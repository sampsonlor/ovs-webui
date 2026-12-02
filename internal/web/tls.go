package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
	"github.com/sampsonlor/ovs-webui/internal/repository/certificates"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
	"github.com/sampsonlor/ovs-webui/internal/tlscontrol"
)

type certificateContext struct{}
type connectionCertificate struct{ ID atomic.Value }
type servingCertificate struct {
	ID, FallbackID string
	Pair, Fallback *tls.Certificate
	State          tlscontrol.State
}
type ManagedTLS struct {
	store   *certificates.Store
	manager tlscontrol.Manager
	serving atomic.Pointer[servingCertificate]
	mu      sync.Mutex
	local   certificates.LocalState
}

func NewManagedTLS(ctx context.Context, store *certificates.Store, manager tlscontrol.Manager) (*ManagedTLS, error) {
	state, err := store.State(ctx)
	if err != nil {
		return nil, err
	}
	m := &ManagedTLS{store: store, manager: manager, local: state}
	selected, err := m.selectServing(ctx, state.Authority)
	if err != nil {
		return nil, err
	}
	m.serving.Store(selected)
	if state.Authority.TrialID != "" && selected.ID != state.Authority.TrialID && !state.Authority.Expired(tlscontrol.Now()) {
		m.local.Authority = tlscontrol.State{}
	}
	_ = m.Sync(ctx)
	return m, nil
}
func (m *ManagedTLS) selectServing(ctx context.Context, state tlscontrol.State) (*servingCertificate, error) {
	active := state.ActiveID
	if active == "" {
		active = m.local.BootstrapID
	}
	old, _, err := m.store.Load(ctx, active)
	if err != nil {
		return nil, err
	}
	selected := &servingCertificate{ID: active, FallbackID: active, Pair: &old, Fallback: &old, State: state}
	if state.TrialID != "" && !state.Expired(tlscontrol.Now()) {
		if old.Leaf == nil || !old.Leaf.NotAfter.After(time.Unix(state.DeadlineWall, 0)) {
			return selected, nil
		}
		pair, _, err := m.store.Load(ctx, state.TrialID)
		if err == nil {
			selected.ID = state.TrialID
			selected.Pair = &pair
		}
	}
	return selected, nil
}
func (m *ManagedTLS) Sync(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, err := m.manager.TLSState(ctx)
	if err != nil {
		return err
	}
	if state == m.local.Authority {
		return nil
	}
	// Load and validate both identities before publishing a lease. The old
	// in-memory certificate remains available if storage or key access fails.
	selected, err := m.selectServing(ctx, state)
	if err != nil {
		return err
	}
	// If a candidate could not be loaded, retain the old state and retry until
	// the fixed lease ends; a bad candidate never prevents serving the fallback.
	if state.TrialID != "" && !state.Expired(tlscontrol.Now()) && selected.ID != state.TrialID {
		return apitypes.Fail(503, "TLS_CANDIDATE_UNAVAILABLE")
	}
	local := m.local
	local.Authority = state
	if err = m.store.SaveState(ctx, local); err != nil {
		return err
	}
	m.local = local
	m.serving.Store(selected)
	return nil
}
func (m *ManagedTLS) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = m.Sync(ctx)
		}
	}
}
func (m *ManagedTLS) ConnContext(ctx context.Context, _ net.Conn) context.Context {
	return context.WithValue(ctx, certificateContext{}, &connectionCertificate{})
}
func (m *ManagedTLS) GetCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	current := m.serving.Load()
	if current == nil {
		return nil, apitypes.Fail(503, "TLS_IDENTITY_UNAVAILABLE")
	}
	id, pair := current.ID, current.Pair
	// The local consumer enforces the same boot/monotonic recovery deadline even
	// while mgrd or storage is unavailable. No polling success can extend it.
	if current.State.Expired(tlscontrol.Now()) {
		id, pair = current.FallbackID, current.Fallback
	}
	if connection, ok := hello.Context().Value(certificateContext{}).(*connectionCertificate); ok {
		connection.ID.Store(id)
	}
	return pair, nil
}
func servedCertificate(ctx context.Context) string {
	if c, ok := ctx.Value(certificateContext{}).(*connectionCertificate); ok {
		if id, ok := c.ID.Load().(string); ok {
			return id
		}
	}
	return ""
}
func (a *Authentication) withTLSEnrollment(ctx context.Context, body json.RawMessage) (json.RawMessage, error) {
	var page map[string]json.RawMessage
	if json.Unmarshal(body, &page) != nil || page == nil {
		return nil, apitypes.Fail(503, "TLS_METADATA_INVALID")
	}
	mode := json.RawMessage(`"static"`)
	if a.certificates != nil {
		mode = json.RawMessage(`"unavailable"`)
		if store := a.certificates.store; store != nil && store.Secrets != nil && store.Secrets.DB != nil {
			status := store.Secrets.DB.Probe(ctx)
			if status.State == "ready" && status.Readable && status.Writable {
				mode = json.RawMessage(`"managed"`)
			}
		}
	}
	page["tls_enrollment"] = mode
	return json.Marshal(page)
}

