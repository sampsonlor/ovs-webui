import test from 'node:test';
import assert from 'node:assert/strict';
import { confirmedProfileFilterFor, confirmedProfileRevisionStatus, profileApplicationEvidence, profileApplicationScope } from '../frontend/src/profile-application-evidence.ts';

const id = n => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const transaction = {
  id: id(1), instance_generation: id(2), candidate_id: id(3), candidate_revision: id(4),
  validation_id: id(5), safe_apply: 'confirmed', commit_outcome: 'committed', applied_outcome: 'applied',
};
const path = '/changes/transactions/' + transaction.id;
const session = {
  principal_id: id(10), csrf_token: 'synthetic', request_epochs: { workspace: id(12) },
  effective_capabilities: ['configuration.read', 'workspace.read', 'inventory.read', 'state.read'],
};
const evidence = {
  proof: {
    transaction_id: transaction.id, validation_id: id(5), candidate_id: id(3), candidate_revision: id(4), intent_id: id(6),
    port: { management_id: id(7), ovs_uuid: id(8), instance_generation: transaction.instance_generation, table: 'Port' },
    origin: { profile_id: id(13), profile_revision: id(14), target_revision: 'a'.repeat(64) },
    applied_vlan_tag: 120, confirmed_at: '2026-12-03T02:06:03.123456789Z',
  },
  comparison: { state: 'drifted', reason: 'PROFILE_TAG_DIFFERS', observed_vlan_tag: 121 },
};

void test('confirmed profile evidence requires its exact scope and current read authority', () => {
  const scope = profileApplicationScope(path, session, transaction);
  assert.ok(scope);
  assert.notEqual(profileApplicationScope(path, { ...session, principal_id: id(11) }, transaction), scope);
  assert.equal(profileApplicationScope(path, { ...session, effective_capabilities: session.effective_capabilities.slice(0, -1) }, transaction), '');
  assert.equal(profileApplicationScope('/changes/transactions/' + id(99), session, transaction), '');
  assert.equal(profileApplicationScope(path, session, { ...transaction, safe_apply: 'rolled-back' }), '');
});

void test('confirmed profile filters never carry private revisions across owners or workspace epochs', () => {
  const active = { id: id(13), revision: id(14), principal: session.principal_id,
    workspaceEpoch: session.request_epochs.workspace };
  assert.deepEqual(confirmedProfileFilterFor(session, active), active);
  assert.equal(confirmedProfileFilterFor({ ...session, principal_id: id(15) }, active), null);
  assert.equal(confirmedProfileFilterFor({ ...session, request_epochs: { workspace: id(17) } }, active), null);
  assert.equal(confirmedProfileFilterFor({ ...session, effective_capabilities: ['inventory.read', 'state.read'] }, active), null);
});

void test('confirmed profile evidence preserves the applied and observed tag with exact transaction identity', () => {
  assert.deepEqual(profileApplicationEvidence(evidence, transaction), evidence);
  assert.equal(profileApplicationEvidence(evidence, { ...transaction, id: id(99) }), null);
  assert.equal(profileApplicationEvidence(evidence, { ...transaction, validation_id: id(99) }), null);
  assert.equal(profileApplicationEvidence(evidence, { ...transaction, instance_generation: id(99) }), null);
  const compare = (state, reason, observed_vlan_tag) => ({ ...evidence, comparison: { state, reason, observed_vlan_tag } });
  assert.ok(profileApplicationEvidence(compare('matches', 'PROFILE_TAG_MATCHES', 120), transaction));
  assert.ok(profileApplicationEvidence(compare('unknown', 'PROFILE_GENERATION_CHANGED', null), transaction));
  assert.equal(profileApplicationEvidence(compare('drifted', 'PROFILE_TAG_DIFFERS', 120), transaction), null);
  assert.equal(profileApplicationEvidence(compare('matches', 'PROFILE_TAG_DIFFERS', 120), transaction), null);
  assert.equal(profileApplicationEvidence(compare('unsupported', 'PROFILE_CURRENT_UNSUPPORTED', 121), transaction), null);
});

void test('saved recipe revisions are compared independently of confirmed native state', () => {
  const origin = evidence.proof.origin;
  const saved = { id: origin.profile_id, revision: origin.profile_revision, version: 1,
    managed_field: 'Port.tag', name: 'synthetic current recipe', vlan_tag: 120 };
  const newer = { ...saved, revision: id(16), version: 2, vlan_tag: 122 };
  assert.equal(confirmedProfileRevisionStatus(origin, { items: [saved] }), 'current');
  assert.equal(confirmedProfileRevisionStatus(origin, { items: [newer] }), 'outdated');
  assert.equal(confirmedProfileRevisionStatus(origin, { items: [{ ...newer, id: id(18) }] }), 'unknown');
  assert.equal(confirmedProfileRevisionStatus(origin, { items: [saved, newer] }), 'unknown');
});
