# Management backup and restore evidence

The root maintenance command `/usr/libexec/ovs-mgrd --create-offline-backup-pair`
accepts an existing private destination through `--backup-pair-root`.
Supply the installed web service UID and GID with `--webd-uid` and
`--webd-gid`. The database paths default to the packaged management state
directories. The command requires the current schema of both installed
daemons and refuses live database writers.

The manager owns its database. It launches the root-owned registered
`/usr/libexec/ovs-webd` executable under the web service's UID and GID.
That process owns the web database throughout its snapshot. The coordinator
validates the two independent SQLite images and publishes the private pair
after both component streams close successfully. A post-rename sync failure
reports the original pair ID with an uncertain publication result.

The private pair contains the two SQLite images, their individual manifests,
and the pair manifest. The manifests bind the database identities, software
versions, schema versions, sizes and SHA-256 digests. Existing ciphertext,
checkpoints and generation history are part of the images. The owner's key
files stay in their separate private storage.

`/usr/libexec/ovs-mgrd --verify-offline-backup-pair <id> --backup-pair-root <directory>`
verifies the original pair and reports key version metadata from
`secret_records` by partition.

## Sealed restore staging

Use a separate, existing root-owned directory with mode `0700` for staged
restore copies. Both roots must be absolute and must have a trusted ancestor
chain. The staging command reads the sealed backup pair and creates a new stage
ID. It takes no database, service or key arguments.

```sh
/usr/libexec/ovs-mgrd --stage-offline-restore-pair "$backup_id" \
  --backup-pair-root "$backup_root" --restore-stage-root "$stage_root"

/usr/libexec/ovs-mgrd --verify-offline-restore-stage "$stage_id" \
  --restore-stage-root "$stage_root"
```

The pair's two images are rechecked for SHA-256, SQLite integrity, database
identity and schema. They are published together in `restore-stage-<id>`.
The verification command reads only that stage, even if the original pair
is offline. After an uncertain publication the command returns the stage ID
with a failing exit status. Verify that ID before considering another attempt.

`sealed` is the durable checkpoint before owner preparation. Manager and Web
preparation and OVS reconciliation remain required. Both slots are root-owned
and private. The Web service owner cannot traverse the staging tree and needs
a separate private working copy in an approved owner-accessible directory.

The manifest's key evidence covers only version metadata in `secret_records`.
`no-secret-records` describes that table partition. The Web database can also
carry ciphertext in `tls_local_state` and `browser_sessions`. External Manager
auth material, the Web session key ring, TLS keys, legacy formats and external
key providers all require their own owner checks. The manifest includes no
private keys and records no decryption result.

## Requirements for owner preparation and installation

1. Bind each private working copy to the exact sealed stage ID, kind, database
   ID, schema and original digest. Resolve the Web UID and GID and executable
   from the installed services. Check that each intended owner can traverse
   its trusted parent chain and exclusively access its own `0700` directory
   and `0600` image. Keep the sealed stage available for retries.
2. Give each owner independent, approved access to its key material. Validate
   expected version coverage and actual authenticated decryption of the
   retained data. Both owner preparation commands now authenticate the retained
   SecretStore envelopes and require the specific key versions recorded for
   them. Web also requires its managed TLS ring when the archive includes
   managed TLS state, verifies the active certificate identity and clears
   restored browser contexts. Treat externally supplied keys and owner
   actions without a verified result as pending.
3. Run the existing `--prepare-restore-security` action only against those
   owner-specific working copies. Preparation requires the installed schema
   version. Review and perform any required schema migration separately on
   private copies. Discard a working copy if any preparation fails or the
   outcome is unknown. Check and record the committed outcomes
   against the working copy identity and post-prepare digest. Manager must
   revoke grants and tokens, change its auth and API epochs and require OVS
   reconciliation. Web must clear the restored browser contexts and discard
   any TLS trial. Record owner results in a separate durable checkpoint under
   trusted root control. SQLite rows or caller-provided success flags alone
   cannot establish which owner performed the action.
