package auth

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/sampsonlor/ovs-webui/internal/apicontract"
	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
)

func (r *Repository) WithLifecycleObservation(observer *lifecycle.PreflightObserver) {
	r.lifecycleView = observer
}

// readLifecycleStatus checks the same grant again after the bounded local
// observation. Neither the SQLite transaction nor the general write lock is
// held while the native process evidence is collected.
func (r *Repository) readLifecycleStatus(ctx context.Context, credential string, op *apicontract.Operation) (authn.Response, error) {
	check := func(ctx context.Context, q querier) (authn.Claims, error) {
		c, err := r.checkOperation(ctx, q, credential, op, nil, false)
		if err == nil {
			err = require(c, "inventory.read", false, 0)
		}
		return c, err
	}
	var original authn.Claims
	if err := r.store.Read(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var err error
		original, err = check(ctx, conn)
		return err
	}); err != nil {
		return authn.Response{}, err
	}
	evidence := r.lifecycleView.Status(ctx)
	var response authn.Response
	err := r.store.Write(ctx, func(ctx context.Context, tx *sql.Tx) error {
		current, err := check(ctx, tx)
		if err != nil {
			return err
		}
		if current.PrincipalID != original.PrincipalID || current.CredentialID != original.CredentialID ||
			current.Revision != original.Revision || current.Epoch != original.Epoch {
			return apitypes.Fail(403, "LIFECYCLE_OBSERVATION_AUTHORITY_CHANGED")
		}
		body, err := json.Marshal(evidence)
		if err != nil {
			return err
		}
		if err = op.ValidateResponse(200, body); err != nil {
			return err
		}
		if err = r.touch(ctx, tx, credential, current); err != nil {
			return err
		}
		response = authn.Response{Status: 200, Body: body}
		return nil
	})
	if err != nil {
		return authn.Response{}, err
	}
	return response, nil
}
