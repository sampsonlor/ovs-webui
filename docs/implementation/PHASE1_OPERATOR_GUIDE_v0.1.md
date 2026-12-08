# Phase 1 administrator and API guide v0.1

Use the build and platform recorded by the acceptance evidence below. Before a
maintenance window, identify an independent host console, the management
interface, the current OVSDB instance, and a forwarding check appropriate to the
site. Record the two WebUI daemon versions, OS and kernel, machine architecture,
OVS version and schema, and current management generation. Choose only actions
admitted by the host's current capabilities. [Phase 1 scope and acceptance mapping](PHASE1_SCOPE_TRACEABILITY_v0.1.md)

## Install and open the management plane

1. Select the exact verified package and architecture. Verify the SHA-256 against
   the approved manifest. In the package directory, use `sudo apt install
   ./<verified-file>.deb` on Ubuntu or Debian, `sudo dnf install
   ./<verified-file>.rpm` on AlmaLinux, or the manual tar payload and its
   ownership manifest. Keep the existing OVS installation and service supervision. The
   package installs application files and units. The administrator owns service
   account creation, configuration, initial data and explicit activation.
   [Package procedures and manifest checks](LINUX_PACKAGE_ACCEPTANCE_v0.1.md)
2. Create the non-login service account and matching group `ovs-webui-web`.
   Create `/etc/ovs-webui/runtime.env` from the example with owner root and mode
   `0600`. Resolve the account's nonzero UID/GID with `id` and set `WEBD_UID`
   and `WEBD_GID` to those values. Use the exact HTTPS
   origin that clients use. The example starts on loopback. Configure a trusted
   certificate for that origin. The web account needs read access to a static
   key through its private group, with root ownership and mode `0640`. For
   daemon-managed TLS, initialize the managed identity as the web account and
   set the two static TLS variables empty. Retrieve and verify the bootstrap
   certificate over the host console before establishing client trust.
   [Runtime environment](../../packaging/systemd/runtime.env.example)
   [Managed TLS and trust](SECRETSTORE_TLS_v0.1.md)
3. For a fresh installation, create `/var/lib/ovs-webui/manager` and
   `/var/lib/ovs-webui/web` with mode `0700`, owned by root and
   `ovs-webui-web` respectively. Initialize each database and independent key
   as its owner. The operator shell must be able to read the one-time password
   input for the last command. For a root-only input, run that line from the
   root console:

   ```sh
   sudo /usr/libexec/ovs-mgrd --init-database
   sudo /usr/libexec/ovs-mgrd --init-auth-key
   sudo -u ovs-webui-web /usr/libexec/ovs-webd --init-database
   sudo -u ovs-webui-web /usr/libexec/ovs-webd --init-session-key
   sudo /usr/libexec/ovs-mgrd --bootstrap-admin admin < /secure/one-time-password-input
   ```

   Supply an owner-controlled password input outside the shell history. If the
   site uses custom database paths, pass the same `--database` to each command
   for that owner. For existing state, use the backup or upgrade procedure.
   [Authority, initialization and session security](AUTH_GRANTS_v0.1.md)
4. Reload units and explicitly enable and start `ovs-mgrd.service` and
   `ovs-webd.service`. Check each binary's `-version`, the unit health and
   `GET /healthz`, `GET /readyz`, and `GET /api/v1/runtime` over verified
   HTTPS. Web liveness can survive Manager failure. Readiness, login and
   current OVS inventory are separate checks. Sign in as the bootstrapped
   Local administrator and confirm the account and effective capabilities.
   [Unit supervision](GO_RUNTIME_IPC_v0.1.md)
   [Management health and service controls](MANAGEMENT_HEALTH_v0.1.md)
5. In Switching, verify the discovered Bridge → Port → Interface hierarchy
   and current generation against the host's OVS instance. A Bond is a Port
   with member Interfaces. If the root-owned local OVSDB socket or database file
   differs from the defaults, supply both reviewed paths to `ovs-mgrd` using
   `--ovsdb-socket` and `--ovsdb-file` in the systemd override. Check source,
   freshness, external control and provider capability before proceeding.
   [OVSDB inventory and instance identity](OVSDB_INVENTORY_v0.1.md)

## Configure, authenticate and collect evidence

