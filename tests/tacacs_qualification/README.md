# Native TACACS+ TLS qualification

The qualification uses a pinned tac_plus-ng source archive in disposable Ubuntu 24.04 amd64 and arm64 jobs. Its MAVIS shared library is staged in a private runpath. The loopback-only namespace has no interfaces other than `lo`. It starts the server and client without elevated privileges inside that namespace. The single synthetic user has a local profile for password authentication whose command authorization script denies access. Certificates, synthetic credentials, configuration and captured process output remain in an ephemeral private directory. The artifact records build identities and approved test outcomes.

The client uses TLS 1.3, checks the configured exact peer SAN and independently pinned CA and direct CRL, and sends PAP credentials only once the server certificate has passed those checks. The range includes correct and incorrect credentials, untrusted and revoked server certificates, missing and untrusted client certificates, timeout and refusal, TLS 1.2 rejection and destinations outside the lab allowlist.

The server validates the client certificate chain. The fixture first authenticates using a distinct CA-signed client certificate. A separate installer verifies a pinned full, direct, signed CRL against its exact issuer and client. Missing, expired, foreign and modified lists leave the marker directory empty. A fresh, correctly signed list can publish an empty marker for the exact revoked issuer AKI and serial under `tls crl-dir`. The native server then refuses that certificate before PAP, while the unlisted client from the same issuer still authenticates. This exercises the importer and the pinned server's marker check during one short-lived fixture run. Production requires continuous CRL freshness and a controlled policy for activating, replacing and withdrawing revocation data, plus Manager principal binding, Local emergency access and durable authentication policy recovery.

