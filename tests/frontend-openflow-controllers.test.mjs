import assert from 'node:assert/strict';
import test from 'node:test';
import {
  openFlowControllerCursor, openFlowControllerEvidence, openFlowControllerNext, openFlowControllerPath,
} from '../frontend/src/openflow-controllers.ts';

const uuid = (part) => `11111111-1111-4111-8111-${String(part).padStart(12, '0')}`;
const [generation, snapshot, id, bridge] = [1, 2, 3, 4].map(uuid);
const state = { effective_capabilities: ['state.read', 'inventory.read'] };
const configuration = { effective_capabilities: [...state.effective_capabilities, 'configuration.read'] };
const row = {
  id, instance_generation: generation, resource_kind: 'controller', allowed_actions: [],
  bridge_refs: [{ kind: 'bridge', id: bridge }],
  connection_state: 'connected', reported_role: 'primary', ownership: 'unknown',
  runtime_association: 'endpoint-unverified',
  endpoint_state: 'reported', controller_target: 'ssl:[2001:db8::123]:6653',
  source: {
    provider_id: 'ovsdb', authority: 'ovsdb', freshness: 'fresh', confidence: 'proven',
    observed_at: '2026-12-02T00:00:00.000Z',
  },
};
const page = {
  snapshot_id: snapshot, instance_generation: generation, items: [row],
  next_cursor: 'payload.signature', truncated: false, valid_for_ms: 5_000,
};
const ready = (value) => ({ status: 'ready', value, received: 100, error: '' });
const evidence = (value, session = configuration, now = 101) =>
  openFlowControllerEvidence(ready(value), session, true, '', now);

await test('Controllers paginate through the single bounded read endpoint', () => {
  assert.equal(openFlowControllerCursor(''), '');
  assert.equal(openFlowControllerCursor('?cursor=payload.signature'), 'payload.signature');
  for (const query of ['?cursor=', '?cursor=..', '?cursor=%00', '?cursor=a&cursor=b', '?snapshot=x', '?cursor=a&extra=b'])
    assert.equal(openFlowControllerCursor(query), null);
  assert.equal(openFlowControllerPath(''), '/openflow/controllers?limit=25');
  assert.equal(openFlowControllerPath('payload.signature'), '/openflow/controllers?limit=25&cursor=payload.signature');
  assert.equal(openFlowControllerNext('payload.signature'), '/switching/openflow/controllers?cursor=payload.signature');
});

await test('Controller roles and proven Bridge scope remain independent of endpoint access', () => {
  const result = evidence(page);
  assert.equal(result.state, 'ready');
  assert.deepEqual(result.page.rows[0], {
    id, bridgeIDs: [bridge], connection: 'connected', role: 'primary',
    endpoint: { state: 'reported', target: row.controller_target }, observedAt: row.source.observed_at,
  });
  assert.equal(result.page.next, page.next_cursor);
  assert.deepEqual(evidence(page, state).page.rows[0].endpoint, { state: 'withheld' });
  for (const target of ['unix:/private/management.sock', 'punix:/private/listen.sock', 'ptcp:6653', 'pssl:6653', 'tcp://host', 'ssl:me@host', '<script>']) {
    const projected = evidence({ ...page, items: [{ ...row, controller_target: target }] });
    assert.deepEqual(projected.page.rows[0].endpoint, { state: 'unknown' });
  }
  const withheld = { ...row, endpoint_state: 'withheld', connection_state: 'unknown', reported_role: 'unknown' };
  assert.deepEqual(evidence({ ...page, items: [withheld] }).page.rows[0], {
    id, bridgeIDs: [bridge], connection: 'unknown', role: 'unknown',
    endpoint: { state: 'withheld' }, observedAt: row.source.observed_at,
  });
});

await test('Controllers distinguish complete empty from truncated, protected, stale and invalid evidence', () => {
  assert.deepEqual(evidence({ ...page, items: [], next_cursor: null }), {
    state: 'ready', page: { rows: [], next: null, truncated: false },
  });
  assert.deepEqual(evidence({ ...page, items: [], next_cursor: null, truncated: true }), {
    state: 'ready', page: { rows: [], next: null, truncated: true },
  });
  assert.deepEqual(evidence(page, { effective_capabilities: ['state.read'] }), { state: 'denied' });
  assert.deepEqual(evidence(page, { effective_capabilities: ['inventory.read'] }), { state: 'denied' });
  assert.deepEqual(evidence(page, configuration, 5_100), { state: 'stale' });
  assert.equal(evidence({ ...page, valid_for_ms: 100 }, configuration, 199).state, 'ready');
  assert.deepEqual(evidence({ ...page, valid_for_ms: 100 }, configuration, 200), { state: 'stale' });
  assert.deepEqual(evidence({ ...page, valid_for_ms: undefined }), { state: 'unavailable' });
  assert.deepEqual(openFlowControllerEvidence({ status: 'unavailable', error: 'CONTROLLER_OBSERVATION_STALE' },
    state, true, '', 100), { state: 'stale' });
  assert.deepEqual(openFlowControllerEvidence({ status: 'unavailable', error: 'CONTROLLER_OBSERVATION_UNAVAILABLE' },
    state, true, '', 100), { state: 'unavailable' });
  for (const patch of [
    { resource_kind: 'bridge' },
    { instance_generation: uuid(10) },
    { bridge_refs: [{ kind: 'port', id: bridge }] },
    { ownership: 'local' },
    { runtime_association: 'verified' },
    { runtime_association: undefined },
    { allowed_actions: ['controller.assign'] },
    { source: { ...row.source, confidence: 'unknown' } },
    { reported_role: 'provider-not-qualified' },
  ]) assert.deepEqual(evidence({ ...page, items: [{ ...row, ...patch }] }), { state: 'unavailable' });
  assert.deepEqual(evidence({ ...page, items: [row, row] }), { state: 'unavailable' });
  assert.deepEqual(evidence({ ...page, items: [], instance_generation: null }), { state: 'unavailable' });
  assert.deepEqual(openFlowControllerEvidence(ready(page), state, true, page.next_cursor, 100), { state: 'unavailable' });
});
