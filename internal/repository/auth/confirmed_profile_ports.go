package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/url"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
)

func (r *Repository) readConfirmedProfilePorts(ctx context.Context, tx *sql.Tx, c authn.Claims, q url.Values, labels *authn.PortLabelSelection) (any, error) {
	for _, capability := range []string{"configuration.read", "workspace.read", "state.read", "inventory.read"} {
		if err := require(c, capability, false, 0); err != nil {
			return nil, err
		}
	}
	profile, revision := q.Get("confirmed_profile_id"), q.Get("confirmed_profile_revision")
	if len(q["confirmed_profile_id"]) != 1 || len(q["confirmed_profile_revision"]) != 1 ||
		!apitypes.ManagementID(profile) || !apitypes.ManagementID(revision) {
		return nil, apitypes.Fail(422, "INVALID_CONFIRMED_PROFILE_FILTER")
	}
	reader, ok := r.inventory.(interface {
		ReadConfirmedProfilePorts(context.Context, url.Values, authn.Claims, *authn.PortLabelSelection, inventory.ConfirmedProfilePortSelection) (any, error)
	})
	if !ok {
		return nil, apitypes.Fail(503, "DOMAIN_SERVICE_UNAVAILABLE")
	}
	var generation string
	err := tx.QueryRowContext(ctx, `
		SELECT generation FROM inventory_state WHERE singleton=1 AND state='confirmed' AND restore_required=0
	`).Scan(&generation)
	if errors.Is(err, sql.ErrNoRows) {
		if q.Get("cursor") != "" {
			return nil, apitypes.Fail(410, "CURSOR_EXPIRED")
		}
		return nil, apitypes.Fail(503, "PROFILE_PORT_SCOPE_UNAVAILABLE")
	}
	if err != nil {
		return nil, err
	}
	ports, err := executions.ConfirmedProfilePorts(ctx, tx, c.PrincipalID, profile, revision, generation, r.key)
	if err != nil {
		return nil, err
	}
	return reader.ReadConfirmedProfilePorts(ctx, q, c, labels, inventory.ConfirmedProfilePortSelection{
		Generation: generation, Profile: profile, Revision: revision, Ports: ports,
	})
}
