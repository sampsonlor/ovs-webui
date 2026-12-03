package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	plan "github.com/sampsonlor/ovs-webui/internal/candidate"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/evidence"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
)

func intentCapabilities(caps []string, c plan.Candidate) bool {
	for _, cap := range plan.Capabilities(c) {
		if !slices.Contains(caps, cap) {
			return false
		}
	}
	return true
}

func (r *Repository) candidateClaims(ctx context.Context, q querier, credential, capability string) (authn.Claims, error) {
	c, err := r.claims(ctx, q, credential)
	if err != nil {
		return c, err
	}
	for _, cap := range []string{capability, "configuration.read", "inventory.read"} {
		if err = require(c, cap, false, r.now().Unix()); err != nil {
			return c, err
		}
	}
	return c, nil
}
func (r *Repository) candidateSnapshot(ctx context.Context, bindings []plan.Binding) (plan.Snapshot, error) {
	p, ok := r.inventory.(plan.Provider)
	if !ok {
		return plan.Snapshot{}, apitypes.Fail(503, "PROVIDER_UNAVAILABLE")
	}
	return p.CandidateSnapshot(ctx, bindings)
}

func checkVLANMembershipScope(ctx context.Context, q querier, claims authn.Claims, targets []plan.VLANMembershipTarget) error {
	for _, cap := range []string{"workspace.read", "workspace.write", "configuration.read", "inventory.read", "state.read", "ovs.port.vlan.write"} {
		if err := require(claims, cap, false, 0); err != nil {
			return err
		}
	}
	refs := make([]apitypes.Ref, 0, len(targets))
	for _, target := range targets {
		refs = append(refs, apitypes.Ref{Kind: "port", ID: target.Object.ManagementID})
	}
	err := checkRefs(ctx, q, claims, refs)
	var problem *apitypes.Problem
	if errors.As(err, &problem) && problem.Code == "NOT_FOUND" {
		return apitypes.Fail(409, "VLAN_MEMBERSHIP_TARGET_CHANGED")
	}
	return err
}

