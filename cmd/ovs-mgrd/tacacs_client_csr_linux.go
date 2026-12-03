//go:build linux

package main

import (
	"context"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/backupop"
	"github.com/sampsonlor/ovs-webui/internal/buildinfo"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/secrets"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
	"github.com/sampsonlor/ovs-webui/internal/secret"
	"github.com/sampsonlor/ovs-webui/internal/tacacstrustpreview"
)

const prepareTACACSClientCSRFlag = "prepare-tacacs-client-csr"

func requestedTACACSClientCSR(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(f *flag.Flag) { requested = requested || f.Name == prepareTACACSClientCSRFlag })
	return requested
}

func runTACACSClientCSR(flags *flag.FlagSet, identity, database, keyDirectory string, output, failure io.Writer) int {
	valid := flags.NArg() == 0 && os.Geteuid() == 0 && database != "" && tacacstrustpreview.ValidClientIdentity(identity)
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case prepareTACACSClientCSRFlag, "database":
		case "secret-key-directory":
			valid = valid && keyDirectory != ""
		default:
			valid = false
		}
	})
	if !valid || !requestedTACACSClientCSR(flags) {
		fmt.Fprintln(failure, "TACACS_CLIENT_CSR_CONFIGURATION_INVALID")
		return 2
	}
	if keyDirectory == "" {
		keyDirectory = filepath.Join(filepath.Dir(database), "secret-keys")
	}
	syscall.Umask(0077)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	csr, err := prepareTACACSClientCSR(ctx, database, keyDirectory, identity)
	switch {
	case errors.Is(err, secrets.ErrTACACSClientIdentityConflict):
		fmt.Fprintln(failure, secrets.ErrTACACSClientIdentityConflict)
		return 1
	case err != nil:
		fmt.Fprintln(failure, "TACACS_CLIENT_CSR_UNAVAILABLE")
		return 1
	}
	if err := pem.Encode(output, &pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr}); err != nil {
		fmt.Fprintln(failure, "TACACS_CLIENT_CSR_OUTPUT_UNAVAILABLE")
		return 1
	}
	return 0
}

func prepareTACACSClientCSR(ctx context.Context, database, keyDirectory, identity string) ([]byte, error) {
	var csr []byte
	err := withTACACSClientStore(ctx, database, keyDirectory, func(privileged *secrets.Store) error {
		var err error
		csr, err = privileged.PrepareTACACSClientCSR(ctx, identity)
		return err
	})
	return csr, err
}

func withTACACSClientStore(ctx context.Context, database, keyDirectory string, run func(*secrets.Store) error) error {
	release, err := backupop.HoldPairedStartup(database)
	if err != nil {
		return err
	}
	defer release()
	store, err := sqlite.OpenCurrentSchema(ctx, sqlite.Options{
		Path: database, Kind: repository.Manager, SoftwareVersion: buildinfo.SoftwareVersion(),
	})
	defer store.Close()
	if err != nil {
		return err
	}
	keys, err := secret.LoadKeys(keyDirectory)
	if err != nil {
		return err
	}
	privileged, err := secrets.New(ctx, store, secret.Privileged, keys)
	if err != nil {
		return err
	}
	return run(privileged)
}
