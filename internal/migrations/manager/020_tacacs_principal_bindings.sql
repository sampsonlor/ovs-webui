CREATE TABLE tacacs_staged_principal_bindings (
 id TEXT PRIMARY KEY,
 provider_sha256 TEXT NOT NULL CHECK(length(provider_sha256)=64),
 subject_sha256 BLOB NOT NULL CHECK(length(subject_sha256)=32),
 subject_collision_sha256 BLOB NOT NULL CHECK(length(subject_collision_sha256)=32),
 principal_id TEXT NOT NULL REFERENCES auth_principals(principal_id),
 principal_revision TEXT NOT NULL,
 authorization_sha256 BLOB NOT NULL CHECK(length(authorization_sha256)=32),
 capability_ceiling BLOB NOT NULL,
 auth_epoch TEXT NOT NULL,
 review_sha256 TEXT NOT NULL CHECK(length(review_sha256)=64),
 created_at INTEGER NOT NULL,
 UNIQUE(provider_sha256,subject_sha256),
 UNIQUE(provider_sha256,subject_collision_sha256),
 UNIQUE(provider_sha256,principal_id)
) STRICT;