// Captured originals and fresh Diff/checks are configuration evidence. A draft
// preparation grant never substitutes the independent current read permission.
func treeReadDenied(c plan.Candidate, caps []string) bool {
	return hasTreeCapability(plan.Capabilities(c)) && !slices.Contains(caps, "configuration.read")
}
func (r *Repository) candidateCommand(input authn.Command, id string) (*apicontract.Operation, json.RawMessage, error) {
	op, path, query, err := r.operation(input.Method, input.URI)
	if err != nil {
		return nil, nil, err
	}
	if op.ID != id || len(query) != 0 {
		return nil, nil, apitypes.Fail(403, "OPERATION_DENIED")
	}
	headers := map[string][]string{"Idempotency-Key": {input.RequestID}, "X-OVS-Request-Epoch": {input.Epoch}, "If-Match": {input.Precondition}}
	if err = op.ValidateParameters(path, query, func(n string) []string { return headers[n] }); err != nil {
		return nil, nil, err
	}
	value, body, err := op.Decode(input.Payload)
	if err != nil {
		return nil, nil, err
	}
	if value["request_id"] != input.RequestID {
		return nil, nil, apitypes.Fail(409, "IDEMPOTENCY_KEY_MISMATCH")
	}
	return op, body, nil
}
func (r *Repository) PrepareCandidate(ctx context.Context, credential string, in plan.PrepareRequest) (plan.Envelope, error) {
	var out plan.Envelope
	op, path, _, err := r.operation(in.Command.Method, in.Command.URI)
	if err != nil {
		return out, err
	}
	importing := op.ID == importVLANOperation
	restoring := op.ID == restoreVLANCheckpointOperation
	transferring := importing || restoring
	profileDraft := op.ID == "stageAccessVLANProfileDraft"
	if !profileDraft && in.ProfileVLANTag != 0 {
		return out, apitypes.Fail(403, "OPERATION_DENIED")
	}
	operation := "changeCandidate"
	if transferring || profileDraft {
		operation = op.ID
	}
	_, body, err := r.candidateCommand(in.Command, operation)
	if err != nil {
		return out, err
	}
	var cmd plan.Command
	// The frozen union includes future operations. Reject every operation not
	// implemented by this typed service, even if it passes the public schema.
	if !transferring && !profileDraft && json.Unmarshal(body, &cmd) != nil {
		return out, apitypes.Fail(422, "INVALID_INTENT")
	}
	var checkpoint vlanCheckpointRestoreRequest
	if restoring {
		if json.Unmarshal(body, &checkpoint) != nil {
			return out, apitypes.Fail(422, "INVALID_INTENT")
		}
		cmd.Operation = "stage"
	}
	unlock, err := r.lock(ctx)
	if err != nil {
		return out, err
	}
	defer unlock()
	c, err := r.CheckAuth(ctx, credential, authn.Check{Capability: "config.stage"})
	if err != nil {
		return out, err
	}
	if err = in.Envelope.Verify(r.key, c.PrincipalID); err != nil {
		return out, err
	}
	if !etagPattern.MatchString(in.Command.Precondition) || in.Command.Precondition != `"`+in.Envelope.Candidate.Revision+`"` {
		return out, apitypes.Fail(412, "ETAG_MISMATCH")
	}
	if in.Command.Epoch != in.Envelope.Epoch {
		return out, apitypes.Fail(410, "REQUEST_EPOCH_CHANGED")
	}
	var snapshot plan.Snapshot
	var profileReview plan.AccessVLANProfileOrigin
	if profileDraft {
		if err := require(c, "ovs.port.vlan.write", false, 0); err != nil {
			return out, err
		}
		if json.Unmarshal(body, &profileReview) != nil {
			return out, apitypes.Fail(422, "INVALID_ACCESS_VLAN_PROFILE")
		}
		var bindings []plan.Binding
		err = r.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
			var err error
			bindings, err = vlanTransferBindings(ctx, db, c, []string{path["port_id"]})
			return err
		})
		if err != nil {
			return out, err
		}
		snapshot, err = r.candidateSnapshot(ctx, bindings)
		if err != nil {
			return out, err
		}
	}
	if transferring && !canStageVLANImport(c) {
		return out, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	if importing {
		cmd, snapshot, err = r.buildVLANImport(ctx, c, in.Envelope, in.Command.RequestID, body)
		if err != nil {
			return out, err
		}
	}
	treeDraft := hasTreeCapability(plan.Capabilities(in.Envelope.Candidate)) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool {
		return plan.IsMirrorOperation(i.Operation) || plan.IsTunnelOperation(i.Operation) || plan.IsSpanningTreeOperation(i.Operation) || i.Operation == plan.PortIsolationSet || i.Operation == plan.BridgeMulticastSet || plan.IsQoSOperation(i.Operation) || plan.IsTelemetryOperation(i.Operation)
	})
	if treeDraft && !slices.Contains(c.Capabilities, "configuration.read") {
		return out, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	treeStage := cmd.Operation == "stage" && treeDraft
	treeCapability := plan.SpanningTreePrepareCapability
	if slices.Contains(plan.Capabilities(in.Envelope.Candidate), plan.TelemetryCapability) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool { return plan.IsTelemetryOperation(i.Operation) }) {
		treeCapability = plan.TelemetryCapability
	}
	if slices.Contains(plan.Capabilities(in.Envelope.Candidate), plan.QoSCapability) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool { return plan.IsQoSOperation(i.Operation) }) {
		treeCapability = plan.QoSCapability
	}
	if slices.Contains(plan.Capabilities(in.Envelope.Candidate), plan.BridgeMulticastCapability) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool { return i.Operation == plan.BridgeMulticastSet }) {
		treeCapability = plan.BridgeMulticastCapability
	}
	if slices.Contains(plan.Capabilities(in.Envelope.Candidate), plan.PortIsolationCapability) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool { return i.Operation == plan.PortIsolationSet }) {
		treeCapability = plan.PortIsolationCapability
	}
	if slices.Contains(plan.Capabilities(in.Envelope.Candidate), plan.SpanningTreeWriteCapability) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool { return i.Operation == plan.SpanningTreeConfigure }) {
		treeCapability = plan.SpanningTreeWriteCapability
	}
	if slices.Contains(plan.Capabilities(in.Envelope.Candidate), plan.TunnelCapability) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool { return plan.IsTunnelOperation(i.Operation) }) {
		treeCapability = plan.TunnelCapability
	}
	if slices.Contains(plan.Capabilities(in.Envelope.Candidate), plan.MirrorCapability) || slices.ContainsFunc(cmd.Intents, func(i plan.Intent) bool { return plan.IsMirrorOperation(i.Operation) }) {
		treeCapability = plan.MirrorCapability
	}
	if treeStage && (!slices.Contains(c.Capabilities, "configuration.read") || !slices.Contains(c.Capabilities, treeCapability)) {
		return out, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	membershipStage := cmd.Operation == plan.StageVLANMembership
	if membershipStage {
		if err := r.store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			return checkVLANMembershipScope(ctx, q, c, cmd.VLANMembershipTargets)
		}); err != nil {
			return out, err
		}
	}
	if !transferring && (cmd.Operation == "stage" || cmd.Operation == "rebase" || membershipStage) {
		bindings := plan.Bindings(in.Envelope.Candidate)
		for _, target := range cmd.VLANMembershipTargets {
			bindings = append(bindings, target.Object)
		}
		for _, i := range cmd.Intents {
			if i.Operation == plan.QoSCreate {
				bindings = append(bindings, plan.Binding{Table: "QoS"})
				continue
			}
			bindings = append(bindings, i.Object)
			if i.Operation == plan.BridgeCreate || i.Operation == plan.InternalPortDelete {
				bindings = append(bindings, plan.Binding{Table: "Bridge"})
			}
		}
		snapshot, err = r.candidateSnapshot(ctx, bindings)
		if err != nil {
			return out, err
		}
	}
	err = r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		currentClaims, err := r.candidateClaims(ctx, tx, credential, "config.stage")
		if err != nil {
			return err
		}
		if transferring && !canStageVLANImport(currentClaims) {
			return apitypes.Fail(403, "CAPABILITY_DENIED")
		}
		if treeStage && (!slices.Contains(currentClaims.Capabilities, "configuration.read") || !slices.Contains(currentClaims.Capabilities, treeCapability)) {
			return apitypes.Fail(403, "CAPABILITY_DENIED")
		}
		if err := candidateFence(ctx, tx, in.Envelope, false); err != nil {
			return err
		}
		if membershipStage {
			if err := checkVLANMembershipScope(ctx, tx, currentClaims, cmd.VLANMembershipTargets); err != nil {
				return err
			}
		}
		if profileDraft {
			for _, cap := range []string{"workspace.read", "state.read", "ovs.port.vlan.write"} {
				if err := require(currentClaims, cap, false, 0); err != nil {
					return err
				}
			}
			if err := checkRefs(ctx, tx, currentClaims, refsFor(op, path)); err != nil {
				return err
			}
			cmd, err = plan.BuildAccessVLANProfileDraft(in.Envelope.Candidate, snapshot, path["port_id"], profileReview.TargetRevision, in.ProfileVLANTag, in.Command.RequestID)
			if err != nil {
				return err
			}
			if profileReview.BindingRevision != "" {
				if err = r.requireProfileReapplyBinding(ctx, tx, currentClaims, cmd.Intents[0].Object, in.ProfileVLANTag, profileReview); err != nil {
					return err
				}
			}
		}
		if restoring {
			cmd, snapshot, err = r.buildVLANCheckpointRestore(ctx, tx, currentClaims, in.Envelope, in.Command.RequestID, checkpoint)
			if err != nil {
				return err
			}
		}
		out, err = plan.Prepare(in.Envelope, cmd, snapshot)
		if err != nil {
			return err
		}
		if profileDraft {
			if len(out.Candidate.Intents) != 1 || out.Candidate.Intents[0].ID != cmd.Intents[0].ID {
				return apitypes.Fail(503, "PROFILE_DRAFT_INVALID")
			}
			out.Candidate.Intents[0].AccessVLANProfile = &profileReview
		}
		if cmd.Operation == "stage" && hasTreeCapability(plan.Capabilities(out.Candidate)) && !intentCapabilities(currentClaims.Capabilities, out.Candidate) {
			return apitypes.Fail(403, "CAPABILITY_DENIED")
		}
		out.Sign(r.key)
		if err = plan.Budget(out); err != nil {
			return err
		}
		return r.touch(ctx, tx, credential, c)
	})
	return out, err
}

