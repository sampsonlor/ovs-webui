# Native Noble stock candidate installation witness

This fixture boots a separate disposable overlay of the same signed Ubuntu 24.04 image as the native read-only APT and two-boot rehearsal. It verifies the isolated GitHub-hosted runner, architecture, guest marker, machine, boot and overlay identity. The caller provides the existing signed input and runtime-library directories. The guest obtains the exact inputs through the verified read-only QEMU block device.

The native APT simulation runs again before install. Its normalized action digest must match the reviewed result for the guest architecture. The installer compares the live dpkg file byte-for-byte and checks its identity immediately before invoking dpkg. It uses the simulation's Inst order and the seven exact, digest-verified local DEB paths. dpkg comes from the installed guest and runs with no network namespace connectivity. This yields an installed candidate baseline for a later stock APT transaction witness.

## Guest service evidence

The signed openvswitch-switch postinst calls `invoke-rc.d` and `deb-systemd-invoke`. It may enable units with `deb-systemd-helper`. The fixture refuses existing site policy, OVS files, vendor service state, unit masks and known enablement links. It adds a temporary guest policy returning 101 and keeps the four OVS units runtime-masked from before dpkg until disposal. It checks actual masked/inactive status and reports the recognized enablement links the maintainer script produced. The fixture verifies the packaged `/etc/openvswitch/conf.db` link and checks for absence of the native service DB socket through the end of the witness.

The resulting dpkg delta must be the exact seven new installed records. The existing inventory must retain every package identity, version and state. `dpkg-query` and `dpkg --audit` independently confirm the live result.

The fixture verifies hashes and dpkg ownership for the native binaries, OVSDB schema and compiled Python extension. It starts the installed daemons in the private network namespace with an isolated dummy bridge and root-private database, checks the live schema and OVSDB marker, and binds socket peers to each signed installed process. The existing accepted read-only and two-boot paths keep their current behavior.

## CI invocation

Same-repository pull requests that trigger the Noble rehearsal run the separate candidate overlay after preparing the signed inputs. Manual runs request the installation witness explicitly with `validate_stock_candidate_install`. Both paths use the same archived inputs and manifest SHA-256 on the corresponding GitHub-hosted architecture.

```bash
OVS_WEBUI_CI_NOBLE_STOCK_INSTALL=1 \
  python3 -B tests/packaging/noble_stock_candidate_install.py run \
  --arch "$FIXTURE_ARCH" --inputs "$work/signed" --libraries "$work/libraries" \
  --manifest-sha256 "$input_sha" > "$report/stock-candidate-install.json"
```

The installer reports the raw before/after dpkg hashes, reviewed simulation, input lineage, boot/overlay, exact installed tuple, service policy and installed native runtime. Require the result for both native architectures before using the resulting qualification to design the stock APT upgrade or rollback. Each job discards its overlay on success or failure.
