# Isolated OVS kernel vport lifetime probe

This probe adds a synthetic Linux datapath and a down veth in a newly created anonymous network namespace. It opens two Generic Netlink request sockets and a kernel vport multicast subscriber. Its only target is a fixed private `system` port with a fixed ODP number. The separate device descriptor has protocol zero and is never used for transmit or receive. The isolated datapath has no packet upcalls.

The fresh attach holds a Linux device descriptor across a real `VPORT_NEW` echo and acknowledgement. It checks the echo's local namespace, device ifindex, name, type and datapath vport number. It requires the matching subscribed event, including the local request socket ID and sequence number, followed by a fresh kernel query. The held descriptor stays with that particular proof. [Linux vport creation and query](https://github.com/torvalds/linux/blob/v7.0/net/openvswitch/datapath.c#L2143-L2360) · [Linux device lifetime invalidation](https://github.com/torvalds/linux/blob/v6.8/net/packet/af_packet.c#L3926-L3967)

The second socket removes and recreates the same vport on the still-live Linux device with the same ODP number. The old device descriptor must remain bound, and an independent query must return the same public vport fields. The old vport proof must still be rejected after the delete/create events. Fresh owner-controlled attachment can establish a new proof. The probe then deletes and recreates the Linux device at the same ifindex and confirms that the old descriptor stays detached, and that only a new descriptor plus a new attachment can produce a current proof. [OVS vport UAPI](https://github.com/openvswitch/ovs/blob/1a3fefbcd0b0f70ced621b92e286fef3dffaac09/include/linux/openvswitch.h)

The final fixture case destroys the private datapath through its independent request socket and validates the exact datapath DEL echo and notification. That teardown removes contained vports. The fresh device descriptor must remain live while the monitor invalidates the original attachment. [Linux datapath destruction and notification](https://github.com/torvalds/linux/blob/v7.0/net/openvswitch/datapath.c#L1917-L1978)

Run on each native architecture in a disposable Linux VM with root, Python 3.12+, iproute2, veth support and a preloaded kernel Open vSwitch module. The probe refuses a missing module before contacting its Generic Netlink family. It issues no commands in the original namespace and creates no named namespace. All links, datapath state and sockets are private to the process's network namespace. Process exit releases them.

```sh
sudo -- python3 -I -B tests/ovs_witness/ovs_vport_lifetime_probe.py \
  --disposable-vm --report "$fresh_report_path"
```

This exercises a sole-author private experiment with explicit controlled mutations. Linux serializes individual vport requests. This test does not acquire a cross-request exclusive netlink lock, and the public vport reply has no lifetime generation. The probe invalidates its locally held proof on the relevant observed event and holds on missing, lost, ambiguous or unmatched evidence. An untrusted concurrent operator, a restarted/adopting provider or an arbitrary lost event interval remains outside the proof. Product integration still needs exact ownership transfer at a real fresh OVS attach and a continuously attributable vport notification stream paired with the current RSTP engine and source fence. A successful report only qualifies these private kernel observations.