func candidateFence(ctx context.Context, tx *sql.Tx, e plan.Envelope, advance bool) error {
	var id, epoch, rev, hash string
	var seq int64
	err := tx.QueryRowContext(ctx, "SELECT candidate_id,workspace_epoch,sequence,revision,envelope_hash FROM candidate_witnesses WHERE owner_id=?", e.Owner).Scan(&id, &epoch, &seq, &rev, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if id != e.Candidate.ID || epoch != e.Epoch {
			return apitypes.Fail(409, "WORKSPACE_RECONCILIATION_REQUIRED")
		}
		if seq > e.Sequence || seq == e.Sequence && (rev != e.Candidate.Revision || hash != plan.Digest(e)) {
			return apitypes.Fail(409, "CANDIDATE_WITNESS_CHANGED")
		}
		if seq == e.Sequence || !advance {
			return nil
		}
	} else if !advance {
		return nil
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO candidate_witnesses VALUES(?,?,?,?,?,?) ON CONFLICT(owner_id) DO UPDATE SET sequence=excluded.sequence,revision=excluded.revision,envelope_hash=excluded.envelope_hash`, e.Owner, e.Candidate.ID, e.Epoch, e.Sequence, e.Candidate.Revision, plan.Digest(e))
	return err
}

type validationRecord struct {
	plan.Validation
	Credential     string `json:"credential_id"`
	AuthEpoch      string `json:"auth_epoch"`
	RequestEpoch   string `json:"request_epoch"`
	Capabilities   string `json:"capabilities_digest"`
	ProviderPolicy string `json:"provider_policy"`
	Validator      string `json:"validator"`
}

func candidateProblem(err error) plan.Gate {
	code := "PROVIDER_UNAVAILABLE"
	var p *apitypes.Problem
	if errors.As(err, &p) {
		code = p.Code
	}
	return plan.Gate{Code: code, State: "blocked", Reason: code}
}
func invalidation(v *plan.Validation, code string) {
	v.Usable = false
	v.Invalidations = append(v.Invalidations, plan.Gate{Code: code, State: "blocked", Reason: code})
}

func (r *Repository) ReadCandidate(ctx context.Context, credential string, in plan.ReadRequest) (authn.Response, error) {
	var out authn.Response
	cap := "workspace.read"
	if in.ValidationID != "" {
		cap = "config.validate"
	}
	unlock, err := r.lock(ctx)
	if err != nil {
		return out, err
	}
	defer unlock()
	c, err := r.CheckAuth(ctx, credential, authn.Check{Capability: cap})
	if err != nil {
		return out, err
	}
	if err = in.Envelope.Verify(r.key, c.PrincipalID); err != nil {
		return out, err
	}
	var record validationRecord
	var original plan.Envelope
	bindings := plan.Bindings(in.Envelope.Candidate)
	if in.ValidationID != "" {
		err = r.store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			var doc, blob []byte
			if err := q.QueryRowContext(ctx, "SELECT document,envelope FROM candidate_validations WHERE id=? AND owner_id=?", in.ValidationID, c.PrincipalID).Scan(&doc, &blob); errors.Is(err, sql.ErrNoRows) {
				return apitypes.Fail(404, "NOT_FOUND")
			} else if err != nil {
				return err
			}
			if json.Unmarshal(doc, &record) != nil || json.Unmarshal(blob, &original) != nil {
				return repository.ErrUnavailable
			}
			return nil
		})
		if err != nil {
			return out, err
		}
		bindings = plan.Bindings(original.Candidate)
	}
	reviewed := in.Envelope.Candidate
	if in.ValidationID != "" {
		reviewed = original.Candidate
	}
	if treeReadDenied(reviewed, c.Capabilities) {
		return out, apitypes.Fail(403, "CAPABILITY_DENIED")
	}
	snapshot, snapshotErr := r.candidateSnapshot(ctx, bindings)
	err = r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		c, err := r.candidateClaims(ctx, tx, credential, cap)
		if err != nil {
			return err
		}
		if treeReadDenied(reviewed, c.Capabilities) {
			return apitypes.Fail(403, "CAPABILITY_DENIED")
		}
		if err = candidateFence(ctx, tx, in.Envelope, true); err != nil {
			return err
		}
		var value any
		if in.ValidationID == "" {
			v := plan.Review(in.Envelope.Candidate, snapshot)
			if snapshotErr != nil {
				v = plan.View{Candidate: in.Envelope.Candidate, Diff: []plan.Diff{}, Checks: []plan.Gate{candidateProblem(snapshotErr)}}
				if len(v.Intents) > 0 {
					v.State = "stale"
				}
			} else if err := r.checkProfileReapply(ctx, tx, c, in.Envelope.Candidate, snapshot); err != nil {
				v.Checks = append(v.Checks, candidateProblem(err))
				v.State = "stale"
			}
			v.SafeApplyAvailable = r.SafetyAvailable()
			value = v
		} else {
			v := record.Validation
			if in.Envelope.Candidate.ID != v.CandidateID || in.Envelope.Candidate.Revision != v.CandidateRevision {
				invalidation(&v, "CANDIDATE_CHANGED")
			}
			if !r.now().Before(v.Expires) {
				invalidation(&v, "VALIDATION_EXPIRED")
			}
			if c.Revision != v.PolicyRevision || c.Epoch != record.AuthEpoch || c.RequestEpoch != record.RequestEpoch || plan.Digest(c.Capabilities) != record.Capabilities || record.Validator != plan.ValidatorVersion {
				invalidation(&v, "POLICY_CHANGED")
			}
			// A result remains inspectable by its owner after re-login, but only
			// the exact current credential that validated it may continue using it.
			if c.CredentialID != record.Credential {
				invalidation(&v, "VALIDATION_CREDENTIAL_CHANGED")
			}
			if !intentCapabilities(c.Capabilities, original.Candidate) {
				invalidation(&v, "CAPABILITY_DENIED")
			}
			current, e := snapshot, snapshotErr
			if e != nil {
				invalidation(&v, candidateProblem(e).Code)
			} else {
				if current.Policy != record.ProviderPolicy {
					invalidation(&v, "AUTHORITY_POLICY_CHANGED")
				}
				if err := r.checkProfileReapply(ctx, tx, c, original.Candidate, current); err != nil {
					invalidation(&v, candidateProblem(err).Code)
				}
				checks, _ := plan.Checks(original.Candidate, current)
				for _, g := range checks {
					if g.State != "allowed" {
						v.Usable = false
						v.Invalidations = append(v.Invalidations, g)
					}
				}
			}
			v.ExecutionReady = v.Usable && r.SafetyAvailable()
			value = v
		}
		out.Status = 200
		out.Body, err = json.Marshal(value)
		if err != nil {
			return err
		}
		if len(out.Body) > 48<<10 {
			return apitypes.Fail(429, "RESPONSE_BUDGET_EXCEEDED")
		}
		return r.touch(ctx, tx, credential, c)
	})
	return out, err
}

func (r *Repository) ValidateCandidate(ctx context.Context, credential string, in plan.ValidateRequest) (apitypes.Result, error) {
	var out apitypes.Result
	op, body, err := r.candidateCommand(in.Command, "createValidation")
	if err != nil {
		return out, err
	}
	var request struct {
		RequestID   string `json:"request_id"`
		CandidateID string `json:"candidate_id"`
		Revision    string `json:"candidate_revision"`
	}
	if json.Unmarshal(body, &request) != nil {
		return out, apitypes.Fail(422, "INVALID_REQUEST")
	}
	unlock, err := r.lock(ctx)
	if err != nil {
		return out, err
	}
	defer unlock()
	var c authn.Claims
	authorize := func(ctx context.Context) error {
		return r.store.Read(ctx, func(ctx context.Context, q *sql.Conn) error {
			var err error
			c, err = r.candidateClaims(ctx, q, credential, op.Capability)
			if err == nil && treeReadDenied(in.Envelope.Candidate, c.Capabilities) {
				return apitypes.Fail(403, "CAPABILITY_DENIED")
			}
			return err
		})
	}
	if err = authorize(ctx); err != nil {
		return out, err
	}
	command := requests.Command{Principal: c.PrincipalID, Epoch: in.Command.Epoch, Domain: "management", ID: in.Command.RequestID, Operation: op.ID, Method: in.Command.Method, URI: in.Command.URI, Payload: body, Credential: c.CredentialID, Capability: "configuration.validate"}
	if prior, found, err := r.receipts.Replay(ctx, command, authorize); err != nil || found {
		return prior, err
	}
	if err = in.Envelope.Verify(r.key, c.PrincipalID); err != nil {
		return out, err
	}
	if request.CandidateID != in.Envelope.Candidate.ID || request.Revision != in.Envelope.Candidate.Revision {
		return out, apitypes.Fail(409, "CANDIDATE_CHANGED")
	}
	snapshot, snapshotErr := r.candidateSnapshot(ctx, plan.Bindings(in.Envelope.Candidate))
	return r.receipts.Execute(ctx, command, authorize, func(ctx context.Context, tx *sql.Tx) (requests.Mutation, error) {
		var result requests.Mutation
		c, err := r.candidateClaims(ctx, tx, credential, op.Capability)
		if err != nil {
			return result, err
		}
		if treeReadDenied(in.Envelope.Candidate, c.Capabilities) {
			return result, apitypes.Fail(403, "CAPABILITY_DENIED")
		}
		if err = candidateFence(ctx, tx, in.Envelope, true); err != nil {
			return result, err
		}
		var count int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM candidate_validations").Scan(&count); err != nil {
			return result, err
		}
		if count >= 10000 {
			return result, apitypes.Fail(429, "VALIDATION_CAPACITY_REACHED")
		}
		checks, diff := plan.Checks(in.Envelope.Candidate, snapshot)
		state := "passed"
		if !plan.Passed(checks) {
			state = "blocked"
		}
		if snapshotErr != nil {
			checks = []plan.Gate{candidateProblem(snapshotErr)}
			diff = []plan.Diff{}
			state = "failed"
		} else if err := r.checkProfileReapply(ctx, tx, c, in.Envelope.Candidate, snapshot); err != nil {
			checks = append(checks, candidateProblem(err))
			state = "blocked"
		}
		if !intentCapabilities(c.Capabilities, in.Envelope.Candidate) {
			checks = append(checks, plan.Gate{Code: "CAPABILITY_DENIED", State: "blocked", Reason: "CAPABILITY_DENIED"})
			state = "blocked"
		}
		generation := snapshot.Generation
		if generation == "" {
			if in.Envelope.Candidate.Generation != nil {
				generation = *in.Envelope.Candidate.Generation
			} else {
				return result, apitypes.Fail(503, "PROVIDER_UNAVAILABLE")
			}
		}
		revision := snapshot.Revision
		if revision == "" {
			revision = "unavailable"
		}
		id, changeset, jobID := repository.NewID(), repository.NewID(), repository.NewID()
		v := plan.Validation{ID: id, CandidateID: request.CandidateID, CandidateRevision: request.Revision, Generation: generation, ConfigRevision: revision, PolicyRevision: c.Revision, Expires: r.now().Add(plan.ValidFor).UTC(), Job: &apitypes.Ref{Kind: "job", ID: jobID}, State: state, Checks: checks, Diff: diff, ChangeSetID: changeset, Usable: state == "passed", Invalidations: []plan.Gate{}, Risk: "connectivity-unknown-safe-apply-required", ExecutionReady: false}
		for _, intent := range in.Envelope.Candidate.Intents {
			if plan.IsTopologyOperation(intent.Operation) {
				v.Risk = "high-topology-safe-apply-required"
			}
		}
		if c.ExpiresAt.Before(v.Expires) {
			v.Expires = c.ExpiresAt
		}
		record := validationRecord{Validation: v, Credential: c.CredentialID, AuthEpoch: c.Epoch, RequestEpoch: c.RequestEpoch, Capabilities: plan.Digest(c.Capabilities), ProviderPolicy: snapshot.Policy, Validator: plan.ValidatorVersion}
		doc, _ := json.Marshal(record)
		if len(doc) > 48<<10 && plan.OmitTopologyDiffMemberNames(record.Validation.Diff) {
			doc, _ = json.Marshal(record)
		}
		blob, _ := json.Marshal(in.Envelope)
		if len(doc) > 48<<10 || len(blob) > plan.MaxDocument {
			return result, apitypes.Fail(429, "CANDIDATE_BUDGET_EXCEEDED")
		}
		resource := &apitypes.Ref{Kind: "validation", ID: id}
		jobState, business := "succeeded", "success"
		if state == "failed" {
			jobState = "failed"
			business = "failure"
		}
		// Evaluation is bounded in-memory work. It commits its completed Job,
		// immutable result and receipt together; no worker or provider write can
		// be orphaned by a lost HTTP/IPC response or a daemon restart.
		_, err = evidence.CreateJob(ctx, tx, evidence.Job{ID: jobID, State: jobState, Resource: resource, ChangeSet: changeset, Created: r.now().UTC(), Dispatch: "completed", Business: business, Commit: "not-applicable", Reason: "validation-" + state})
		if err != nil {
			return result, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO candidate_validations VALUES(?,?,?,?,?,?,?,?,?)", id, c.PrincipalID, request.CandidateID, request.Revision, jobID, changeset, r.now().UnixMilli(), blob, doc); err != nil {
			return result, err
		}
		if _, err = evidence.Append(ctx, tx, evidence.Record{Collection: "audit", Origin: "Manager", Operation: "validate-candidate", Result: state, Reason: "validation-" + state, Object: resource, Job: jobID, ChangeSet: changeset, Created: r.now().UTC()}); err != nil {
			return result, err
		}
		if err = r.touch(ctx, tx, credential, c); err != nil {
			return result, err
		}
		return requests.Mutation{Status: 202, Body: json.RawMessage(`{}`), Resource: resource, Job: v.Job, Terminal: true}, nil
	})
}

var _ plan.Manager = (*Repository)(nil)

func hasTreeCapability(caps []string) bool {
	return slices.Contains(caps, plan.TelemetryCapability) || slices.Contains(caps, plan.QoSCapability) || slices.Contains(caps, plan.MirrorCapability) || slices.Contains(caps, plan.TunnelCapability) || slices.Contains(caps, plan.BridgeMulticastCapability) || slices.Contains(caps, plan.PortIsolationCapability) || slices.Contains(caps, plan.SpanningTreePrepareCapability) || slices.Contains(caps, plan.SpanningTreeWriteCapability)
}
