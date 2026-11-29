//go:build linux

package backupop

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"golang.org/x/sys/unix"
)

const (
	fixtureWorkerMode = "OVS_WEBUI_CROSS_OWNER_PROBE"
	fixtureWebDigest  = "OVS_WEBUI_CROSS_OWNER_WEB_SHA256"
	fixtureProbeName  = "cross-owner-fixture.test"
	fixtureWebUID     = 59773
	fixtureWebGID     = 59774
)

func TestNativeRestoreCrossOwnerCustody(t *testing.T) {
	if mode := os.Getenv(fixtureWorkerMode); mode != "" {
		runCrossOwnerChild(t, mode)
		return
	}
	if os.Getenv("OVS_WEBUI_CI_RESTORE_CROSS_OWNER") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" ||
		os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Geteuid() != 0 {
		t.Skip("requires an opted-in disposable hosted Linux root fixture")
	}
	root := t.TempDir()
	for _, path := range []string{filepath.Dir(root), root} {
		if err := os.Chmod(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	owner := restoreOwner{uid: fixtureWebUID, gid: fixtureWebGID}
	for _, kind := range []repository.Kind{repository.Manager, repository.Web} {
		parent := filepath.Join(root, string(kind))
		if err := os.Mkdir(parent, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(parent, string(kind)+".db")
		initializeCrossOwnerSQLite(t, path, kind)
	}
	web := filepath.Join(root, "web", "web.db")
	manager := filepath.Join(root, "manager", "manager.db")
	staged := filepath.Join(privateRestoreFixtureDirectory(t), "web.db")
	initializeCrossOwnerSQLite(t, staged, repository.Web)
	spare := filepath.Join(filepath.Dir(web), restoreInstallSpareName(testInstallJournal))
	preparedImage, err := os.ReadFile(staged)
	if err != nil {
		t.Fatal(err)
	}
	writeFixtureRestoreFile(t, spare, preparedImage)
	for _, path := range []string{web, web + ".lock", spare, filepath.Dir(web)} {
		if err := os.Chown(path, int(owner.uid), int(owner.gid)); err != nil {
			t.Fatal(err)
		}
	}
	before := Pair{Manager: installFixtureDigest(t, manager), Web: installFixtureDigest(t, web)}
	desired := Pair{Manager: before.Manager, Web: installFixtureDigest(t, spare)}
	rootFD, uid := openFixtureGate(t, root)
	gate, err := lockPairedStateRoot(rootFD, uid, unix.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(gate)
	webDir := openCrossOwnerFixture(t, filepath.Dir(web))
	webGuard := openCrossOwnerFixture(t, web+".lock")
	managerGuard := openCrossOwnerFixture(t, manager+".lock")
	for _, guard := range []*os.File{managerGuard, webGuard} {
		if err := unix.Flock(int(guard.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			t.Fatal(err)
		}
	}
	beforeParent := crossOwnerFixtureMeta(t, webDir)
	beforeGuard := crossOwnerFixtureMeta(t, webGuard)
	beforePrepared := crossOwnerPathMeta(t, spare)
	beforeImage := crossOwnerPathMeta(t, web)
	if beforeParent.UID != owner.uid || beforeParent.GID != owner.gid || beforeParent.Mode != unix.S_IFDIR|0700 ||
		beforeImage.UID != owner.uid || beforeImage.GID != owner.gid || beforePrepared.UID != owner.uid || beforePrepared.GID != owner.gid {
		t.Fatal("fixture did not establish distinct original Web ownership")
	}
	review, err := json.Marshal([]fixtureRestoreMeta{beforeParent, beforeGuard, beforeImage, beforePrepared})
	if err != nil {
		t.Fatal(err)
	}
	journal := Journal{Version: 1, ID: testInstallJournal, ReviewSHA256: fixtureRestoreDigest(review), Decision: Install,
		Images: Images{Before: before, Prepared: desired}}
	state := journalStore{parent: gate, owner: uid}
	if err := state.publishPending(journal); err != nil {
		t.Fatal(err)
	}
	probePath := stageCrossOwnerProbe(t, root)
	worker := crossOwnerWorker(t, probePath, "hold", before.Web)
	input, err := worker.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := worker.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	var waited bool
	defer func() {
		if !waited {
			_ = worker.Process.Kill()
			_ = worker.Wait()
		}
	}()
	reader := bufio.NewScanner(output)
	reader.Buffer(make([]byte, 64), 256)
	expectCrossOwnerStage(t, reader, "web-descriptor-open")
	if err := unix.Fchown(int(webDir.Fd()), 0, os.Getegid()); err != nil {
		t.Fatal(err)
	}
	inCustody := crossOwnerFixtureMeta(t, webDir)
	workingParent := beforeParent
	workingParent.UID, workingParent.GID = 0, uint32(os.Getegid())
	if inCustody != workingParent || webDir.Sync() != nil {
		t.Fatal("custody changed an unreviewed directory attribute")
	}
	if _, err := io.WriteString(input, "check\n"); err != nil {
		t.Fatal(err)
	}
	expectCrossOwnerStage(t, reader, "fresh-open-denied-old-descriptor-valid")
	checked := openCrossOwnerFixture(t, web)
	_, leaseErr := unix.FcntlInt(checked.Fd(), unix.F_SETLEASE, unix.F_WRLCK)
	if err := checked.Close(); err != nil || !errors.Is(leaseErr, unix.EAGAIN) {
		t.Fatalf("kernel did not identify the stale descriptor: lease=%v close=%v", leaseErr, err)
	}
	slot := closedInstallSlot{directory: webDir, guard: webGuard, kind: repository.Web, owner: owner}
	if err := slot.exchange(t.Context(), journal.ID, before.Web, desired.Web); !errors.Is(err, repository.ErrUnavailable) {
		t.Fatalf("exchange accepted a still-open Web descriptor: %v", err)
	}
	assertFixtureCurrentPair(t, root, before)
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	waitErr := worker.Wait()
	waited = true
	if waitErr != nil {
		t.Fatal(waitErr)
	}
	if err := slot.exchange(t.Context(), journal.ID, before.Web, desired.Web); err != nil {
		t.Fatal(err)
	}
	if current := crossOwnerPathMeta(t, web); current != beforePrepared || crossOwnerPathMeta(t, spare) != beforeImage ||
		crossOwnerPathMeta(t, web+".lock") != beforeGuard {
		t.Fatal("exchange changed the owner or identity of a reviewed file")
	}
	if err := unix.Fchown(int(webDir.Fd()), int(owner.uid), int(owner.gid)); err != nil {
		t.Fatal(err)
	}
	if crossOwnerFixtureMeta(t, webDir) != beforeParent || webDir.Sync() != nil {
		t.Fatal("Web directory did not return to its exact original metadata")
	}
	assertFixtureCurrentPair(t, root, desired)
	observed, err := sqlite.InspectRestoreCopy(t.Context(), web, repository.Web, owner.uid)
	if err != nil || observed.SHA256 != desired.Web {
		t.Fatalf("installed Web image failed the read-only SQLite verifier: %v", err)
	}
	if err := crossOwnerWorker(t, probePath, "read", desired.Web).Run(); err != nil {
		t.Fatal("distinct Web owner cannot read the selected image", err)
	}
	if err := state.finish(journal, desired); err != nil {
		t.Fatal(err)
	}
}

func runCrossOwnerChild(t *testing.T, mode string) {
	self, err := os.Executable()
	groups, groupErr := os.Getgroups()
	if err != nil || filepath.Base(self) != fixtureProbeName || os.Geteuid() != fixtureWebUID ||
		os.Getegid() != fixtureWebGID || groupErr != nil || len(groups) != 0 || !validRestoreDigest(os.Getenv(fixtureWebDigest)) {
		t.Fatal("invalid cross-owner fixture process identity")
	}
	root := filepath.Dir(self)
	assertDenied := func(path string) {
		t.Helper()
		file, err := os.Open(path)
		if file != nil {
			_ = file.Close()
		}
		if !errors.Is(err, os.ErrPermission) {
			t.Fatal("fixture owner crossed the filesystem ownership boundary", err)
		}
	}
	web := filepath.Join(root, "web", "web.db")
	manager := filepath.Join(root, "manager", "manager.db")
	assertDenied(manager)
	if mode == "read" {
		if installFixtureDigest(t, web) != os.Getenv(fixtureWebDigest) {
			t.Fatal("unexpected Web image after custody return")
		}
		return
	}
	if mode != "hold" {
		t.Fatal("unknown fixture probe mode")
	}
	old, err := os.OpenFile(web, os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	data, err := io.ReadAll(io.LimitReader(old, 2<<20))
	if err != nil || fixtureRestoreDigest(data) != os.Getenv(fixtureWebDigest) {
		t.Fatal("wrong original Web image", err)
	}
	fmt.Println("web-descriptor-open")
	release := bufio.NewReaderSize(os.Stdin, 64)
	if request, err := release.ReadSlice('\n'); err != nil || string(request) != "check\n" {
		t.Fatal("invalid custody test checkpoint", err)
	}
	assertDenied(web)
	assertDenied(manager)
	var header [16]byte
	if _, err := old.ReadAt(header[:], 0); err != nil || string(header[:]) != "SQLite format 3\x00" {
		t.Fatal("previous Web descriptor was unexpectedly revoked", err)
	}
	fmt.Println("fresh-open-denied-old-descriptor-valid")
	if _, err := release.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatal("invalid fixture descriptor release", err)
	}
}

func crossOwnerWorker(t *testing.T, executable, mode, digest string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestNativeRestoreCrossOwnerCustody$")
	cmd.Env = []string{fixtureWorkerMode + "=" + mode, fixtureWebDigest + "=" + digest}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: fixtureWebUID, Gid: fixtureWebGID, Groups: []uint32{}}}
	cmd.Stderr = os.Stderr
	return cmd
}

func stageCrossOwnerProbe(t *testing.T, root string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	from := openCrossOwnerFixture(t, self)
	data, err := io.ReadAll(io.LimitReader(from, (64<<20)+1))
	if err != nil || len(data) == 0 || len(data) > 64<<20 {
		t.Fatal("fixture binary exceeds its copy budget", err)
	}
	path := filepath.Join(root, fixtureProbeName)
	if err := os.WriteFile(path, data, 0555); err != nil {
		t.Fatal(err)
	}
	return path
}

func expectCrossOwnerStage(t *testing.T, output *bufio.Scanner, expected string) {
	t.Helper()
	if !output.Scan() || output.Text() != expected {
		t.Fatalf("expected %s: %s, %v", expected, output.Text(), output.Err())
	}
}

func initializeCrossOwnerSQLite(t *testing.T, path string, kind repository.Kind) {
	t.Helper()
	if err := sqlite.Initialize(t.Context(), sqlite.Options{Path: path, Kind: kind, SoftwareVersion: "synthetic-test"}); err != nil {
		t.Fatal(err)
	}
}

func openCrossOwnerFixture(t *testing.T, path string) *os.File {
	t.Helper()
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func crossOwnerFixtureMeta(t *testing.T, file *os.File) fixtureRestoreMeta {
	t.Helper()
	meta, err := fixtureRestoreMetadata(file)
	if err != nil {
		t.Fatal(err)
	}
	return meta
}

func crossOwnerPathMeta(t *testing.T, path string) fixtureRestoreMeta {
	t.Helper()
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	return crossOwnerFixtureMeta(t, file)
}