4. Keep both services stopped and persistently masked. Review and install the
   prepared pair, then use a new observation of the running OVSDB to confirm a
   fresh generation before bringing management back online. Review the
   destination physical connections and the recovery path before staging any
   cross-hardware configuration changes.

Both normal daemon entry points take a shared startup lease on the existing
root-owned `/var/lib/ovs-webui` directory for the canonical database paths. The
installer must take an exclusive lease on that same directory inode before
acquiring both database process guards, publish a root-owned `0600`
`restore-install.pending` journal there, and synchronize the journal and its
directory before either replacement. Keep the directory inode and access mode
fixed until both services are stopped and installation is complete. After a
crash, a remaining journal blocks both services even after the kernel releases
the process locks. Daemons check journal metadata and never open its contents.
The installer verifies both digests and the owner layout, then publishes a
durable terminal receipt and clears the pending marker while holding the
exclusive lease. Use the packaged paths, a shared state directory both owners
can read and traverse, and local ext4. Both daemon binaries must include the
startup gate. Pause other offline maintenance for the duration of recovery.

### Check service isolation before in-place recovery

An administrator can run the following command on the local host after
stopping both management services and arranging persistent systemd masks for
their package units. Run the check again after reboot or any change to the
service or filesystem state.

```sh
/usr/libexec/ovs-mgrd --check-offline-restore-isolation
```

The check reads the two fixed service units from PID 1 and verifies the
root-owned `/etc/systemd/system` masks, inactive service states, absence of
queued jobs and empty service cgroups. It acquires the canonical startup lock
exclusively and rechecks the evidence while holding it. Runtime-only masks
and service drop-ins fail this check. The command leaves systemd settings,
database files, process guard files and journal contents in place.

Exit zero returns `{"status":"isolated","pending_install":false}`.
When the canonical journal exists with its expected owner and mode,
`pending_install` is `true` and the interruption needs recovery. An invalid
marker or unavailable shared directory returns `RESTORE_INSTALL_UNAVAILABLE`.
An already held startup lock returns `RESTORE_INSTALL_BUSY`. The preflight
witness and lock expire with the command. Installation, journal verification,
owner custody and post-install OVS reconciliation remain separate.

### Hold and release the Web state directory across a reboot

Run this step as root against the packaged state directories on local ext4.
Keep both management services stopped and persistently masked throughout the
operation, including any restart. Keep other offline maintenance commands
stopped. Record the generated operation ID before requesting custody.

```sh
restore_id=$(cat /proc/sys/kernel/random/uuid)
/usr/libexec/ovs-mgrd --offline-restore-custody hold --restore-custody-id "$restore_id"
/usr/libexec/ovs-mgrd --offline-restore-custody verify --restore-custody-id "$restore_id"
/usr/libexec/ovs-mgrd --offline-restore-custody release --restore-custody-id "$restore_id"
```

`hold` locks the common state directory and both database guard files, then
acquires the kernel write leases for the two closed SQLite images. It
records their identities and digests along with the directory ownership,
mode, POSIX ACLs and SELinux labels. The root-owned pending record reaches
disk before the Web state directory is transferred to `root:root`. The
Manager directory keeps its normal owner. The startup gate reads the pending
record as a maintenance barrier.

After reboot, use `verify` with the same ID to reacquire all guards and check
the saved layout. The command can report `acquiring`, `held`, `releasing`
or `released`. An interrupted `hold` can be retried when the status is
`acquiring`. A durable release decision blocks another `hold` with the
same ID. Run `release` again when the status is `releasing`.

`release` verifies the recorded layout and returns the Web directory to the
installed Web account. It synchronizes the operation record and the owner
change before clearing the startup barrier. Repeated `release` and `verify`
calls can report the terminal receipt for the same ID. A conflicting layout
or active database descriptor stops the operation for review. Keep the
original ID when an interruption leaves the outcome uncertain.

Use the same operation ID for the install review while custody is held.
The packaged target is Ubuntu 24.04 on amd64 and arm64.

## Prepare a fresh offline destination

Supply a separate, existing root-owned destination parent that the installed
Web service account can traverse. A root-owned directory with mode `0710` and
the Web service group provides this access. Prepare from an exact sealed stage
with the reviewed installed daemon digests and keys available to their owners.

