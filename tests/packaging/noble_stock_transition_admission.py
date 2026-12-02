"""Admission checks for native stock Noble package state and scoped resolver actions."""

from dataclasses import dataclass
import hashlib
import json
import re
import uuid

from noble_apt_candidate import OVS, SHA, SNAPSHOT, STOCK_PINS, extra_rows
from noble_ovs_transition_inputs import SLOTS
from noble_stock_candidate_install import inventory


UNITS = frozenset(("openvswitch-switch.service", "ovs-record-hostname.service", "ovs-vswitchd.service", "ovsdb-server.service"))
ROUTE = {"upgrade": ("prior", "candidate"), "rollback": ("candidate", "prior")}
PLAN_SCOPE = "isolated-native-noble-stock-apt-transition-plan"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def canonical(document):
    return json.dumps(document, sort_keys=True, separators=(",", ":")).encode("ascii")


def uuid_string(value):
    try:
        parsed = uuid.UUID(value)
        return bool(parsed.int) and str(parsed) == value
    except (ValueError, AttributeError, TypeError):
        return False


def settled(inventory, arch, role):
    require(arch in SLOTS and role in ("prior", "candidate"), "unsupported stock version role")
    release = SLOTS[arch][role][1]
    fixed = {(name, arch): release for name in OVS}
    fixed.update({(name, row["architecture"]): row["version"] for name, row in extra_rows(arch).items()})
    require(all(name not in OVS or native == arch for name, native in inventory), "foreign OVS package row")
    require(all(inventory.get(key) == ("install ok installed", version) for key, version in fixed.items()),
            "signed OVS tuple or fixed installed dependencies differ")


def admitted_actions(*, identity, direction, status, plan, expected_actions_sha256):
    """Verify normalized output of the closed native APT simulator against its bound source state."""
    identity.verified()
    arch = identity.architecture
    require(direction in ROUTE, "unsupported stock transition")
    source, destination = ROUTE[direction]
    settled(inventory(status, arch), arch, source)
    require(plan["scope"] == PLAN_SCOPE and plan["architecture"] == arch and plan["direction"] == direction and
            plan["boot_id"] == identity.boot_id and plan["overlay_sha256"] == identity.overlay_sha256 and
            plan["snapshot"] == SNAPSHOT and
            plan["dpkg_status_sha256"] == digest(status) and plan["stock_receipt_sha256"] == STOCK_PINS[arch],
            "APT transition belongs to different signed inputs or source dpkg bytes")
    actions = plan["actions"]
    require(len(actions) == 6 and expected_actions_sha256 == plan["actions_sha256"] == digest(canonical(actions)),
            "APT actions differ from the reviewed transition")
    target_version = SLOTS[arch][destination][1]
    stage = {name: "Inst" for name in OVS}
    order = []
    for event in actions:
        name, action = event.get("package"), event.get("action")
        require(name in stage and action == stage[name] and event ==
                {"package": name, "action": action, "architecture": arch, "version": target_version},
                "APT package operation is outside exact transition tuple")
        stage[name] = "Conf" if action == "Inst" else "complete"
        if action == "Inst":
            order.append(name)
    require(set(stage.values()) == {"complete"}, "APT transition is incomplete")
    return tuple(order)


def verify_dpkg_delta(status_before, status_after, *, arch, direction):
    require(direction in ROUTE, "unsupported stock transition")
    prior, next_role = ROUTE[direction]
    before, after = inventory(status_before, arch), inventory(status_after, arch)
    settled(before, arch, prior)
    settled(after, arch, next_role)
    require(set(before) == set(after), "native dpkg installed package set changed")
    changed = {key for key, row in before.items() if row != after[key]}
    require(changed == {(name, arch) for name in OVS}, "native dpkg mutation extends outside the three OVS records")


@dataclass(frozen=True)
class GuestIdentity:
    architecture: str
    machine_id: str
    overlay_sha256: str
    boot_id: str

    def verified(self):
        require(self.architecture in SLOTS and re.fullmatch(r"[a-f0-9]{32}", self.machine_id) and
                self.machine_id != "0" * 32 and SHA.fullmatch(self.overlay_sha256) and uuid_string(self.boot_id),
                "unexpected disposable guest identity")
        return self