- **Switching.** In the desktop UI, open the exact Port, stage the reviewed
  access or trunk VLAN in Candidate, and review the server Diff and Validation.
  Use the current Candidate and validation, a recorded maintenance reason and
  an approved Safe Apply probe. Watch for actual Applied evidence and verify
  reachability and forwarding from the independent console before confirming.
  Roll back within the active window when necessary. Keep the transaction,
  Job and Audit correlation IDs. Standard and Expert use the same grants and
  admission checks. For Bridge, internal Port, Bond/LACP or another native
  field, follow the corresponding capability and provider constraints.
  [Candidate and validation](CANDIDATE_VALIDATION_v0.1.md)
  [Safe Apply deadlines and probe configuration](SAFE_APPLY_v0.1.md)
  [Native topology](NATIVE_TOPOLOGY_v0.1.md)
  [Bond and LACP](PORT_BOND_LACP_v0.1.md)

  To change one VLAN across several Ports, open **Switching → VLANs** on
  desktop with an empty Candidate. Select up to eight eligible Ports on the
  page, review the before and after trunk lists, and stage the selection
  together. If any selected Port changes before staging, review the selection
  again. Validate and complete the shared Safe Apply workflow for the batch.

  For a repeatable access VLAN, create a private, revisioned template in
  **Changes → Drift**. Open the eligible Port, review the exact template
  revision and the current and proposed tags, then stage the draft. After the
  shared Safe Apply workflow is confirmed, open the original transaction and
  choose **Check profile evidence**. The owner can compare the recorded tag
  with the tag observed at the time of the check. A missing, retired or
  changed native Port identity can leave the result unknown. The result
  refers to the original transaction and template revision. Choose
  **Find Ports confirmed with this revision** to filter the full current
  Ports inventory by your retained confirmations. This filter uses the
  exact template revision and the current native Port identity. A later
  tag change can appear as drift while the original confirmation remains
  in the history. The evidence panel also checks the currently saved
  profile revision separately. A profile edit leaves the confirmed
  configuration in place until a new change is reviewed and applied.

  Bind a confirmed revision from the original transaction after reviewing the
  exact Port and its current VLAN configuration. A Port has at most one
  active association. Review its current binding revision before detaching.
  The binding command changes metadata and records its own Audit and request
  receipt. The existing VLAN configuration and the original confirmation
  remain available for review. API clients read, attach, or detach through
  `/api/v1/ports/{port_id}/access-vlan-profile-binding`. The detach request
  uses the current strong ETag. Recover the original management request before
  submitting a replacement when its response is lost.

  **Check active binding** compares the pinned tag with a fresh Manager
  observation of the same Port. Review the saved template revision separately.
  On drift, **Review reapply** loads the bound revision, including when a
  newer revision exists. Stage it into an empty Candidate, review the Diff,
  then validate and use Safe Apply. The Manager verifies the binding
  revision again before validation and execution.

  **Review Accept Current** records the fresh observed tag as a workspace
  override for this exact binding. Native alignment then uses the override.
  Review and clear it explicitly to compare the live tag against the pinned
  revision again and re-enable Reapply. Accepting and clearing retain the OVS
  configuration and the original profile history. Recover a lost response by
  its workspace request ID. Owners with audit access can use **View last
  override event** to inspect the latest correlated workspace event.

  For an association whose owner is disabled or has lost the required scope,
  stop Manager during an approved maintenance window. On the local root
  Console, run `ovs-mgrd --review-orphaned-access-vlan-profile-binding=<port-id>`.
  Review the exact Port identifiers, binding revision and persisted reason.
  Pass that Port to `--release-orphaned-access-vlan-profile-binding`, and pass
  the reported digest and request ID as `--profile-binding-review-sha256` and
  `--profile-binding-recovery-request-id`. Keep the returned Audit correlation.
  To recover its receipt after a lost response, repeat the exact release command.

