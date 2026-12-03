# Inspect a proposed Linux management path

From the local host console, identify the source interface carrying the
management IP and the intended OVS internal interface. Review both Linux
names and current interface indices. The command below uses synthetic
example names and indices.

```sh
sudo /usr/libexec/ovs-mgrd --inspect-management-path 'ens3:2,br-mgmt:7'
```

The command returns a scoped JSON preview. Each interface record includes its
own observation time, current Linux network namespace, boot, bounded address
and route list, and completeness indicators. Linux names and indices select
the exact interfaces to inspect at that moment. Declined or unrecognized
rows make the corresponding completeness indicator false. A route marked
`GeneratedFrom` was matched to one observed address using the supported
kernel route shape. Treat the result as a dependency to review.

`routing_policy` reports `default-only` for two consistent observations of
the stock IPv4 and IPv6 rules, `additional-or-altered-rules` for a different
rule set, and `unknown` when the rules could not be read consistently. A
change in the proof while reading returns an unavailable observation.
Treat either unavailable endpoint as a sign to repeat the inspection after
checking live interface identities. Exit status 2 means the input or privilege
check failed. Exit status 1 means an endpoint or report was unavailable.

The standalone report's `link_continuity` field is scoped to these two
snapshots. `verified-for-snapshot` means the kernel notification subscription
was active before both reads and its bounded queue showed no change for either
link through the final check. `changed` withholds both snapshots when a selected
interface changed. An unavailable subscription leaves continuity `unknown`.
Any reported notification loss or incomplete queue read invalidates both
snapshots. A reusable link epoch requires an independently maintained identity witness.

The `address_route_continuity` field checks for address, route and policy-rule
notifications during both endpoint reads. A change anywhere in the namespace
can affect either endpoint, so a detected change withholds the pair. An
unavailable subscription reports `unknown`. A dropped or incomplete
notification also invalidates the pair. `verified-for-snapshot` covers this
observation interval only.

The preview leaves dependencies marked `unselected-dependencies`. The
interface incarnation, OVS binding, competing paths and configuration owner
need independent proof before an address can be moved. Continue to use the
ordinary topology guard for attaching an unused system interface and keep
existing management IP and routes in place during this inspection.

The kernel evidence follows the [Linux rtnetlink wire definitions](https://github.com/torvalds/linux/blob/v6.8/include/uapi/linux/rtnetlink.h) and [routing rule wire definitions](https://github.com/torvalds/linux/blob/v6.8/include/uapi/linux/fib_rules.h).

## Manager status for one approved interface

The read-only `GET /api/v1/management-network` requires `state.read` and
`inventory.read`. The host administrator can approve one exact Interface at
Manager startup. With the packaged systemd service, set
`MANAGEMENT_NETWORK_OBSERVE_INTERFACE` in the root-owned
`/etc/ovs-webui/runtime.env` and restart `ovs-mgrd.service` during a reviewed
maintenance window. For a direct launch, pass
`--observe-management-network-interface`. Both take the Interface management
ID, native OVS UUID and current instance generation, in that order, separated
by commas. An empty value reports an unconfigured scope.

The status reports an Interface reference only when the approved tuple matches
one unambiguous, fresh OVS Interface. It reports the Linux device association
and its own timestamp when the existing pinned-sysfs sample still matches the
same local association. A changed generation, lost link evidence or expired
sample clears the affected result. The HTTP read never starts a Linux probe
or accepts a requested interface, endpoint or host path.

Treat the management path as unbound until there is a separately verified link
incarnation within the same Linux boot and namespace. The status read omits
addresses, routes and Linux identifiers. A matched device sample does not
provide address ownership, route ownership, reachability or migration
authority. The manual console preview remains separately available.
