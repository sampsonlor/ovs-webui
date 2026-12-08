//go:build linux

package lifecycleartifacts

import (
	"context"
	"runtime"

	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

// ReadApprovedNobleResolverPlan reads a pinned root-owned document. It does
// not start APT or copy the host's package database.
func ReadApprovedNobleResolverPlan(ctx context.Context, path, sha256 string) lifecycle.ResolverPlanObservation {
	if path == "" {
		return lifecycle.ResolverPlanObservation{}
	}
	raw, ok := runtimehost.ReadApprovedHostFile(ctx, path, sha256, nobleResolverPlanLimit)
	if !ok {
		return lifecycle.ResolverPlanObservation{Configured: true}
	}
	return parseNobleResolverPlan(raw, sha256, runtime.GOARCH)
}
