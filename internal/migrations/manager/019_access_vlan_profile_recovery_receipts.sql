-- Private Console ledger. Audit is independently retained by the evidence
-- lifecycle, so the linkage must survive Audit pruning.
CREATE TABLE access_vlan_profile_recovery_receipts (
 request_id TEXT PRIMARY KEY CHECK(length(request_id)=36),
 review_digest TEXT NOT NULL CHECK(length(review_digest)=64),
 port_id TEXT NOT NULL CHECK(length(port_id)=36),
 binding_revision TEXT NOT NULL CHECK(length(binding_revision)=36),
 origin TEXT NOT NULL CHECK(origin='linux-root-console'),
 reason TEXT NOT NULL CHECK(reason IN ('owner-disabled','owner-scope-lost')),
 audit_id TEXT NOT NULL UNIQUE CHECK(length(audit_id)=36),
 correlation_id TEXT NOT NULL UNIQUE CHECK(length(correlation_id)=36),
 completed_at_ms INTEGER NOT NULL CHECK(completed_at_ms>0)
) STRICT;
