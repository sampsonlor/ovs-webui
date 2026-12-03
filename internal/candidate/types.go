// Package candidate defines bounded, typed configuration intent. It has no
// provider write operation and does not depend on HTTP, SQLite or generated DTOs.
package candidate

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
	"github.com/sampsonlor/ovs-webui/internal/authn"
	"github.com/sampsonlor/ovs-webui/internal/multicast"
)

const MaxIntents = 32
const MaxDocument = 40 << 10
const ValidFor = 300 * time.Second
const ValidatorVersion = "native-mirror-sessions-v1"

type Binding struct {
	ManagementID string `json:"management_id"`
	OVSUUID      string `json:"ovs_uuid"`
	Table        string `json:"table"`
	Generation   string `json:"instance_generation"`
}
type VLAN struct {
	Mode   *string `json:"vlan_mode"`
	Tag    *int    `json:"tag"`
	Trunks []int   `json:"trunks"`
	CVLANs []int   `json:"cvlans"`
}
type Intent struct {
	VLANMigration     *VLANMigrationTarget `json:"vlan_migration,omitempty"`
	TelemetryProtocol string               `json:"protocol,omitempty"`
	TelemetryTargets  []string             `json:"targets,omitempty"`
	TelemetrySettings map[string]*int64    `json:"settings,omitempty"`
	QoSGeneration     string               `json:"instance_generation,omitempty"`
	QoSBinding        *Binding             `json:"qos,omitempty"`
	QoSType           string               `json:"type,omitempty"`
	QoSMaximum        uint64               `json:"max_rate_bps,omitempty"`
	QoSQueues         []QoSQueueRate       `json:"queues,omitempty"`
	Multicast         *multicast.Request   `json:"multicast,omitempty"`
	Protected         *bool                `json:"protected,omitempty"`
	SpanningTree      *SpanningTreeRequest `json:"spanning_tree,omitempty"`
	Topology          *TopologyRequest     `json:"topology,omitempty"`
	Policing          *PolicingRequest     `json:"policing,omitempty"`
	ID                string               `json:"intent_id"`
	Operation         string               `json:"operation"`
	Object            Binding              `json:"object"`
	Value             VLAN                 `json:"value"`
	Mode              string               `json:"mode,omitempty"`
	LACP              string               `json:"lacp,omitempty"`
	Members           []string             `json:"member_interface_ids,omitempty"`
	Fallback          string               `json:"fallback,omitempty"`
	Name              string               `json:"name,omitempty"`
	VLANID            int                  `json:"vlan_id,omitempty"`
	MTURequest        int                  `json:"mtu_request,omitempty"`
}
type StoredIntent struct {
	AccessVLANProfile *AccessVLANProfileOrigin `json:"access_vlan_profile_origin,omitempty"`
	VLANMigration     *VLANMigrationTarget     `json:"vlan_migration,omitempty"`
	Telemetry         *TelemetryChange         `json:"telemetry_change,omitempty"`
	QoSCreation       *QoSCreation             `json:"qos_creation,omitempty"`
	QoS               *QoSChange               `json:"qos_change,omitempty"`
	Multicast         *MulticastChange         `json:"multicast_change,omitempty"`
	Isolation         *IsolationChange         `json:"isolation_change,omitempty"`
	SpanningTree      *SpanningTreeChange      `json:"spanning_tree_change,omitempty"`
	Topology          *TopologyChange          `json:"topology_change,omitempty"`
	Policing          *PolicingChange          `json:"policing_change,omitempty"`
	QinQ              *QinQContext             `json:"qinq_context,omitempty"`
	MTU               *MTUChange               `json:"mtu_change,omitempty"`
	// IPC fields are explicit: strict request decoding deliberately does not
	// infer encoding/json's anonymous-field promotion rules.
	ID           string                `json:"intent_id"`
	Operation    string                `json:"operation"`
	Object       Binding               `json:"object"`
	Value        VLAN                  `json:"value"`
	Before       VLAN                  `json:"before"`
	Dependency   string                `json:"dependency_revision"`
	Schema       string                `json:"schema_digest"`
	Bond         *Bond                 `json:"bond,omitempty"`
	BeforeBond   *Bond                 `json:"before_bond,omitempty"`
	BondMembers  []string              `json:"bond_member_interface_ids,omitempty"`
	Creation     *BridgeCreation       `json:"bridge_creation,omitempty"`
	Deletion     *BridgeDeletion       `json:"bridge_deletion,omitempty"`
	PortDeletion *InternalPortDeletion `json:"internal_port_deletion,omitempty"`
	PortCreation *InternalPortCreation `json:"internal_port_creation,omitempty"`
}
type Candidate struct {
	ID           string         `json:"id"`
	Revision     string         `json:"revision"`
	Generation   *string        `json:"instance_generation"`
	BaseRevision *string        `json:"base_config_revision"`
	State        string         `json:"state"`
	Intents      []StoredIntent `json:"intents"`
	Consumed     *apitypes.Ref  `json:"consumed_by"`
}

