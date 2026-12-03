package auth

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
)

type profileTagComparison struct {
	State       string `json:"state"`
	Reason      string `json:"reason"`
	ObservedTag *int   `json:"observed_vlan_tag"`
}

func compareConfirmedProfileTag(proof executions.AccessVLANProfileApplication, view plan.Snapshot) profileTagComparison {
	if view.Generation != proof.Port.Generation {
		return profileTagComparison{State: "unknown", Reason: "PROFILE_GENERATION_CHANGED"}
	}
	p, ok := view.Ports[proof.Port.ManagementID]
	if !ok || p.Binding != proof.Port {
		return profileTagComparison{State: "unknown", Reason: "PROFILE_BINDING_CHANGED"}
	}
	if !p.Known {
		return profileTagComparison{State: "unknown", Reason: "PROFILE_CURRENT_UNAVAILABLE"}
	}
	target, ok := plan.AccessVLANProfileTargetFor(p, view.Schema)
	if !ok {
		return profileTagComparison{State: "unsupported", Reason: "PROFILE_CURRENT_UNSUPPORTED"}
	}
	if target.CurrentTag != proof.AppliedTag {
		return profileTagComparison{State: "drifted", Reason: "PROFILE_TAG_DIFFERS", ObservedTag: &target.CurrentTag}
	}
	return profileTagComparison{State: "matches", Reason: "PROFILE_TAG_MATCHES", ObservedTag: &target.CurrentTag}
}

func (r *Repository) readAccessVLANProfileApplication(ctx context.Context, credential string, op *apicontract.Operation, path map[string]string) (authn.Response, error) {
	var out authn.Response
	load := func(ctx context.Context, q querier) (executions.AccessVLANProfileApplication, authn.Claims, error) {
		var proof executions.AccessVLANProfileApplication
		claims, err := r.checkOperation(ctx, q, credential, op, refsFor(op, path), false)
		if err != nil {
			return proof, claims, err
		}
		for _, cap := range []string{"workspace.read", "inventory.read", "state.read"} {
			if err = require(claims, cap, false, 0); err != nil {
				return proof, claims, err
			}
		}
		proof, err = executions.ReadAccessVLANProfileApplication(ctx, q, claims.PrincipalID, path["transaction_id"], r.key)
		return proof, claims, err
	}
	var original executions.AccessVLANProfileApplication
	if err := r.store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
		var err error
		original, _, err = load(ctx, q)
		return err
	}); err != nil {
		return out, err
	}
	comparison := profileTagComparison{State: "unknown", Reason: "PROFILE_CURRENT_UNAVAILABLE"}
	if view, err := r.candidateSnapshot(ctx, []plan.Binding{original.Port}); err == nil {
		comparison = compareConfirmedProfileTag(original, view)
	}
	err := r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		proof, claims, err := load(ctx, tx)
		if err != nil {
			return err
		}
		if proof != original {
			return apitypes.Fail(409, "PROFILE_APPLICATION_CHANGED")
		}
		// Historical evidence remains inspectable by its owner. A live value
		// requires the same active native identity under current inventory.
		if comparison.State != "unknown" {
			var active int
			if err = tx.QueryRowContext(ctx, `
				SELECT count(*) FROM identities i JOIN inventory_state s ON s.generation=i.generation
				WHERE i.management_id=? AND i.ovs_uuid=? AND i.generation=? AND i.state='active'
				AND i.table_name='Port' AND s.state='confirmed' AND s.restore_required=0
			`, proof.Port.ManagementID, proof.Port.OVSUUID, proof.Port.Generation).Scan(&active); err != nil {
				return err
			}
			if active != 1 {
				comparison = profileTagComparison{State: "unknown", Reason: "PROFILE_BINDING_CHANGED"}
			}
		}
		out.Status = 200
		out.Body, err = json.Marshal(struct {
			Proof      executions.AccessVLANProfileApplication `json:"proof"`
			Comparison profileTagComparison                    `json:"comparison"`
		}{proof, comparison})
		if err != nil {
			return err
		}
		if err = op.ValidateResponse(out.Status, out.Body); err != nil {
			return err
		}
		return r.touch(ctx, tx, credential, claims)
	})
	if err != nil {
		return authn.Response{}, err
	}
	return out, nil
}
