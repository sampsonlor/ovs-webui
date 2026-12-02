// Package inventory owns the read-only, provider-independent OVS object view.
// Provider and public handlers never assign or recover identities themselves.
package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/authn"
)

const (
	MaxRows          = 2048
	MaxSnapshotBytes = 4 << 20
	MaxRowBytes      = 16 << 10
	MaxIdentities    = 16384
	FreshFor         = 6 * time.Second
	ContinuityGap    = 30 * time.Second
)

type Reference struct {
	Table    string `json:"table"`
	Strength string `json:"strength"`
	Position string `json:"position"`
}
type Column struct {
	TelemetryCompatible       bool            `json:"-"`
	MulticastCompatible       bool            `json:"-"`
	IsolationCompatible       bool            `json:"-"`
	Name                      string          `json:"name"`
	Type                      string          `json:"type"`
	NativeType                json.RawMessage `json:"native_type"`
	Mutable                   bool            `json:"mutable"`
	Ephemeral                 bool            `json:"ephemeral"`
	References                []Reference     `json:"references"`
	Monitored                 bool            `json:"monitored"`
	VLANCompatible            bool            `json:"-"`
	VLANModes                 []string        `json:"-"`
	BondCompatible            bool            `json:"-"`
	MTUCompatible             bool            `json:"-"`
	PolicingCompatible        bool            `json:"-"`
	InterfaceConfigCompatible bool            `json:"-"`
	PatchCompatible           bool            `json:"-"`
	SpanningTreeCompatible    bool            `json:"-"`
}
type Table struct {
	Name    string     `json:"name"`
	Root    bool       `json:"root"`
	Indexes [][]string `json:"indexes"`
	Columns []Column   `json:"columns"`
}
type Schema struct {
	ControllerObservation bool                      `json:"-"`
	TelemetryWrite        map[string]bool           `json:"-"`
	Telemetry             map[string]bool           `json:"-"`
	QoSCreate             bool                      `json:"-"`
	QoSConfiguration      bool                      `json:"-"`
	QoSRateWrite          bool                      `json:"-"`
	MirrorConfiguration   bool                      `json:"-"`
	MirrorDefaults        map[string]any            `json:"-"`
	TunnelConfiguration   bool                      `json:"-"`
	GraphDefaults         map[string]map[string]any `json:"-"`
	Name                  string                    `json:"name"`
	Version               string                    `json:"version"`
	Digest                string                    `json:"digest"`
	Tables                []Table                   `json:"tables"`
	BridgeCreation        bool                      `json:"-"`
	InternalPortCreation  bool                      `json:"-"`
}
type Row struct {
	// Private, complete persistent configuration. Public projections never emit it.
	Configuration map[string]any `json:"private_configuration,omitempty"`
	// Provider assertion about the FULL raw options map, not its public subset.
	InterfaceOptionsEmpty *bool          `json:"interface_options_empty,omitempty"`
	UUID                  string         `json:"uuid"`
	Values                map[string]any `json:"values"`
}
type Rows map[string]map[string]Row

// A journal witness describes bytes already observed in the configured file.
// No database content, credentials or host path are published by the API.
type FileWitness struct {
	Available     bool   `json:"available"`
	Device        uint64 `json:"device"`
	Inode         uint64 `json:"inode"`
	Size          int64  `json:"size"`
	Offset        int64  `json:"offset"`
	Length        int    `json:"length"`
	Digest        string `json:"digest"`
	PriorMatches  bool   `json:"prior_matches"`
	ServerHasFile bool   `json:"server_has_file"`
	ServerBinding string `json:"server_binding"`
}
type Evidence struct {
	Endpoint   string      `json:"endpoint"`
	Database   string      `json:"database"`
	Schema     string      `json:"schema"`
	Root       string      `json:"root"`
	Anchors    []string    `json:"anchors"`
	Peer       string      `json:"peer"`
	Boot       string      `json:"boot"`
	File       FileWitness `json:"file"`
	ObservedAt time.Time   `json:"observed_at"`
	Continuous bool        `json:"continuous"`
}
type Observation struct {
	// Private current native build qualification, never projected as a path/hash.
	MirrorRuntime        string `json:"-"`
	MirrorRuntimeFailure string `json:"-"`
	Schema               Schema
	Rows                 Rows
	Evidence             Evidence
}
type Binding struct {
	ManagementID   string `json:"management_id"`
	Table          string `json:"table"`
	UUID           string `json:"ovs_uuid"`
	State          string `json:"state"`
	CreationMarker string `json:"-"`
}
type Decision struct {
	Generation    string             `json:"generation"`
	State         string             `json:"state"`
	Reason        string             `json:"reason"`
	Evidence      Evidence           `json:"evidence"`
	PendingDigest string             `json:"pending_digest"`
	Bindings      map[string]Binding `json:"-"`
	Retired       map[string]bool    `json:"-"`
}
type Registry interface {
	Previous(context.Context) (Decision, error)
	Reconcile(context.Context, Observation) (Decision, error)
	Accept(context.Context, Observation, string, string) (Decision, error)
}
type Reader interface {
	Read(context.Context, string, map[string]string, url.Values, authn.Claims) (any, error)
}

func Operation(id string) bool {
	switch id {
	case "listOpenflowControllers", "readController", "listEndpoints", "readEndpoint", "listFdb", "readFdbEntry", "listLldp", "readLldpNeighbor", "listNeighbors", "readNeighbor", "listStatistics", "readStatistic", "listTelemetry", "readTelemetry", "listQos", "readQos", "listMirrors", "readMirror", "listTunnels", "readTunnel", "readInventory", "readInventoryTopology", "readInventorySchema", "listPorts", "readPort", "listBridges", "readBridge", "listInterfaces", "readInterface", "listBonds", "readBond", "listSpanningTreeObservations", "readSpanningTreeObservation":
		return true
	}
	return false
}
func Key(table, uuid string) string { return table + "/" + uuid }
func Digest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func EvidenceDigest(e Evidence) string {
	// Same observed state can be reviewed offline; sampling time/transport PID do
	// not confer continuity or invalidate the review on an ordinary reconnect.
	e.ObservedAt = time.Time{}
	e.Continuous = false
	e.Peer = ""
	e.File.PriorMatches = false
	e.File.ServerBinding = "" // hardened service vs root CLI may use different witnesses
	return Digest(e)
}
