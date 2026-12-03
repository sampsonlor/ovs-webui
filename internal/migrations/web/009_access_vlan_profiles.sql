-- A Profile is Web-owned desired configuration. Native associations and
-- application evidence belong to the Manager and have independent lifetimes.
CREATE TABLE access_vlan_profile_revisions (
 owner_id TEXT NOT NULL CHECK(length(owner_id)=36),
 profile_id TEXT NOT NULL CHECK(length(profile_id)=36),
 version INTEGER NOT NULL CHECK(version BETWEEN 1 AND 16),
 revision TEXT NOT NULL CHECK(length(revision)=36),
 name TEXT NOT NULL CHECK(length(name) BETWEEN 1 AND 64),
 vlan_tag INTEGER NOT NULL CHECK(vlan_tag BETWEEN 1 AND 4094),
 PRIMARY KEY(owner_id,profile_id,version),
 UNIQUE(owner_id,profile_id,revision)
) STRICT;