```sh
/usr/libexec/ovs-mgrd --prepare-fresh-restore-stage "$stage_id" \
  --restore-stage-root "$stage_root" --restore-destination-root "$destination_root" \
  --restore-manager-sha256 "$manager_sha256" --restore-web-sha256 "$web_sha256" \
  --restore-manager-auth-key "$manager_auth_key" --restore-web-session-keys "$web_session_keys" \
  --restore-web-tls-keys "$web_tls_keys" --restore-public-origin "$public_origin"
```

For a legacy session key and a statically provisioned TLS certificate with no
retained managed Web identity, use this command:

```sh
/usr/libexec/ovs-mgrd --prepare-fresh-restore-stage "$stage_id" \
  --restore-stage-root "$stage_root" --restore-destination-root "$destination_root" \
  --restore-manager-sha256 "$manager_sha256" --restore-web-sha256 "$web_sha256" \
  --restore-manager-auth-key "$manager_auth_key" --restore-web-session-key "$web_session_key" \
  --restore-public-origin "$public_origin"
```

Use `--restore-web-session-key` for a legacy session key file.
Supply `--restore-web-tls-keys` if the Web store retains a managed identity.
When the installed Web service uses a private CA through `--tls-trust-file`,
also supply the same owner-readable PEM trust file with
`--restore-web-trust-file`. Keep verified client HTTPS trust for the original
identity available independently of the backup and its key rings.
Use `--restore-manager-secret-keys` when the restored
Manager store retains encrypted records. The command requires the installed
schema and a settled native configuration checkpoint. It verifies the two
owners' prepared working copies, checks a retained managed certificate, and
publishes `restore-ready-<stage-id>` once without replacing any path. The
manager and web directories have mode `0700` and retain their separate owners.
The root-only manifest records database and executable digests, never keys.

The result is `offline-prepared`. Use the published stage for installation and
review the current OVS database before starting management services. A failed
owner step leaves the stage unpublished. A post-publish durability failure
returns the stage ID with an uncertain result. Verify the exact stage using the
command below. An interrupted coordinator can leave an unpublished
`.preparing-*` directory under the dedicated root for offline cleanup.

### Verify publication after an interrupted report

Use the sealed stage ID and the two build digests recorded before preparation.
The verifier opens the existing closed destination and its sealed stage under
their trusted roots, acquires both owner process locks, and checks the original
backup pair, database identities, exact schemas, rotated epochs, revoked
credentials and prepared image digests.

```sh
/usr/libexec/ovs-mgrd --verify-fresh-restore-stage "$stage_id" \
  --restore-stage-root "$stage_root" --restore-destination-root "$destination_root" \
  --restore-manager-sha256 "$manager_sha256" --restore-web-sha256 "$web_sha256"
```

Exit zero returns the original `offline-prepared` report. A missing destination,
busy owner lock, damaged image, or conflicting digest yields a nonzero exit.
Verification reads the sealed and published images through pinned descriptors,
using only the recorded build digests. The report still requires separately
reviewed OVS reconciliation.

The hosted acceptance fixture uses synthetic data and separate service
accounts. It verifies exclusive writer refusal, per-owner acquisition,
complete pair publication, digest verification, a sealed restore independently
verified before and after per-owner preparation, absent-key refusal, auth and
request epoch changes on the working copies, independent verification of
published copies including damage and competing owner locks, and continued
isolated OVS forwarding. A deliberately failed output write verifies recovery
of the committed report from the exact prepared pair. The fixture copies the
two verified published slots under their separate owners. Its Manager
observes the current OVSDB and
requires the exact reviewed digest before assigning a new generation. Both
daemons then start from those same working copies. The HTTPS service presents
the restored managed certificate, rejects the old browser cookie and accepts
a fresh login. The fixture re-verifies the published pair and sealed stage
after shutdown. The original databases and OVS configuration stay in place.

## Install the reviewed pair in place

After preparing the fresh copy and holding custody, review the exact two
before-images and the two prepared images. The before-images allow rollback
until the installer returns a terminal result. Retain a separately sealed
backup for any later recovery.