// Envelope is private IPC/storage data. Seal authenticates mgrd-captured
// originals; neither a browser nor a modified web.db may invent a before value.
type Envelope struct {
	Owner     string    `json:"owner_id"`
	Epoch     string    `json:"workspace_epoch"`
	Sequence  int64     `json:"sequence"`
	Candidate Candidate `json:"candidate"`
	Seal      string    `json:"seal"`
}
type Command struct {
	VLANMembershipTargets []VLANMembershipTarget `json:"targets,omitempty"`
	VLANMembershipAction  string                 `json:"action,omitempty"`
	VLANID                int                    `json:"vlan,omitempty"`
	RequestID             string                 `json:"request_id"`
	Operation             string                 `json:"operation"`
	Intents               []Intent               `json:"intents,omitempty"`
	IntentIDs             []string               `json:"intent_ids,omitempty"`
	Generation            string                 `json:"instance_generation,omitempty"`
	ConfigRevision        string                 `json:"current_config_revision,omitempty"`
	ConflictSnapshot      *string                `json:"conflict_snapshot_id,omitempty"`
	Resolutions           []Resolution           `json:"resolutions,omitempty"`
}
type Resolution struct {
	IntentID string `json:"intent_id"`
	Choice   string `json:"choice"`
}
type Gate struct {
	Code     string `json:"code"`
	State    string `json:"state"`
	Reason   string `json:"reason"`
	IntentID string `json:"intent_id,omitempty"`
}
type Diff struct {
	Object    Binding `json:"object"`
	Field     string  `json:"field"`
	Before    any     `json:"before"`
	After     any     `json:"after"`
	Authority string  `json:"authority"`
	Current   any     `json:"current"`
	Operation string  `json:"operation"`
	IntentID  string  `json:"intent_id"`
	Conflict  bool    `json:"conflict"`

	TopologyMemberNames *TopologyDiffMemberNames `json:"topology_member_names,omitempty"`
}
type View struct {
	Candidate
	SafeApplyAvailable bool    `json:"safe_apply_available"`
	CurrentGeneration  *string `json:"current_instance_generation"`
	CurrentRevision    *string `json:"current_config_revision"`
	ConflictSnapshot   *string `json:"conflict_snapshot_id"`
	Diff               []Diff  `json:"diff"`
	Checks             []Gate  `json:"checks"`
	DiffTruncated      bool    `json:"diff_truncated"`
}

// Snapshot is one coherent, immutable projection of mgrd's current monitor.
// Dependencies contain only digests of the relevant structural/native fields.
type Port struct {
	// ExecutionView clones this private snapshot by encoding it as JSON.
	VLANMigration                   *VLANMigrationTarget `json:"vlan_migration,omitempty"`
	QinQ                            *QinQContext
	QinQSupported                   bool
	Binding                         Binding
	VLAN                            VLAN
	Known, SchemaSupported          bool
	Modes                           []string
	Dependency, Authority, Reason   string
	Bond                            Bond
	BondKnown, BondSupported        bool
	BondDependency, BondAuthority   string
	Members                         []string
	MemberKindsSupported, LocalPort bool
	FloodVLANs                      []int
	STP, RSTP                       bool
}

// VLANMigrationTarget binds a reviewed cross-generation mapping to the current
// Bridge, Interface and host observation. It is never part of the public
// changeCandidate input or exported configuration document.
type VLANMigrationTarget struct {
	Bridge         Binding `json:"bridge"`
	Member         Binding `json:"member"`
	Boot           string  `json:"boot"`
	IfIndex        int     `json:"ifindex"`
	PCI            string  `json:"pci,omitempty"`
	DeviceIdentity string  `json:"device_identity,omitempty"`
	Revision       string  `json:"review_revision"`
}

func matchesVLANMigration(review, current *VLANMigrationTarget) bool {
	if review == nil {
		return true
	}
	if current == nil {
		return false
	}
	actual := *current
	if review.Revision == "" {
		// Compensation and post-commit observation retain the durable native
		// identity. A manager restart invalidates a draft's review epoch, but
		// must still allow guarded recovery of an already-sent transaction.
		actual.Revision = ""
	}
	return *review == actual
}

func (i *StoredIntent) retainVLANMigrationIdentity() {
	if i.VLANMigration != nil {
		binding := *i.VLANMigration
		binding.Revision = ""
		i.VLANMigration = &binding
	}
}

