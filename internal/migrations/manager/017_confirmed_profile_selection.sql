-- Scope historical Profile evidence before decoding private execution plans.
-- The index selects candidates only. The reader verifies the original signed
-- Candidate, retained validation and confirmed Safe Apply outcome.
CREATE INDEX field_execution_profile_origin ON field_executions(
 owner_id,
 CASE WHEN json_valid(CAST(document AS TEXT)) THEN json_extract(CAST(document AS TEXT), '$.plan.envelope.candidate.intents[0].access_vlan_profile_origin.profile_id') END,
 CASE WHEN json_valid(CAST(document AS TEXT)) THEN json_extract(CAST(document AS TEXT), '$.plan.envelope.candidate.intents[0].access_vlan_profile_origin.profile_revision') END,
 id
) WHERE state='succeeded';
