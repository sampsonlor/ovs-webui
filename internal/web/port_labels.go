package web

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

const (
	portLabelPrefix       = "port-labels:v1:"
	maxPortLabelLength    = 48
	maxPortLabels         = authn.MaxPortLabelSelection
	maxPortLabelDocuments = 4096
	maxPortLabelDocument  = 32768
)

// Construct this scope from the current authenticated principal and the
// Manager's fresh, exact Port read before consulting the Web-owned metadata.
type portLabelScope struct {
	owner, port, generation string
}

type portLabelCommand struct {
	RequestID          string  `json:"request_id"`
	ExpectedGeneration string  `json:"expected_generation"`
	Label              *string `json:"label"`
}

type portLabelDocument struct {
	Revision string            `json:"revision"`
	Labels   map[string]string `json:"labels"`
}

type portLabelView struct {
	PortID             string `json:"port_id"`
	InstanceGeneration string `json:"instance_generation"`
	Label              string `json:"label"`
	Revision           string `json:"revision"`
}

type portLabelQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (w *Workspace) checkPortLabelAuthority(ctx context.Context, s publicapi.Subject, port, capability string) error {
	check := authn.Check{Capability: capability}
	if port != "" {
		check.Resources = []apitypes.Ref{{Kind: "port", ID: port}}
	}
	c, err := w.auth.CheckAuth(ctx, s.Credential, check)
	if err != nil {
		return err
	}
	if c.PrincipalID != s.ID {
		return apitypes.Fail(401, "SESSION_INVALID")
	}
	return nil
}

func (w *Workspace) readPortLabelInventory(ctx context.Context, s publicapi.Subject, uri string, selection *authn.PortLabelSelection) (authn.Response, error) {
	query := authn.Query{Method: "GET", URI: uri, PortLabelSelection: selection}
	if reader, ok := w.auth.(interface {
		ReadInventory(context.Context, string, authn.Query) (authn.Response, error)
	}); ok {
		return reader.ReadInventory(ctx, s.Credential, query)
	}
	return w.auth.ReadAuth(ctx, s.Credential, query)
}

func (w *Workspace) currentPortLabelScope(ctx context.Context, s publicapi.Subject, port, capability string) (portLabelScope, error) {
	result, err := w.readPortLabelInventory(ctx, s, "/api/v1/ports/"+port, nil)
	if err != nil {
		return portLabelScope{}, err
	}
	scope, err := verifiedPortLabelScope(s.ID, port, result)
	if err != nil {
		return portLabelScope{}, err
	}
	// Recheck the caller after the inventory read so a capability withdrawn
	// while awaiting it cannot authorize a metadata read or write.
	if err = w.checkPortLabelAuthority(ctx, s, port, capability); err != nil {
		return portLabelScope{}, err
	}
	return scope, nil
}

func (w *Workspace) readUserPortLabel(ctx context.Context, s publicapi.Subject, port string) (publicapi.Response, error) {
	scope, err := w.currentPortLabelScope(ctx, s, port, "workspace.read")
	if err != nil {
		return publicapi.Response{}, err
	}
	var body []byte
	err = w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		doc, err := loadPortLabels(ctx, db, scope)
		if err == nil {
			body, err = json.Marshal(doc.view(scope))
		}
		return err
	})
	return publicapi.Response{Status: 200, Body: body}, err
}

func (w *Workspace) saveUserPortLabel(ctx context.Context, s publicapi.Subject, port string, c requests.Command) (apitypes.Result, error) {
	if c.Principal != s.ID || c.Operation != "saveUserPortLabel" || c.Domain != "workspace" || c.Method != "PATCH" {
		return apitypes.Result{}, apitypes.Fail(403, "OPERATION_DENIED")
	}
	scope, err := w.currentPortLabelScope(ctx, s, port, "workspace.write")
	if err != nil {
		return apitypes.Result{}, err
	}
	label, err := parsePortLabelCommand(c.Payload, c.ID, scope.generation)
	if err != nil {
		return apitypes.Result{}, err
	}
	// Reauthorize before replay and again inside the Web writer. These bounded
	// Manager calls do not touch the Web DB.
	authorize := func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, sqlite.ReadTimeout)
		defer cancel()
		current, err := w.currentPortLabelScope(ctx, s, port, "workspace.write")
		if err != nil {
			return err
		}
		if current.generation != scope.generation {
			return apitypes.Fail(409, "PORT_LABEL_SCOPE_CHANGED")
		}
		return nil
	}
	return w.receipts.Execute(ctx, c, authorize, func(ctx context.Context, tx *sql.Tx) (requests.Mutation, error) {
		view, err := writePortLabel(ctx, tx, scope, label, c.Precondition)
		if err != nil {
			return requests.Mutation{}, err
		}
		body, err := json.Marshal(view)
		return requests.Mutation{Status: 200, Body: body, Resource: &apitypes.Ref{Kind: "port", ID: scope.port}, Terminal: true}, err
	})
}

