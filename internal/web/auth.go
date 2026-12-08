package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
	"github.com/sampsonlor/ovs-webui/internal/repository/sessions"
)

const sessionCookie = "__Host-ovs_session"

type Authentication struct {
	manager       authn.Manager
	sessions      *sessions.Repository
	certificates  *ManagedTLS
	workspace     *Workspace
	runtimeHealth *runtimeHealth
}

func NewAuthentication(manager authn.Manager, sessions *sessions.Repository) *Authentication {
	return &Authentication{manager: manager, sessions: sessions}
}
func (a *Authentication) WithWorkspace(w *Workspace) *Authentication { a.workspace = w; return a }
func (a *Authentication) WithCertificates(c *ManagedTLS) *Authentication {
	a.certificates = c
	return a
}
func authError(err error) error {
	if err == nil {
		return nil
	}
	var remote *ipc.RemoteError
	if errors.As(err, &remote) {
		return apitypes.Fail(remote.Status, remote.Code)
	}
	var p *apitypes.Problem
	if errors.As(err, &p) {
		return p
	}
	if errors.Is(err, repository.ErrNotFound) {
		return apitypes.Fail(401, "UNAUTHENTICATED")
	}
	return apitypes.Fail(503, "AUTH_UNAVAILABLE")
}
func (a *Authentication) Authenticate(ctx context.Context, r *http.Request) (publicapi.Subject, error) {
	var subject publicapi.Subject
	if r.Header.Get("Authorization") != "" {
		if len(r.Header.Values("Authorization")) != 1 || r.Header.Get("Cookie") != "" {
			return subject, apitypes.Fail(400, "AMBIGUOUS_AUTHENTICATION")
		}
		raw := r.Header.Get("Authorization")
		if !strings.HasPrefix(raw, "Bearer ") {
			return subject, apitypes.Fail(401, "UNAUTHENTICATED")
		}
		credential := strings.TrimPrefix(raw, "Bearer ")
		if !authn.ValidSecret(credential, "ovst_") {
			return subject, apitypes.Fail(401, "API_TOKEN_REQUIRED")
		}
		c, err := a.manager.InspectAuth(ctx, credential)
		if err != nil {
			return subject, authError(err)
		}
		if c.CredentialKind != "token" {
			return subject, apitypes.Fail(401, "API_TOKEN_REQUIRED")
		}
		return publicapi.Subject{ID: c.PrincipalID, PermissionRevision: c.Revision, CredentialKind: "bearer", Credential: credential}, nil
	}
	cookies := r.CookiesNamed(sessionCookie)
	if len(cookies) != 1 {
		return subject, apitypes.Fail(401, "UNAUTHENTICATED")
	}
	cookie := cookies[0].Value
	m, err := a.sessions.Load(ctx, cookie)
	if err != nil {
		return subject, authError(err)
	}
	c, err := a.manager.InspectAuth(ctx, m.Grant)
	if err != nil {
		return subject, authError(err)
	}
	if c.PrincipalID != m.PrincipalID || c.CredentialKind != "grant" {
		return subject, apitypes.Fail(401, "SESSION_INVALID")
	}
	return publicapi.Subject{ID: c.PrincipalID, PermissionRevision: c.Revision, CredentialKind: "cookie", CSRFToken: m.CSRF, Credential: m.Grant, SessionCookie: cookie, TLSIdentity: servedCertificate(r.Context())}, nil
}
func (a *Authentication) Revalidate(ctx context.Context, s publicapi.Subject) (publicapi.Subject, error) {
	// Re-read the sealed mapping as well, so deleted/replaced local sessions stop
	// WebSocket subscriptions. Manager expiry/ceiling/revocation remains authority.
	if s.CredentialKind == "cookie" {
		m, err := a.sessions.Load(ctx, s.SessionCookie)
		if err != nil {
			return s, authError(err)
		}
		if m.Grant != s.Credential || m.PrincipalID != s.ID || m.CSRF != s.CSRFToken {
			return s, apitypes.Fail(401, "SESSION_INVALID")
		}
	}
	c, err := a.manager.InspectAuth(ctx, s.Credential)
	if err != nil {
		return s, authError(err)
	}
	if c.PrincipalID != s.ID {
		return s, apitypes.Fail(401, "SESSION_INVALID")
	}
	s.PermissionRevision = c.Revision
	return s, nil
}
func (a *Authentication) Allow(ctx context.Context, s publicapi.Subject, capability string, refs []apitypes.Ref) error {
	if capability == "state.read" && len(refs) == 1 && refs[0].Kind == "capability" {
		// Capability IDs are fixed by this registry and have no inventory row.
		// Keep the manager's current credential and state.read checks.
		if _, err := a.runtimeClaims(ctx, s, true); err != nil {
			return err
		}
		if !isRuntimeCapability(refs[0].ID) {
			return apitypes.Fail(404, "NOT_FOUND")
		}
		return nil
	}
	if len(refs) == 1 && refs[0].Kind == accessVLANProfileKind && apitypes.ManagementID(refs[0].ID) &&
		(capability == "workspace.read" || capability == "workspace.write") {
		// Profile identity and ownership are verified by the typed Web metadata reader/writer.
		refs = nil
	}
	c, err := a.manager.CheckAuth(ctx, s.Credential, authn.Check{Capability: capability, Resources: refs})
	if err != nil {
		return authError(err)
	}
	if c.PrincipalID != s.ID {
		return apitypes.Fail(401, "SESSION_INVALID")
	}
	return nil
}
func (a *Authentication) representation(ctx context.Context, c authn.Claims, csrf string, assignedRoleNames []string) (json.RawMessage, error) {
	epoch, err := a.sessions.Epoch(ctx)
	if err != nil {
		return nil, err
	}
	// Auth and request epochs are deliberately separate. Fetch the management
	// request epoch from mgrd's session response extension, not web.db metadata.
	result := map[string]any{"principal_id": c.PrincipalID, "display_name": c.DisplayName, "effective_capabilities": c.Capabilities, "expires_at": c.ExpiresAt, "csrf_token": csrf, "request_epochs": map[string]string{"workspace": epoch, "management": c.RequestEpoch}, "server_time": time.Now().UTC(), "elevated_until": c.ElevatedUntil}
	if assignedRoleNames != nil {
		result["assigned_role_names"] = assignedRoleNames
	}
	return json.Marshal(result)
}
func (a *Authentication) Session(ctx context.Context, s publicapi.Subject, q publicapi.Query, body json.RawMessage) (publicapi.Response, error) {
	var out publicapi.Response
	switch q.Operation.ID {
	case "createSession":
		var in authn.Login
		if err := ipc.DecodeStrict(body, &in); err != nil {
			return out, apitypes.Fail(422, "INVALID_REQUEST")
		}
		result, err := a.manager.Authenticate(ctx, in)
		if err != nil {
			return out, authError(err)
		}
		cookie := authn.Secret("ovss_")
		csrf := authn.Secret("ovsc_")
		mapping := sessions.Mapping{Grant: result.Grant, PrincipalID: result.Claims.PrincipalID, CSRF: csrf, ExpiresAt: result.Claims.ExpiresAt}
		if err = a.sessions.Save(ctx, cookie, mapping); err != nil {
			_ = a.manager.RevokeAuth(ctx, result.Grant)
			return out, authError(err)
		}
		out.Body, err = a.representation(ctx, result.Claims, csrf, nil)
		if err != nil {
			_ = a.manager.RevokeAuth(ctx, result.Grant)
			_ = a.sessions.Delete(ctx, cookie)
			return out, authError(err)
		}
		out.Status = 201
		out.Cookie = &http.Cookie{Name: sessionCookie, Value: cookie, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, Expires: mapping.ExpiresAt}
	case "reauthenticateSession":
		if s.CredentialKind != "cookie" {
			return out, apitypes.Fail(403, "BROWSER_SESSION_REQUIRED")
		}
		var in authn.Reauthentication
		if ipc.DecodeStrict(body, &in) != nil {
			return out, apitypes.Fail(422, "INVALID_REQUEST")
		}
		c, err := a.manager.Reauthenticate(ctx, s.Credential, in)
		if err != nil {
			return out, authError(err)
		}
		out.Status = 200
		out.Body, err = a.representation(ctx, c, s.CSRFToken, nil)
		if err != nil {
			return out, authError(err)
		}
	case "deleteSession":
		if s.CredentialKind != "cookie" {
			return out, apitypes.Fail(403, "BROWSER_SESSION_REQUIRED")
		}
		if err := a.manager.RevokeAuth(ctx, s.Credential); err != nil {
			return out, authError(err)
		}
		if err := a.sessions.Delete(ctx, s.SessionCookie); err != nil {
			return out, authError(err)
		}
		out.Status = 204
		out.Cookie = &http.Cookie{Name: sessionCookie, Value: "", Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1, Expires: time.Unix(1, 0)}
	default:
		return out, apitypes.Fail(503, "SERVICE_UNAVAILABLE")
	}
	return out, nil
}
func (a *Authentication) Read(ctx context.Context, s publicapi.Subject, q publicapi.Query) (publicapi.Response, error) {
	switch q.Operation.ID {
	case "readAccessVLANProfileDraft":
		if a.workspace == nil {
			return publicapi.Response{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.readAccessVLANProfileDraft(ctx, s, q)
		return out, authError(err)
	case "readAccessVLANProfileOverride", "readAccessVLANProfileOverrideEvent":
		if a.workspace == nil {
			return publicapi.Response{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.readProfileOverride(ctx, s, q)
		return out, authError(err)
	case "listAccessVLANProfiles", "readAccessVLANProfile", "readAccessVLANProfileRevision":
		if a.workspace == nil {
			return publicapi.Response{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.readAccessVLANProfiles(ctx, s, q)
		return out, authError(err)
	case "readAbout", "readHealth", "listCapabilities", "readCapability":
		return a.readRuntimeHealth(ctx, s, q)
	case "listPorts":
		if q.Values.Has("user_label") {
			if a.workspace == nil {
				return publicapi.Response{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
			}
			out, err := a.workspace.readUserLabelPorts(ctx, s, q.Values)
			return out, authError(err)
		}
	case "readUserPortLabel":
		if a.workspace == nil {
			return publicapi.Response{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.readUserPortLabel(ctx, s, q.Path["port_id"])
		return out, authError(err)
	}
	if q.Operation.ID == "readCandidate" || q.Operation.ID == "readWorkspace" || q.Operation.ID == "readValidation" || q.Operation.ID == "readRequestReceipt" && q.Values.Get("domain") == "workspace" {
		if a.workspace == nil {
			return publicapi.Response{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.Read(ctx, s, q)
		return out, authError(err)
	}
	uri := q.Operation.Path
	for key, id := range q.Path {
		uri = strings.ReplaceAll(uri, "{"+key+"}", id)
	}
	if len(q.Values) > 0 {
		uri += "?" + q.Values.Encode()
	}
	input := authn.Query{Method: q.Operation.Method, URI: uri}
	var result authn.Response
	var err error
	if reader, ok := a.manager.(interface {
		ReadInventory(context.Context, string, authn.Query) (authn.Response, error)
	}); ok && inventory.Operation(q.Operation.ID) {
		result, err = reader.ReadInventory(ctx, s.Credential, input)
	} else {
		result, err = a.manager.ReadAuth(ctx, s.Credential, input)
	}
	if err != nil {
		return publicapi.Response{}, authError(err)
	}
	if result.Status == http.StatusOK {
		switch q.Operation.ID {
		case "listCertificates":
			result.Body, err = a.withTLSEnrollment(ctx, result.Body)
		case "readCertificate":
			result.Body, err = certificateConnectionEvidence(result.Body, q.Path["certificate_id"], s.TLSIdentity)
		}
		if err != nil {
			return publicapi.Response{}, err
		}
	}
	if q.Operation.ID == "readSession" {
		var session authn.SessionClaims
		if json.Unmarshal(result.Body, &session) != nil || session.PrincipalID != s.ID {
			return publicapi.Response{}, apitypes.Fail(503, "AUTH_RESPONSE_INVALID")
		}
		result.Body, err = a.representation(ctx, session.Claims, s.CSRFToken, session.AssignedRoleNames)
		if err != nil {
			return publicapi.Response{}, authError(err)
		}
	}
	return publicapi.Response{Status: result.Status, Body: result.Body, ETag: result.ETag}, nil
}
func (a *Authentication) Execute(ctx context.Context, s publicapi.Subject, q publicapi.Query, c requests.Command) (apitypes.Result, error) {
	switch q.Operation.ID {
	case profileOverrideOperation:
		if a.workspace == nil {
			return apitypes.Result{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.changeProfileOverride(ctx, s, q.Path["port_id"], c)
		err = authError(err)
		var problem *apitypes.Problem
		if errors.As(err, &problem) {
			switch problem.Code {
			case "PROFILE_OVERRIDE_BINDING_CHANGED", "PROFILE_OVERRIDE_TARGET_CHANGED", "PROFILE_OVERRIDE_REVISION_CHANGED", "PROFILE_OVERRIDE_REAPPLY_IN_PROGRESS",
				"PROFILE_OVERRIDE_ALREADY_ACCEPTED", "PROFILE_OVERRIDE_ALREADY_CLEARED", "PROFILE_OVERRIDE_CAPACITY_REACHED":
				problem.CommandEffect = "not-started"
			}
		}
		return out, err
	case "createAccessVLANProfile", "reviseAccessVLANProfile":
		if a.workspace == nil {
			return apitypes.Result{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.writeAccessVLANProfile(ctx, s, q.Path["profile_id"], c)
		return out, authError(err)
	case "saveUserPortLabel":
		if a.workspace == nil {
			return apitypes.Result{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.saveUserPortLabel(ctx, s, q.Path["port_id"], c)
		err = authError(err)
		var problem *apitypes.Problem
		if errors.As(err, &problem) {
			switch problem.Code {
			case "INVALID_PORT_LABEL", "ETAG_MISMATCH", "PORT_LABEL_CAPACITY_REACHED":
				problem.CommandEffect = "not-started"
			}
		}
		return out, err
	case "changeCandidate", "createValidation", "createTransaction", "importVLANConfiguration", "restoreVLANCheckpointToCandidate", "stageAccessVLANProfileDraft":
		if a.workspace == nil {
			return apitypes.Result{}, apitypes.Fail(503, "WORKSPACE_UNAVAILABLE")
		}
		out, err := a.workspace.Execute(ctx, s, q, c)
		err = authError(err)
		// These draft-only rejections occur before web.db commits the Candidate.
		// Other failures, especially validation/execution handoffs, remain unknown.
		var problem *apitypes.Problem
		if q.Operation.ID == "stageAccessVLANProfileDraft" && errors.As(err, &problem) {
			switch problem.Code {
			case "PROFILE_REVISION_CHANGED", "PROFILE_CANDIDATE_NOT_EMPTY", "PROFILE_TARGET_CHANGED", "PROFILE_ALREADY_MATCHES",
				"INVALID_ACCESS_VLAN_PROFILE", "ETAG_MISMATCH", "CANDIDATE_RESERVED", "NOT_FOUND", "CAPABILITY_DENIED",
				"PROFILE_REAPPLY_BINDING_CHANGED", "PROFILE_REAPPLY_RESTAGE_REQUIRED", "PROFILE_OVERRIDE_CLEAR_REQUIRED":
				problem.CommandEffect = "not-started"
			}
		}
		if q.Operation.ID == "changeCandidate" && errors.As(err, &problem) {
			switch problem.Code {
			case "INVALID_VLAN_MEMBERSHIP", "VLAN_MEMBERSHIP_CANDIDATE_NOT_EMPTY", "VLAN_MEMBERSHIP_TARGET_CHANGED", "VLAN_MEMBERSHIP_TARGET_INELIGIBLE":
				problem.CommandEffect = "not-started"
			case "ETAG_MISMATCH", "CONFLICT_SNAPSHOT_CHANGED", "RESOLUTION_REQUIRED", "INVALID_RESOLUTION", "INVALID_INTENT", "UNSUPPORTED_CONFIGURATION", "INTENT_BINDING_MISMATCH", "DUPLICATE_FIELD_INTENT", "OBJECT_BINDING_CHANGED", "NATIVE_CONFIGURATION_UNKNOWN", "CANDIDATE_RESERVED", "CANDIDATE_CONSUMED", "CONFIG_MIGRATION_RESTAGE_REQUIRED", "PROFILE_REAPPLY_RESTAGE_REQUIRED":
				problem.CommandEffect = "not-started"
			}
		}
		// This planner refusal occurs before the Candidate can be staged.
		if q.Operation.ID == "importVLANConfiguration" && errors.As(err, &problem) && problem.Status == 409 {
			switch problem.Code {
			case "CONFIG_DESTINATION_MEMBER_CHANGED", "CONFIG_MIGRATION_TARGET_CHANGED", "CONFIG_MIGRATION_TARGET_UNPROVEN":
				problem.CommandEffect = "not-started"
			}
		}
		if q.Operation.ID == "importVLANConfiguration" && errors.As(err, &problem) && problem.Status == 422 {
			switch problem.Code {
			case "CONFIG_DOCUMENT_INVALID", "CONFIG_DOCUMENT_LIMIT", "CONFIG_SCOPE_INVALID", "CONFIG_MAPPING_INVALID", "CONFIG_MAPPING_REQUIRED", "CONFIG_EXACT_FIELDS_REQUIRED", "CONFIG_MIGRATION_REVIEW_REQUIRED":
				problem.CommandEffect = "not-started"
			}
		}
		if q.Operation.ID == "restoreVLANCheckpointToCandidate" && errors.As(err, &problem) && problem.Status == 409 {
			switch problem.Code {
			case "CHECKPOINT_REVIEW_CHANGED", "CONFIG_DESTINATION_MEMBER_CHANGED", "CONFIG_NO_CHANGES":
				problem.CommandEffect = "not-started"
			}
		}
		return out, err
	}
	if q.Operation.ID == "createCertificate" || q.Operation.ID == "activateCertificate" || q.Operation.ID == "confirmCertificate" {
		if a.certificates == nil {
			return apitypes.Result{}, apitypes.Fail(503, "TLS_STORE_UNAVAILABLE")
		}
		if q.Operation.ID == "createCertificate" {
			// Stage writes encrypted material before Manager admission. Check the
			// current grant and step-up before touching that local store as well.
			claims, err := a.manager.CheckAuth(ctx, s.Credential, authn.Check{Capability: q.Operation.Capability})
			if err != nil {
				return apitypes.Result{}, authError(err)
			}
			if claims.PrincipalID != s.ID {
				return apitypes.Result{}, apitypes.Fail(401, "SESSION_INVALID")
			}
			if s.CredentialKind != "cookie" || claims.CredentialKind != "grant" || !claims.ElevatedUntil.After(time.Now()) {
				return apitypes.Result{}, apitypes.Fail(403, "REAUTHENTICATION_REQUIRED")
			}
		}
		return a.certificates.Execute(ctx, s, q, c)
	}
	result, err := a.manager.ExecuteAuth(ctx, s.Credential, authn.Command{Method: c.Method, URI: c.URI, Epoch: c.Epoch, RequestID: c.ID, Precondition: c.Precondition, Payload: c.Payload})
	err = authError(err)
	var problem *apitypes.Problem
	if errors.As(err, &problem) {
		switch q.Operation.ID {
		case "decideTransaction":
			// These monotonic guards run after the Manager's receipt lookup.
			if problem.Status == 409 && (problem.Code == "TRANSACTION_VERSION_CHANGED" || problem.Code == "TRANSACTION_SETTLED") {
				problem.CommandEffect = "not-started"
			}
		case "attachAccessVLANProfileBinding", "detachAccessVLANProfileBinding":
			// These binding guards run after exact Manager receipt replay.
			// Storage, transport and current authorization failures stay unknown.
			switch problem.Code {
			case "PROFILE_BINDING_NOT_FOUND", "PROFILE_BINDING_EXISTS", "PROFILE_BINDING_TARGET_UNAVAILABLE",
				"PROFILE_BINDING_TARGET_CHANGED", "PROFILE_BINDING_REVIEW_CHANGED", "PROFILE_BINDING_REVISION_CHANGED", "FIELD_PROTECTED":
				problem.CommandEffect = "not-started"
			}
		case "createUser", "changeUser", "changePassword", "createRole", "changeRole":
			// These checks reject the Manager's SQLite transaction after it looks
			// for a prior receipt. Storage and transport failures stay unknown.
			if (problem.Status == 412 && problem.Code == "PRECONDITION_FAILED") ||
				(problem.Status == 403 && problem.Code == "CAPABILITY_CEILING_EXCEEDED") ||
				(problem.Status == 422 && problem.Code == "ROLE_NOT_FOUND") ||
				(problem.Status == 409 && (problem.Code == "LAST_LOCAL_ADMINISTRATOR" || problem.Code == "USERNAME_EXISTS" || problem.Code == "ROLE_NAME_EXISTS")) {
				problem.CommandEffect = "not-started"
			}
		}
	}
	return result, err
}