[Applicable certificate requirements](https://www.rfc-editor.org/rfc/rfc9887.html#section-3.4) · [Pinned marker handling](https://github.com/tacplus-ng/event-driven-servers/blob/27afb13b003d2cf198124a81968f97481d846809/tac_plus-ng/main.c#L1050-L1170) · [Pinned TLS configuration](https://github.com/tacplus-ng/event-driven-servers/blob/27afb13b003d2cf198124a81968f97481d846809/tac_plus-ng/config.c#L2260-L2264)

## Manager compatibility against pinned upstream

Run the opt-in check on a disposable GitHub-hosted Ubuntu 24.04 amd64 or arm64
runner with the same build prerequisites as the native qualification. Build
Manager from the reviewed checkout, record its SHA-256 in the trusted build
step, and use the independently reviewed upstream archive.

```sh
go build -trimpath -o "$RUNNER_TEMP/ovs-mgrd" ./cmd/ovs-mgrd
manager="$RUNNER_TEMP/ovs-mgrd"
manager_sha="$(sha256sum "$manager" | cut -d ' ' -f 1)"
python3 -I -B tests/tacacs_qualification/native_qualification.py \
  --archive "$approved_tacacs_archive" \
  --manager-binary "$manager" --manager-sha256 "$manager_sha" \
  > "$RUNNER_TEMP/manager-compatibility.json"
```

The check first runs the existing native qualification. The Manager check
uses a fresh PID and network namespace with a single allowed listener at
`127.0.0.1:1300`. It copies the digest-verified Manager executable into a
root-owned private directory, initializes a disposable database and key store,
and admits a client certificate signed for Manager's public CSR by the
ephemeral fixture CA. Both certificate chains and their current full signed
CRLs come from this fixture. The upstream server and standalone control client
run with the unprivileged runner identity.

The standalone client must receive PAP PASS and FAIL from the same upstream
listener. The real Manager command must observe the bound TLS controls, accept
the correct synthetic password, reject the wrong password, and leave all
Manager session grants, authentication grants and API tokens empty. Manager
receives each password through standard input. The JSON report contains only
the build digests, stable outcomes and credential counts.

Exit 0 requires all compatibility checks. Exit 3 preserves a valid report with
compatibility withheld. An explicit missing post-handshake ticket, including
one missing from the actual PAP connection, has its own outcome. A general
timeout remains unclassified as to ticket receipt. Exit 1 indicates invalid
input, fixture setup failure or invalid evidence. The optional hosted workflow
runs both architectures when dispatched with `qualify` and
`manager_compatibility` enabled. It preserves the JSON report on failure so
the refusal reason can be reviewed.

### Fixture-only client-certificate handshake proof

Add `--prove-fixture-client-certificate` to the Manager qualification command
above to build a second daemon from the same digest-verified source. This
additional check compares three independently isolated runs with the same
generated profile and Manager executable.

| Daemon and selection | Expected Manager observation |
| --- | --- |
| Stock daemon | Required authenticated empty-certificate alert unobserved |
| Patched daemon with default settings | Required authenticated empty-certificate alert unobserved |
| Patched daemon with the explicit fixture opt-in | Both negative controls verified, then positive receipt unobserved |

The opt-in changes an individual TLS connection only on the private IPv4
loopback listener at `127.0.0.1:1300`. The eligibility checks require explicit
TACACS+ over TLS 1.3, certificate chain and peer SAN validation, and no automatic
TLS detection, PSK, proxy, SNI realm selection or custom certificate types.
The fixture code adds OpenSSL's missing-client-certificate requirement to the
already configured verification mode. It keeps the existing verification
callback, certificate and CRL tests, and ticket behavior. Every run requires
standalone PAP PASS and FAIL and zero stored credentials.

The proof exits 0 when the treatment accounts for the changed outcome. The
stock Manager compatibility result still records its failure. An unproven
comparison exits 3 and preserves its report. The pinned daemon explicitly
sets its TLS 1.3 ticket count to zero on OpenSSL, leaving the admitted-client
receipt and the Manager PAP exchange unresolved. The patched binary is an
isolated test fixture. [Pinned ticket handling](https://github.com/tacplus-ng/event-driven-servers/blob/27afb13b003d2cf198124a81968f97481d846809/tac_plus-ng/main.c#L2139-L2147)

### Fixture-only receipt and Manager PAP proof

Add `--prove-fixture-manager-pap` to the Manager qualification command to
include a third build from the same pinned upstream archive. It runs only
after the earlier client-certificate handshake comparison proves the two
negative controls. The second patch sends one TLS 1.3 ticket from the exact
private listener after its client certificate, SAN and revocation checks.
Automatic tickets and server-side caching remain off. The patched connection
uses OpenSSL's stateful ticket format and requires a full handshake on a
returning client.

The standalone transport control observes exactly one ticket on an accepted
connection. It observes the same ticket identity in two fresh ClientHello
messages, verifies a fresh certificate exchange with the authorized client,
and verifies refusal when the client offers the ticket without a certificate.
It also checks that a client with a fresh revocation marker receives no ticket.
The control sends no application data and retains the ticket only in process
memory. Receipt-enabled Manager PAP trials run only after this control passes.

Exit 0 requires real Manager PAP acceptance and rejection with zero stored
grants on the patched fixture. The report still records the stock and strict
handshake-only results. An OpenSSL build that suppresses the ticket, a partial
native flush, or any observed recovery of a session prevents the PAP trial.
The test does not affect default provider behavior.

## Staged server trust preflight

An operator can review an independently approved snapshot of the server's
public trust material before configuring external authentication. From a root
console, run:

```sh
ovs-mgrd --inspect-tacacs-server-trust /etc/ovs-webui/tacacs-trust.json \
  --tacacs-server-trust-sha256 "$reviewed_manifest_sha256"
```

Use the manifest digest from the independent approval. The manifest format is
`ovs-webui.tacacs-server-trust.v1`. It contains `peer_name` for the exact DNS
name or canonical IP, one `anchor`, the ordered `peer_chain` starting with the
server leaf, and `issuer_crls` in leaf-issuer order through the trust anchor.
Each file reference contains an absolute `path` and an independently reviewed
lower-case `sha256`. Use DER files at exact root-owned local paths. Grant write
access only to root. Each issuer list must be full, signed by its exact issuer
and current.
Refresh the approval together with the staged material when any digest changes.

The command reads only the staged public files. Its report gives a scope,
status and stable reason. A verified report establishes the static certificate
identity, signed revocation coverage and validity at review time. The service
continues to accept Local sign-in. Peer key possession, live connectivity,
managed client key custody and continuous revocation remain separate checks.

## Manager client certificate request

Use a root console and an approved stable client DNS name or canonical IP
address. Stop Manager first and use an existing Manager database and
initialized privileged SecretStore. Follow the site's change window for the
temporary management-plane interruption.

```sh
sudo /usr/libexec/ovs-mgrd --prepare-tacacs-client-csr switch.example.test > tacacs-client.csr
```

The command emits a public PEM certificate request after committing the
encrypted private key to Manager's SecretStore. Retry with the same reviewed
identity after an interruption to get the identical public request. Any
different identity is refused, and an unreadable record is withheld for
recovery. Use the reviewed client-certificate CA policy to request TLS client
authentication for the exact SAN. The command accepts no private key, sets no
remote endpoint and does not activate external authentication. Keep the
paired backup and its Manager key versions available for recovery. A later
admission step verifies the issued certificate against this key, the client
trust chain and revocation policy.
[TLS certificate identity requirements](https://www.rfc-editor.org/rfc/rfc9887.html#section-3.4.2)

## Offline issued client certificate admission

Use a separate, independently approved client certificate manifest and
digest. The manifest format is `ovs-webui.tacacs-client-certificate.v1`.
Set `client_name` to the DNS name or IP in the original CSR and include
`anchor`, the ordered `client_chain` starting with the issued leaf, and
`issuer_crls` starting with its issuer. Each reference has an exact root-owned
local `path` and independently reviewed `sha256` for a public DER file.
The issued leaf must contain the exact DNS or IP SAN from the CSR, Client
Authentication as its only extended key usage and Digital Signature as its
only key usage.

```sh
sudo /usr/libexec/ovs-mgrd --admit-tacacs-client-certificate /etc/ovs-webui/tacacs-client.json \
  --tacacs-client-certificate-sha256 "$reviewed_client_manifest_sha256"
```

Stop Manager within the approved maintenance window before using the command.
A successful report records admission of the exact certificate chain alongside
the staged key. An identical retry rechecks both the certificate path and each
full signed CRL while it is current. The command withholds changed approvals
or replacement certificates. Live mutual TLS and later AAA trial activation
require separately verified current trust and Local emergency access.

### Advance the staged client's issuer CRLs

Before a staged CRL expires, archive the current approved manifest and its public DER files.
Prepare a separately pinned replacement manifest of the same format, with the same client
name, exact leaf and issuing chain, and trust anchor. Obtain current full signed CRLs from
each issuing CA. Every changed CRL needs a greater CRL Number and a This Update time at
least as recent as the archived list. An unchanged list can be retained while it is current.

During an approved maintenance window with Manager stopped, run:

```sh
sudo /usr/libexec/ovs-mgrd --refresh-tacacs-client-crls /etc/ovs-webui/tacacs-client-next.json \
  --tacacs-client-certificate-sha256 "$reviewed_next_manifest_sha256" \
  --previous-tacacs-client-certificate /etc/ovs-webui/tacacs-client-current.json \
  --previous-tacacs-client-certificate-sha256 "$reviewed_current_manifest_sha256"
```

Check the report before running further trials. `refreshed` records the replacement approval.
Update the separately reviewed transport references to its exact manifest, then recheck the
provider binding and readiness. `revoked` means a signed CRL has retired the sealed credential
and all approvals for that slot are withheld from TLS. Keep Local authentication in service
and handle replacement through the approved credential recovery procedure. `withheld` means
the guard or approval check failed. A retry of the same successfully committed change leaves
the encrypted record intact while the replacement CRLs are current. After restoring an older
backup, obtain current issuer material and recheck the credential before any provider trial.

## Bounded live mutual TLS observation

Follow an approved maintenance window and stop Manager before invoking the
observer. The operator reviews the exact destination before running it. The
root-owned manifest uses `ovs-webui.tacacs-live-tls.v1`, a canonical numeric
`destination` with TCP port, and independently pinned `server_trust` and
`client_admission` file references. Each reference contains its exact local
`path` and `sha256`. Use the same admitted client manifest and currently valid
CRLs. The destination cannot be a DNS name or the legacy TCP port 49.

```sh
sudo /usr/libexec/ovs-mgrd --inspect-tacacs-live-tls /etc/ovs-webui/tacacs-live.json \
  --tacacs-live-tls-sha256 "$reviewed_live_manifest_sha256"
```

The observer performs three fresh TLS 1.3 handshakes. An observed result
requires the verified server to reject an absent client certificate and a
synthetic untrusted certificate, then request the admitted client certificate
and emit a post-handshake ticket. The observer discards the ticket, never
resumes a session and sends no application data or PAP. Both certificate
chains and the signed revocation evidence are checked for freshness. This is
an observation of those handshakes only. A server that emits no ticket yields
an unproven observation even if its mutual TLS is valid. The command does
not enable AAA or impose a session resumption setting on future sign-in.
The observations apply individually to the reviewed connections, including
when one endpoint and certificate front several server processes.
[TLS 1.3 post-handshake messages](https://www.rfc-editor.org/rfc/rfc8446.html#section-4.6)

## Stage an exact external principal mapping

The Manager can retain a dormant binding while the production login chain
continues to use Local. Review the external username and transport profile
with the provider administrator. In Manager, obtain the existing account's
ID, current revision and capabilities. Keep a separate enabled Local
administrator for emergency recovery.

Use a root-owned manifest with format `ovs-webui.tacacs-principal-binding.v1`.
It contains `provider_manifest` as a pinned reference to the reviewed
`ovs-webui.tacacs-live-tls.v1` transport manifest, the exact case-sensitive
`external_subject`, the Manager `principal_id` and `principal_revision`,
and the explicitly reviewed `capability_ceiling` array from that account's
Manager permissions. A fully capable Local administrator cannot be the
binding target. The operation records the hashed subject, exact provider
approval and Manager authorization evidence, with an audit entry.

Use the approved maintenance window and stop Manager before staging.

```sh
sudo /usr/libexec/ovs-mgrd --stage-tacacs-principal-binding /etc/ovs-webui/tacacs-binding.json \
  --tacacs-principal-binding-sha256 "$reviewed_binding_manifest_sha256"
```

Invoke `--inspect-tacacs-principal-binding` with the same file and digest to
verify the current staged record. Exact retries preserve the original ID.
Principal, role and auth epoch changes invalidate the review. Changed
subjects or targets cannot replace this staged record, and subjects that
differ only by ASCII case cannot form separate bindings on one provider.
The command writes
no roles or grants and performs no provider connection. Provider activation
still needs a durable trial, verified provider account and realm semantics,
and a separate, verified Local emergency login.

## One-time provider login trial

An approved root operator can test a dedicated provider account before any
change to the authentication chain. Stop Manager first. Start with the same
pinned live review and use the manifest format `ovs-webui.tacacs-pap-trial.v1`
with an exact `trial_principal` for the approved test account. The password is
supplied as one newline-terminated line through an approved anonymous pipe to
standard input. The command reports only the trial
scope, outcome and reason code.

Pass `--qualify-tacacs-login <approved manifest>` and
`--tacacs-live-tls-sha256 <independently reviewed digest>` to the installed
Manager executable. The command requires the mutual TLS controls above,
then performs one bounded PAP exchange on a fresh verified connection.
The connection used for PAP must itself receive a post-handshake ticket for
the admitted client certificate. Session resumption remains disabled.
It reports accepted, rejected, provider error or withheld observation. A
trial creates no Manager grant and leaves the active chain unchanged. Record
the result and keep the separately verified Local sign-in available.

Manager records the start of an approved trial before the connection and
seals its accepted result in the privileged store. A later failed or
interrupted provider exchange leaves the new attempt without acceptance.
The record holds the approved trial manifest digest, Manager auth epoch
and timestamps. The password remains in the private input and exchange.

## Offline cutover readiness review

After staging a binding, a root operator can verify that it uses the same
approved transport as the dedicated login trial. Prepare a separately pinned
manifest with format `ovs-webui.tacacs-cutover-readiness.v1`. Its
`principal_binding` and `login_trial` fields are root-owned file references
with an absolute `path` and independently approved `sha256`. Use the exact
binding manifest already staged in Manager and the approved PAP trial manifest.

```sh
sudo /usr/libexec/ovs-mgrd --inspect-tacacs-cutover-readiness /etc/ovs-webui/tacacs-readiness.json \
  --tacacs-cutover-readiness-sha256 "$reviewed_readiness_manifest_sha256"
```

Run this command with Manager stopped in the approved maintenance window.
Under the offline database guard, it rechecks the exact staged binding,
current auth epoch and capability ceiling, and the enabled Local
administrator record. It requires matching destination, server trust digest
and admitted client manifest digest, and rejects trial subjects that match
the staged external subject exactly or by case. It checks both certificate
chains and signed revocation material at the same instant.

The offline operation uses local approval files and Manager stores and
reports only scope, status and reason. Exit 0 with `inputs-verified` confirms
these checks at review time. Establish provider realm and alias semantics
with the provider administrator. Verify the actual Local emergency sign-in
in a separate session and run the approved provider login trial separately.
Production activation also requires durable policy trial and recovery.

For a planned maintenance window, use `ovs-webui.tacacs-cutover-readiness.v2`
with the same references and a `valid_through` field. Set it to the approved
future end time in UTC, in whole-second RFC 3339 form ending in `Z`. Pin the
whole manifest and pass it to the same root-console command. The v1 format
continues to report point-in-time checks.

The v2 review verifies the same pinned certificate chains and revocation
material at review time and at the requested deadline. The deadline must
precede every issuer CRL's `NextUpdate`. Certificate validity uses the
X.509 endpoints accepted by the existing verifier. Exit 0 with
`window-verified` confirms validity of the supplied material through that
instant. A deadline that is invalid or has passed reports
`TACACS_CUTOVER_WINDOW_INVALID`. Material that is current but expires
within the requested window reports `TACACS_CUTOVER_VALIDITY_INSUFFICIENT`.

Use `ovs-webui.tacacs-cutover-readiness.v3` to also require Manager's
recorded PAP acceptance. Keep the same fields as v2 and add
`trial_observed_since`, the approved earliest trial start in the same UTC
format. Run the approved trial after that time, then run the readiness
review. `trial-window-verified` confirms that the latest completed
acceptance was for the exact pinned trial in the current Manager auth
epoch. A missing, interrupted, superseded or out-of-window result
reports `TACACS_CUTOVER_PAP_TRIAL_UNPROVEN`.

This is an offline observation of the supplied approvals. Provider reachability,
new revocations and changes after review require their own evidence, as do Local
sign-in and a recoverable authentication policy trial.
