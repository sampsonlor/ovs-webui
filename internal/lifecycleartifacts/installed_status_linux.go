//go:build linux

package lifecycleartifacts

import (
	"context"
	"runtime"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

// NewNobleInstalledPackageObserver adds an independent snapshot of dpkg's
// installed tuple. It does not read the package archives, acquire the dpkg
// lock, simulate a plan or claim that a reversal can run.
func NewNobleInstalledPackageObserver() lifecycle.InstalledPackageObserver {
	active := make(chan struct{}, 1)
	return func(ctx context.Context, platform lifecycle.Platform, build lifecycle.Build) lifecycle.BoundObservation {
		var unknown lifecycle.BoundObservation
		unknown.State = lifecycle.ProofUnknown
		pins, ok := nobleBuilds[runtime.GOARCH]
		if !ok || platform != (lifecycle.Platform{Distribution: "ubuntu", Release: "24.04", Architecture: runtime.GOARCH}) ||
			!acceptsNobleBuild(pins[0], build) && !acceptsNobleBuild(pins[1], build) || ctx.Err() != nil {
			return unknown
		}
		select {
		case active <- struct{}{}:
		default:
			return unknown
		}

		// A blocked local read must not hold up the HTTP request or start
		// another collection while the original reader still owns its slot.
		sample := make(chan lifecycle.BoundObservation, 1)
		go func() {
			defer func() { <-active }()
			raw, digest, ok := runtimehost.ReadNobleDpkgStatus(ctx)
			if !ok {
				sample <- unknown
				return
			}
			state := readInstalledStatus(ctx, raw, platform.Architecture, build.PackageRelease)
			sample <- lifecycle.BoundObservation{
				Proof: lifecycle.Proof{State: state, ObservedAt: time.Now().UTC()},
				Value: digest,
			}
		}()
		select {
		case observed := <-sample:
			if ctx.Err() == nil {
				return observed
			}
		case <-ctx.Done():
		}
		return unknown
	}
}
