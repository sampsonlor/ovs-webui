//go:build linux

package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"golang.org/x/sys/unix"
)

type LifecycleBackupOrigin struct {
	GenerationID, SchemaSHA256, RootUUID string
}

// VerifiedLifecycleBackupPair represents the two independently verified
// closed images. A root review can select their use but cannot supply Origin.
type VerifiedLifecycleBackupPair struct {
	root, id string
	identity BackupPairIdentity
	origin   LifecycleBackupOrigin
	files    lifecycleBackupFiles
}

type lifecycleBackupFiles struct {
	root, pair, manager, web   os.FileInfo
	manifest                   os.FileInfo
	managerManifest, managerDB os.FileInfo
	webManifest, webDB         os.FileInfo
}

// VerifyLifecycleBackupOrigin must run outside the request path. It verifies
// both complete images, then reads the origin through the same Manager image
// descriptor used for hashing. It starts no services and changes no archive.
func VerifyLifecycleBackupOrigin(ctx context.Context, root, id string) (*VerifiedLifecycleBackupPair, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	files, err := readLifecycleBackupFiles(ctx, root, id)
	if err != nil {
		return nil, err
	}
	pair := filepath.Join(root, backupPairPrefix+id)
	data, err := readLifecycleBackupManifest(filepath.Join(pair, pairManifestFile), files.manifest)
	if err != nil {
		return nil, err
	}
	manifest, err := decodeBackupPairManifest(data, id)
	if err != nil {
		return nil, err
	}
	origin, err := verifyLifecycleBackupSnapshot(ctx, filepath.Join(pair, "manager"), manifest.Manager, files.managerManifest, files.managerDB)
	if err != nil {
		return nil, err
	}
	if _, err = verifyLifecycleBackupSnapshot(ctx, filepath.Join(pair, "web"), manifest.Web, files.webManifest, files.webDB); err != nil {
		return nil, err
	}
	identity, err := backupPairIdentity(manifest, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	verified := &VerifiedLifecycleBackupPair{root: root, id: id, identity: identity, origin: origin, files: files}
	if _, _, err = verified.Current(ctx); err != nil {
		return nil, err
	}
	return verified, nil
}

// Current rereads only metadata and the bounded canonical pair manifest. The
// observation is withheld if either complete verified image lost continuity.
func (verified *VerifiedLifecycleBackupPair) Current(ctx context.Context) (BackupPairIdentity, LifecycleBackupOrigin, error) {
	files, err := readLifecycleBackupFiles(ctx, verified.root, verified.id)
	if err != nil || !verified.files.same(files) {
		return BackupPairIdentity{}, LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	path := filepath.Join(verified.root, backupPairPrefix+verified.id, pairManifestFile)
	data, err := readLifecycleBackupManifest(path, files.manifest)
	if err != nil {
		return BackupPairIdentity{}, LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	digest := sha256.Sum256(data)
	after, err := readLifecycleBackupFiles(ctx, verified.root, verified.id)
	if err != nil || !files.same(after) || hex.EncodeToString(digest[:]) != verified.identity.ManifestSHA256 {
		return BackupPairIdentity{}, LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	return verified.identity, verified.origin, nil
}

func readLifecycleBackupFiles(ctx context.Context, root, id string) (lifecycleBackupFiles, error) {
	var files lifecycleBackupFiles
	if ctx.Err() != nil || !backupUUID.MatchString(id) || !privatePairDirectory(root) {
		return files, pairUnavailable(ctx)
	}
	pair := filepath.Join(root, backupPairPrefix+id)
	manager, web := filepath.Join(pair, "manager"), filepath.Join(pair, "web")
	if !exactPairEntries(pair, pairManifestFile, "manager", "web") ||
		!exactPairEntries(manager, pairManifestFile, pairDatabaseFile) || !exactPairEntries(web, pairManifestFile, pairDatabaseFile) {
		return files, pairUnavailable(ctx)
	}
	for _, row := range []struct {
		path string
		info *os.FileInfo
	}{{root, &files.root}, {pair, &files.pair}, {manager, &files.manager}, {web, &files.web}} {
		info, err := os.Lstat(row.path)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return files, pairUnavailable(ctx)
		}
		*row.info = info
	}
	for _, row := range []struct {
		path string
		info *os.FileInfo
		max  int64
	}{
		{filepath.Join(pair, pairManifestFile), &files.manifest, MaxBackupPairManifestBytes},
		{filepath.Join(manager, pairManifestFile), &files.managerManifest, MaxBackupPairManifestBytes},
		{filepath.Join(manager, pairDatabaseFile), &files.managerDB, MaxBackupPairDatabaseBytes},
		{filepath.Join(web, pairManifestFile), &files.webManifest, MaxBackupPairManifestBytes},
		{filepath.Join(web, pairDatabaseFile), &files.webDB, MaxBackupPairDatabaseBytes},
	} {
		info, err := os.Lstat(row.path)
		if err != nil || !safeFile(info, uint32(os.Geteuid())) || info.Size() <= 0 || info.Size() > row.max {
			return files, pairUnavailable(ctx)
		}
		*row.info = info
	}
	if ctx.Err() != nil {
		return files, pairUnavailable(ctx)
	}
	return files, nil
}

func (a lifecycleBackupFiles) same(b lifecycleBackupFiles) bool {
	// Other sealed archives can be published under the same backup root.
	return os.SameFile(a.root, b.root) && sameLifecycleBackupFile(a.pair, b.pair) &&
		sameLifecycleBackupFile(a.manager, b.manager) && sameLifecycleBackupFile(a.web, b.web) &&
		sameLifecycleBackupFile(a.manifest, b.manifest) && sameLifecycleBackupFile(a.managerManifest, b.managerManifest) &&
		sameLifecycleBackupFile(a.managerDB, b.managerDB) && sameLifecycleBackupFile(a.webManifest, b.webManifest) &&
		sameLifecycleBackupFile(a.webDB, b.webDB)
}

func sameLifecycleBackupFile(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) &&
		a.Sys().(*syscall.Stat_t).Ctim == b.Sys().(*syscall.Stat_t).Ctim
}

func openLifecycleBackupFile(path string, selected os.FileInfo) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, repository.ErrUnavailable
	}
	file := os.NewFile(uintptr(fd), "verified-backup-component")
	info, err := file.Stat()
	if err != nil || !safeFile(info, uint32(os.Geteuid())) || !sameLifecycleBackupFile(selected, info) {
		_ = file.Close()
		return nil, repository.ErrUnavailable
	}
	return file, nil
}

