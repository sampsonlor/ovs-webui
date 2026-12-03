package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
	"github.com/sampsonlor/ovs-webui/internal/repository/executions"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
)

const (
	attachAccessVLANProfileBinding = "attachAccessVLANProfileBinding"
	detachAccessVLANProfileBinding = "detachAccessVLANProfileBinding"
	accessVLANProfileBindingKind   = "access-vlan-profile-binding"
)

type accessVLANProfileBindingCommand struct {
	Object          plan.Binding `json:"object"`
	ProfileID       string       `json:"profile_id"`
	ProfileRevision string       `json:"profile_revision"`
	TransactionID   string       `json:"transaction_id"`
	TargetRevision  string       `json:"target_revision"`
}

type accessVLANProfileBindingView struct {
	State           string       `json:"state"`
	Object          plan.Binding `json:"object"`
	Revision        string       `json:"revision"`
	ProfileID       string       `json:"profile_id"`
	ProfileRevision string       `json:"profile_revision"`
	ManagedField    string       `json:"managed_field"`
	Tag             int          `json:"vlan_tag"`
	TransactionID   string       `json:"transaction_id"`
	BoundAt         time.Time    `json:"bound_at"`
}

func bindingView(b executions.AccessVLANProfileBinding, state string) accessVLANProfileBindingView {
	return accessVLANProfileBindingView{
		State: state, Object: b.Port, Revision: b.Revision, ProfileID: b.Profile.ID,
		ProfileRevision: b.Profile.Revision, ManagedField: b.ManagedField, Tag: b.Tag,
		TransactionID: b.TransactionID, BoundAt: b.BoundAt,
	}
}

type accessVLANProfileBindingStatus struct {
	Binding          accessVLANProfileBindingView        `json:"binding"`
	NativeComparison plan.AccessVLANProfileTagComparison `json:"native_comparison"`
}

func (r *Repository) readAccessVLANProfileBindingStatus(ctx context.Context, credential string, op *apicontract.Operation, path map[string]string) (authn.Response, error) {
	load := func(ctx context.Context, q querier) (executions.AccessVLANProfileBinding, authn.Claims, error) {
		claims, err := r.checkOperation(ctx, q, credential, op, refsFor(op, path), false)
		if err == nil {
			err = authorizeAccessVLANProfileBinding(claims, false)
		}
		if err != nil {
			return executions.AccessVLANProfileBinding{}, claims, err
		}
		binding, err := executions.ReadAccessVLANProfileBinding(ctx, q, claims.PrincipalID, path["port_id"], r.key)
		return binding, claims, err
	}

	var original executions.AccessVLANProfileBinding
	if err := r.store.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var err error
		original, _, err = load(ctx, conn)
		return err
	}); err != nil {
		return authn.Response{}, err
	}

	comparison := plan.AccessVLANProfileTagComparison{State: "unknown", Reason: "PROFILE_CURRENT_UNAVAILABLE"}
	if snapshot, err := r.candidateSnapshot(ctx, []plan.Binding{original.Port}); err == nil {
		comparison = original.Compare(snapshot, nil).Native
	}

	var out authn.Response
	err := r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		current, claims, err := load(ctx, tx)
		if err != nil {
			return err
		}
		if current != original {
			return apitypes.Fail(409, "PROFILE_BINDING_REVISION_CHANGED")
		}
		out.Status = 200
		out.Body, err = json.Marshal(accessVLANProfileBindingStatus{
			Binding: bindingView(current, "attached"), NativeComparison: comparison,
		})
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

