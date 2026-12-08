# AlmaLinux 9.9 package VM qualification

## Verify the reviewed inputs

Use an unprivileged Linux account with GnuPG and an asset directory prepared
outside the guest. Supply the official AlmaLinux 9 and CentOS NFV public keys
under `keys/` using their published filenames. Under `images/x86_64/` or
`images/aarch64/`, supply the fixed `AlmaLinux-9-GenericCloud-9.9-20261116.<machine>.qcow2`
file, `CHECKSUM`, and `CHECKSUM.asc` for that machine. Under `rpms/`, supply these
files with `<machine>` set to the same architecture.

| Package | Filename |
| --- | --- |
| Open vSwitch | `openvswitch3.3-3.3.4-107.el9.<machine>.rpm` |
| OVS supplemental SELinux module | `openvswitch-selinux-extra-policy-1.0-30.el9.noarch.rpm` |
| AlmaLinux Unbound libraries | `unbound-libs-1.26.1-1.el9_9.<machine>.rpm` |

The AlmaLinux project publishes the dated image files with their architecture
specific detached signatures. The NFV SIG publishes the OVS and SELinux policy
RPMs in its CentOS Stream 9 `openvswitch-common` repository. AlmaLinux advisory
ALSA-2026:97497 records both Unbound RPM checksums. [AlmaLinux cloud images](https://almalinux.org/wiki/cloud/Generic-cloud) · [CentOS NFV packages](https://sigs.centos.org/nfv/) · [Unbound advisory](https://errata.almalinux.org/9/ALSA-2026-97497.html)

```sh
python3 -B tests/packaging/alma9_asset_verify.py --assets "$assets" --arch amd64
python3 -B tests/packaging/alma9_asset_verify.py --assets "$assets" --arch arm64
```

The verifier checks the dated image record, the exact image bytes, the full
RPM SHA-256, each signed RPM identity and the digest of its compressed payload.
It uses a fresh local GnuPG keyring containing the expected primary signers.
The result has scope `reviewed-assets-only`. Runtime libraries and SELinux
policy behavior still require qualification with the exact image.

The automated stock VM and native RPM pilot use the frozen architecture-specific
`CHECKSUM` and `CHECKSUM.asc` files in `fixtures/alma9-stock/`. AlmaLinux signed
both on 2026-12-01 after publishing the original 20261116 cloud build. The signed
rows list the same checked-in QCOW2 names and SHA-256 digests. The fixture
verifies the exact manifest and signature bytes, the original AlmaLinux 9
signer, and the downloaded QCOW2 digest before boot. The standalone verifier
above and historical VM reports retain support for the original 2026-11-16
signature. [x86_64 source](https://repo.almalinux.org/almalinux/9/cloud/x86_64/images/) · [aarch64 source](https://repo.almalinux.org/almalinux/9/cloud/aarch64/images/)

## Qualify a disposable guest

1. Use the verified cloud image and the existing private QEMU overlay and
   loopback-only pinned SSH transport. Confirm that the cloud image is a
   standalone QCOW2 before converting a verified private copy to raw. Record
   both hashes. For aarch64, record the separately verified UEFI code and
   matching fresh variable store. Keep QEMU guest egress disabled for the
   complete lifecycle.
2. On the stock first boot, check the guest identity, the available Python
   interpreter, `rpm2archive` and the installed library and SELinux package
   versions. Use the common Python 3.9-compatible guest paths. Replace the
   guest only if a newly prepared, pinned image is needed. Resolve the exact
   OVS dependency closure against each guest architecture before enabling the
   pilot. The NFV x86_64 build also links to RDMA, mlx5, numa and archive
   libraries. The NFV aarch64 build links to libatomic. Validate the required
   SONAMEs and versioned symbols from the actual selected executables and
   libraries. Record and verify the signatures and hashes of any added RPMs.
3. Provision a single guest-only OVS database and dummy Bridge using the
   existing private fixture. Leave the distro's normal OVS units stopped.
   For private staging, use the verified policy with native executable,
   database and runtime socket labels. Have the guest apply persistent label
   mappings to the fixed fixture paths. The socket directory is recreated on
   reboot and must have its expected label before the daemons start. Verify
   active process labels and actual shared-library paths. A daemon transition
   can change the loader's treatment of a private library search path. Use
   standard native binary and library locations from an offline-prepared
   guest image if needed to preserve the confinement and library bindings.
4. Require SELinux `Enforcing` before guest staging, during the package
   stages and after reboot. Verify that both OVS PIDs run in `openvswitch_t`,
   that the database has `openvswitch_rw_t` and that the private socket paths
   have `openvswitch_var_run_t`. Check the applicable audit records for
   denials and verify the daemons stay confined while the fixture runs in
   its private network namespace. Two private native services have systemd
   execute the signed OVS binaries directly. They join the already prepared
   namespace of the guarded fixture and use `NoNewPrivileges=no` for the
   stock SELinux exec transition. Both retain `PrivateNetwork=yes`,
   `PrivateTmp=yes` and `ProtectSystem=strict`, and the preparation service
   keeps `NoNewPrivileges=yes`. The collector verifies the exact unit files,
   main PIDs, cgroups, namespace, executable hashes and `openvswitch_t`
   domains on both boots. The vendor OVS services stay masked. This verifies
   the private OVS fixture with the distribution policy. The application
   package lifecycle has a separate acceptance run.
   [OVS SELinux confinement](https://docs.openvswitch.org/en/stable/howto/selinux/)
5. Use a fresh VM for each architecture. Feed the exact same-run prior and
   candidate application artifacts from their verified native package pair. Require the
   existing install, bootstrap, pair verification, schema admission, upgrade,
   removal, reinstallation and reboot evidence. Confirm forwarding during
   the lifecycle and after a changed boot ID on the same machine. Record the
   host-verified image and staged asset hashes with the sanitized VM report.

Workflow activation requires an exact dependency closure and a successful
enforcing SELinux lifecycle on both architectures. The asset verifier can be
run before those VM tests are available.

## Run the reviewed package pilots

Dispatch **AlmaLinux stock VM preflight** for the exact candidate revision.
Supply the ID of that revision's **Linux package upgrade pairs** run.
The two native pair-build jobs must have published their artifacts.
The reviewed solver run must still provide the stock, RPMDB and dry-solve
artifacts for each architecture. If the pinned artifacts have expired, refresh
and review the signed snapshot and solver evidence before retrying a pilot.
The optional dry-solve dispatch preserves its stock artifacts even when the
requested solver evidence is unavailable. In that case the dry-solve check
fails and the separate solver artifact records the reason.

Select `dry_solve=true`, `dry_solve_profile=review-20261207` and
`rpm_lifecycle=off` to rehearse the separately pinned December 7 snapshot.
This refresh uses the same signed stock image and OVS selection roots. A
new solve is evidence for the reviewed snapshot. The default package pilot
uses the historical review. To use the separately accepted December 7
solver evidence for a package pilot, select `rpm_evidence_profile=review-20261207`.
The refreshed review pins the exact two native jobs, six Actions artifacts
and acquisition receipts from workflow run `47776942944`. Its five signed
RPMs per architecture match the historical package set byte for byte. The
application package build must still match the candidate commit. The
workflow cannot stage expired source artifacts.

The package pilot for this review takes the original signed repository
metadata from `refs/tags/alma9-review-20261207-source` and requires its
exact commit `7a586785f82b9549c4355e9ef3f041f21193354b`. The data tag
retains the publisher keys, detached signatures, and all signed metadata
objects for both architectures. The pilot checks the signatures and
reproduces the original metadata receipt without fetching replacement
metadata from the live repositories. It still fetches and verifies the
RPMs at their exact signed paths.

- Select `ovs-only` to rehearse the two-boot native OVS fixture.
- Select `full` to qualify the application RPMs through DNF.
- Select `full-tar` to qualify the manual tar archives on both architectures.

Each lifecycle uses the same reviewed stock image, signed offline OVS RPMs
and enforcing SELinux forwarding witness. The manual tar run checks the
prior and candidate archive path, commit, version and SHA-256 before boot.
Its per-architecture artifact is `alma-9.9-<arch>-tar-full-pilot`, with
`sources.json` recording `application_format: tar` and the application
result recording `lifecycle.format: tar`. The existing `rpm_install`
section records the native OVS dependency installation.

The full Alma pilots also build a test-only SQLite reader from this checkout
using the same Go driver as the daemons. Its digest is checked on upload and
before execution. Stock AlmaLinux SQLite 3.34 cannot validate the daemons'
`STRICT` schema. The reader checks only the closed fixture copies, with the
same sidecar rejection, immutable read, `quick_check`, and migration version
checks. The guest's SQLite installation and the application packages stay
as provided.

## Observe the stock guest

The separate **AlmaLinux stock VM preflight** workflow prepares the pinned
official image and, on arm64, the authenticated firmware package used by the
existing Linux package jobs. It boots one fresh QEMU guest per architecture
with egress disabled and ephemeral SSH credentials. It starts from the stock
image with only the standard cloud-init seed and performs no package or OVS
provisioning. The work tree needs the existing Linux package pilot helpers
`download_archive_packages`, `ubuntu_sources` and `stage_firmware`.

Pull requests that change the stock workflow, its probe or its pinned input
helpers run the two stock cells automatically. Manual dispatch is also
available. For a pull request, the checked-out revision and reported `commit`
are the exact pull request head SHA. Manual dispatch records the selected
revision.

The report records actual executable availability, the stock Python version
and its SQLite, SSL and DNF imports. Installed package versions come from
native RPM database queries. The `rpm2archive` check sends a signed, fixed
AlmaLinux key package through standard input and compares the public-key
member in the returned archive with its signed digest. The package is never
installed. Library evidence pairs the loader cache with actual native ELF
headers. The x86_64 RPM database is also queried for the mlx5 symbol version
declared by the reviewed NFV build.

The `ovs-webui.alma-stock-preflight.v2` report includes
`observations.installed_rpms`. When its state is `observed`, `nevra` is a
sorted and unique set of package name, numeric epoch, version, release and
architecture from the image's RPM database. A missing epoch is zero. The
query returns up to 4,096 rows and 256 KiB of data within 12 seconds. The
collector omits RPM public-key records and requests only package identity
fields. Use this set with the pinned image digest and signed repositories
when resolving the offline transaction. States `unavailable` and `missing`
carry an empty list and cannot serve as input to dependency resolution.

The probe reads SELinux before and after the other checks. `enforcing_verified`
requires both `getenforce` and the kernel enforcement flag to agree. The
policy report records the existing modules and the policy's expected labels
for the native OVS paths. Actual OVS PID labels, runtime sockets and
forwarding still require the separate lifecycle case.

Download the exact run's `alma-9.9-stock-preflight-amd64` and
`alma-9.9-stock-preflight-arm64` artifacts. Each contains
`alma-stock-preflight.json`. The local verification mode checks the source
revision, architecture, input pins and stock-only evidence structure.

```sh
python3 -B tests/packaging/alma9_stock_preflight.py \
  --arch "$arch" --commit "$commit" --verify-report "$report"
```

Missing tools, libraries or policy data are explicit in the report. A
completed observation does not add a package lifecycle matrix result.

### Separate stock RPM header artifact

The original v2 stock report stays available under its existing artifact name
and format. A separate `alma-9.9-stock-rpmdb-<arch>` artifact contains
`rpmdb-evidence.json` and, when observed, `rpmdb.headers`. Its receipt binds
the exact workflow run and attempt, commit, signed image digest, boot and raw
v2 report SHA-256 to the RPM header bytes and installed NEVRA set.

The same no-egress guest runs a bounded `rpmdb --exportdb` over pinned SSH.
RPM uses a read transaction and writes its header-list format to stdout.
The capture keeps up to 128 MiB and 4,112 framed headers. It compares exported
package NEVRAs with native RPM queries before and after the export on the same
boot. RPM may use its normal read locks or transient database sidecars. The
guest runs no RPMDB imports, package scriptlets or package transactions. The
artifact contains installed package metadata from the signed public stock
image, including its public package signing records. It contains no file
contents from the installed filesystem, SSH credentials or cloud-init data.
[RPM 4.16.1.3 export and import implementation](https://github.com/rpm-software-management/rpm/blob/rpm-4.16.1.3/rpmdb.c#L46-L83)

```sh
python3 -B tests/packaging/alma9_stock_rpmdb.py \
  --arch "$arch" --commit "$commit" --run-id "$run_id" --run-attempt "$attempt" \
  --stock-report "$report" --evidence "$evidence"
```

For offline dependency solving, append `--replay-directory "$new_private_dir"`
on an unprivileged AlmaLinux 9.9 host of the matching architecture. This runs
the native `--importdb` into temporary private SQLite storage, checks the
entire re-exported header multiset and its NEVRA set, and publishes the closed
`rpmdb.sqlite` only after both checks pass. The replay receipt records the
derived SQLite SHA-256. Supply those bytes and the original stock report to
the offline solver. [RPM database tool manual](https://rpm.org/docs/6.0.x/man/rpmdb.8)

If the stock tool cannot export, reaches a bound, or returns headers that
cannot be verified, the separate receipt reports `unavailable` and has no
payload. A replay that changes header bytes also fails closed. The exact
fallback is extracting the closed SQLite RPMDB from the original authenticated
QCOW2 through a read-only image reader, pinning the extracted bytes, and
matching its native installed NEVRA set to the same v2 stock report. Keep the
documented `3.3.4-107.el9` pilot package pin through this replay.

## Read-only dependency resolution

Materialize the reviewed signed BaseOS, AppStream, CRB and NFV metadata for the
same architecture as the stock receipt. Supply the archived signed indexes
with `--signed-indices` when the official locations have advanced. The
materializer checks the signer and pinned index digest and verifies the size
and SHA-256 of each required compressed and expanded object.

```sh
python3 -B tests/packaging/alma9_solver_metadata.py \
  --arch "$arch" --signed-indices "$indices" --output "$metadata"

python3 -B tests/packaging/alma9_dry_solve.py \
  --arch "$arch" --commit "$commit" --run-id "$run_id" --run-attempt "$attempt" \
  --stock-report "$report" --stock-sha256 "$report_sha256" \
  --rpmdb-evidence "$evidence" --metadata "$metadata" --metadata-sha256 "$metadata_sha256"
```

Run the second command as an unprivileged user in an isolated native AlmaLinux
9.9 guest with no network egress. It matches the RPM database against the
stock inventory, then resolves the exact OVS and SELinux policy pins using the
four local metadata repositories. It reports the selected package identities
and digests for review. The solve performs no package transaction. An RPM
lifecycle cell still requires verified package payloads and hosted installation,
upgrade, removal, reinstall and reboot evidence with SELinux Enforcing.

The stock preflight's manual `dry_solve` option runs this check in the same
verified guest and retains its result separately from the stock inventory and
RPM database artifacts. An unavailable input or solver leaves the stock
observations available.
