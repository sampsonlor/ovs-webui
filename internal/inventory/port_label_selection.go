package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
)

// ReadUserLabelPorts intersects an authenticated private selection with the
// Manager's exact current Port snapshot before ordering and pagination.
func (s *Service) ReadUserLabelPorts(ctx context.Context, q url.Values, c authn.Claims, selection authn.PortLabelSelection) (any, error) {
	if err := validatePortLabelSelection(c, selection); err != nil {
		return nil, err
	}
	return s.read(ctx, "listPorts", nil, q, c, &selection, nil)
}

func validatePortLabelSelection(c authn.Claims, selection authn.PortLabelSelection) error {
	if c.PrincipalID != selection.PrincipalID || !slices.Contains(c.Capabilities, "workspace.read") ||
		!slices.Contains(c.Capabilities, "state.read") || !slices.Contains(c.Capabilities, "inventory.read") {
		return apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	key, err := hex.DecodeString(selection.MatchKey)
	if !apitypes.ManagementID(selection.PrincipalID) || !apitypes.ManagementID(selection.Generation) ||
		err != nil || len(key) != sha256.Size || strings.ToLower(selection.MatchKey) != selection.MatchKey ||
		selection.PortIDs == nil || len(selection.PortIDs) > authn.MaxPortLabelSelection ||
		(selection.LabelRevision == "" && len(selection.PortIDs) != 0) ||
		(selection.LabelRevision != "" && !apitypes.ManagementID(selection.LabelRevision)) {
		return apitypes.Fail(422, "INVALID_PORT_LABEL_SELECTION")
	}
	for i, id := range selection.PortIDs {
		if !apitypes.ManagementID(id) || (i > 0 && selection.PortIDs[i-1] >= id) {
			return apitypes.Fail(422, "INVALID_PORT_LABEL_SELECTION")
		}
	}
	return nil
}
