//go:build linux

package main

import (
	"context"
	"errors"
	"flag"
	"sync/atomic"

	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/lifecycleartifacts"
	"github.com/sampsonlor/ovs-webui/internal/lifecyclebackup"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

type lifecycleObservationOptions struct {
	switchSocket, databaseExecutable, switchExecutable, manifest, manifestDigest string
	review, reviewDigest                                                         string
	backupRoot, backupUse, backupUseDigest                                       string
	packageRoot, packagePlan, packagePlanDigest                                  string
}

func lifecycleObservationFlags() *lifecycleObservationOptions {
	options := new(lifecycleObservationOptions)
	flag.StringVar(&options.switchSocket, "lifecycle-vswitchd-socket", "", "Reviewed local ovs-vswitchd control socket for lifecycle observation")
	flag.StringVar(&options.databaseExecutable, "lifecycle-ovsdb-executable", "", "Expected installed ovsdb-server executable for lifecycle observation")
	flag.StringVar(&options.switchExecutable, "lifecycle-vswitchd-executable", "", "Expected installed ovs-vswitchd executable for lifecycle observation")
	flag.StringVar(&options.manifest, "lifecycle-source-manifest", "", "Reviewed OVS build source manifest for lifecycle observation")
	flag.StringVar(&options.manifestDigest, "lifecycle-source-manifest-sha256", "", "Approved SHA-256 of the lifecycle source manifest")
	flag.StringVar(&options.review, "lifecycle-reviewed-transition", "", "Root-reviewed exact OVS lifecycle transition declaration")
	flag.StringVar(&options.reviewDigest, "lifecycle-reviewed-transition-sha256", "", "Independently approved SHA-256 of the lifecycle transition declaration")
	flag.StringVar(&options.backupRoot, "lifecycle-backup-pair-root", "", "Private root containing the sealed lifecycle backup pair")
	flag.StringVar(&options.backupUse, "lifecycle-backup-pair-use", "", "Root-reviewed use of the exact sealed lifecycle backup pair")
	flag.StringVar(&options.backupUseDigest, "lifecycle-backup-pair-use-sha256", "", "Independently approved SHA-256 of the lifecycle backup pair use declaration")
	flag.StringVar(&options.packageRoot, "lifecycle-package-root", "", "Root-owned exact reviewed Noble upgrade and rollback package evidence")
	flag.StringVar(&options.packagePlan, "lifecycle-package-plan", "", "Root-approved offline Noble APT resolver plan")
	flag.StringVar(&options.packagePlanDigest, "lifecycle-package-plan-sha256", "", "Independently approved SHA-256 of that offline plan")
	return options
}

func (o lifecycleObservationOptions) nativeObserver(databaseSocket string, uid uint32) (*runtimehost.OVSLifecycleObserver, error) {
	if (o.review == "") != (o.reviewDigest == "") {
		return nil, errors.New("incomplete lifecycle transition review configuration")
	}
	if o.packageRoot != "" && o.review == "" {
		return nil, errors.New("lifecycle package inputs require an approved transition")
	}
	if (o.packagePlan == "") != (o.packagePlanDigest == "") || o.packagePlan != "" && o.packageRoot == "" {
		return nil, errors.New("incomplete lifecycle resolver plan configuration")
	}
	if o.backupRoot != "" || o.backupUse != "" || o.backupUseDigest != "" {
		if o.review == "" || o.backupRoot == "" || o.backupUse == "" || o.backupUseDigest == "" {
			return nil, errors.New("incomplete lifecycle backup evidence configuration")
		}
	}
	if o.switchSocket == "" && o.databaseExecutable == "" && o.switchExecutable == "" &&
		o.manifest == "" && o.manifestDigest == "" {
		if o.review != "" {
			return nil, errors.New("lifecycle transition review requires daemon observation")
		}
		return nil, nil
	}
	return runtimehost.NewOVSLifecycleObserver(runtimehost.OVSLifecycleOptions{
		Database: runtimehost.OVSDaemonEndpoint{Socket: databaseSocket, Executable: o.databaseExecutable, PeerUID: uid},
		Switch:   runtimehost.OVSDaemonEndpoint{Socket: o.switchSocket, Executable: o.switchExecutable, PeerUID: uid},
		Manifest: o.manifest, ManifestSHA256: o.manifestDigest,
	})
}

func (o lifecycleObservationOptions) connect(ctx context.Context, native *runtimehost.OVSLifecycleObserver, observed *inventory.Service) *lifecycle.PreflightObserver {
	if native == nil {
		return nil
	}
	var backupReader, packageReader atomic.Pointer[lifecycle.RecoveryEvidenceReader]
	if o.backupRoot != "" {
		go func() {
			reader, err := lifecyclebackup.Open(ctx, o.backupRoot, o.backupUse, o.backupUseDigest)
			if err == nil && ctx.Err() == nil {
				backupReader.Store(&reader)
			}
		}()
	}
	if o.packageRoot != "" {
		go func() {
			reader, err := lifecycleartifacts.Open(ctx, o.packageRoot, o.loadReview(ctx))
			if err == nil && ctx.Err() == nil {
				packageReader.Store(&reader)
			}
		}()
	}
	recovery := func(ctx context.Context, scope lifecycle.RecoveryEvidenceScope) lifecycle.RecoveryEvidence {
		var result lifecycle.RecoveryEvidence
		if reader := backupReader.Load(); reader != nil {
			result = (*reader)(ctx, scope)
		}
		if reader := packageReader.Load(); reader != nil {
			packages := (*reader)(ctx, scope)
			result.TargetArtifacts = packages.TargetArtifacts
			result.TransitionArchives = packages.TransitionArchives
			result.TransitionArchiveSetSHA256 = packages.TransitionArchiveSetSHA256
		}
		result.ResolverPlan = lifecycleartifacts.ReadApprovedNobleResolverPlan(ctx, o.packagePlan, o.packagePlanDigest)
		return result
	}
	view := lifecycle.NewPreflightObserver(nil, native, observed, recovery)
	if o.packageRoot != "" {
		view.WithInstalledPackageObserver(lifecycleartifacts.NewNobleInstalledPackageObserver())
	}
	if o.review != "" {
		view.WithReviewedTransition(o.loadReview)
	}
	return view
}

func (o lifecycleObservationOptions) loadReview(ctx context.Context) *lifecycle.ReviewedTransition {
	raw, ok := runtimehost.ReadApprovedOVSLifecycleReview(ctx, o.review, o.reviewDigest)
	if !ok {
		return nil
	}
	review, _ := lifecycle.ParseReviewedTransition(raw, o.reviewDigest)
	return review
}