func (w *Workspace) authorizePortLabelReceipt(ctx context.Context, s publicapi.Subject, epoch, id string, ref *apitypes.Ref) (historical bool, err error) {
	if ref == nil || ref.Kind != "port" || !apitypes.ManagementID(ref.ID) {
		return false, apitypes.Fail(403, "RESOURCE_DENIED")
	}
	var originalPort, generation string
	err = w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		return db.QueryRowContext(ctx, `
			SELECT json_extract(CAST(response AS TEXT),'$.port_id'),
			       json_extract(CAST(response AS TEXT),'$.instance_generation')
			FROM api_receipts WHERE principal_id=? AND epoch=? AND domain='workspace' AND request_id=? AND operation='saveUserPortLabel'
			      AND initial_status=200 AND status=200 AND completed_at_ms IS NOT NULL
		`, s.ID, epoch, id).Scan(&originalPort, &generation)
	})
	if err != nil {
		return false, err
	}
	if originalPort != ref.ID || !apitypes.ManagementID(generation) {
		return false, apitypes.Fail(503, "PORT_LABEL_STORAGE_INVALID")
	}
	scope, err := w.currentPortLabelScope(ctx, s, ref.ID, "workspace.read")
	if err == nil {
		return scope.generation != generation, nil
	}
	if !portLabelNotFound(err) {
		return false, err
	}
	// A single NOT_FOUND can race an inventory update. Require the current
	// Manager identity check to agree and the inventory to be reconciled.
	if err = w.checkPortLabelAuthority(ctx, s, ref.ID, "workspace.read"); !portLabelNotFound(err) {
		if err == nil {
			err = apitypes.Fail(503, "PORT_LABEL_SCOPE_UNAVAILABLE")
		}
		return false, err
	}
	result, err := w.readPortLabelInventory(ctx, s, "/api/v1/inventory", nil)
	if err != nil {
		return false, err
	}
	if _, err = portLabelInventoryGeneration(result); err != nil {
		return false, err
	}
	if err = w.checkPortLabelAuthority(ctx, s, "", "workspace.read"); err != nil {
		return false, err
	}
	return true, nil
}

func portLabelNotFound(err error) bool {
	var problem *apitypes.Problem
	return errors.As(authError(err), &problem) && problem.Status == 404 && problem.Code == "NOT_FOUND"
}

func validPortLabel(label string) bool {
	if !utf8.ValidString(label) || utf8.RuneCountInString(label) > maxPortLabelLength || label != strings.TrimSpace(label) {
		return false
	}
	return strings.IndexFunc(label, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp)
	}) == -1
}

func verifiedPortLabelScope(owner, port string, result authn.Response) (portLabelScope, error) {
	invalid := apitypes.Fail(503, "PORT_LABEL_SCOPE_UNAVAILABLE")
	if result.Status != 200 || !apitypes.ManagementID(owner) || !apitypes.ManagementID(port) {
		return portLabelScope{}, invalid
	}
	body, err := ipc.ParseObject(result.Body)
	if err != nil || body["resource_kind"] != "port" || body["id"] != port || body["management_id"] != port {
		return portLabelScope{}, invalid
	}
	generation, ok := body["instance_generation"].(string)
	if !ok || !apitypes.ManagementID(generation) {
		return portLabelScope{}, invalid
	}
	if !freshPortLabelSource(body["source"]) {
		return portLabelScope{}, invalid
	}
	return portLabelScope{owner: owner, port: port, generation: generation}, nil
}

func freshPortLabelSource(value any) bool {
	source, ok := value.(map[string]any)
	if !ok || source["provider_id"] != "ovsdb" || source["authority"] != "ovsdb" ||
		source["freshness"] != "fresh" || source["confidence"] != "proven" {
		return false
	}
	observedAt, _ := source["observed_at"].(string)
	_, err := time.Parse(time.RFC3339Nano, observedAt)
	return err == nil
}

