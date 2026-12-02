import assert from 'node:assert/strict';
import test from 'node:test';
import { backupRestoreEvidence, canReadBackupRestore } from '../frontend/src/backup-restore.ts';

const generation = '11111111-1111-4111-8111-111111111111';
const observedAt = '2026-12-02T00:00:00Z';
const permitted = { effective_capabilities: ['inventory.read', 'backup.create'] };
const current = {
  resource_kind: 'inventory', instance_generation: generation, availability: 'complete',
  reconciliation_state: 'confirmed', lifecycle_reason: 'continuity-proven',
  configuration_ready: false,
  source: { provider_id: 'ovsdb', authority: 'ovsdb', freshness: 'fresh', confidence: 'proven', observed_at: observedAt },
  reviewed_evidence_digest: 'private-review-digest',
  continuity_evidence: { root_uuid: 'withheld-root-uuid' },
};
const pending = {
  ...current, reconciliation_state: 'reconciliation-required',
  lifecycle_reason: 'management-restore', availability: 'degraded',
  source: { ...current.source, confidence: 'partial' },
};
const read = (value) => ({ status: 'ready', value, received: 100, error: '' });
const evidence = (value, now = 200) => backupRestoreEvidence(read(value), permitted, true, now);
const scope = { generation, observedAt };

await test('backup and restore observations require inventory and a canonical backup privilege', () => {
  for (const capabilities of [
    [], ['inventory.read'], ['backup.create'], ['backup.restore'],
    ['inventory.read', 'configuration.read'], ['inventory.read', 'backup.read'],
  ]) {
    const session = { effective_capabilities: capabilities };
    assert.equal(canReadBackupRestore(session), false);
    assert.deepEqual(backupRestoreEvidence(read(current), session, true, 200), { state: 'denied' });
  }
  assert.equal(canReadBackupRestore(permitted), true);
  assert.equal(canReadBackupRestore({ effective_capabilities: ['inventory.read', 'backup.restore'] }), true);
  assert.deepEqual(backupRestoreEvidence(read(current), permitted, false, 200), { state: 'loading' });
});

await test('only a fresh exact management restore marker is presented as waiting for restore reconciliation', () => {
  assert.deepEqual(evidence(current), { state: 'current', scope });
  assert.deepEqual(evidence(pending), { state: 'restore-pending', scope });
  assert.deepEqual(evidence({ ...pending, lifecycle_reason: 'database-file-replaced-or-rewound' }),
    { state: 'other-reconciliation', scope });
  assert.deepEqual(evidence({ ...pending, source: { ...pending.source, freshness: 'stale' } }),
    { state: 'stale', scope });
  assert.deepEqual(evidence(pending, 5_101), { state: 'stale', scope });
});

await test('missing scope, malformed authority and inconsistent status withhold restore conclusions', () => {
  for (const patch of [
    { instance_generation: null },
    { lifecycle_reason: 'management-restore' },
    { availability: 'unavailable' },
    { source: { ...current.source, provider_id: 'mgrd' } },
    { source: { ...current.source, confidence: 'unknown' } },
    { source: { ...current.source, observed_at: null } },
    { source: { ...current.source, freshness: 'unknown' } },
  ]) assert.deepEqual(evidence({ ...current, ...patch }), { state: 'unavailable' });
  assert.deepEqual(backupRestoreEvidence({ ...read(current), status: 'unavailable' }, permitted, true, 200),
    { state: 'unavailable' });
  assert.deepEqual(backupRestoreEvidence({ ...read(current), status: 'denied' }, permitted, true, 200),
    { state: 'denied' });
});
