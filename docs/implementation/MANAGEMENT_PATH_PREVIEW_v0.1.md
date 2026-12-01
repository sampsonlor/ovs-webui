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

The preview leaves dependencies marked `unselected-dependencies`. The
interface incarnation, OVS binding, competing paths and configuration owner
need independent proof before an address can be moved. Continue to use the
ordinary topology guard for attaching an unused system interface and keep
existing management IP and routes in place during this inspection.

The kernel evidence follows the [Linux rtnetlink wire definitions](https://github.com/torvalds/linux/blob/v6.8/include/uapi/linux/rtnetlink.h) and [routing rule wire definitions](https://github.com/torvalds/linux/blob/v6.8/include/uapi/linux/fib_rules.h).
