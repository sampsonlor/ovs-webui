-- Explicit active associations, independent from Web recipes and Manager
-- confirmation history. Existing transactions never backfill a binding.
CREATE TABLE access_vlan_profile_bindings (
 port_id TEXT PRIMARY KEY REFERENCES identities(management_id) CHECK(length(port_id)=36),
 generation TEXT NOT NULL REFERENCES generations(id) CHECK(length(generation)=36),
 ovs_uuid TEXT NOT NULL CHECK(length(ovs_uuid)=36),
 owner_id TEXT NOT NULL REFERENCES principals(id) CHECK(length(owner_id)=36),
 revision TEXT NOT NULL UNIQUE CHECK(length(revision)=36),
 profile_id TEXT NOT NULL CHECK(length(profile_id)=36),
 profile_revision TEXT NOT NULL CHECK(length(profile_revision)=36),
 managed_field TEXT NOT NULL CHECK(managed_field='Port.tag'),
 vlan_tag INTEGER NOT NULL CHECK(vlan_tag BETWEEN 1 AND 4094),
 transaction_id TEXT NOT NULL REFERENCES safe_applies(id) CHECK(length(transaction_id)=36),
 bound_at_ms INTEGER NOT NULL CHECK(bound_at_ms>0),
 UNIQUE(generation,ovs_uuid)
) STRICT;
