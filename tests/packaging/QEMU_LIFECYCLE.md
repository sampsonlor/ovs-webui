# Local QEMU package qualification

Run one acceptance cell at a time from an unprivileged Linux account with
the matching QEMU system executable, `qemu-img`, `cloud-localds`, `genisoimage`, `ssh` and
`ssh-keygen` already installed. Use a QEMU build with user networking and
seccomp sandbox support. TCG supports either guest architecture from
the same host. The launcher uses a private temporary directory, a disposable
disk overlay and an SSH listener restricted to the host loopback interface.
QEMU user networking disables guest egress. Fresh SSH client and host keys
are scoped to the guest boot and passed through a local NoCloud seed. QEMU
and the temporary workspace are torn down after the run. [QEMU networking](https://www.qemu.org/docs/master/system/invocation.html) · [NoCloud seed](https://docs.cloud-init.io/en/24.2/reference/datasources/nocloud.html)

## Required qualified inputs

- A locally prepared bootable raw system image for the exact distro release
  and architecture. Verify the distro image source and the prepared fixture
  independently, then pin the prepared image's SHA-256. The launcher verifies
  the bytes it uses. It does not download images or authenticate their
  upstream provenance. Provision the required tools and distro OVS package
  through a separately reviewed offline image build before sealing the image,
  or use the optional Ubuntu or Debian fixture below.
- The system image boots systemd normally and reprovisions its machine ID on
  the first boot. It has working DHCP via a virtio NIC, cloud-init NoCloud and
  OpenSSH ready for the seed's ephemeral root public key with password login
  disabled. Start SSH after cloud-init has installed the seeded host key.
  Remove preexisting SSH credentials and cloud-init instance state before
  sealing the base. Configure NoCloud without a network datasource.
- The image contains Python 3.9 or newer, the distro-native package readers/installers,
  `systemd-detect-virt`, OpenSSL and the installed OVS binaries with dummy mode
  and `/usr/share/openvswitch/vswitch.ovsschema`. Keep the app, account, units,
  marker and previous fixture directories absent. The launcher supplies the
  fixture and marker after authenticating the guest. It leaves installed OVS
  packages and the distro's normal OVS service configuration intact.
  The optional offline fixture provides the OVS runtime within the guest's
  private test directory from reviewed archive payloads.
  That fixture uses Ubuntu 24.04's bundled Python. Use `--guest-python` to
  select a specific installed Python version when needed.
- Arm64 requires a separately reviewed, hash-pinned read-only UEFI code
  volume and a matching fresh variable-store image. Supply both for an
  amd64 image that requires UEFI. An amd64 BIOS image can use the system
  emulator's installed BIOS.
- Prior and candidate packages from separate supported app releases, with
  their independently reviewed SHA-256 values. Reuse the same architecture
  and package format for both. Use the exact minor release from `os-release`
  for Rocky Linux or AlmaLinux.

## Prepare the optional Ubuntu 24.04 OVS fixture

Use a fresh official Ubuntu 24.04 Server cloud image for the chosen architecture.
In a disposable preparation job, select a dated image build and verify the
signature on its `SHA256SUMS` using the independently pinned Canonical cloud
image signing key. Check the image against that manifest before reading its
disk format. Confirm the source is a standalone QCOW2 image with no backing
file or external data file, then convert to sparse raw with
`qemu-img convert -f qcow2 -O raw -S 4k "$source" "$raw"`. Record both
digests, image build, format and the signature evidence. [Cloud image signature verification](https://ubuntu.com/docs/public-images/public-images-how-to/verify-image-checksum/)

Select a reviewed Ubuntu Archive snapshot timestamp in a disposable Ubuntu
24.04 preparation runner. Use only the Canonical Noble sources for the target
architecture (`archive.ubuntu.com/ubuntu` for amd64,
`ports.ubuntu.com/ubuntu-ports` for arm64), with the Ubuntu Archive keyring
specified by `Signed-By`. Use `apt-get update --snapshot "$snapshot"` to
verify the chosen indexes. For each of the five packages below, pick and
record the exact version from those indexes and retrieve only its binary using
`apt-get download --snapshot "$snapshot" "$name:$arch=$version"`.
Verify that the package's name, version, architecture, size and SHA-256 match
the applicable `Packages` stanza. The `Packages` index hash itself must
come from the signed `InRelease` for that snapshot. Record each package's
archive filename, digest and source package/version for review. The two
Open vSwitch packages must have the same Ubuntu package version.
[Archive signature chain](https://documentation.ubuntu.com/security/software-integrity/archive-verification/) · [Ubuntu Snapshot Service](https://snapshot.ubuntu.com/)

Name the reviewed files `openvswitch-switch.deb`, `openvswitch-common.deb`,
`libxdp1.deb`, `libunbound8.deb` and `libevent-2.1-7t64.deb` and place
them beside the reviewed JSON manifest. The manifest has these exact top-level
fields:

- `distribution` set to `ubuntu` and `release` set to `24.04`.
- `architecture` set to `amd64` or `arm64`.
- `packages` mapping the five names above, without `.deb`, to their
  exact `version` and lowercase `sha256` strings.

After verification, record the manifest's SHA-256 independently. Pass
`--ubuntu-ovs-debs "$manifest" --ubuntu-ovs-debs-sha256 "$manifest_sha256"`
with the existing image and product package options. The hashed manifest is
an offline integrity input and relies on the archive provenance review above.
The launcher checks its SHA-256 and all package hashes before starting QEMU.
The guest rechecks the package bytes and metadata after the authenticated VM
identity and current boot are established.

The preparation uses `dpkg-deb` only to read metadata and archive data. It
copies six OVS executables, the schema and three specific shared libraries
to a root-only fixture directory. It runs no maintainer scripts and installs
no package units, system files or libraries. The base image supplies the
remaining shared libraries. Every staged executable must pass a version
probe before the private dummy OVS fixture can start. The fixture uses the
same private staged files after reboot and the evidence includes the input
manifest SHA-256. If a different base or OVS release has an additional
dependency, treat it as unqualified until that exact dependency is reviewed.

## Prepare the optional Debian 13 OVS fixture

Use the [dated Debian generic cloud images](https://cloud.debian.org/images/cloud/trixie/20261123-2671/)
for amd64 and arm64. Verify the SHA-512 against both the checked-in pin and
the official HTTPS `SHA512SUMS` for that build. The
[Debian Cloud Team's verification instructions](https://cloudfront.debian.net/cdimage/cloud/)
use HTTPS and checksums for current cloud images. The archive signing keys
authenticate the packages below. Convert the verified standalone QCOW2 to
raw as above and record its SHA-256.

Use `https://snapshot.debian.org/archive/debian/20261126T000000Z/` for
`trixie` and `trixie-updates`, and
`https://snapshot.debian.org/archive/debian-security/20261126T000000Z/`
for `trixie-security`. Authenticate each source with the corresponding
[Debian 13 archive signing keys](https://ftp-master.debian.org/keys.html).
Use `Check-Valid-Until: no` on those dated sources while keeping APT
signature and index verification enabled. Pin the five package versions
listed in the pilot. `libunbound8` comes from the security archive.
[Debian Snapshot verification](https://snapshot.debian.org/#usage)

Supply the same five-package manifest layout with `distribution` set to
`debian` and `release` set to `13`. Pass the manifest and its SHA-256 to
`--offline-ovs-debs` and `--offline-ovs-debs-sha256`. This fixture currently
covers DEB and tar on both architectures. The existing Ubuntu option names
remain available.

### GitHub Actions pilot

The Linux package workflow runs DEB and tar cells for both Ubuntu 24.04 and
Debian 13 on amd64 and arm64. Pull requests and package changes on `main`
each use fresh VMs on runners of the matching architecture.
After the build and inspection jobs pass, each cell reads its architecture's
package pair from the same run and checks the candidate commit against the checkout.
Each Ubuntu job pins the Canonical cloud build and image SHA-256 in
`ubuntu_qemu_pilot.py`, checks Canonical's manifest signature, and selects
the five OVS packages from a fixed authenticated Noble Archive snapshot.
For a failed DEB transfer, the runner tries the same filename in the
architecture's Canonical package pool, then in Ubuntu's primary Launchpad archive.
The bytes must match the size and SHA-256 in the authenticated snapshot index before entering the guest.
Package versions and SHA-256 values are retained with the guest evidence.
The amd64 runner uses the 20261017 Standard cloud image. The arm64 runner
uses the 20260926 Standard cloud image and its stock SSH service.
[amd64 image](https://cloud-images.ubuntu.com/releases/noble/release-20261017/)
· [arm64 image](https://cloud-images.ubuntu.com/releases/noble/release-20260926/)

Each arm64 job reads `AAVMF_CODE.fd` and the pristine `AAVMF_VARS.fd` from
the same archive-authenticated `qemu-efi-aarch64` package. The report
records the package hash and separate hashes for both firmware files.
The launcher gives QEMU a read-only code image and a writable private copy of
the variable store. Both architectures use TCG.
[Canonical ARM QEMU firmware layout](https://ubuntu.com/hardware/docs/boards/how-to/ubuntu_supported/qemu-arm64/)

The Ubuntu arm64 CI cells use two emulated Neoverse N1 CPUs and carry OpenSSH over
an isolated VirtIO serial port.
The runner checks the private Unix socket belongs to its QEMU process. The guest
opens the relay only after seeing the stock OpenSSH server respond locally.
It forwards only to that guest loopback service. The host still authenticates
the pinned Ed25519 key and verifies the new boot of the same guest. A new
OpenSSH control socket is authenticated on each boot. Lifecycle commands
use that socket and fail if it is lost. Each result records the serial
transport and the per-boot SSH session mode.
[QEMU VirtIO serial PCI device](https://github.com/qemu/qemu/blob/v8.2.2/hw/virtio/virtio-serial-pci.c)

Ubuntu arm64 also reads the thirteen reviewed fixture and package inputs
from a separate read-only VirtIO block device. The launcher binds the
device to the authenticated guest and the current boot. The guest checks
each file’s length and SHA-256 before the OVS fixture or app is installed.
The report records the verified input count and the block transport.

Each job retains a sanitized report as
`ubuntu-24.04-<architecture>-<format>-pilot` or
`debian-13-<architecture>-<format>-pilot`. The report checks the pre-upgrade
copy and the older Manager's response to the candidate schema. The DEB cells
also require the upgrade worker to be interrupted after the package commit.
That recovery is qualified when the corresponding hosted CI cell passes.
A failed guest action reports its fixed launcher name and last recognized
fixture milestone. RPM-family hosts, restoring a deployed pair and explicit
erasure require separate results. [AlmaLinux 9.9 inputs and qualification](ALMA9_LIFECYCLE.md)

## Run an isolated cell

From the repository root, set the paths and SHA-256 values to the reviewed
local inputs. This example is Ubuntu amd64 using a BIOS image and Debian
package files.

```sh
python3 -B tests/packaging/qemu_lifecycle.py \
  --distribution ubuntu --release 24.04 --arch amd64 --format deb \
  --image "$image" --image-sha256 "$image_sha256" \
  --prior "$prior" --prior-sha256 "$prior_sha256" \
  --candidate "$candidate" --candidate-sha256 "$candidate_sha256"
```

For an arm64 fixture, use `--arch arm64` and also pass `--firmware-code`,
`--firmware-code-sha256`, `--firmware-vars` and `--firmware-vars-sha256`.
For manual installation, use `--format tar` with the corresponding prior and
candidate `.tar.gz` archives and their own SHA-256 values.
Repeat for each distro and package format that needs lifecycle evidence.
Each run starts from the base and creates its own hostname, nonce and host
key. Inside the marked guest, it enables one fixture unit with a separate
network namespace and private filesystem sockets. The unit creates only the
`ci-pkg` dummy bridge and two test ports in its private database. At every
boot it reinstalls the fixed forwarding flow and proves a test frame reaches
the output port before releasing application startup ordering. This uses the
distro's OVS executables without running a package manager or reconfiguring
the default OVS instance. [OVS dummy mode](https://docs.openvswitch.org/en/stable/tutorials/ovs-advanced/) · [systemd network isolation](https://freedesktop.org/software/systemd/man/latest/systemd.exec.html#PrivateNetwork=)

After the initial lifecycle assertions, it requests a reboot and checks
the same guest machine ID, a different boot ID, the exact packages and the
post-boot OVS forwarding witness. Save the successful JSON output as the
evidence for that cell.

The Python unit tests run without QEMU. Completing them establishes launcher
behavior only. A distro and architecture are qualified after the actual
lifecycle and reboot complete on an approved local guest with those exact
inputs. Recovery or incompatible-upgrade scenarios require separate evidence.
