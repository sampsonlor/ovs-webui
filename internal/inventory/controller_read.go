package inventory

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/sampsonlor/ovs-webui/internal/apitypes"
)

type controllerObservation struct {
	target, endpoint, connection, role string
	bridges                            []apitypes.Ref
}

func (o controllerObservation) resource(v *view, binding Binding, validForMS int64) map[string]any {
	item := base(binding.ManagementID, "controller", "fresh", v)
	item["instance_generation"] = v.decision.Generation
	item["bridge_refs"] = o.bridges
	item["endpoint_state"] = o.endpoint
	item["connection_state"] = o.connection
	item["reported_role"] = o.role
	// OVSDB does not attach a configured-target revision to the runtime cells.
	item["runtime_association"] = "endpoint-unverified"
	item["valid_for_ms"] = validForMS
	item["ownership"] = "unknown"
	if o.target != "" {
		item["controller_target"] = o.target
	}
	return item
}

// Controller IDs are bound to the current OVSDB instance generation and native
// row. They are read-only references and never enter the editable registry.
func readControllerObservations(ctx context.Context, v *view, freshness string, configuration bool) (map[string]Binding, map[string]controllerObservation, error) {
	if freshness != "fresh" {
		return nil, nil, apitypes.Fail(503, "CONTROLLER_OBSERVATION_STALE")
	}
	if !v.observation.Schema.ControllerObservation {
		return nil, nil, apitypes.Fail(503, "CONTROLLER_SCHEMA_UNSUPPORTED")
	}
	unproven := apitypes.Fail(503, "CONTROLLER_SCOPE_UNPROVEN")
	rootUUID := v.observation.Evidence.Root
	roots := v.observation.Rows["Open_vSwitch"]
	root := roots[rootUUID]
	if len(roots) != 1 || !apitypes.UUID(rootUUID) || root.UUID != rootUUID || !apitypes.ManagementID(v.decision.Generation) {
		return nil, nil, unproven
	}
	bridgeIDs, valid := controllerUUIDSet(root.Values["bridges"])
	if !valid {
		return nil, nil, unproven
	}
	bindings := map[string]Binding{}
	observations := map[string]controllerObservation{}
	for _, id := range bridgeIDs {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		bridge := v.observation.Rows["Bridge"][id]
		bound := v.decision.Bindings[Key("Bridge", id)]
		if bridge.UUID != id || bound.Table != "Bridge" || bound.UUID != id ||
			bound.State != "active" || !apitypes.ManagementID(bound.ManagementID) {
			return nil, nil, unproven
		}
		controllerIDs, valid := controllerUUIDSet(bridge.Values["controller"])
		if !valid {
			return nil, nil, unproven
		}
		for _, nativeID := range controllerIDs {
			row := v.observation.Rows["Controller"][nativeID]
			if row.UUID != nativeID {
				return nil, nil, unproven
			}
			key := schemaID(v.decision.Generation, Key("Controller", nativeID))
			binding := Binding{ManagementID: key, Table: "Controller", UUID: nativeID, State: "active"}
			observation, existing := observations[key]
			if existing && bindings[key] != binding || len(observation.bridges) >= 32 {
				return nil, nil, unproven
			}
			if !existing {
				observation = projectControllerObservation(row, configuration)
			}
			observation.bridges = append(observation.bridges, apitypes.Ref{Kind: "bridge", ID: bound.ManagementID})
			observations[key] = observation
			bindings[key] = binding
		}
	}
	for key, observation := range observations {
		slices.SortFunc(observation.bridges, func(a, b apitypes.Ref) int { return strings.Compare(a.ID, b.ID) })
		// The daemon writes connection and role into the shared OVSDB row.
		// Multiple Bridges make the origin of that runtime report ambiguous.
		if len(observation.bridges) > 1 {
			observation.connection, observation.role = "unknown", "unknown"
			observations[key] = observation
		}
	}
	return bindings, observations, nil
}

func controllerUUIDSet(raw any) ([]string, bool) {
	found := refs(raw)
	switch v := raw.(type) {
	case string:
	case []any:
		if len(found) != len(v) {
			return nil, false
		}
	default:
		return nil, false
	}
	seen := make(map[string]bool, len(found))
	for _, id := range found {
		if !apitypes.UUID(id) || seen[id] {
			return nil, false
		}
		seen[id] = true
	}
	return found, true
}

func projectControllerObservation(row Row, configuration bool) controllerObservation {
	o := controllerObservation{endpoint: "unknown", connection: "unknown", role: "unknown"}
	target, _ := row.Values["target"].(string)
	if !SafeControllerTarget(target) {
		if target != "" {
			o.endpoint = "withheld"
		}
		return o
	}
	o.endpoint = "withheld"
	if configuration {
		o.target, o.endpoint = target, "reported"
	}
	if connected, observed := row.Values["is_connected"].(bool); observed {
		if !connected {
			o.connection = "disconnected"
			return o
		}
		o.connection = "connected"
		switch textValue(row.Values["role"]) {
		case "master":
			o.role = "primary"
		case "slave":
			o.role = "secondary"
		case "other":
			o.role = "equal"
		}
	}
	return o
}

// SafeControllerTarget accepts the subset of active TCP and SSL targets this
// observation may retain. It treats targets as data and performs no I/O.
func SafeControllerTarget(target string) bool {
	protocol, address, ok := strings.Cut(target, ":")
	if !ok || (protocol != "tcp" && protocol != "ssl") || len(address) == 0 || len(address) > 254 {
		return false
	}
	host, port, err := net.SplitHostPort(address)
	if err == nil {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 || strconv.FormatUint(number, 10) != port {
			return false
		}
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")
		if host != address && address != "["+host+"]" {
			return false
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == "" && (!ip.Is6() || strings.HasPrefix(address, "["))
	}
	if host == "" || strings.ContainsAny(address, "[]") {
		return false
	}
	for _, c := range host {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '-') {
			return false
		}
	}
	return true
}
