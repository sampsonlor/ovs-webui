# Isolated RSTP Port recovery probe

This separate proof uses the reviewed OVS 3.3.9 Port diagnostic expansion with patch SHA-256 `e57e60ff6b8c8a7c242f2132881d83b8facb7b722b221461ce0128a0c9bf6a17`. Use the matching build and manifest from the isolated ASan/UBSan qualification build.

Each private run adds one documentation-range IPv4 or IPv6 address to a veth with no prefix route. Fixture links suppress automatic IPv6 link-local address generation before being brought up. The IPv6 case adds its address with duplicate-address detection disabled to isolate the explicit address notification. The OVS 3.3.9 Linux provider handles the address multicast and advances the device sequence. The probe waits for the original Bridge fence and a strict Port refusal with the exact `CAPTURE_NETDEV_SEQ_CHANGED` diagnostic and `RTNL_IPV4_ADDRESS` or `RTNL_IPV6_ADDRESS` source. A changed Bridge fence, changed kernel identity, or different or unattributed refusal fails the case.

The probe verifies the old reply is rejected as a replay under the fresh nonce. In this unchanged-Bridge phase the stale reply's original nonce remains a historical answer. The reviewed fixture sync performs an atomic next_cfg wait and increments it exactly once, then waits for cur_cfg. The probe verifies an advanced Bridge configuration epoch and unchanged graph digest and authority. It independently confirms both kernel/OVSDB identities and installed costs before and after sync, then requires a fresh strict target proof, a different target incarnation, the same sibling incarnation, and rejection of both old source proofs under the fresh fence.

Run only in a disposable native amd64 or arm64 Linux VM with kernel Open vSwitch and the reviewed build prerequisites. The program requires an outer network namespace and creates its own private inner fixture. A successful report is evidence of explicit read-only recovery in this fixture. Ordinary reads must still reject a stale capture.

```sh
sudo -- env ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=halt_on_error=1 \
  unshare --net -- python3 -I -B tests/ovs_witness/rstp_port_recovery_native.py \
    --disposable-vm --family ipv4 --repo "$repo" --source "$patched_source" \
    --build "$sanitized_build" --manifest "$manifest" --manifest-sha256 "$manifest_sha256" \
    --decoder "$legacy_decoder" --build-commit "$exact_build_commit" --report "$recovery_report"
```

Run again with `--family ipv6` and a separate report path to exercise the explicit IPv6 change.
