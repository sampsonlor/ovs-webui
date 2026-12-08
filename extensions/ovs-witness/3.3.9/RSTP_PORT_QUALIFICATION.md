# OVS 3.3.9 RSTP Port read-only qualification

The OVS 3.3.9 experimental Port witness reads the locally installed RSTP path cost from one participating `system` Interface. It verifies the existing Bridge and IDL identity before and after the Port read. The Port evidence ties the OVSDB Port and Interface UUIDs to the native ofport, Linux ifindex, device change sequence and RSTP runtime incarnation. The response carries scalar values and UUIDs. Rejected responses carry a reason and omit the Port values.

The patch adds a separate build-time switch, `--enable-ovs-webui-stp-port-witness`. The switch defaults to off and requires the existing Bridge witness switch. The original Bridge protocol remains available in the Bridge-enabled controls. Port witness v1 retains its cost-only reply. Port witness v2 also reports explicit configured and locally installed RSTP priority and administrative edge. The daemon reads all three fields under the same RSTP mutex and withholds v2 evidence when the raw inputs are unqualified or the captured and current values disagree. The private fixture corroborates priority through the upstream RSTP view and independently reads the exact configured priority and admin-edge values in OVSDB. The witness verifies the installed administrative flag. Operational edge state, Manager admission, Port writes, other attributes and other OVS releases remain outside this qualification.

## Run the hosted qualification

For pre-merge qualification, open a ready-for-review pull request to `main` from a same-repository branch starting with `codex/rstp-port-witness-`. A change to one of the workflow's explicitly listed Port prototype paths triggers the two architecture jobs at the PR head. Once the workflow is on the default branch, **OVS 3.3.9 RSTP Port read-only qualification** can also be dispatched manually with `qualify` selected.

Each job uses a native Ubuntu 24.04 GitHub-hosted VM. It checks out the selected revision, downloads the pinned OVS 3.3.9 archive and official schema, checks the existing Bridge input-column registry, then validates the source and digests before applying the Port patch. Source and runtime evidence is scoped to the Bridge witness baseline and this Port delta.

| Build | Checks |
| --- | --- |
| Existing Bridge witness | Existing protocol and native cost differential, ignored invalid cost, participation changes, same-name replacement and absence of the Port command. |
| Patched with both switches off | Neither witness command is registered. |
| Patched with Bridge witness enabled | The original Bridge command reports a verified native RSTP sample. The Port command remains unregistered. |
| Patched with both switches enabled | Attested local cost, exact Bridge and Port identity, unchanged sibling cost and incarnation, restored cost, denied invalid cost, denied nonparticipation, changed incarnation after re-enablement, and denial of stale or wrong identities. |
| Patched with both switches and sanitizers enabled | The same native checks under ASan and UBSan. |

The baseline and enabled candidate also run upstream RSTP tests. Each native probe uses an outer network namespace and the existing private namespace, OVSDB, daemon sockets and synthetic veth devices. The compatibility probe checks the existing Go decoder and reconstructs the Bridge digest from independent OVSDB reads. The Port probe compares the new command to that fence and the independent native lab oracle for local cost. The lab-only `rstp/show` table supplies a differential observation for short, known fixture names.

The per-architecture artifact contains source and executable hashes, build variants, case identifiers, synthetic path costs and the fixed stage at failure or completion. Raw sockets, process logs, workspace paths and runtime UUIDs stay in the ephemeral runner. The qualification writes no production build manifest or product capability. A successful workflow establishes this read-only evidence for the tested revision and architecture.

Only the isolated sanitizer build enables the fixed-code Port binding diagnostics. A failed Port read still returns the original withheld response. The fixture may retain an allow-listed code and a synthetic target or sibling label from that read.

For a stale captured sequence, the sanitizer build records the Linux provider's
last eight sequence changes. The report can identify IPv4 or IPv6 address
notifications, link notifications, notifier overflow, MII carrier changes or
a state refresh by `RTM_GETLINK`. It records mixed sources if the observed
interval contains more than one category. A missing entry, expired history or
a sequence that advances during classification produces `UNATTRIBUTED`. Raw
interface names, addresses and counters are excluded. This diagnostic does
not change the strict decision or establish device ownership.

The same build qualifies ownership at the daemon's own kernel attach. The
fixture retains the original Linux descriptor through a fresh request and
matched kernel reply. It then restarts the private daemon while the same
kernel vport survives and expects a separate adoption result.
[Daemon attach and adoption probe](../../../tests/ovs_witness/OWNED_VPORT_ATTACH_PROBE.md)

The independent kernel probe covers vport recreation on the same Linux
device and device recreation at the same ifindex. A retained product proof
needs both lifetimes, paired with the exact Port and RSTP engine instance.
The required evidence starts at the daemon's confirmed fresh attachment
and expires on removal, ambiguity or a notification gap. Adoption keeps
the attachment unproven. The existing strict qualification continues to
govern the read-only Port witness.
[Kernel vport lifetime probe](../../../tests/ovs_witness/OVS_VPORT_LIFETIME_PROBE.md)
