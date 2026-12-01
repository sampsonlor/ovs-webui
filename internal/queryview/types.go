// Package queryview defines the bounded read models shared by global search
// and one-hop local topology.
package queryview

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
)

type Source = map[string]any

type Resource struct {
	ID             string   `json:"id"`
	Kind           string   `json:"resource_kind"`
	State          string   `json:"state"`
	Sequence       string   `json:"sequence"`
	Source         Source   `json:"source"`
	AllowedActions []string `json:"allowed_actions"`
}

type Hit struct {
	Resource
	Label      string       `json:"label"`
	Reference  apitypes.Ref `json:"resource_ref"`
	Generation *string      `json:"instance_generation"`
	Native     *string      `json:"ovs_uuid"`
}

type Coverage struct {
	Kind         string `json:"kind"`
	Availability string `json:"availability"`
	Reason       string `json:"reason,omitempty"`
	Truncated    bool   `json:"truncated"`
	Eligible     *int   `json:"eligible,omitempty"`
	Observed     *int   `json:"observed,omitempty"`
	Source       Source `json:"source"`
}

type Group struct {
	Coverage
	Matched int        `json:"matched"`
	Sources []Coverage `json:"sources,omitempty"`
}

type SearchPage struct {
	Snapshot   string  `json:"snapshot_id"`
	Generation *string `json:"instance_generation"`
	Items      []Hit   `json:"items"`
	Groups     []Group `json:"groups"`
	Next       *string `json:"next_cursor"`
	Truncated  bool    `json:"truncated"`
}

type Node struct {
	Reference  apitypes.Ref `json:"resource_ref"`
	Generation string       `json:"instance_generation"`
	Native     string       `json:"ovs_uuid"`
	Name       string       `json:"name"`
	Source     Source       `json:"source"`
}

type Link struct {
	From   apitypes.Ref `json:"from"`
	To     apitypes.Ref `json:"to"`
	Kind   string       `json:"kind"`
	Source Source       `json:"source"`
}

type Observation struct {
	Reference apitypes.Ref `json:"resource_ref"`
	Interface apitypes.Ref `json:"interface_ref"`
	Label     string       `json:"label"`
	State     string       `json:"state"`
	Source    Source       `json:"source"`
}

type Topology struct {
	Resource
	Scope        string        `json:"scope"`
	Generation   *string       `json:"instance_generation"`
	Availability string        `json:"availability"`
	Reason       string        `json:"reason,omitempty"`
	Anchor       *Node         `json:"anchor"`
	Nodes        []Node        `json:"nodes"`
	Links        []Link        `json:"links"`
	Observations []Observation `json:"observations"`
	Sources      []Coverage    `json:"sources"`
	Truncated    bool          `json:"truncated"`
}

func Unavailable(provider, authority, freshness string) Source {
	return Source{"provider_id": provider, "authority": authority, "observed_at": nil, "freshness": freshness, "confidence": "unknown"}
}

func Result(id, kind, state, sequence string, evidence Source, ref apitypes.Ref, label string) Hit {
	return Hit{Resource: Resource{ID: id, Kind: kind, State: state, Sequence: sequence, Source: evidence, AllowedActions: []string{}},
		Label: label, Reference: ref}
}

func Matches(needle string, fields ...string) bool {
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), needle) {
			return true
		}
	}
	return false
}

// Label exposes only the visibly searchable part of provider raw text.
func Label(value, fallback string) string {
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return unicode.ReplacementChar
		}
		return r
	}, value))
	if value == "" {
		return fallback
	}
	if len(value) > 160 {
		end := 160
		for !utf8.RuneStart(value[end]) {
			end--
		}
		return value[:end]
	}
	return value
}
