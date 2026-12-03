package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/backupop"
	"github.com/sampsonlor/ovs-webui/internal/buildinfo"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/auth"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

const (
	reviewProfileOrphanFlag    = "review-orphaned-access-vlan-profile-binding"
	releaseProfileOrphanFlag   = "release-orphaned-access-vlan-profile-binding"
	profileOrphanDigestFlag    = "profile-binding-review-sha256"
	profileOrphanRequestIDFlag = "profile-binding-recovery-request-id"
)

type profileBindingRecoveryFlags struct {
	review, release, digest, requestID string
}

func registerProfileBindingRecoveryFlags(flags *flag.FlagSet) *profileBindingRecoveryFlags {
	opts := &profileBindingRecoveryFlags{}
	flags.StringVar(&opts.review, reviewProfileOrphanFlag, "", "Offline root review of an orphaned Profile binding for one exact Port management ID")
	flags.StringVar(&opts.release, releaseProfileOrphanFlag, "", "Offline root release of an exact reviewed orphaned Profile binding")
	flags.StringVar(&opts.digest, profileOrphanDigestFlag, "", "Exact digest emitted by the root Profile binding review")
	flags.StringVar(&opts.requestID, profileOrphanRequestIDFlag, "", "Recovery request ID emitted by the root Profile binding review")
	return opts
}

func (f *profileBindingRecoveryFlags) requested(flags *flag.FlagSet) bool {
	requested := false
	flags.Visit(func(option *flag.Flag) {
		switch option.Name {
		case reviewProfileOrphanFlag, releaseProfileOrphanFlag, profileOrphanDigestFlag, profileOrphanRequestIDFlag:
			requested = true
		}
	})
	return requested
}

func (f *profileBindingRecoveryFlags) valid(flags *flag.FlagSet) bool {
	valid := flags.NArg() == 0
	review, release, digest, request := false, false, false, false
	flags.Visit(func(option *flag.Flag) {
		switch option.Name {
		case reviewProfileOrphanFlag:
			review = true
		case releaseProfileOrphanFlag:
			release = true
		case profileOrphanDigestFlag:
			digest = true
		case profileOrphanRequestIDFlag:
			request = true
		case "database", "auth-key-file":
			valid = valid && option.Value.String() != ""
		default:
			valid = false
		}
	})
	if review {
		return valid && !release && !digest && !request && apitypes.ManagementID(f.review)
	}
	return valid && release && digest && request && auth.ValidProfileBindingOrphanRelease(f.release, f.requestID, f.digest)
}

func runProfileBindingRecovery(flags *flag.FlagSet, inputs *profileBindingRecoveryFlags, database, keyPath string, output, failure io.Writer) int {
	if !inputs.valid(flags) || os.Geteuid() != 0 || !filepath.IsAbs(database) {
		fmt.Fprintln(failure, "PROFILE_BINDING_RECOVERY_CONFIGURATION_INVALID")
		return 2
	}
	if keyPath == "" {
		keyPath = filepath.Join(filepath.Dir(database), "auth.key")
	}
	syscall.Umask(0077)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	receipt, err := profileBindingRecovery(ctx, inputs, database, keyPath)
	if errors.Is(err, repository.ErrCommitUnknown) {
		fmt.Fprintln(failure, "PROFILE_BINDING_RECOVERY_COMMIT_UNKNOWN")
		return 1
	}
	if err != nil {
		fmt.Fprintln(failure, auth.ErrorCode(err))
		return 1
	}
	if err = json.NewEncoder(output).Encode(receipt); err != nil {
		fmt.Fprintln(failure, "PROFILE_BINDING_RECOVERY_OUTPUT_UNAVAILABLE")
		return 1
	}
	return 0
}

func profileBindingRecovery(ctx context.Context, inputs *profileBindingRecoveryFlags, database, keyPath string) (any, error) {
	release, err := backupop.HoldPairedStartup(database)
	if err != nil {
		return nil, apitypes.Fail(503, "PROFILE_BINDING_RECOVERY_STORAGE_UNAVAILABLE")
	}
	defer release()
	store, err := sqlite.OpenCurrentSchema(ctx, sqlite.Options{
		Path: database, Kind: repository.Manager, SoftwareVersion: buildinfo.SoftwareVersion(),
	})
	if store != nil {
		defer store.Close()
	}
	if err != nil {
		return nil, apitypes.Fail(503, "PROFILE_BINDING_RECOVERY_STORAGE_UNAVAILABLE")
	}
	key, err := authn.KeyFile(keyPath, false)
	if err != nil {
		return nil, apitypes.Fail(503, "AUTH_KEY_UNAVAILABLE")
	}
	r, err := auth.New(store, key)
	if err != nil {
		return nil, err
	}
	if inputs.review != "" {
		return r.ReviewProfileBindingOrphan(ctx, inputs.review)
	}
	return r.ReleaseProfileBindingOrphan(ctx, inputs.release, inputs.requestID, inputs.digest)
}
