package inventory

import (
	"context"
	"net/url"
	"slices"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
)

// ConfirmedProfilePortSelection is derived inside Manager from its private
// journal. Values are native UUIDs keyed by exact active Port management ID.
type ConfirmedProfilePortSelection struct {
	Generation, Profile, Revision string
	Ports                         map[string]string
}

func (s *Service) ReadConfirmedProfilePorts(ctx context.Context, q url.Values, c authn.Claims, labels *authn.PortLabelSelection, profile ConfirmedProfilePortSelection) (any, error) {
	for _, capability := range []string{"workspace.read", "configuration.read", "state.read", "inventory.read"} {
		if !slices.Contains(c.Capabilities, capability) {
			return nil, apitypes.Fail(403, "CAPABILITY_DENIED")
		}
	}
	if labels != nil {
		if err := validatePortLabelSelection(c, *labels); err != nil {
			return nil, err
		}
	}
	return s.read(ctx, "listPorts", nil, q, c, labels, &profile)
}
