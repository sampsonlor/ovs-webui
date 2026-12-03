# Isolated RSTP Port recovery probe

This separate proof uses the reviewed OVS 3.3.9 Port diagnostic expansion with patch SHA-256 `a18bca7193e68bff1a3ea62595b14a5b9e4223e5f41722812a828dcde24dac00`. Use the matching build and manifest from the isolated ASan/UBSan qualification build. The existing strict suite and its result remain independent.

In the private fixture, the probe adds one IPv4 documentation-range address to an existing veth, with link scope and no prefix route. OVS 3.3.9's Linux provider handles the address multicast and advances the device sequence. The Bridge notifier subscribes to the link multicast group. The kernel acknowledgement proves the address operation. The probe waits for one stronger predicate, the original Bridge fence plus a strict Port refusal with the exact `CAPTURE_NETDEV_SEQ_CHANGED` diagnostic. It holds if the Bridge fence moves first, the kernel identity changes, or the observed refusal has a different cause.

The probe verifies the old reply is rejected as a replay under the fresh nonce. In this unchanged-Bridge phase the stale reply's original nonce remains a historical answer. The reviewed fixture sync performs an atomic next_cfg wait and increments it exactly once, then waits for cur_cfg. The probe verifies an advanced Bridge configuration epoch and unchanged graph digest and authority. It independently confirms both kernel/OVSDB identities and installed costs before and after sync, then requires a fresh strict target proof, a different target incarnation, the same sibling incarnation, and rejection of both old source proofs under the fresh fence.

Run only in a disposable native amd64 or arm64 Linux VM with kernel Open vSwitch and the reviewed build prerequisites. The program requires an outer network namespace and creates its own private inner fixture. A successful report is evidence of explicit read-only recovery in this fixture. Ordinary reads must still reject a stale capture.

```sh
sudo -- env ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=halt_on_error=1 \
  unshare --net -- python3 -I -B tests/ovs_witness/rstp_port_recovery_native.py \
    --disposable-vm --repo "$repo" --source "$patched_source" \
    --build "$sanitized_build" --manifest "$manifest" --manifest-sha256 "$manifest_sha256" \
    --decoder "$legacy_decoder" --build-commit "$exact_build_commit" --report "$recovery_report"
```