- **Identity.** Use Local for first login and console recovery. Retain a usable
  local break-glass administrator. The login contract contains a TACACS+
  provider value. The current authentication service returns
  `503 AUTH_PROVIDER_UNAVAILABLE` for that provider.
  Open **Administration → AAA** with the `access.aaa.manage` capability to
  read the active Local-only chain, Local administrator record status and
  explicit Local sign-in path. Verify emergency access by signing in through
  a separate browser profile or private window, then open AAA in that window.
  In the emergency profile, **Verify Local emergency sign-in** should show
  the time for that session. An unavailable TACACS+ attempt leaves the
  emergency profile signed out. Select Local explicitly to recover access.
  If the Local administrator is reported missing or the sign-in proof stays
  unverified, keep the original administrator session open and use the
  independent console to check the account and recovery path before any
  authentication change.
  Before reviewing a future TACACS+ provider, use the Manager's offline trust
  preflight to verify the approved server chain, exact peer name and signed
  revocation lists. [Offline TACACS+ trust preflight](../../tests/tacacs_qualification/README.md)
  The offline mapping command can review a dormant binding from one
  exact provider subject to an existing Manager principal. Review the local
  authorization ceiling and preserve a separate emergency administrator.
  [Staged principal mapping](../../tests/tacacs_qualification/README.md#stage-an-exact-external-principal-mapping)
  During an approved maintenance window, Manager can prepare the public
  client certificate request and retain its private key in the privileged
  SecretStore. [Manager client certificate request](../../tests/tacacs_qualification/README.md#manager-client-certificate-request)
  After offline admission, the root Console can check mutual TLS against the
  exact approved server endpoint. This checks the handshake only and leaves
  the active authentication chain unchanged.
  [Live TLS observation](../../tests/tacacs_qualification/README.md#bounded-live-mutual-tls-observation)
  An approved root operator can also make a single sign-in trial with a
  dedicated provider account. Record the result and retain the local
  administrator session. The trial issues no Manager credential and leaves
  the active chain in its current state.
  [One-time provider login trial](../../tests/tacacs_qualification/README.md#one-time-provider-login-trial)
  The page shows when the current authorized administrator session signed in
  if Manager retains that session's Local sign-in evidence. Earlier sessions
  and pruned evidence can leave the result unverified. The sign-in uses the
  existing Local authentication flow and its normal attempt limits.
  In the desktop Users & Roles page, reauthenticate and review the exact
  account before making administrative changes. Review the current role
  assignments and the proposed set before saving. A password reset keeps the
  account's current status and roles, and invalidates its sessions, grants and
  API tokens. Reset another account from a separate administrator session,
  deliver the new password through an approved channel and have the account
  sign in again. If the account record changes, review its current version
  before resubmitting. If a reply is lost, recover the original request
  receipt before taking further action.
  For API tokens,
  review the required scopes and expiry and retain the one-time value in
  approved secret storage. Use a token as Bearer, with no session Cookie.
  If the token creation reply is lost, recover the receipt, identify the
  token metadata, revoke that credential and create a separate token if
  necessary. Receipt recovery returns metadata only.
  [Auth Grant, roles and token policy](AUTH_GRANTS_v0.1.md)
- **TLS.** For managed TLS, upload the candidate chain and paired key with an
  elevated session. Check SAN, chain, validity and fingerprint. Activate using
  the current strong ETag, open a fresh HTTPS connection under the candidate,
  and confirm within the 120-second trial. A correlated
  `TLS_FRESH_CONNECTION_REQUIRED` with `not-started` allows a fresh review
  over a new connection. For a lost confirmation reply, recover the original
  request receipt. If the trial expires, establish trust with the previous
  identity and inspect the original Job. Static file TLS follows the
  configured certificate files. [TLS activation and recovery](SECRETSTORE_TLS_v0.1.md)
- **Diagnostics.** Select Link/LACP or Active Interface Counter for the exact
  object and inspect the Job's bounded samples, unavailable sources and
  partial results. Support Bundle lets the authorized owner select Runtime,
  OVS, System Health, Events and Audit. Review the redaction manifest,
  sections, digests and 15-minute expiry before downloading the archive.
  Packet Capture is separately opt-in, with an elevated session and a reviewed
  allowlist, and exposes bounded Ethernet headers for selected protocols.
  [Native diagnostics and Support Bundle](NATIVE_DIAGNOSTICS_v0.1.md)

### Run a diagnostic and check a Support Bundle

1. Open **Operations → Diagnostics**. For a Link/LACP review, choose **Port**
   as the target type, find the Port by name and select the returned identity.
   To review one Port, choose **1** for **Maximum ports** and **10 seconds**
   for the observation budget. Select **Run diagnostic** once.
2. On the resulting Job, check the Port reference and the Link and LACP
   result. Read the individual runtime and configured states. When a source
   is unavailable or the result is partial, preserve the Job reference and
   its reported collection boundary.
3. Open **Operations → Support Bundle**. Select the sections needed for the
   incident. To collect a small review bundle, select **Runtime** and
   **Events**, then use **Create Support Bundle**.
4. In the bundle manifest, check the selected sections and expiry. Open
   **Expert** view to review the SHA-256 and redaction policy. Use
   **Download verified ZIP** to save the archive.
   **Review Job** links the archive to its original collection. If the
   original command reply is lost, recover that request and use its Job or
   artifact reference. Access to the archive ends at expiry or when its
   owner loses the required permissions.

## Maintenance and recovery

| Situation | Operator action |
| --- | --- |
| Configuration Export or Import | Export selected standalone system/internal Port VLAN fields. In Merge, confirm current destination mappings and review omitted fields. In Exact Restore, map the exact current Port and sole member for every source. Review fresh system-device evidence across generations. Both routes stage a Candidate for separate Diff, Validation and Safe Apply. [VLAN transfer procedure](MANAGEMENT_BACKUP_v0.1.md#transfer-managed-port-vlan-settings) |
| Management Backup or Restore | Make and verify a sealed offline pair containing `manager.db` and `web.db`. Maintain the two owners' matching key material separately. For in-place recovery, check service isolation, persistently mask both app units, stage and prepare each reviewed owner image, then install the exact pair using the documented custody and recovery transaction. Complete OVSDB reconciliation before reactivation, sign in again and verify current inventory and forwarding. Restoring the pair invalidates prior sessions, grants and API tokens. [Paired restore steps](MANAGEMENT_BACKUP_v0.1.md) |
| Rolling Last Known Good | A confirmed eligible transaction advances the singleton checkpoint. Review its source and exact target and stage restore-to-Candidate when appropriate. The separately published offline VLAN checkpoint covers a confirmed single access VLAN change. Verify the original confirmation and generation before using its recovery member. [Online and offline checkpoint modes](ROLLING_VLAN_CHECKPOINT_v0.1.md) |
| WebUI upgrade or removal | Capture the sealed pair and matching key custody, inspect unsettled Safe Apply work, stop only the WebUI units according to the maintenance procedure and use the same approved package format. Recheck files, migrations, login, token access and forwarding. Ordinary removal preserves operator configuration and management data. If the package worker disappears, independently inspect exact installed package, data and service state before reactivation. A downgrade to an older schema requires the appropriate verified earlier pair. [Package upgrade, interruption and removal](LINUX_PACKAGE_ACCEPTANCE_v0.1.md) |
| OVS lifecycle | Keep WebUI upgrade and OVS package review as separate maintenance operations. Verify the running OVS binary/socket identity, named artifact digests and backup linkage. The signed Ubuntu 24.04 OVS rehearsal used a private fixture and qualified original database restoration on the same VM after reboot. Apply the site's OVS maintenance and recovery procedure under its own console and forwarding checks. [Lifecycle observation](OVS_LIFECYCLE_OBSERVATION_v0.1.md) [Isolated Noble OVS rehearsal](../../tests/packaging/NOBLE_OVSDB_REHEARSAL.md) |
| Management path lost during Safe Apply | Use the independent console. Inspect the original transaction and its stored deadline when available. Allow Manager's recovery to run under its persisted safety state. Check its final proof, live bindings and real management reachability before modifying the Candidate. With unknown or conflicting evidence, keep the transaction for review and use the site's console recovery procedure. The separate root-only Linux management path preview can inspect proposed interfaces, observed routes and policy rules. Its dependencies remain unselected and the preview makes no IP or route changes. [Safe Apply](SAFE_APPLY_v0.1.md) [Management path preview](MANAGEMENT_PATH_PREVIEW_v0.1.md) |
| DB degraded or missing | Compare web liveness, Manager readiness and storage health. Pause new configuration and preserve both databases, journals, keys and original identifiers. Check root-owned files, ownership, free space, current backend and storage status through the console. If storage cannot recover safely, use the reviewed paired procedure and reconcile with the actual OVSDB. [SQLite failure handling](SQLITE_REPOSITORIES_v0.1.md) [Paired recovery](MANAGEMENT_BACKUP_v0.1.md) |
| OutcomeUnknown or Rollback Conflict | Recover the original receipt and read its Transaction, Job, applied evidence, and Audit. On overlapping changes, verify the current touched fields and native identities. Keep the protective journal and use the authorized review or reconciliation path. An unresolved dispatch or rollback leaves the safety of further writes unproven. [Applied evidence and conflict handling](SAFE_APPLY_v0.1.md) |
| New instance generation | Read the current OVS root, schema and generation. Reconcile through the documented review, reload inventory and retire old resource bindings. Re-stage from fresh objects or explicitly map a portable VLAN export. Old IDs, validation, receipts and checkpoints provide historical evidence under their original authority. [Restore reconciliation](MANAGEMENT_BACKUP_v0.1.md#reconcile-the-restored-manager-with-current-ovsdb) |

### SQLite recovery files after stopping the WebUI units

From the independent host console, inspect both units with
`systemctl show --property=Id,ActiveState,SubState,Result ovs-mgrd.service ovs-webd.service`.
Check the configured Manager and Web databases for a remaining `-wal`, `-shm`
or `-journal` file. Treat the stopped-database snapshot as blocked while any of
these files remain, even when systemd reports a successful stop. Record the
affected database role, file type and stop result. Pause the package procedure
and preserve the original databases, recovery files and owner keys. Keep the
sealed backup available for review. Resume when the reviewed package procedure
can verify a complete stopped pair. If recovery requires restoring an
earlier pair, follow the paired restore procedure and reconcile with current
OVSDB before reactivation.
[SQLite failure handling](SQLITE_REPOSITORIES_v0.1.md)
[Paired recovery](MANAGEMENT_BACKUP_v0.1.md)

## Public REST v1

Start with `GET /api/v1/openapi.json`, `GET /api/v1/contract` and
`GET /api/v1/runtime` from the exact installation. `/api/v1` is the major
route. Additive operations may be present in the current document. Discover
current capabilities and use the operation's HTTP method, request domain and
permission contract. Stable IDs follow the generation. Revision strings are
opaque. Preserve unknown response fields and decline automation for unknown
states. [Frozen v1.0.0](../../contracts/releases/v1.0.0.openapi.json)
[Current OpenAPI](../../contracts/v1.openapi.json)
[Compatibility and limits](PUBLIC_API_v1.0.md)

To identify the running daemons, sign in with `state.read` and open About
or request `GET /api/v1/about`. Compare the returned
`runtime_build.source_revision` with the reviewed installation record.
The page labels the running daemon revision and the frontend bundle
revision. If the pair's running identity is unknown or the request fails,
record the observed state and recheck it over the trusted connection.

The examples use synthetic IDs, credentials and inputs. Replace them with
new UUIDv7 request IDs and the live response values before running a workflow.
Send the same request ID in the `Idempotency-Key` header and body for each
command that requires a request ID.

**Authenticate.** Browser `POST /api/v1/sessions` requires the canonical HTTPS
`Origin` and JSON. A successful 201 sets the Secure HttpOnly
`__Host-ovs_session` Cookie. Use `GET /api/v1/session` to read current
permissions, original request epochs and CSRF token. Cookie-authenticated
mutations send the exact Origin and `X-OVS-CSRF-Token`. For API automation use
the scoped Bearer credential on operations that allow it. The two credential
modes are exclusive.

<!-- example POST /api/v1/sessions -->
```json
{"provider":"local","username":"operator-example","password":"synthetic-password-00"}
```

**Token scope and permissions.** A reauthenticated browser principal with
the current token-management grant can use `POST /api/v1/tokens` with the
management request epoch. The response returns a one-time value. Request
only scopes the intended operation needs. Inventory endpoints such as
`GET /api/v1/ports` require both `state.read` and `inventory.read`, subject to
the holder's effective authority.

<!-- example POST /api/v1/tokens -->
```json
{
  "request_id":"01900a00-0000-7000-8000-000000000004",
  "name":"synthetic-inventory-reader",
  "scopes":["state.read","inventory.read"],
  "expires_at":"2030-07-01T09:00:00Z"
}
```

Choose an expiry within the current 365-day token limit before sending the
command. [Token scope and expiry](AUTH_GRANTS_v0.1.md)

**Revoke a scoped token.** With a reauthenticated browser session, submit
`POST /api/v1/tokens/{token_id}/revocations` for the exact token ID from the
issued metadata. Use a fresh idempotency key, the management request epoch and
the browser CSRF token.

<!-- example POST /api/v1/tokens/{token_id}/revocations -->
```json
{"request_id":"01900a00-0000-7000-8000-000000000005"}
```

Recover the original revocation receipt and check its token and Job references.
Use the same still-authorized browser session to read the Job and its related
Audit and Events. The checks require `jobs.read`, `audit.read`, and
`events.read`. Substitute the receipt's `job_ref.id` and `correlation_id` in
these synthetic examples. Keep the same filters and limit when following a
returned cursor.

<!-- example GET token-revocation-evidence -->
```http
GET /api/v1/jobs/10000000-0000-4000-8000-000000000009
GET /api/v1/audit?job_id=10000000-0000-4000-8000-000000000009&correlation_id=10000000-0000-4000-8000-000000000010&limit=20
GET /api/v1/events?job_id=10000000-0000-4000-8000-000000000009&correlation_id=10000000-0000-4000-8000-000000000010&limit=20
```

Check that the Job targets the same token and reports `revokeToken` with a
`succeeded` state. Match the successful `revokeToken` Audit and the `job-created`
Event by Job and correlation IDs. The Event records Job creation. Keep the
receipt and terminal Job as the record of what completed. If evidence is
missing or access is denied, record the observed result and keep the original
identifiers for review.

Use an isolated client to verify that the old bearer returns HTTP 401 for the
same inventory request. Check the browser session separately.

**Run Link/LACP and collect support evidence.** With an authorized browser
session, use the current management request epoch and a distinct request ID
for each command. Resolve the exact active Port from inventory before
running Link/LACP. Follow the returned `job_id` for both commands. Inspect
the diagnostic result or the artifact manifest before downloading.

<!-- example POST /api/v1/diagnostics/link-lacp -->
```json
{
  "request_id":"01900a00-0000-7000-8000-000000000007",
  "target_ref":{"kind":"port","id":"10000000-0000-4000-8000-000000000002"},
  "sample_seconds":10,
  "port_limit":1
}
```

<!-- example POST /api/v1/support-bundles -->
```json
{
  "request_id":"01900a00-0000-7000-8000-000000000008",
  "include_kinds":["runtime","events"],
  "redact":true
}
```

**Stage and apply.** Read `GET /api/v1/ports` and `GET /api/v1/candidate`. Use the
Port's complete binding and current Candidate ETag. `PATCH /api/v1/candidate`
uses the workspace `X-OVS-Request-Epoch` and the single strong
`If-Match: "candidate-revision"` returned by the server.

<!-- example PATCH /api/v1/candidate -->
```json
{
  "request_id":"01900a00-0000-7000-8000-000000000001",
  "operation":"stage",
  "intents":[{
    "intent_id":"10000000-0000-4000-8000-000000000001",
    "operation":"port.vlan.set",
    "object":{
      "management_id":"10000000-0000-4000-8000-000000000002",
      "ovs_uuid":"10000000-0000-4000-8000-000000000003",
      "table":"Port",
      "instance_generation":"10000000-0000-4000-8000-000000000004"
    },
    "value":{"vlan_mode":"access","tag":120,"trunks":[],"cvlans":[]}
  }]
}
```

Validation and execution commands use their own request IDs and the management
epoch. Review the actual validation result before submitting a transaction.

<!-- example POST /api/v1/validations -->
```json
{
  "request_id":"01900a00-0000-7000-8000-000000000002",
  "candidate_id":"10000000-0000-4000-8000-000000000005",
  "candidate_revision":"synthetic-revision"
}
```

<!-- example POST /api/v1/transactions -->
```json
{
  "request_id":"01900a00-0000-7000-8000-000000000003",
  "candidate_id":"10000000-0000-4000-8000-000000000005",
  "candidate_revision":"synthetic-revision",
  "validation_id":"10000000-0000-4000-8000-000000000006",
  "mode":"safe-apply","reason":"Synthetic isolated VLAN review"
}
```

Before sending a command, save its method, canonical resource, ID, domain,
epoch, exact input and any precondition according to the client's secret
handling policy. A 202 returns the original request ID, a resource reference
and a Job ID. Read `GET /api/v1/jobs/{job_id}` and the linked resource. Job acceptance
and receipt completion identify management-plane progress. Use the transaction's
server Applied and management-path evidence and its current sequence for
`POST /api/v1/transactions/{transaction_id}/decisions`.

Read the exact transaction with `GET /api/v1/transactions/{transaction_id}`
before taking a decision. Submit the returned `sequence` as a decimal string
with a fresh request ID and the management request epoch. Send `confirm` only
while the server allows confirmation and the reviewed management path is
reachable. This example requests `rollback` during the confirmation window.

<!-- example POST /api/v1/transactions/{transaction_id}/decisions -->
```json
{
  "request_id":"01900a00-0000-7000-8000-000000000006",
  "decision":"rollback",
  "expected_sequence":"17"
}
```

If the server returns `TRANSACTION_VERSION_CHANGED` with a `not-started`
effect, read the latest transaction and review its available actions. For a
missing reply, check the original decision receipt and current transaction
before issuing another command. Verify the terminal transaction state and
linked Job/Audit to establish the result of the decision.

**Recover after a lost reply.** Query the original ID, domain and epoch as
the same still-authorized principal. Preserve the linked resource and Job if
present. When the receipt or transaction remains unknown, keep watching
current evidence and preserve the original identifiers for reconciliation.

```http
GET /api/v1/requests/01900a00-0000-7000-8000-000000000003?domain=management&epoch=10000000-0000-4000-8000-000000000007
```

| Stable Problem code or result | Client action |
| --- | --- |
| `PRECONDITION_REQUIRED` / `STRONG_PRECONDITION_REQUIRED` (428) | Refresh and use the single strong ETag when required. |
| `ETAG_MISMATCH` or `PRECONDITION_FAILED` (412) | Refresh, compare and review the new revision before requesting a different command. |
| `IDEMPOTENCY_KEY_MISMATCH` / `IDEMPOTENCY_MISMATCH` (409) | Retain the original command identity and recover it. The input, precondition and body/header IDs must agree on any exact replay. |
| `RESULT_UNKNOWN` (503), timeout, or receipt 404/410 | Keep the original identity and check its receipt and linked Job/transaction. These observations leave the side effect unproven. |
| `STORAGE_DEGRADED` (503) or `SAFE_APPLY_REQUIRED` (409) | Check health or stage a newly reviewed Safe Apply as appropriate. |

Parse Problem responses as `application/problem+json` and branch on the
machine-readable `code` and `command_effect`. Preserve the correlation ID.
Check current authorization after 401/403. Keep credentials, cookies, CSRF
and secret responses out of logs. [Request recovery and stable errors](PUBLIC_API_v1.0.md)

**Page and resynchronize.** Start with `GET /api/v1/ports?limit=20`. Follow the
opaque `next_cursor` with the same applicable filter, sort and limit. Keep pages in their
original snapshot and generation. On an invalid or expired cursor, start a
fresh REST read. Cursor lifetimes are bounded. A new authorization revision
or restart can invalidate the previous cursor.

Connect to `wss://switch.example.test/api/v1/stream` with subprotocol
`ovs.v1`, the canonical Origin and an authorized session. Send one
subscription frame. The resource ID below represents the exact Port returned
from the REST inventory.

<!-- example WS /api/v1/stream -->
```json
{"resources":[{"kind":"port","id":"10000000-0000-4000-8000-000000000002"}],"cursor":null}
```

The initial `resync.required`, a stream change, an unexpected sequence gap or
reconnection calls for a new REST read of the authoritative resource. Treat
sequence as a decimal string. Notification frames are hints. Obtain Jobs,
transactions, Events and Audit through REST and use the available correlation
filters. [Stream and cursor protocol](PUBLIC_API_v1.0.md#游标权限变化与通知)
[Shared evidence](SHARED_EVIDENCE_v0.1.md)

## Accepted evidence and release review

| Baseline | Verified scope |
| --- | --- |
| #48, `ca2349545c83c7070399cda122a33fc9cce36b40` | amd64 and arm64 paired in-place restore and abort across reboot, old credential invalidation, retained and freshly initialized OVSDB reconciliation, and assisted VLAN migration through real browser Safe Apply and rollback. [Accepted tag](https://github.com/sampsonlor/ovs-webui/tree/phase1-management-restore-and-migration-v0.1) [Main CI](https://github.com/sampsonlor/ovs-webui/actions/runs/46403933777) [Package lifecycle](https://github.com/sampsonlor/ovs-webui/actions/runs/46403933765) |
| #50, `57593c01b0ade20b05a1509865a67b8c7e60ccbc` | Disposable systemd VM package pilots for Ubuntu 24.04 and Debian 13 DEB and manual tar on both architectures. AlmaLinux 9.9 scope includes native stock preflight, actual DNF lifecycle and manual tar on both architectures. Use the run reports for exact images, package SHA-256, OVS versions/schema and forwarding samples. [Accepted tag](https://github.com/sampsonlor/ovs-webui/tree/phase1-linux-package-pilots-v0.1) [Main CI](https://github.com/sampsonlor/ovs-webui/actions/runs/46239273523) [Ubuntu and Debian](https://github.com/sampsonlor/ovs-webui/actions/runs/46239273534) [Alma stock](https://github.com/sampsonlor/ovs-webui/actions/runs/46239925102) [Alma DNF](https://github.com/sampsonlor/ovs-webui/actions/runs/46239919726) [Alma tar](https://github.com/sampsonlor/ovs-webui/actions/runs/46239918760) |
| #49 OVS rehearsal | Signed Ubuntu 24.04 inputs, isolated daemon handoff, same-guest reboot, original OVSDB bytes and forwarding restoration on both architectures. The new management path inspector is a separate read-only preview. [Accepted rehearsal](https://github.com/sampsonlor/ovs-webui/tree/phase1-noble-ovs-rollback-rehearsal-v0.1) [Disposable VM run](https://github.com/sampsonlor/ovs-webui/actions/runs/46274321705) |

The release review consumes these specific results. OVS deployment and OS,
package repository and kernel administration stay with the operator.
DPDK/Offload and OpenFlow remain observational under the current runtime
capabilities. Check the native support evidence for the exact installation
before exposing any configuration feature. [Capabilities and native observation](NATIVE_OPENFLOW_ACCELERATION_v0.1.md)
[Release Gate and support-matrix review](PHASE1_RELEASE_GATE_v0.1.md)

For a documentation run, use a disposable systemd VM and pin the candidate
commit, package digest, OS/kernel and OVS identity. Start from this guide, record
each command and sanitized observable result, and retain the first failure and
its eventual disposition. Exercise first login, OVS discovery, Candidate
validation, Safe Apply and rollback, token recovery, TLS trial, diagnostic and
Support Bundle, then the approved paired restore and package lifecycle cases.
Capture the exact test scope and failed or deferred steps so the release review
can distinguish a documented recovery procedure from evidence that it ran.
Ubuntu 24.04 amd64 DEB has an archived guide-driven first installation and
retained-OVSDB recovery using static TLS and Local authentication. The clean
guest executed five initialization commands. The recovery guest executed ten
reviewed restore commands, then checked current inventory and real forwarding.
The original browser session and Bearer token were rejected after the restore.
The artifact retains the two exact guides and the candidate package identity.
[Guide-driven installation and recovery archive](https://github.com/sampsonlor/ovs-webui/actions/runs/46804739135/artifacts/15569569481)

The real browser suite has exercised managed certificate enrollment, trial
activation and confirmation on a fresh HTTPS connection using a trusted
fixture CA on amd64 and arm64.
[Managed TLS trial evidence](https://github.com/sampsonlor/ovs-webui/actions/runs/46826205181#artifacts)

A separate Ubuntu 24.04 amd64 DEB guest restored the retained OVSDB path with
the managed bootstrap certificate. Across four boots, the restored server
presented the same reported public fingerprint. The reviewed key files
kept their owner, access mode and digest. Old browser sessions and API tokens
were rejected. A new Local administrator session recovered current inventory
and real OVS forwarding after the paired restore.
[Managed TLS recovery archive](https://github.com/sampsonlor/ovs-webui/actions/runs/46862766799/artifacts/15596744959)

Keep the required procedures that have not been exercised together in the
release review. An independent operator still needs to record the integrated
workflow, including the approved authentication and recovery variants.