```sh
/usr/libexec/ovs-mgrd --offline-restore-install review \
  --restore-custody-id "$restore_id" --verify-fresh-restore-stage "$stage_id" \
  --restore-stage-root "$stage_root" --restore-destination-root "$destination_root" \
  --restore-manager-sha256 "$manager_sha256" --restore-web-sha256 "$web_sha256"
```

Keep the returned `review_sha256` with the operation ID. Review the source
backup, the original and candidate digests, the key availability and the
planned OVS reconciliation before approving installation.

```sh
/usr/libexec/ovs-mgrd --offline-restore-install install \
  --restore-custody-id "$restore_id" --restore-install-review-sha256 "$review_sha256"
```

After install review, use the install command's `verify` with the same
arguments to recover the current or terminal status.

```sh
/usr/libexec/ovs-mgrd --offline-restore-install verify \
  --restore-custody-id "$restore_id" --restore-install-review-sha256 "$review_sha256"
```

Repeat `install` to complete the reviewed
pair, or use `abort` to restore the exact before-images while the operation
is pending. Once an abort decision is durable, finish with `abort`.
An interrupted command may already have exchanged one database. Keep both
services persistently masked, retain the original ID and digest, and use the
reported state to continue. `advance` performs one journal-selected step
when single-step supervision is needed. An `installed` receipt confirms the
reviewed install completed. Later reconciliation legitimately changes the
installed Manager image. The transaction's root-only directory retains the
displaced originals after installation, or the candidate images after abort.
An interrupted review can leave a private `.restore-install-preparing-*`
directory for offline cleanup.

## Reconcile the restored Manager with current OVSDB

Keep both management services stopped and persistently masked. Run the
read-only OVSDB review against the running database. For a host that sets a
different local OVSDB endpoint, pass its reviewed `--ovsdb-socket` and
`--ovsdb-file` to both commands. The file must resolve directly to the regular
database used by the local root OVSDB server.

```sh
/usr/libexec/ovs-mgrd --review-offline-restore-ovsdb
/usr/libexec/ovs-mgrd --accept-offline-restore-ovsdb "$ovs_review_sha256" \
  --reconciliation-reason "$review_reason"
```

Check the reported old generation and current OVS root and schema. The review
digest includes the current database file witness and the rotated Manager
authentication epoch. Acceptance requires current matching evidence and
creates a new management generation, retiring earlier object bindings. An
evidence mismatch requires another review. The command reads OVSDB and writes
the Manager registry and audit only. After a `reconciled` result, restore the
intended service activation settings, check current inventory and forwarding,
and sign in again.

## Transfer managed Port VLAN settings

Configuration Transfer exports selected standalone system and internal Ports
to a deterministic `ovs-webui.port-vlan.v1` document. The document records the
source generation, schema digest, exact Port and sole member, and the explicit
VLAN mode, tag and trunk set. The supported modes are `access`, `trunk`,
`native-tagged` and `native-untagged`. The tag is `[]` for absence or `[id]` for a
value. An empty trunk set retains its native OVS meaning for the selected mode.

Merge preserves fields omitted from a document. Across generations, explicitly
select each current destination Port and inspect the reviewed Bridge, Port and
Interface. A system Interface also requires a fresh Linux link observation.
The review displays its interface index and its PCI address when observed.
After checking the destination cabling and topology, confirm the mapping in
the transfer form. The review is tied to the destination binding, boot and
device evidence. A changed or unproven binding requires another review.

Exact Restore requires all three fields for every source and a reviewed
current destination Port and member ID for each mapping, including within the
same generation. A changed member, different Port shape, native default mode,
or unrepresentable before-image blocks Exact Restore. The transfer scope is
standalone system and internal Port VLAN configuration.

Both modes stage the same field-level intents in the current Candidate. Review
the Diff and run Validation before using the normal authorized apply flow. The
export, mapping review, staging and Validation leave live OVS configuration in
place. The isolated Exact Restore test then starts the reviewed Safe Apply,
observes the native VLAN change and requests rollback. It checks the original
transaction evidence after reload and verifies restoration of the exact Port
row and member identity.