func parsePortLabelCommand(body []byte, requestID, currentGeneration string) (string, error) {
	var command portLabelCommand
	if ipc.DecodeStrict(body, &command) != nil || command.Label == nil ||
		!apitypes.ManagementID(command.ExpectedGeneration) || !validPortLabel(*command.Label) {
		return "", apitypes.Fail(422, "INVALID_PORT_LABEL")
	}
	if _, valid := apitypes.RequestTime(command.RequestID); !valid || command.RequestID != requestID {
		return "", apitypes.Fail(409, "IDEMPOTENCY_KEY_MISMATCH")
	}
	if !apitypes.ManagementID(currentGeneration) {
		return "", apitypes.Fail(503, "PORT_LABEL_SCOPE_UNAVAILABLE")
	}
	if command.ExpectedGeneration != currentGeneration {
		return "", apitypes.Fail(409, "PORT_LABEL_SCOPE_CHANGED")
	}
	return *command.Label, nil
}

func loadPortLabels(ctx context.Context, q portLabelQuerier, scope portLabelScope) (portLabelDocument, error) {
	if !apitypes.ManagementID(scope.port) {
		return portLabelDocument{}, apitypes.Fail(503, "PORT_LABEL_SCOPE_UNAVAILABLE")
	}
	return loadPortLabelDocument(ctx, q, scope.owner, scope.generation)
}

func loadPortLabelDocument(ctx context.Context, q portLabelQuerier, owner, generation string) (portLabelDocument, error) {
	if !apitypes.ManagementID(owner) || !apitypes.ManagementID(generation) {
		return portLabelDocument{}, apitypes.Fail(503, "PORT_LABEL_SCOPE_UNAVAILABLE")
	}
	var document portLabelDocument
	var body []byte
	err := q.QueryRowContext(ctx, `
		SELECT CASE WHEN length(document) <= ? THEN document ELSE X'' END
		FROM metadata WHERE kind='label' AND owner_id=? AND id=?
	`, maxPortLabelDocument, owner, portLabelPrefix+generation).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return portLabelDocument{Labels: map[string]string{}}, nil
	}
	if err != nil {
		return document, err
	}
	if ipc.DecodeStrict(body, &document) != nil || !apitypes.ManagementID(document.Revision) ||
		document.Labels == nil || len(document.Labels) > maxPortLabels {
		return portLabelDocument{}, apitypes.Fail(503, "PORT_LABEL_STORAGE_INVALID")
	}
	for port, label := range document.Labels {
		if !apitypes.ManagementID(port) || label == "" || !validPortLabel(label) {
			return portLabelDocument{}, apitypes.Fail(503, "PORT_LABEL_STORAGE_INVALID")
		}
	}
	return document, nil
}

func (d portLabelDocument) view(scope portLabelScope) portLabelView {
	// A deletion advances the document revision even when it removes the final
	// label. Stale empty-state preconditions cannot survive a create/clear cycle.
	key := sha256.Sum256([]byte("ovs-webui/port-label-etag/v1\x00" + scope.owner + "\x00" +
		scope.generation + "\x00" + scope.port + "\x00" + d.Revision))
	return portLabelView{PortID: scope.port, InstanceGeneration: scope.generation, Label: d.Labels[scope.port], Revision: hex.EncodeToString(key[:])}
}

// writePortLabel runs in the same Web DB transaction as the workspace
// receipt. Native inventory and auth calls belong outside this transaction.
func writePortLabel(ctx context.Context, tx *sql.Tx, scope portLabelScope, label, ifMatch string) (portLabelView, error) {
	if !validPortLabel(label) {
		return portLabelView{}, apitypes.Fail(422, "INVALID_PORT_LABEL")
	}
	document, err := loadPortLabels(ctx, tx, scope)
	if err != nil {
		return portLabelView{}, err
	}
	current := document.view(scope)
	if ifMatch != `"`+current.Revision+`"` {
		return portLabelView{}, apitypes.Fail(412, "ETAG_MISMATCH")
	}
	if current.Label == label {
		return current, nil
	}
	if document.Revision == "" {
		var count int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM metadata WHERE kind='label' AND id LIKE 'port-labels:v1:%'").Scan(&count); err != nil {
			return portLabelView{}, err
		}
		if count >= maxPortLabelDocuments {
			return portLabelView{}, apitypes.Fail(429, "PORT_LABEL_CAPACITY_REACHED")
		}
	}
	if label == "" {
		delete(document.Labels, scope.port)
	} else {
		if current.Label == "" && len(document.Labels) >= maxPortLabels {
			return portLabelView{}, apitypes.Fail(429, "PORT_LABEL_CAPACITY_REACHED")
		}
		document.Labels[scope.port] = label
	}
	document.Revision = repository.NewID()
	body, err := json.Marshal(document)
	if err != nil {
		return portLabelView{}, err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO metadata(kind,owner_id,id,document) VALUES('label',?,?,?)
		ON CONFLICT(kind,owner_id,id) DO UPDATE SET document=excluded.document
	`, scope.owner, portLabelPrefix+scope.generation, body)
	return document.view(scope), err
}
