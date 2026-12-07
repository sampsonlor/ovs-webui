# Isolated OVS 3.3.9 daemon-owned vport attachment

The optional Linux build switch `--enable-ovs-webui-owned-vport-diagnostics` requires the existing Port diagnostics. It defaults to off and produces only fixed log identifiers. It preserves the active RSTP and manager guards. It does not add a command, product flag or permission.

The patched kernel datapath provider observes an already requested local `OVS_VPORT_TYPE_NETDEV` attachment. It opens and checks a protocol-zero device descriptor before the daemon sends its own `OVS_VPORT_CMD_NEW`. After the real native port and normal channel setup succeed, the diagnostic checks the direct transaction reply for the exact name, type, kernel datapath and actual device ifindex, checks the returned ODP port, and verifies the original descriptor still binds the same Linux device. The descriptor has close-on-exec and is closed before returning. No frames are received or transmitted. The existing-vport branch explicitly records adoption without a creation receipt. [OVS 3.3.9 kernel attach](https://github.com/openvswitch/ovs/blob/1a3fefbcd0b0f70ced621b92e286fef3dffaac09/lib/dpif-netlink.c#L976) · [OVS 3.3.9 adoption branch](https://github.com/openvswitch/ovs/blob/1a3fefbcd0b0f70ced621b92e286fef3dffaac09/ofproto/ofproto-dpif.c)

The independent probe attests the private daemon's root peer identity and executable. It requires one direct fresh receipt and a separate kernel read of the created vport. It kills only that private daemon, verifies the same vport still exists with the daemon absent, and restarts a new daemon against the same private database and kernel datapath. It requires both preserved kernel/OVSDB identity and one actual existing-vport branch decision with no fresh receipt. A recreated or non-adopted vport fails this test.

Before the private fixture asks for the attach, a separate observer binds a second zero-protocol descriptor and subscribes to both vport and datapath notifications in the attested daemon's network namespace. The fixture permits one mutator, observes one matching vport NEW, and checks the exact tuple and descriptor after each controlled address add and remove. The kernel attachment can survive a daemon exit. The fixture retires the proof issued during that daemon's lifetime and requires a separate adoption result after restart.

Use the matched isolated ASan/UBSan build, source and build manifest. The private qualification workflow enables `--enable-ovs-webui-owned-vport-diagnostics` in its sanitizer build and records that option in the manifest. The nested C patch SHA-256 is `e57e60ff6b8c8a7c242f2132881d83b8facb7b722b221461ce0128a0c9bf6a17`.

```sh
sudo -- env ASAN_OPTIONS=detect_leaks=0:abort_on_error=1 UBSAN_OPTIONS=halt_on_error=1 \
  unshare --net -- python3 -I -B tests/ovs_witness/owned_vport_attach_probe.py \
    --disposable-vm --repo "$repo" --source "$patched_source" \
    --build "$sanitized_build" --decoder "$legacy_decoder" \
    --manifest "$manifest" --manifest-sha256 "$manifest_sha256" \
    --build-commit "$exact_build_commit" --report "$fresh_report"
```

The test covers serialized actions in the private fixture. The Linux kernel publishes explicit vport NEW and DEL notifications after releasing its OVS lock. A concurrent mutation can become visible to a vport GET before its notification arrives. Production admission requires a kernel-side generation or a mutation boundary that establishes ordering, plus a one-owner handoff to the exact ofport and RSTP engine. [Linux VPORT_NEW](https://github.com/torvalds/linux/blob/v7.0/net/openvswitch/datapath.c#L2342-L2365) · [Linux VPORT_DEL and GET](https://github.com/torvalds/linux/blob/v7.0/net/openvswitch/datapath.c#L2450-L2504)
