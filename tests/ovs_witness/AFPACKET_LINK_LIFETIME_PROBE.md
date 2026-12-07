# Linux AF_PACKET device lifetime probe

The probe tests a possible kernel lifetime witness for the #43 RSTP Port investigation. It uses only a protocol-zero `SOCK_DGRAM` packet socket created and bound once per device. It calls `getsockname` for the numerical binding and never sends or receives frames. Linux v6.8 keeps protocol-zero sockets on the namespace's packet-socket list and clears an existing device binding on `NETDEV_UNREGISTER`. The original descriptor should therefore remain detached if its former ifindex is reused. [Linux packet socket implementation](https://github.com/torvalds/linux/blob/v6.8/net/packet/af_packet.c#L3926-L3967)

Run in a disposable native amd64 or arm64 Linux VM with root, Python 3.12+, iproute2 and util-linux. The probe unshares a fresh anonymous network namespace before any networking, creates a second anonymous namespace held by a child process and creates only an administratively down synthetic veth pair. It passes the verified destination namespace descriptor to the move and read operations. Device removal when the private namespaces close cleans up fixture state.

```sh
sudo -- python3 -I -B tests/ovs_witness/afpacket_link_lifetime_probe.py \
  --disposable-vm --report "$fresh_report_path"
```

The run verifies an address add/delete while the original binding stays valid, invalidation on deletion, continued invalidation while a second device has the same name and exact requested ifindex, and invalidation of the second binding when its device moves into the other private namespace. Conversion of unsupported recreation, namespace moves or partial assertions to a passing result is forbidden. The JSON contains the tested kernel release, architecture, fixed check names and a result.

A pass establishes behavior on the observed kernel in this fixture. RSTP admission still requires verifying that the descriptor was bound to the exact intended device during setter capture, survives harmless notifications without rebinding, fails closed on setup or permission errors, and remains valid around the same native engine, Bridge and IDL checks. Concurrent initial bind/removal, rename, repeated same-index ABA, namespace handoff, actual daemon lifecycle and the supported kernel range need separate qualification. The probe does not open a production capability.
