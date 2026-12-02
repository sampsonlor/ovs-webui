import test from 'node:test';
import assert from 'node:assert/strict';
import { workspaceDrift } from '../frontend/src/workspace-drift.ts';

const uuid = (n) => `11111111-1111-4111-8111-${String(n).padStart(12, '0')}`;
const [id, generation, snapshot, epoch, intent, otherIntent] = [1, 2, 3, 4, 5, 6].map(uuid);
const session = { effective_capabilities: ['workspace.read'], request_epochs: { workspace: epoch } };
const row = {
  object: { management_id: uuid(7), ovs_uuid: uuid(8), table: 'Port', instance_generation: generation },
  intent_id: intent, field: 'tag', operation: 'port.vlan.set',
  before: 10, current: 10, after: 20, authority: 'ovsdb-configuration', conflict: false,
};
const candidate = {
  id, revision: uuid(9), state: 'dirty', consumed_by: null, instance_generation: generation, base_config_revision: 'original',
  intents: [{ intent_id: intent }],
  current_instance_generation: generation, current_config_revision: 'revision-2',
  conflict_snapshot_id: snapshot, diff: [row], checks: [], diff_truncated: false,
};
const read = (value) => ({
  status: 'ready', received: 100, value: { candidate: value, request_epochs: { workspace: epoch } },
});
const evidence = (value) => workspaceDrift(read(value), session, true, 200);

await test('a complete Candidate snapshot proves only scoped conflict absence', () => {
  assert.deepEqual(evidence(candidate), {
    state: 'clear',
    review: {
      id, revision: candidate.revision, snapshot, generation, currentRevision: 'revision-2',
      checks: [], fields: [],
    },
  });
  assert.deepEqual(evidence(null), { state: 'empty' });
  assert.deepEqual(evidence({ ...candidate, state: 'empty', intents: [] }), { state: 'empty' });
  assert.equal(evidence({ ...candidate, state: 'staged' }).state, 'clear');
  for (const patch of [
    { conflict_snapshot_id: null },
    { current_config_revision: '' },
    { current_instance_generation: uuid(20) },
    { diff: [] },
    { diff: [{ ...row, current: undefined }] },
    { consumed_by: { kind: 'transaction', id } },
    { checks: undefined },
    { state: 'provider-new-state' },
    { diff_truncated: undefined },
    { intents: [{ intent_id: intent }, { intent_id: otherIntent }] },
    { diff: [{ ...row, intent_id: otherIntent }] },
  ]) assert.deepEqual(evidence({ ...candidate, ...patch }), { state: 'unknown' });
  assert.deepEqual(evidence(undefined), { state: 'unknown' });
});

await test('marked conflicts keep their full intent context and exact native current values', () => {
  const mark = { ...row, current: null, conflict: true };
  const sameIntent = { ...row, field: 'vlan_mode', current: 'access' };
  const positiveAbsence = { ...row, intent_id: otherIntent, operation: 'bridge.create-isolated', current: 'absent', conflict: true };
  const separate = { ...row, intent_id: otherIntent, operation: 'bridge.create-isolated', current: 'absent' };
  const check = { code: 'FIELD_CONFLICT', state: 'blocked', reason: 'FIELD_CONFLICT', intent_id: intent };
  const conflict = evidence({
    ...candidate, state: 'conflict', intents: [{ intent_id: intent }, { intent_id: otherIntent }],
    diff: [mark, sameIntent, separate], checks: [check],
  });
  assert.equal(conflict.state, 'conflict');
  assert.deepEqual(conflict.review.fields, [mark, sameIntent]);
  assert.deepEqual(conflict.review.checks, [check]);
  assert.equal(conflict.review.fields[0].current, null);
  const explicitAbsence = evidence({
    ...candidate, state: 'conflict', intents: [{ intent_id: intent }, { intent_id: otherIntent }],
    diff: [mark, positiveAbsence], checks: [check],
  });
  assert.deepEqual(explicitAbsence.review.fields.map(field => field.current), [null, 'absent']);
  const reconciliation = evidence({
    ...candidate, state: 'reconciliation-required', diff: [row], checks: [check],
  });
  assert.equal(reconciliation.state, 'reconciliation-required');
  assert.equal(reconciliation.review.snapshot, snapshot);
  assert.deepEqual(reconciliation.review.fields, []);
  assert.deepEqual(reconciliation.review.checks, [check]);
});

await test('authority loss and incomplete or stale reads do not expose prior comparison rows', () => {
  const load = read(candidate);
  assert.deepEqual(workspaceDrift(load, session, false, 200), { state: 'loading' });
  assert.deepEqual(workspaceDrift(load, { ...session, effective_capabilities: [] }, true, 200), { state: 'withheld' });
  assert.deepEqual(workspaceDrift(load, { ...session, request_epochs: { workspace: uuid(10) } }, true, 200), { state: 'withheld' });
  assert.deepEqual(workspaceDrift({ ...load, status: 'denied' }, session, true, 200), { state: 'withheld' });
  assert.deepEqual(workspaceDrift({ ...load, status: 'loading' }, session, true, 200), { state: 'loading' });
  assert.deepEqual(workspaceDrift({ ...load, status: 'unavailable' }, session, true, 200), { state: 'unavailable' });
  assert.deepEqual(workspaceDrift(load, session, true, 5_101), { state: 'stale' });
  assert.deepEqual(evidence({ ...candidate, state: 'stale', conflict_snapshot_id: null }), { state: 'stale' });
  assert.deepEqual(evidence({ ...candidate, state: 'review-limited', conflict_snapshot_id: null, diff_truncated: true }), { state: 'truncated' });
});
