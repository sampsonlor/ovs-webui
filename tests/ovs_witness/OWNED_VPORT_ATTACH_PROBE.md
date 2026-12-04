# Isolated OVS 3.3.9 daemon-owned vport attachment

The optional Linux build switch `--enable-ovs-webui-owned-vport-diagnostics` requires the existing Port diagnostics. It defaults to off and produces only fixed log identifiers. It preserves the active RSTP and manager guards. It does not add a command, product flag or permission.

The patched kernel datapath provider observes an already requested local `OVS_VPORT_TYPE_NETDEV` attachment. It opens and checks a protocol-zero device descriptor before the daemon sends its own `OVS_VPORT_CMD_NEW`. After the real native port and normal channel setup succeed, the diagnostic checks the direct transaction reply for the exact name, type, kernel datapath and actual device ifindex, checks the returned ODP port, and verifies the original descriptor still binds the same Linux device. The descriptor has close-on-exec and is closed before returning. No frames are received or transmitted. The existing-vport branch explicitly records adoption without a creation receipt. [OVS 3.3.9 kernel attach](https://github.com/openvswitch/ovs/blob/1a3fefbcd0b0f70ced621b92e286fef3dffaac09/lib/dpif-netlink.c#L976) · [OVS 3.3.9 adoption branch](https://github.com/openvswitch/ovs/blob/1a3fefbcd0b0f70ced621b92e286fef3dffaac09/ofproto/ofproto-dpif.c)

The independent probe attests the private daemon's root peer identity and executable. It requires one direct fresh receipt and a separate kernel read of the created vport. It kills only that private daemon, verifies the same vport still exists with the daemon absent, and restarts a new daemon against the same private database and kernel datapath. It requires both preserved kernel/OVSDB identity and one actual existing-vport branch decision with no fresh receipt. A recreated or non-adopted vport fails this test.

Use the matched isolated ASan/UBSan build, source and build manifest. The private qualification workflow enables `--enable-ovs-webui-owned-vport-diagnostics` in its sanitizer build and records that option in the manifest. The nested C patch SHA-256 is `5d70da6ec3eb0d2368ecc83922b6a032af7979d4e81b69249fb72a28d5eb89fb`.

```sh
sudo -- env ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=halt_on_error=1 \
  unshare --net -- python3 -I -B tests/ovs_witness/owned_vport_attach_probe.py \
    --disposable-vm --repo "$repo" --source "$patched_source" \
    --build "$sanitized_build" --decoder "$legacy_decoder" \
    --manifest "$manifest" --manifest-sha256 "$manifest_sha256" \
    --build-commit "$exact_build_commit" --report "$fresh_report"
```

The scope is the daemon-owned creation transaction. It does not establish an enduring RSTP Port lifecycle handle. Long-lived adoption, one-owner handoff to the native ofport, continuity across vport notifications, notifier loss and protection against same-device vport replacement remain separate requirements before using a retained descriptor in RSTP admission.
