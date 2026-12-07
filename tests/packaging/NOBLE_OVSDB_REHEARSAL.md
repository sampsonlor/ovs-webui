# Noble OVSDB conversion rehearsal

`Native Noble OVSDB file conversion rehearsal` runs on matching Ubuntu 24.04
amd64 and arm64 hosted runners. It starts on pull requests to `main` that
touch the rehearsal files and checks out their exact head commit. Manual
dispatch is available after the workflow exists on the default branch.

Each cell verifies the 20261126T000000Z archive's exact signed InRelease
and package indexes. It acquires `openvswitch-common` and `openvswitch-switch`
using the following reviewed paths.

| Architecture | Prior | Candidate |
| --- | --- | --- |
| amd64 | `noble-security` `3.3.0-1ubuntu3.2` | `noble-updates` `3.3.9-0ubuntu0.24.04.1` |
| arm64 | `noble` `3.3.0-1ubuntu1` | `noble-updates` `3.3.9-0ubuntu0.24.04.1` |

The two `ovsdb-tool` binaries and schemas are unpacked from those packages.
The runner also verifies and stages the exact `libunbound8` and
`libevent-2.1-7t64` dependencies in its private working directory.

The native CI invokes acquisition with `--retain-stock-apt-inputs`. This
also verifies the exact native `python3-openvswitch` package for each role
against the same signed index and reviewed byte digest. Its separate
`stock-apt-inputs.json` binds the three DEBs per role, their package-control
dependency clauses and the original two-package daemon-manifest digest.
The stock receipt scopes its claims to signed archive material. The
existing file-conversion and process handoff retain their original
two-package manifest.

Stock APT resolution needs separate prior and candidate guest states.
Before that rehearsal, provision two disposable overlays per architecture
with the already configured exact three-package tuple and an authenticated
native dependency closure. Use the authenticated Noble cloud image, guest
identity and read-only input media helpers already used below. Bind each
resolution receipt to the live dpkg status digest, role, architecture,
reviewed media and boot identity. The prior overlay supplies the forward
plan and the candidate overlay supplies the reverse plan. Retain only the
bounded resolution evidence. Qualify package dispatch, service activation,
interruption recovery and native database restoration separately.

Run this on the matching unprivileged Ubuntu 24.04 host with the Ubuntu
archive keyring, Python 3, dpkg, curl, GnuPG and APT. Set `arch` to `amd64`
or `arm64` to match the host.

```sh
work=$(mktemp -d)
python3 -B tests/packaging/noble_ovs_transition_inputs.py --arch "$arch" --output "$work/signed"
input_sha=$(sha256sum "$work/signed/manifest.json" | cut -d ' ' -f 1)
python3 -B tests/packaging/noble_ovs_conversion_rehearsal.py --arch "$arch" \
  --inputs "$work/signed" --manifest-sha256 "$input_sha"
```

The file rehearsal verifies actual 8.5.0 to 8.5.1 conversion, preserved row
identities, use of the fourth permitted flow-table prefix, and an independent
return to the exact sealed 8.5.0 bytes. The workflow retains signed input
lineage and the native result as separate JSON files in each named
architecture artifact. It uses only fresh
local files and never opens an OVS socket or starts a service.

## Two-boot daemon acceptance

The private process-handoff fixture can run before VM reboot qualification.
It uses the same signed-input output and independently pinned native runtime
libraries. Prepare the libraries before entering the empty network namespace.
The launcher opens the PID 1 network namespace handle while privileged. The
driver checks it against its own network namespace and closes the handle
before starting the daemons as the ordinary test user.

```sh
python3 -B tests/packaging/noble_ovs_daemon_rehearsal.py prepare-libraries \
  --arch "$arch" --output "$work/libraries"
sudo -- /bin/bash -euc '
  exec 3</proc/1/ns/net
  exec /usr/bin/unshare --net --setgid "$1" --setuid "$2" -- "${@:3}"
' noble-ovs "$(id -g)" "$(id -u)" \
  /usr/bin/python3 -B "$PWD/tests/packaging/noble_ovs_daemon_rehearsal.py" run \
  --arch "$arch" --inputs "$work/signed" --libraries "$work/libraries" \
  --manifest-sha256 "$input_sha" --pid1-netns-fd 3
```

The fixture launches the old database and switch daemons as foreground
children. It checks their executable bytes, PID/start identity, private
socket peers, schema, and dummy output-port counters. It repeats these
checks for the converted database and candidate daemons, then for a fresh
old database restored from the exactly sealed source bytes. The recovered
DB is hashed before restarting the old pair. All daemons and sockets are
confined to private test paths. The driver stops its children on exit and
binds their lifetime to that of the driver.

