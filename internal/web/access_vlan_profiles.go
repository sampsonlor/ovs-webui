package web

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/publicapi"
	"github.com/sampsonlor/ovs-webui/internal/repository"
	"github.com/sampsonlor/ovs-webui/internal/repository/requests"
	"github.com/sampsonlor/ovs-webui/internal/repository/sqlite"
)

const (
	accessVLANProfileKind    = "access-vlan-profile"
	maxAccessVLANProfiles    = 32
	maxAccessVLANVersions    = 16
	maxAccessVLANProfileRows = 16_384
)

type accessVLANProfileValues struct {
	Name string `json:"name"`
	Tag  int    `json:"vlan_tag"`
}

type accessVLANProfile struct {
	ID           string `json:"id"`
	Revision     string `json:"revision"`
	Version      int    `json:"version"`
	ManagedField string `json:"managed_field"`
	accessVLANProfileValues
}

type accessVLANProfileQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type accessVLANProfileScanner interface {
	Scan(...any) error
}

func validAccessVLANProfile(values accessVLANProfileValues) bool {
	return values.Tag >= 1 && values.Tag <= 4094 && values.Name != "" &&
		utf8.RuneCountInString(values.Name) <= 64 && strings.TrimSpace(values.Name) == values.Name &&
		strings.IndexFunc(values.Name, unicode.IsControl) < 0
}

func scanAccessVLANProfile(row accessVLANProfileScanner) (accessVLANProfile, error) {
	p := accessVLANProfile{ManagedField: "Port.tag"}
	err := row.Scan(&p.ID, &p.Revision, &p.Version, &p.Name, &p.Tag)
	if errors.Is(err, sql.ErrNoRows) {
		return p, apitypes.Fail(404, "NOT_FOUND")
	}
	if err != nil {
		return p, err
	}
	if !apitypes.ManagementID(p.ID) || !apitypes.ManagementID(p.Revision) ||
		p.Version < 1 || p.Version > maxAccessVLANVersions || !validAccessVLANProfile(p.accessVLANProfileValues) {
		return p, apitypes.Fail(503, "PROFILE_STORAGE_INVALID")
	}
	return p, nil
}

func accessVLANProfileBy(ctx context.Context, q accessVLANProfileQuery, owner, profile, revision string) (accessVLANProfile, error) {
	return scanAccessVLANProfile(q.QueryRowContext(ctx, `
		SELECT profile_id,revision,version,name,vlan_tag
		FROM access_vlan_profile_revisions
		WHERE owner_id=? AND profile_id=? AND (?='' OR revision=?)
		ORDER BY version DESC LIMIT 1`, owner, profile, revision, revision))
}

func listAccessVLANProfiles(ctx context.Context, db *sql.Conn, owner string) ([]accessVLANProfile, error) {
	profiles := []accessVLANProfile{}
	rows, err := db.QueryContext(ctx, `
		SELECT p.profile_id,p.revision,p.version,p.name,p.vlan_tag
		FROM access_vlan_profile_revisions p
		WHERE p.owner_id=? AND p.version=(
			SELECT max(version) FROM access_vlan_profile_revisions
			WHERE owner_id=p.owner_id AND profile_id=p.profile_id)
		ORDER BY p.name,p.profile_id LIMIT ?`, owner, maxAccessVLANProfiles+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanAccessVLANProfile(rows)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, p)
	}
	if len(profiles) > maxAccessVLANProfiles {
		return nil, apitypes.Fail(503, "PROFILE_STORAGE_INVALID")
	}
	return profiles, rows.Err()
}

func (w *Workspace) readAccessVLANProfiles(ctx context.Context, s publicapi.Subject, q publicapi.Query) (publicapi.Response, error) {
	if err := w.authorize(ctx, s, "workspace.read"); err != nil {
		return publicapi.Response{}, err
	}
	var body []byte
	err := w.store.Read(ctx, func(ctx context.Context, db *sql.Conn) error {
		var value any
		if profileID := q.Path["profile_id"]; profileID != "" {
			p, err := accessVLANProfileBy(ctx, db, s.ID, profileID, q.Path["revision_id"])
			if err != nil {
				return err
			}
			value = p
		} else {
			profiles, err := listAccessVLANProfiles(ctx, db, s.ID)
			if err != nil {
				return err
			}
			value = struct {
				Items []accessVLANProfile `json:"items"`
			}{Items: profiles}
		}
		var err error
		body, err = json.Marshal(value)
		return err
	})
	return publicapi.Response{Status: 200, Body: body}, err
}