func readLifecycleBackupManifest(path string, selected os.FileInfo) ([]byte, error) {
	file, err := openLifecycleBackupFile(path, selected)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxBackupPairManifestBytes+1))
	if err != nil || int64(len(data)) != selected.Size() {
		return nil, repository.ErrUnavailable
	}
	return data, nil
}

func verifyLifecycleBackupSnapshot(ctx context.Context, directory string, expected BackupPairSnapshot, manifestInfo, dbInfo os.FileInfo) (LifecycleBackupOrigin, error) {
	data, err := readLifecycleBackupManifest(filepath.Join(directory, pairManifestFile), manifestInfo)
	digest := sha256.Sum256(data)
	if err != nil || !exactPairJSON(data, expected.BackupManifest) || hex.EncodeToString(digest[:]) != expected.ManifestSHA256 ||
		dbInfo.Size() != expected.DatabaseBytes {
		return LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	file, err := openLifecycleBackupFile(filepath.Join(directory, pairDatabaseFile), dbInfo)
	if err != nil {
		return LifecycleBackupOrigin{}, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, backupReader{ctx: ctx, source: io.LimitReader(file, dbInfo.Size()+1)})
	if err != nil || size != dbInfo.Size() || hex.EncodeToString(hash.Sum(nil)) != expected.BackupManifest.SHA256 {
		return LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	db, closeImage, err := openPinnedRestoreImage(file, dbInfo)
	if err != nil {
		return LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	defer closeImage()
	kind := expected.BackupManifest.Kind
	if verifyBackupDatabase(ctx, db, kind, expected.BackupManifest) != nil {
		return LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	if kind == repository.Manager {
		return readLifecycleBackupOrigin(ctx, db)
	}
	return LifecycleBackupOrigin{}, nil
}

func readLifecycleBackupOrigin(ctx context.Context, db *sql.DB) (LifecycleBackupOrigin, error) {
	var origin LifecycleBackupOrigin
	var envelope []byte
	var observed struct {
		Database   string    `json:"database"`
		Schema     string    `json:"schema"`
		Root       string    `json:"root"`
		ObservedAt time.Time `json:"observed_at"`
		Continuous bool      `json:"continuous"`
	}
	err := db.QueryRowContext(ctx, `SELECT generation,evidence FROM inventory_state WHERE singleton=1
  AND state='confirmed' AND pending_digest='' AND restore_required=0`).Scan(&origin.GenerationID, &envelope)
	if err != nil || !backupUUID.MatchString(origin.GenerationID) || len(envelope) > 524288 || json.Unmarshal(envelope, &observed) != nil ||
		observed.Database != "Open_vSwitch" || !validPairDigest(observed.Schema) || !apitypes.UUID(observed.Root) ||
		observed.ObservedAt.IsZero() || !observed.Continuous || ctx.Err() != nil {
		return LifecycleBackupOrigin{}, pairUnavailable(ctx)
	}
	origin.SchemaSHA256, origin.RootUUID = observed.Schema, observed.Root
	return origin, nil
}