The report uses the `isolated-native-ovs-process-restart-handoff` scope and
marks guest reboot as unobserved. Run the independent VM qualification on the
matching unprivileged Noble host from the same prepared input directory.
The runner requires the matching QEMU executable, qemu-img, cloud-localds,
genisoimage, OpenSSH, and the same archive tools as the file rehearsal.

```sh
python3 -B tests/packaging/noble_ovs_boot_rehearsal.py run --arch "$arch" \
  --inputs "$work/signed" --libraries "$work/libraries" \
  --manifest-sha256 "$input_sha"
```

The driver authenticates the same pinned Noble cloud image used for package
qualification. One QEMU process owns a fresh overlay with restricted networking
and pinned SSH host keys. Signed OVS packages, libraries, and fixture code are
attached through a read-only block device. The stock guest does not install
the OVS packages or register the private daemons as services.

1. On the first boot, start only the private dummy OVS pair and record the
   boot identity, executable hashes, original schema, row UUIDs and
   ingress-to-egress forwarding. Stop only that pair, seal its actual OVSDB
   bytes and digest, and convert an independent copy. Start the target pair
   from the candidate runtime on the converted database. Recheck the
   schema, identities and forwarding while the candidate is live.
2. Stop the candidate, seal its resulting DB digest and publish the durable
   rollback intent. The first host-verified SSH session returns the intent
   hash before requesting a guest reboot. A new host-verified session checks
   the unchanged machine and overlay plus an independently read new boot ID.
   The guest rechecks the intent hash, candidate DB digest and sealed prior
   bytes before creating the recovered DB. It verifies the recovered bytes
   before starting the old pair and rechecks its live identities, schema,
   row UUIDs and forwarding after launch.

The VM report uses `isolated-noble-ovs-two-boot-rollback`. The independent
file and process tests keep their existing scopes. This fixture qualifies
the exact staged native daemons on a dummy datapath inside the guest. It
does not qualify a package-managed production service upgrade or any
management-path change. Portable tests check orchestration and rejection
paths. Both native guest boots on each architecture remain a separate gate.

The dual-architecture PR workflow retains the signed input manifest, native
file conversion, process handoff, and two-boot rollback reports for each
architecture. The process and guest reports carry separate observed scopes.

## Native stock APT setup simulation

The workflow runs the candidate setup preflight during the first authenticated boot of the disposable Noble overlay. It runs before either signed daemon is staged. The existing boot guard checks the stock image, job and architecture, and verifies the nonce, machine ID and boot ID. The exact package inputs enter over the existing verified read-only QEMU block device.

Each setup simulation uses the three signed native OVS candidate DEBs and four reviewed Ubuntu dependencies. The pinned archives are `libevent-2.1-7t64` `2.1.12-stable-9ubuntu2.2`, `libunbound8` `1.19.2-1ubuntu3.12`, `libxdp1` `1.4.2-1ubuntu4`, and architecture-independent `python3-sortedcontainers` `2.4.0-2`. These pins come from the signed noble and noble-updates main indexes for the frozen `20261126T000000Z` snapshot. The stock OVS receipt is paired with the signed daemon-input manifest. [Ubuntu snapshot](https://snapshot.ubuntu.com/ubuntu/20261126T000000Z/)

A private guest mount exposes just the stock receipt and seven verified data files read-only. APT runs with an unprivileged UID in a private network namespace, with a temporary cache, empty sources and preferences, and a copy of the live dpkg status. Admission requires a settled native inventory with all seven package names absent. The plan must contain exactly one local archive install and configuration for each reviewed version. The raw live dpkg bytes, file identity, boot ID and mounted file identities are checked again after the simulation.

The workflow publishes `candidate-apt-setup.json` with the exact plan, archive hashes, boot, input-medium and dpkg status digests. The existing two-boot artifact records the later daemon rehearsal. The candidate setup witness covers the APT resolver simulation only.

### Ubuntu Snapshot transport

A failed Snapshot transfer identifies the architecture, role, pocket, and resource. When the already
authenticated InRelease advertises Acquire-By-Hash, a failed Packages.xz transfer gets one attempt at the
same timestamp, pocket and architecture under the by-hash/SHA256 path derived from the signed index hash.
That attempt has a 60-second process deadline. The same signed compressed and clear index checks apply.
If the snapshot cannot transfer a DEB, the runner tries the same filename through the Ubuntu archive pool
for the matching architecture, followed by Ubuntu's primary Launchpad archive. Each alternate transfer has a
60-second process deadline. The bytes must match the size and SHA-256 in the authenticated snapshot index.
The reviewed snapshot is the primary InRelease source. A transport failure for the base `noble` release can
use the matching Canonical archive. Both copies must match the pinned InRelease digest and signer. The
`noble-updates` and `noble-security` releases still come from the fixed snapshot. Any digest or signature
failure stops the acquisition.