func (w *Workspace) writeAccessVLANProfile(ctx context.Context, s publicapi.Subject, profileID string, c requests.Command) (apitypes.Result, error) {
	create := c.Operation == "createAccessVLANProfile" && c.Method == "POST" && profileID == ""
	revise := c.Operation == "reviseAccessVLANProfile" && c.Method == "PATCH" && apitypes.ManagementID(profileID)
	if c.Principal != s.ID || c.Domain != "workspace" || !create && !revise {
		return apitypes.Result{}, apitypes.Fail(403, "OPERATION_DENIED")
	}
	var input struct {
		RequestID string `json:"request_id"`
		accessVLANProfileValues
	}
	if json.Unmarshal(c.Payload, &input) != nil || input.RequestID != c.ID || !validAccessVLANProfile(input.accessVLANProfileValues) {
		return apitypes.Result{}, profileCommandRejection(422, "INVALID_ACCESS_VLAN_PROFILE")
	}
	authorize := func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, sqlite.ReadTimeout)
		defer cancel()
		return w.authorize(ctx, s, "workspace.read", "workspace.write")
	}
	return w.receipts.Execute(ctx, c, authorize, func(ctx context.Context, tx *sql.Tx) (requests.Mutation, error) {
		status := 201
		p := accessVLANProfile{ID: repository.NewID(), Version: 1, ManagedField: "Port.tag"}
		if revise {
			status = 200
			prior, err := accessVLANProfileBy(ctx, tx, s.ID, profileID, "")
			if err != nil {
				return requests.Mutation{}, err
			}
			if c.Precondition != `"`+prior.Revision+`"` {
				return requests.Mutation{}, profileCommandRejection(412, "ETAG_MISMATCH")
			}
			if prior.accessVLANProfileValues == input.accessVLANProfileValues {
				return accessVLANProfileMutation(prior, status)
			}
			if prior.Version >= maxAccessVLANVersions {
				return requests.Mutation{}, profileCommandRejection(429, "PROFILE_REVISION_CAPACITY_REACHED")
			}
			p.ID, p.Version = prior.ID, prior.Version+1
		} else {
			var count int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM access_vlan_profile_revisions WHERE owner_id=? AND version=1", s.ID).Scan(&count); err != nil {
				return requests.Mutation{}, err
			}
			if count >= maxAccessVLANProfiles {
				return requests.Mutation{}, profileCommandRejection(429, "PROFILE_CAPACITY_REACHED")
			}
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM access_vlan_profile_revisions").Scan(&count); err != nil {
			return requests.Mutation{}, err
		}
		if count >= maxAccessVLANProfileRows {
			return requests.Mutation{}, profileCommandRejection(429, "PROFILE_CAPACITY_REACHED")
		}
		p.Revision = repository.NewID()
		p.accessVLANProfileValues = input.accessVLANProfileValues
		_, err := tx.ExecContext(ctx, `INSERT INTO access_vlan_profile_revisions
			(owner_id,profile_id,version,revision,name,vlan_tag) VALUES(?,?,?,?,?,?)`,
			s.ID, p.ID, p.Version, p.Revision, p.Name, p.Tag)
		if err != nil {
			return requests.Mutation{}, err
		}
		return accessVLANProfileMutation(p, status)
	})
}

func accessVLANProfileMutation(p accessVLANProfile, status int) (requests.Mutation, error) {
	body, err := json.Marshal(p)
	return requests.Mutation{Status: status, Body: body, Resource: &apitypes.Ref{Kind: accessVLANProfileKind, ID: p.ID}, Terminal: true}, err
}

func profileCommandRejection(status int, code string) *apitypes.Problem {
	problem := apitypes.Fail(status, code)
	problem.CommandEffect = "not-started"
	return problem
}
