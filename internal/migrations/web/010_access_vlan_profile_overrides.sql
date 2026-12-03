-- Events and pointers are private to the workspace owner. The Manager binding
-- revision is the lifecycle namespace, including after a clear or a detach.
CREATE TABLE access_vlan_profile_override_events (
 id TEXT PRIMARY KEY CHECK(length(id)=36),
 owner_id TEXT NOT NULL CHECK(length(owner_id)=36),
 binding_revision TEXT NOT NULL CHECK(length(binding_revision)=36),
 port_id TEXT NOT NULL CHECK(length(port_id)=36),
 generation TEXT NOT NULL CHECK(length(generation)=36),
 ovs_uuid TEXT NOT NULL CHECK(length(ovs_uuid)=36),
 request_epoch TEXT NOT NULL CHECK(length(request_epoch)=36),
 request_id TEXT NOT NULL CHECK(length(request_id)=36),
 action TEXT NOT NULL CHECK(action IN ('accept-current','clear')),
 prior_tag INTEGER CHECK(prior_tag BETWEEN 1 AND 4094),
 tag INTEGER CHECK(tag BETWEEN 1 AND 4094),
 target_revision TEXT CHECK(length(target_revision)=64),
 created_at_ms INTEGER NOT NULL CHECK(created_at_ms>0),
 CHECK((action='accept-current' AND tag IS NOT NULL AND target_revision IS NOT NULL)
    OR (action='clear' AND tag IS NULL AND target_revision IS NULL AND prior_tag IS NOT NULL)),
 UNIQUE(owner_id,request_epoch,request_id),
 UNIQUE(owner_id,binding_revision,id)
) STRICT;
CREATE TABLE access_vlan_profile_overrides (
 owner_id TEXT NOT NULL,
 binding_revision TEXT NOT NULL,
 event_id TEXT NOT NULL UNIQUE,
 PRIMARY KEY(owner_id,binding_revision),
 FOREIGN KEY(owner_id,binding_revision,event_id)
   REFERENCES access_vlan_profile_override_events(owner_id,binding_revision,id)
) STRICT;