func authorizeAccessVLANProfileBinding(claims authn.Claims, write bool) error {
	for _, cap := range []string{"workspace.read", "inventory.read", "state.read", "configuration.read"} {
		if err := require(claims, cap, false, 0); err != nil {
			return err
		}
	}
	if write {
		for _, cap := range []string{"workspace.write", "ovs.port.vlan.write"} {
			if err := require(claims, cap, false, 0); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *Repository) changeAccessVLANProfileBinding(ctx context.Context, credential string, input authn.Command, operation, portID string) (apitypes.Result, error) {
	var out apitypes.Result
	op, raw, err := r.candidateCommand(input, operation)
	if err != nil {
		return out, err
	}
	if op.Domain != "management" {
		return out, apitypes.Fail(403, "OPERATION_DENIED")
	}
	attaching := operation == attachAccessVLANProfileBinding
	var requested accessVLANProfileBindingCommand
	if attaching {
		if input.Precondition != "" || json.Unmarshal(raw, &requested) != nil ||
			requested.Object.ManagementID != portID || requested.Object.Table != "Port" {
			return out, apitypes.Fail(422, "INVALID_PROFILE_BINDING")
		}
	} else if !etagPattern.MatchString(input.Precondition) || !apitypes.ManagementID(input.Precondition[1:len(input.Precondition)-1]) {
		return out, apitypes.Fail(428, "STRONG_PRECONDITION_REQUIRED")
	}
	unlock, err := r.lock(ctx)
	if err != nil {
		return out, err
	}
	defer unlock()
	claims, err := r.InspectAuth(ctx, credential)
	if err != nil {
		return out, err
	}
	authorize := func(ctx context.Context, q querier) (authn.Claims, error) {
		current, err := r.claims(ctx, q, credential)
		if err != nil {
			return current, err
		}
		if current.PrincipalID != claims.PrincipalID {
			return current, apitypes.Fail(401, "SESSION_INVALID")
		}
		return current, authorizeAccessVLANProfileBinding(current, true)
	}
	reauthorize := func(ctx context.Context) error {
		return r.store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			_, err := authorize(ctx, q)
			return err
		})
	}
	command := requests.Command{Principal: claims.PrincipalID, Credential: claims.CredentialID, Capability: "ovs.port.vlan.write",
		Epoch: input.Epoch, Domain: "management", ID: input.RequestID, Operation: op.ID, Method: input.Method, URI: input.URI,
		Precondition: input.Precondition, Payload: raw}
	if prior, found, err := r.receipts.Replay(ctx, command, reauthorize); err != nil || found {
		return prior, err
	}
	var snapshot plan.Snapshot
	if attaching {
		err = r.store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			current, err := authorize(ctx, q)
			if err != nil {
				return err
			}
			if err = checkRefs(ctx, q, current, []apitypes.Ref{{Kind: "port", ID: portID}}); err != nil {
				return err
			}
			proof, err := executions.ReadAccessVLANProfileApplication(ctx, q, current.PrincipalID, requested.TransactionID, r.key)
			if err != nil {
				return err
			}
			if proof.Port != requested.Object || proof.Origin.ProfileID != requested.ProfileID || proof.Origin.ProfileRevision != requested.ProfileRevision {
				return apitypes.Fail(409, "PROFILE_BINDING_REVIEW_CHANGED")
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		snapshot, err = r.candidateSnapshot(ctx, []plan.Binding{requested.Object})
		if err != nil {
			return out, err
		}
	}
	return r.receipts.Execute(ctx, command, reauthorize, func(ctx context.Context, tx *sql.Tx) (requests.Mutation, error) {
		current, err := authorize(ctx, tx)
		if err != nil {
			return requests.Mutation{}, err
		}
		var binding executions.AccessVLANProfileBinding
		var status int
		var state string
		if attaching {
			binding, err = executions.CreateAccessVLANProfileBinding(ctx, tx, current.PrincipalID, executions.AccessVLANProfileBindingReview{
				Port: requested.Object, ProfileID: requested.ProfileID, ProfileRevision: requested.ProfileRevision,
				TransactionID: requested.TransactionID, TargetRevision: requested.TargetRevision,
			}, snapshot, r.key, r.now())
			status, state = 201, "attached"
		} else {
			revision := input.Precondition[1 : len(input.Precondition)-1]
			binding, err = executions.DetachAccessVLANProfileBinding(ctx, tx, current.PrincipalID, portID, revision, r.key)
			status, state = 200, "detached"
		}
		if err != nil {
			return requests.Mutation{}, err
		}
		ref := apitypes.Ref{Kind: accessVLANProfileBindingKind, ID: binding.Revision}
		if _, err = evidence.Append(ctx, tx, evidence.Record{
			Collection: "audit", Origin: "Manager", Operation: op.ID, Result: state,
			Object: &apitypes.Ref{Kind: "port", ID: portID}, RelatedObjects: []apitypes.Ref{ref},
			Transaction: binding.TransactionID, Created: r.now(),
		}); err != nil {
			return requests.Mutation{}, err
		}
		if err = r.touch(ctx, tx, credential, current); err != nil {
			return requests.Mutation{}, err
		}
		body, err := json.Marshal(bindingView(binding, state))
		if err == nil {
			err = op.ValidateResponse(status, body)
		}
		return requests.Mutation{Status: status, Body: body, Resource: &ref, Terminal: true}, err
	})
}

func (r *Repository) readAccessVLANProfileBindingReceipt(ctx context.Context, q querier, c authn.Claims, receipt apitypes.Receipt) (apitypes.Receipt, error) {
	if err := authorizeAccessVLANProfileBinding(c, true); err != nil {
		return apitypes.Receipt{}, err
	}
	if receipt.State != "completed" || receipt.Effect != "linked-resource" || receipt.Job != nil ||
		receipt.Resource == nil || receipt.Resource.Kind != accessVLANProfileBindingKind || !apitypes.ManagementID(receipt.Resource.ID) {
		return apitypes.Receipt{}, apitypes.Fail(503, "PROFILE_BINDING_RECEIPT_INVALID")
	}
	current, err := executions.AccessVLANProfileBindingIsCurrent(ctx, q, c.PrincipalID, receipt.Resource.ID)
	if err != nil {
		return apitypes.Receipt{}, err
	}
	if !current {
		receipt.Effect, receipt.Resource = "historical-resource", nil
	}
	return receipt, nil
}
