# #50 Linux package acceptance

Issue [#50](https://github.com/sampsonlor/ovs-webui/issues/50) requires installation, upgrade, recovery, and removal evidence on both supported CPU architectures. The package builder can be exercised before the disposable host lifecycle matrix is available.

## Build from a clean revision

Build the embedded production frontend and both Go daemons from the exact clean checkout. Use pinned Node, pnpm, Go, Python, dpkg and RPM toolchain versions in the release build jobs. Keep the binary and output directories outside the checkout, or use Git-ignored paths, so the binary's embedded Git status is clean. Run the repository's release quality gates first.

On each native Linux architecture job, use an otherwise empty binary directory and fresh destination paths. The example assumes approved release metadata, including the Debian maintainer identity and the RPM license expression, is supplied by the release configuration. Set arch to amd64 or arm64.

~~~sh
set -eu

commit="$(git rev-parse HEAD)"
epoch="$(git show -s --format=%ct "$commit")"

pnpm install --frozen-lockfile --no-runtime
pnpm frontend:build

for daemon in ovs-mgrd ovs-webd; do
  GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -buildvcs=true -trimpath \
    -ldflags="-X github.com/sampsonlor/ovs-webui/internal/buildinfo.Version=$version -X github.com/sampsonlor/ovs-webui/internal/buildinfo.Commit=$commit" \
    -o "$binary_dir/$daemon" "./cmd/$daemon"
  test "$("$binary_dir/$daemon" -version)" = "$version+$commit"
done

python3 -B -m unittest discover -s tests/packaging -v
python3 packaging/build_artifacts.py \
  --binary-dir "$binary_dir" --output "$package_dir" --arch "$arch" \
  --commit "$commit" --version "$version" --source-date-epoch "$epoch" \
  --maintainer "$deb_maintainer" --rpm-license "$rpm_license"
~~~

The tool emits an amd64/x86_64 or arm64/aarch64 `.deb`, `.rpm`, `.tar.gz`, and `SHA256SUMS`. The same daemon bytes go into all three formats. The packages contain the existing service units and configuration examples read directly from the exact Git commit, plus a payload manifest under `/usr/share/doc/ovs-webui`. The deployment owns its existing OVS installation, management accounts, `/etc/ovs-webui`, keys, and `/var/lib/ovs-webui`. Creation of accounts and configuration, bootstrap, app activation, restoration, and explicit data erasure are operator procedures.

Use a fixed packaging image for reproducibility. Rebuild twice into separate destinations and compare the bytes and `SHA256SUMS`. Verify the checksums in each bundle and independently extract each format into a temporary directory as an ordinary user. Compare the paths, modes, root archive ownership, and hashes with the manifest and the original binaries. Check package names, architecture and version fields and confirm that package control files and RPM metadata have no maintainer scriptlets, service enablement, or package dependency on OVS. Extracting the archive to inspect it never installs an RPM or Debian package. `rpm -qp --scripts` and `dpkg-deb --control` provide separate inspection of lifecycle metadata.

Release license metadata must come from an approved project source. A license accompanying a vendored test fixture cannot supply the license of an OVS WebUI distribution.

### Read-only CI inspection

Use the same checker on each exact archived file. It checks package identity, SHA-256, payload allowlist, root ownership, modes and the payload manifest. Debian control archives must contain only the generated control file. RPM inspection also checks scriptlets, triggers and package dependencies. This command performs no installation, service management or OVS operations. It needs the native inspection tools for the selected format. RPM inspection uses the stdin form of rpm2archive for compatibility with the 4.16 release family. [RPM stdin documentation](https://rpm.org/docs/4.20.x/man/rpm2archive.8)

~~~sh
python3 -B tests/packaging/lifecycle_vm.py inspect \
  --format "$format" --package "$package" --sha256 "$sha256" --arch "$arch"
~~~

Use the same previous and candidate release hashes for the VM test. A successful package-format inspection on a hosted Linux runner supplies package evidence for that runner. Installation and reboot acceptance is recorded by the dedicated VM case below.

The native GitHub workflow retains `internal-linux-package-pair-amd64` and
`internal-linux-package-pair-arm64` for seven days after a successful run.
The prior package is built as `0.1.0` from
`33e31ba1d9c8d31e9546e7a9495efa44871b514b`. The candidate is `0.1.1` from the
exact checked-out commit. Both use package release `1`, with source time and
payload files taken from their own commits. Each revision is assembled twice
and checked for matching SHA-256 values. The artifact includes both package
sets, their `SHA256SUMS`, format inspection reports and `pair.json`. Use
`pair.json` to select the matching architecture and one format for both
packages. The workflow runs Ubuntu 24.04 and Debian 13 APT-managed DEB and
manual tarball cells on amd64 and arm64 for pull requests and package changes
on `main`. Each cell uses a fresh QEMU guest and its exact package
pair from the same run. Reports include the exact distro image and package
provenance and, on arm64, the matched UEFI digests. Artifacts are for internal
validation. RPM-family hosts and recovery cases require their own evidence.
[AlmaLinux 9.9 inputs and qualification](../../tests/packaging/ALMA9_LIFECYCLE.md)

## Disposable host lifecycle proof

Run this as a dedicated lifecycle job with a clean, restorable systemd VM and a test operator. Collect a distinct result per cell. The existing GitHub Linux runtime jobs can supply exact native binaries and package inspection, but a runner kernel shared with a distro container does not establish normal boot, systemd state handling or a supported-host installation.

| Host family | amd64 | arm64 | Package managers under test |
| --- | --- | --- | --- |
| Ubuntu 24.04 | Required | Required | APT and manual tar |
| Debian 13 | Required | Required | APT and manual tar |
| Rocky Linux 9 or AlmaLinux 9 | Required | Required | DNF and manual tar |

Record the exact OS/kernel, architecture, OVS version/schema, package SHA-256, current and prior app versions and commits, and the test's isolation boundary. Use a separate disposable VM for each package format path so competing ownership semantics cannot mask a removal problem. A fixture maintained by the native VM harness must already supply a disposable, working OVS dataplane and forwarding witness. Packaging build and inspection do not provision OVS or activate services.

### Integrate the VM fixture

The VM harness identifies a fresh, sacrificial systemd VM for one matrix cell. Use hostname ovs-webui-package-ci- followed by eight lowercase hex digits. As root, create /etc/ovs-webui-package-ci.json with mode 0600 and the exact fields purpose (ovs-webui-package-lifecycle), machine_id (the current /etc/machine-id), and nonce (a new 32-character lowercase hex value). Use this nonce to bind both stages to the same prepared VM. The script checks VM detection, PID 1, OS/architecture, marker ownership and machine identity before any package or application operation. The opted-in entry point rejects containers and hosts with existing application files, account, services or earlier fixture state.

Preload the earlier supported package and the exact candidate as ordinary root-controlled files under /var/lib/ovs-webui-package-ci/artifacts. Record trusted source SHA-256 values in harness input before copying. Preinstall the OS's package managers, format inspection tools, Python, OpenSSL, user management and OVS testing tools. The lifecycle uses APT for Debian-format packages with download disabled, DNF for RPM with repositories and plugins disabled, and explicit allowlisted file ownership for manual tar. Use a clean VM per format. Package scripts contain no host bootstrap. For the test's separate operator phase the checker creates the fixture account, loopback TLS configuration, segregated state directories and explicit admin through the installed daemon CLI.

The harness also preprovisions the private dummy OVS fixture before the test and restores it automatically when the VM boots. Use /var/lib/ovs-webui-package-ci/ovs/conf.db as the persistent OVSDB input, and /run/ovs-webui-package-ci/ovs as the private runtime directory with db.sock, switch.ctl, db.pid, switch.pid and ci-pkg.mgmt. Keep these directories and files root-controlled. Start the isolated ovsdb-server with that exact database argument, and ovs-vswitchd with unix:/run/ovs-webui-package-ci/ovs/db.sock and --enable-dummy. The bridge ci-pkg is a dummy bridge with dummy ci-pkg-in and ci-pkg-out at OpenFlow ports 1 and 2. The harness establishes a forwarding rule from port 1 to port 2 both before the first stage and after reboot. Keep the same database and native UUIDs across reboot. All forwarding probes address the named dummy netdev through the private socket. The checker never installs, starts, or restarts OVS.

~~~sh
sudo -- env OVS_WEBUI_PACKAGE_VM=1 python3 -B tests/packaging/lifecycle_vm.py exercise \
  --nonce "$nonce" --format "$format" \
  --prior "$prior" --prior-sha256 "$prior_sha256" \
  --candidate "$candidate" --candidate-sha256 "$candidate_sha256"
~~~

The VM test starts with the previous release so the upgrade uses the supported package manager path. It checks bytes and build identity after each install, and runs the separate app bootstrap only after proving package installation left both services disabled and stopped. With the same original browser session and a scoped bearer token, it proves TLS-to-IPC readiness, split root/non-root execution and manager database inaccessibility from the web account. Upgrade preserves the operator configuration and protected API objects. Default removal and reinstallation preserve both stopped database files byte-for-byte. A dummy packet witness samples forwarding throughout the package stages, checking successful transmission rather than assuming service liveness implies forwarding. Configuration and both OVS process identities are checked at each checkpoint. Sampled traffic is an observation of those probes, with no measurement between samples.

After the first stage passes, have the VM harness reboot the same machine, then wait for the preprovisioned private OVS endpoints. Run the second stage promptly within the unchanged session expiry. No service is explicitly started by this stage, so healthy application and OVS processes give evidence of actual boot activation.

~~~sh
sudo -- env OVS_WEBUI_PACKAGE_VM=1 python3 -B tests/packaging/lifecycle_vm.py verify-reboot \
  --nonce "$nonce"
~~~

The verifier requires a changed Linux boot ID, the same exact candidate and operator configuration, functioning enabled services, equal OVS configuration and forwardable dummy traffic. The original scoped token and its receipt and the original sealed browser session must still work. Collect the script's sanitized JSON output and destroy the VM after collection. The private state folder contains a mode-0600 credentials.json only between stages, and the checker deletes it after successful boot verification. Exclude that file from collected artifacts. On failure, retain only sanitized evidence and reset the VM before retrying.

Before upgrading, the fixture verifies private copies of both stopped databases and checks their migration history. When the candidate advances the Manager schema, it also checks that the exact prior binary refuses the newer Manager database on a disposable copy before it can write keys. The lifecycle checks continue to verify the original databases and OVS forwarding. Restoring a deployed pair, interrupted package upgrade and explicit erasure require separate evidence.

The Ubuntu and Debian CI DEB cells exercise post-upgrade recovery automatically.
For a manual native Debian-format cell, add `--verify-post-upgrade-recovery`
to the QEMU launcher or to the guarded `exercise` command above. A dedicated worker
runs the ordinary offline upgrade once. It terminates after APT and systemd
reload return, leaving the parent without a successful worker response. Before
starting the application, the parent checks that the exact candidate is fully
installed in dpkg, verifies package files, unchanged operator configuration,
both stopped databases and their sealed copies, and observes fresh OVS
forwarding. The regular lifecycle then checks the original session and token.
The sanitized report records `post_upgrade_recovery` after this reconciliation
succeeds. This exercise covers the period after package commit and before app
activation. Interrupting a native package transaction, restoring a deployed
backup pair, and RPM or manual tar recovery require their own cases.

1. **Install.** Record bridge, Port, and OVSDB identity/configuration, a live forwarding witness, app service enablement, and preexisting directories. Install the appropriate application package in the VM. Verify the file list and exact daemon identity, that app activation is a deliberate operator action, and that OVS version, service state, and forwarding witness continue to reflect the original fixture. For tar, the manual path supplies only the listed manager files and records exactly which paths it owns.
2. **Configure and activate.** Follow the existing least-privilege unit and runtime environment conventions on the test VM. Confirm the manager and web app report the expected identity. Save harmless management state in both databases, record permissions and metadata, and take the backup required by [#48](https://github.com/sampsonlor/ovs-webui/issues/48). Fixture logs should remain separate from credential and secret material.
3. **Upgrade.** Exercise the exact previous supported release to the candidate with the same package format. Confirm the absence of active configuration transactions, take the expected backups, and stop the two app daemons through the operator procedure. Leave the OVS forwarding fixture running. Verify manager and web data and permissions, schema compatibility, and unchanged OVS forwarding. On systems with existing overrides or local credentials, verify they are preserved.
4. **Exercise recovery.** Test incompatible or interrupted upgrade only in the disposable VM. Verify that startup respects the migration and recovery safeguards, that the previous app and paired verified data can be restored using the approved recovery procedure when required, and that OVS remains independent. Unsupported automatic downgrade by replacing binaries around newer schemas is outside the promised path.
5. **Remove and reinstall.** Stop the app with the operator procedure, then remove the package or delete only the recorded tar payload files. Check that local config, service account, and management data persist by default. Validate the continuous forwarding witness through removal and restore expected access after reinstall. Use a separate explicit operator test of any documented data-erasure procedure and record its scope.
6. **Boot.** Reboot the VM through its harness on a dedicated lifecycle run. Verify existing OVS forwarding after boot, and verify that app activation and management state match the preserved operator configuration and systemd state.

Save per-cell logs for package inspection, versions, health, service and data checks, before/after OVS state, forwarding and upgrade/recovery outcomes. Native format inspection, package lifecycle, and forwarding each require their own evidence. A missing prior package, host, license, recovery dependency, or uninterrupted forwarding witness leaves the corresponding acceptance case pending.
