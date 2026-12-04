//go:build linux

// Package lifecycleartifacts verifies the retained upgrade and rollback
// artifacts for the native Noble pair.
package lifecycleartifacts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/inventory"
	"github.com/sampsonlor/ovs-webui/internal/lifecycle"
	"github.com/sampsonlor/ovs-webui/internal/runtimehost"
)

var errArtifactsUnavailable = errors.New("reviewed Noble package pair unavailable")

// Open verifies the exact archive and schema bytes outside request handling.
// The returned reader only checks package identity and file metadata.
func Open(ctx context.Context, root string, review *lifecycle.ReviewedTransition) (lifecycle.RecoveryEvidenceReader, error) {
	if review == nil || !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, errArtifactsUnavailable
	}
	declaration, intent := review.Binding()
	pins, supported := nobleBuilds[runtime.GOARCH]
	if !supported || declaration.Platform != (lifecycle.Platform{Distribution: "ubuntu", Release: "24.04", Architecture: runtime.GOARCH}) ||
		intent.ExplicitMajor || !acceptsNobleBuild(pins[0], declaration.From) || !acceptsNobleBuild(pins[1], declaration.To) {
		return nil, errArtifactsUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var stamps []runtimehost.ApprovedOVSArtifact
	var python [2]runtimehost.ApprovedOVSArtifact
	for index, slot := range []struct {
		name   string
		schema pinnedFile
		build  lifecycle.Build
	}{{"prior", priorSchema, declaration.From}, {"candidate", targetSchema, declaration.To}} {
		for _, pin := range []pinnedFile{pins[index].common, pins[index].network, slot.schema} {
			schema := pin.name == slot.schema.name
			stamp, raw, err := runtimehost.VerifyOVSArtifact(ctx, filepath.Join(root, slot.name, pin.name), pin.size, pin.hash, schema)
			if err != nil || schema && packagedSchemaDigest(raw) != slot.build.SchemaSHA256 {
				return nil, errArtifactsUnavailable
			}
			stamps = append(stamps, stamp)
		}
	}
	for index, name := range []string{"prior", "candidate"} {
		pin := pins[index].python
		python[index], _, _ = runtimehost.VerifyOVSArtifact(ctx, filepath.Join(root, name, pin.name), pin.size, pin.hash, false)
	}
	archiveSetSHA256 := nobleArchiveSetSHA256(declaration.Platform.Architecture, pins)
	return func(ctx context.Context, scope lifecycle.RecoveryEvidenceScope) lifecycle.RecoveryEvidence {
		if scope.GenerationID != intent.ExpectedGenerationID || scope.SchemaSHA256 != declaration.From.SchemaSHA256 ||
			scope.TargetManifestSHA256 != declaration.To.ManifestSHA256 {
			return lifecycle.RecoveryEvidence{}
		}
		for _, stamp := range stamps {
			if !stamp.Current(ctx) {
				return lifecycle.RecoveryEvidence{}
			}
		}
		proof := lifecycle.Proof{State: lifecycle.ProofVerified, ObservedAt: time.Now().UTC()}
		result := lifecycle.RecoveryEvidence{
			TargetArtifacts:    lifecycle.BoundObservation{Proof: proof, Value: declaration.To.ManifestSHA256},
			TransitionArchives: lifecycle.BoundObservation{Proof: lifecycle.Proof{State: lifecycle.ProofUnknown}},
		}
		if python[0].Current(ctx) && python[1].Current(ctx) {
			result.TransitionArchives = result.TargetArtifacts
			result.TransitionArchiveSetSHA256 = archiveSetSHA256
		}
		// Archive proofs cover the three reviewed OVS packages at each version.
		// Package recovery also needs the dependency closure and a proven reversal
		// of the package database and service handoff.
		return result
	}, nil
}

func decodeNobleSchema(raw []byte) map[string]any {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var schema map[string]any
	if decoder.Decode(&schema) != nil || schema["name"] != "Open_vSwitch" {
		return nil
	}
	var trailing json.RawMessage
	if decoder.Decode(&trailing) != io.EOF {
		return nil
	}
	return schema
}

// packagedSchemaDigest projects the already pinned Noble schema files into
// the representation ovsdb_schema_to_json returns in get_schema. Inventory
// hashes that live representation exactly. Keep the original archive and
// schema byte pins as a separate obligation.
func packagedSchemaDigest(raw []byte) string {
	schema := decodeNobleSchema(raw)
	tables, ok := schema["tables"].(map[string]any)
	if !ok || len(tables) == 0 {
		return ""
	}
	for _, node := range tables {
		table, ok := node.(map[string]any)
		if !ok {
			return ""
		}
		columns, ok := table["columns"].(map[string]any)
		if !ok {
			return ""
		}
		for _, node := range columns {
			column, ok := node.(map[string]any)
			if !ok {
				return ""
			}
			projectPackagedColumn(column)
		}
	}
	return inventory.Digest(schema)
}

func projectPackagedColumn(column map[string]any) {
	shape, ok := column["type"].(map[string]any)
	if !ok {
		return
	}
	for _, field := range []string{"min", "max"} {
		if shape[field] == json.Number("1") {
			delete(shape, field)
		}
	}
	for _, field := range []string{"key", "value"} {
		atom, ok := shape[field].(map[string]any)
		if !ok {
			continue
		}
		if atom["refType"] == "strong" {
			delete(atom, "refType")
		}
		if len(atom) == 1 {
			if name, ok := atom["type"].(string); ok {
				shape[field] = name
			}
		} else if set, ok := atom["enum"].([]any); ok {
			projectStringEnum(set)
		}
	}
	if len(shape) == 1 {
		if key, ok := shape["key"].(string); ok {
			column["type"] = key
		}
	}
}

func projectStringEnum(set []any) {
	if len(set) != 2 || set[0] != "set" {
		return
	}
	members, ok := set[1].([]any)
	if !ok {
		return
	}
	items := make([]string, 0, len(members))
	for _, item := range members {
		text, ok := item.(string)
		if !ok {
			return
		}
		items = append(items, text)
	}
	slices.Sort(items)
	set[1] = items
}
