package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/url"
	"slices"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/ipc"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
)

func portLabelInventoryGeneration(result authn.Response) (string, error) {
	body, err := ipc.ParseObject(result.Body)
	generation, _ := body["instance_generation"].(string)
	if err != nil || result.Status != 200 || body["resource_kind"] != "inventory" ||
		body["availability"] != "complete" || body["reconciliation_state"] != "confirmed" ||
		!apitypes.ManagementID(generation) || !freshPortLabelSource(body["source"]) {
		return "", apitypes.Fail(503, "PORT_LABEL_SCOPE_UNAVAILABLE")
	}
	return generation, nil
}

func (w *Workspace) readUserLabelPorts(ctx context.Context, s publicapi.Subject, q url.Values) (publicapi.Response, error) {
	var out publicapi.Response
	label := q.Get("user_label")
	if label == "" || !validPortLabel(label) {
		return out, apitypes.Fail(422, "INVALID_PORT_LABEL")
	}
	if err := w.checkPortLabelAuthority(ctx, s, "", "workspace.read"); err != nil {
		return out, err
	}
	state, err := w.readPortLabelInventory(ctx, s, "/api/v1/inventory", nil)
	if err != nil {
		return out, err
	}
	generation, err := portLabelInventoryGeneration(state)
	if err != nil {
		return out, err
	}
	var selection authn.PortLabelSelection
	err = w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		doc, err := loadPortLabelDocument(ctx, db, s.ID, generation)
		if err == nil {
			selection = doc.selectPorts(w.portLabelFilterKey, s.ID, generation, label)
		}
		return err
	})
	if err != nil {
		return out, err
	}
	native := make(url.Values, len(q))
	for key, values := range q {
		if key != "user_label" {
			native[key] = values
		}
	}
	uri := "/api/v1/ports"
	if len(native) != 0 {
		uri += "?" + native.Encode()
	}
	// Manager reauthorizes this credential and intersects the complete list
	// with its current native snapshot. Only the matching IDs leave Web DB.
	result, err := w.readPortLabelInventory(ctx, s, uri, &selection)
	return publicapi.Response{Status: result.Status, Body: result.Body}, err
}

func (d portLabelDocument) selectPorts(key [32]byte, owner, generation, label string) authn.PortLabelSelection {
	ids := []string{}
	for port, value := range d.Labels {
		if value == label {
			ids = append(ids, port)
		}
	}
	slices.Sort(ids)
	// Bind the exact label to pagination without sharing a guessable digest.
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte("ovs-webui/port-label-filter/v1\x00" + owner + "\x00" + generation + "\x00" + label))
	return authn.PortLabelSelection{
		PrincipalID: owner, Generation: generation, LabelRevision: d.Revision,
		MatchKey: hex.EncodeToString(mac.Sum(nil)), PortIDs: ids,
	}
}
