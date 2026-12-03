# Native TACACS+ TLS qualification

The qualification uses a pinned tac_plus-ng source archive in disposable Ubuntu 24.04 amd64 and arm64 jobs. Its MAVIS shared library is staged in a private runpath. The loopback-only namespace has no interfaces other than `lo`. It starts the server and client without elevated privileges inside that namespace. The single synthetic user has a local profile for password authentication whose command authorization script denies access. Certificates, synthetic credentials, configuration and captured process output remain in an ephemeral private directory. The artifact records build identities and approved test outcomes.

The client uses TLS 1.3, checks the configured exact peer SAN and independently pinned CA and direct CRL, and sends PAP credentials only once the server certificate has passed those checks. The range includes correct and incorrect credentials, untrusted and revoked server certificates, missing and untrusted client certificates, timeout and refusal, TLS 1.2 rejection and destinations outside the lab allowlist.

The server validates the client certificate chain. The fixture first authenticates using a distinct CA-signed client certificate. A separate installer verifies a pinned full, direct, signed CRL against its exact issuer and client. Missing, expired, foreign and modified lists leave the marker directory empty. A fresh, correctly signed list can publish an empty marker for the exact revoked issuer AKI and serial under `tls crl-dir`. The native server then refuses that certificate before PAP, while the unlisted client from the same issuer still authenticates. This exercises the importer and the pinned server's marker check during one short-lived fixture run. Production requires continuous CRL freshness and a controlled policy for activating, replacing and withdrawing revocation data, plus Manager principal binding, Local emergency access and durable authentication policy recovery.

[Applicable certificate requirements](https://www.rfc-editor.org/rfc/rfc9887.html#section-3.4) · [Pinned marker handling](https://github.com/tacplus-ng/event-driven-servers/blob/27afb13b003d2cf198124a81968f97481d846809/tac_plus-ng/main.c#L1050-L1170) · [Pinned TLS configuration](https://github.com/tacplus-ng/event-driven-servers/blob/27afb13b003d2cf198124a81968f97481d846809/tac_plus-ng/config.c#L2260-L2264)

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
