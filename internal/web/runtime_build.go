package web

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apidto"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
)

const runtimeBuildID = "298ab8d5-0027-461b-86bb-d536d82bde7f"

var (
	buildVersionPattern  = regexp.MustCompile(`^[0-9][0-9A-Za-z.+:~-]{0,95}$`)
	buildRevisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type runtimeBuildResource struct {
	runtimeResource
	Build *apidto.RuntimeBuild `json:"runtime_build,omitempty"`
}

func (a *Authentication) readRuntimeBuild(ctx context.Context, subject publicapi.Subject, software string, observedAt time.Time) (publicapi.Response, error) {
	current, err := a.Revalidate(ctx, subject)
	if err != nil {
		return publicapi.Response{}, err
	}
	if current.PermissionRevision != subject.PermissionRevision {
		return publicapi.Response{}, apitypes.Fail(403, "AUTHORIZATION_CHANGED")
	}
	now := time.Now().UTC()
	if ctx.Err() != nil {
		return publicapi.Response{}, apitypes.Fail(503, "HEALTH_EVIDENCE_UNAVAILABLE")
	}

	state := "unknown"
	var build *apidto.RuntimeBuild
	if separator := strings.LastIndexByte(software, '+'); separator >= 0 {
		version, revision := software[:separator], software[separator+1:]
		if buildVersionPattern.MatchString(version) && buildRevisionPattern.MatchString(revision) {
			state = "ready"
			build = &apidto.RuntimeBuild{Version: version, SourceRevision: revision}
		}
	}
	return runtimeHealthResponse(runtimeBuildResource{
		runtimeResource: runtimeReadResource(runtimeBuildID, "about", state,
			runtimeSource("ovs-webd", "matched-ipc-build", state, &observedAt, now)),
		Build: build,
	})
}