func certificateConnectionEvidence(body json.RawMessage, id, served string) (json.RawMessage, error) {
	var row map[string]json.RawMessage
	if json.Unmarshal(body, &row) != nil || row == nil {
		return nil, apitypes.Fail(503, "TLS_METADATA_INVALID")
	}
	// Evidence belongs to this read on the actual webd connection. A later
	// confirmation must independently prove its own handshake in the manager.
	row["tls_served_on_connection"], _ = json.Marshal(served != "" && id == served)
	return json.Marshal(row)
}

func (m *ManagedTLS) Execute(ctx context.Context, s publicapi.Subject, q publicapi.Query, c requests.Command) (apitypes.Result, error) {
	var result apitypes.Result
	input := tlscontrol.Command{Method: c.Method, URI: c.URI, Epoch: c.Epoch, RequestID: c.ID, Precondition: c.Precondition}
	switch q.Operation.ID {
	case "createCertificate":
		d, err := m.store.Stage(ctx, s.ID, c.Epoch, c.ID, c.Payload)
		if err != nil {
			// Stage checks the local original identity before parsing new input.
			// This validation error proves the new upload did not write a candidate.
			var invalid *apitypes.Problem
			if errors.As(err, &invalid) && invalid.Status == 422 && invalid.Code == "TLS_CANDIDATE_INVALID" {
				refusal := *invalid
				refusal.CommandEffect = "not-started"
				return result, &refusal
			}
			return result, err
		}
		input.Candidate = &d
	case "activateCertificate":
		// mgrd checks current descriptor validity for new admission. Local loading
		// happens in Sync after its durable receipt, so an already accepted retry
		// can recover the receipt even if that certificate has since expired.
	case "confirmCertificate":
		// Keep the actual handshake identity as admission evidence. The manager
		// checks for an existing receipt before using that evidence.
		input.ServedID = s.TLSIdentity
	default:
		return result, apitypes.Fail(503, "TLS_OPERATION_UNAVAILABLE")
	}
	result, err := m.manager.ExecuteTLS(ctx, s.Credential, input)
	if err != nil {
		problem := authError(err)
		if refusal, ok := problem.(*apitypes.Problem); ok && tlsAdmissionRefusal(q.Operation.ID, refusal) {
			// TLS IPC carries the status and code. This exact manager refusal
			// occurs after replay lookup and before a confirmation can mutate.
			definitive := *refusal
			definitive.CommandEffect = "not-started"
			return result, &definitive
		}
		return result, problem
	}
	// The durable mgrd receipt is returned even if local installation fails; its
	// nonterminal Job and deadline accurately expose pending/rollback recovery.
	_ = m.Sync(ctx)
	return result, nil
}

// These codes come from the Manager after original receipt lookup and
// before a certificate mutation. Lost and post-admission errors stay unknown.
func tlsAdmissionRefusal(op string, p *apitypes.Problem) bool {
	if op != "activateCertificate" && op != "confirmCertificate" {
		return false
	}
	if p.Status == 412 && p.Code == "PRECONDITION_FAILED" {
		return true
	}
	if op == "confirmCertificate" {
		return p.Status == 409 && p.Code == "TLS_FRESH_CONNECTION_REQUIRED"
	}
	return p.Status == 409 && (p.Code == "TLS_ACTIVATION_CONFLICT" || p.Code == "MANAGEMENT_RESTART_IN_PROGRESS") ||
		p.Status == 422 && p.Code == "TLS_CANDIDATE_EXPIRED"
}
