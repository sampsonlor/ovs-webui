// sqlite_snapshot_check reads a closed package-fixture snapshot using the
// same STRICT-aware SQLite driver as the product daemons.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const maxSnapshot = 64 << 20

func fixtureSnapshot(path string) (os.FileInfo, error) {
	name := filepath.Base(path)
	if !filepath.IsAbs(path) || path != filepath.Clean(path) || name != "manager.db" && name != "web.db" {
		return nil, errors.New("expected a package fixture snapshot path")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxSnapshot {
		return nil, errors.New("invalid closed package fixture snapshot")
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("package fixture snapshot has a recovery sidecar")
		}
	}
	return info, nil
}

func schemaVersion(ctx context.Context, path string) (int64, error) {
	before, err := fixtureSnapshot(path)
	if err != nil {
		return 0, err
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath, RawQuery: "mode=ro&immutable=1&_pragma=query_only(1)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return 0, err
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var status string
	if !rows.Next() || rows.Scan(&status) != nil || status != "ok" || rows.Next() || rows.Err() != nil {
		return 0, errors.New("package fixture quick check failed")
	}
	var version int64
	if err := db.QueryRowContext(ctx, "SELECT max(version) FROM schema_migrations").Scan(&version); err != nil || version < 1 {
		return 0, errors.New("package fixture migration history is unavailable")
	}
	after, err := fixtureSnapshot(path)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return 0, errors.New("package fixture snapshot changed during verification")
	}
	return version, nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "expected one closed package fixture snapshot")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	version, err := schemaVersion(ctx, os.Args[1])
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "package fixture SQLite snapshot verification failed")
		os.Exit(1)
	}
	fmt.Println(version)
}