type Snapshot struct {
	Telemetry                            map[string]TelemetryTarget
	QoSCreate                            QoSCreateState
	QoSPorts                             map[string]QoSPort
	QoSDetachPorts                       map[string]QoSPort
	QoSAttachPorts                       map[string]QoSPort
	Multicasts                           map[string]MulticastBridge
	Isolations                           map[string]IsolationPort
	SpanningTrees                        map[string]SpanningTreeBridge
	Topology                             TopologySnapshot
	Generation, Revision, Schema, Policy string
	Ports                                map[string]Port
	Interfaces                           map[string]InterfaceMTU
	Policings                            map[string]InterfacePolicing
	Creation                             CreationSnapshot
	Deletion                             DeletionSnapshot
	PortDeletions                        InternalPortDeletionSnapshot
	InternalPorts                        InternalPortSnapshot
}
type Provider interface {
	CandidateSnapshot(context.Context, []Binding) (Snapshot, error)
}
type Validation struct {
	ID                string        `json:"id"`
	CandidateID       string        `json:"candidate_id"`
	CandidateRevision string        `json:"candidate_revision"`
	Generation        string        `json:"instance_generation"`
	ConfigRevision    string        `json:"config_revision"`
	PolicyRevision    string        `json:"policy_revision"`
	Expires           time.Time     `json:"expires_at"`
	Job               *apitypes.Ref `json:"job_ref"`
	State             string        `json:"state"`
	Checks            []Gate        `json:"checks"`
	Diff              []Diff        `json:"diff"`
	ChangeSetID       string        `json:"changeset_id"`
	Usable            bool          `json:"usable"`
	Invalidations     []Gate        `json:"invalidations"`
	Risk              string        `json:"risk"`
	ExecutionReady    bool          `json:"execution_ready"`
}
type PrepareRequest struct {
	Envelope       Envelope      `json:"envelope"`
	Command        authn.Command `json:"command"`
	ProfileVLANTag int           `json:"profile_vlan_tag,omitempty"`
}
type ValidateRequest struct {
	Envelope Envelope      `json:"envelope"`
	Command  authn.Command `json:"command"`
}
type ReadRequest struct {
	Envelope     Envelope `json:"envelope"`
	ValidationID string   `json:"validation_id,omitempty"`
}
type Manager interface {
	PrepareCandidate(context.Context, string, PrepareRequest) (Envelope, error)
	ReadCandidate(context.Context, string, ReadRequest) (authn.Response, error)
	ValidateCandidate(context.Context, string, ValidateRequest) (apitypes.Result, error)
}

func Digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (e Envelope) signature(key []byte) string {
	e.Seal = ""
	b, _ := json.Marshal(e)
	h := hmac.New(sha256.New, key)
	h.Write([]byte("ovs-candidate-original-v1\x00"))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}
func (e *Envelope) Sign(key []byte) { e.Seal = e.signature(key) }
func (e Envelope) Verify(key []byte, owner string) error {
	c := e.Candidate
	if len(key) != 32 || e.Owner != owner || !apitypes.ManagementID(e.Epoch) || !apitypes.ManagementID(c.ID) || !apitypes.ManagementID(c.Revision) || e.Sequence < 0 || len(c.Intents) > MaxIntents {
		return apitypes.Fail(422, "INVALID_CANDIDATE")
	}
	if e.Sequence == 0 && e.Seal == "" && len(c.Intents) == 0 && c.State == "empty" && c.Generation == nil && c.BaseRevision == nil && c.Consumed == nil {
		return nil
	}
	if !hmac.Equal([]byte(e.Seal), []byte(e.signature(key))) {
		return apitypes.Fail(409, "CANDIDATE_INTEGRITY_FAILED")
	}
	return nil
}
func Bindings(c Candidate) []Binding {
	out := []Binding{}
	for _, i := range c.Intents {
		if i.QoSCreation != nil {
			out = append(out, CreationBindings(i)...)
			continue
		}
		out = append(out, i.Object)
		if i.QoS != nil {
			out = append(out, i.QoS.Bridge, i.QoS.Interface)
		}
		if i.Topology != nil {
			out = append(out, TopologyBindings(i)...)
			continue
		}
		if i.Policing != nil {
			out = append(out, i.Policing.Port, i.Policing.Bridge)
		}
		if i.MTU != nil {
			out = append(out, i.MTU.Port, i.MTU.Bridge)
			if i.MTU.Default != nil {
				out = append(out, i.MTU.Default.Bindings...)
			}
		}
		if d := i.PortDeletion; d != nil {
			p := d.Source.Configuration
			out = append(out, p.Bridge, p.Interface, p.LocalPort, p.LocalInterface)
			out = append(out, p.Members...)
			out = append(out, d.Replacement.Bindings()...)
		}
		if p := i.PortCreation; p != nil {
			out = append(out, p.Bridge, p.Interface, p.LocalPort, p.LocalInterface)
			out = append(out, p.Members...)
		}
		if i.Creation != nil {
			out = append(out, i.Creation.Port, i.Creation.Interface)
		}
		if i.Deletion != nil {
			out = append(out, i.Deletion.Source.Port, i.Deletion.Source.Interface)
			out = append(out, i.Deletion.Replacement.Bindings()...)
		}
	}
	return out
}
func Budget(v any) error {
	b, err := json.Marshal(v)
	if err != nil || len(b) > MaxDocument {
		return apitypes.Fail(429, "CANDIDATE_BUDGET_EXCEEDED")
	}
	return nil
}
