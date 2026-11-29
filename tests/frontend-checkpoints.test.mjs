import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { checkpointEvidence, checkpointLocation } from '../frontend/src/checkpoints.ts';
import { Controller } from '../frontend/src/model.ts';

const checkpoint = '11111111-1111-4111-8111-111111111111';
const port = '22222222-2222-4222-8222-222222222222';
const member = '33333333-3333-4333-8333-333333333333';
const generation = '44444444-4444-4444-8444-444444444444';
const principal = '55555555-5555-4555-8555-555555555555';
const old = '66666666-6666-4666-8666-666666666666';
const confirmedAt = '2026-09-25T05:04:03.001Z';
const digest = '8'.repeat(64);
const listRoute = '/changes/checkpoints';
const detailRoute = `${listRoute}/${checkpoint}`;
const session = { principal_id: principal, effective_capabilities: ['configuration.read', 'inventory.read'] };
const checkpointResource = {
  id: checkpoint, sequence: '32', resource_kind: 'checkpoint', state: 'confirmed',
  instance_generation: generation, allowed_actions: [], sha256: digest, scope: 'standalone-system',
  port_ref: { kind: 'port', id: port }, interface_ref: { kind: 'interface', id: member },
  source: { provider_id: 'mgrd', authority: 'durable-evidence', observed_at: confirmedAt, freshness: 'fresh', confidence: 'proven' },
};
const currentPage = {
  snapshot_id: checkpoint, instance_generation: generation,
  items: [checkpointResource], next_cursor: null, truncated: false,
};
const emptyPage = { ...currentPage, items: [], instance_generation: null };
const view = { id: checkpoint, generation, digest, sequence: '32', confirmedAt, scope: 'standalone-system', portID: port, interfaceID: member };
const storage = { getItem: () => null, setItem() {}, removeItem() {} };

await test('checkpoint projection preserves exact identity and distinguishes empty from stale or malformed evidence', () => {
  assert.deepEqual(checkpointLocation(listRoute), { id: null });
  assert.deepEqual(checkpointLocation(detailRoute), { id: checkpoint });
  assert.equal(checkpointLocation(`${detailRoute}/extra`), null);
  assert.equal(checkpointLocation(`${listRoute}/11111111-1111-7111-8111-111111111111`), null);
  assert.deepEqual(checkpointEvidence(currentPage, null), view);
  assert.equal(checkpointEvidence(emptyPage, null), null);
  assert.deepEqual(checkpointEvidence({ ...checkpointResource, recovery: ['unrelated'] }, checkpoint), view);
  for (const invalid of [
    { ...currentPage, snapshot_id: old }, { ...currentPage, instance_generation: old },
    { ...currentPage, next_cursor: 'foreign' }, { ...currentPage, items: [] },
    { ...currentPage, items: [checkpointResource, checkpointResource] },
  ]) assert.equal(checkpointEvidence(invalid, null), undefined);
  for (const invalid of [
    { ...checkpointResource, id: old }, { ...checkpointResource, allowed_actions: ['restore'] },
    { ...checkpointResource, source: { ...checkpointResource.source, freshness: 'stale' } },
    { ...checkpointResource, port_ref: { kind: 'interface', id: port } },
  ]) assert.equal(checkpointEvidence(invalid, checkpoint), undefined);
});

await test('checkpoint route reads only matching evidence, clears failures, and requires both grants', { timeout: 5000 }, async () => {
  let grants = session.effective_capabilities;
  let current = Response.json(currentPage);
  const reads = [];
  const api = new API(async (path, request) => {
    assert.equal(request.method, 'GET');
    if (path === '/api/v1/session') return Response.json({ ...session, effective_capabilities: grants });
    reads.push(path);
    return current.clone();
  }, storage);
  const list = new Controller(api, listRoute);
  await list.refresh();
  assert.deepEqual(list.state.checkpoint.value, view);
  current = Response.json({ code: 'CHECKPOINT_EVIDENCE_UNAVAILABLE' }, { status: 503 });
  await list.refresh();
  assert.equal(list.state.checkpoint.status, 'unavailable');
  assert.equal(list.state.checkpoint.value, null);
  current = Response.json(emptyPage);
  await list.refresh();
  assert.equal(list.state.checkpoint.status, 'ready');
  assert.equal(list.state.checkpoint.value, null);
  const detail = new Controller(api, detailRoute);
  current = Response.json({ code: 'NOT_FOUND' }, { status: 404 });
  await detail.refresh();
  assert.equal(detail.state.checkpoint.error, 'NOT_FOUND');
  assert.equal(detail.state.checkpoint.value, null);
  assert.deepEqual(reads, ['/api/v1/checkpoints', '/api/v1/checkpoints', '/api/v1/checkpoints', `/api/v1/checkpoints/${checkpoint}`]);
  for (const grant of ['configuration.read', 'inventory.read']) {
    grants = [grant];
    const denied = new Controller(api, detailRoute);
    await denied.refresh();
    assert.equal(denied.state.checkpoint.status, 'denied');
  }
  assert.equal(reads.length, 4);

  grants = session.effective_capabilities;
  current = Response.json(checkpointResource);
  await detail.refresh();
  assert.deepEqual(detail.state.checkpoint.value, view);
  grants = ['configuration.read'];
  const revoked = Promise.withResolvers();
  const stop = detail.store.subscribe((state) => {
    if (state.checkpoint.status === 'denied') revoked.resolve(state);
  });
  try {
    await detail.refresh();
    assert.equal((await revoked.promise).checkpoint.value, null);
    assert.equal(reads.length, 5);
  } finally {
    stop();
  }
});

await test('pending checkpoint evidence cannot follow a different detail route', { timeout: 5000 }, async () => {
  const requestStarted = Promise.withResolvers();
  const detailResponse = Promise.withResolvers();
  const reachedNewRoute = Promise.withResolvers();
  const wrongScopeEvidence = [];
  const controller = new Controller(new API(async (path) => {
    if (path === '/api/v1/session') return Response.json(session);
    if (path === `/api/v1/checkpoints/${checkpoint}`) {
      requestStarted.resolve();
      return detailResponse.promise;
    }
    assert.equal(path, `/api/v1/checkpoints/${old}`);
    return Response.json({ code: 'NOT_FOUND' }, { status: 404 });
  }, storage), detailRoute);
  const refresh = controller.refresh();
  await requestStarted.promise;
  const stop = controller.store.subscribe((state) => {
    if (state.path.endsWith(old)) {
      if (state.checkpoint.value) wrongScopeEvidence.push(state.checkpoint.value.id);
      if (state.checkpoint.status !== 'loading') reachedNewRoute.resolve(state);
    }
  });
  try {
    controller.go(`${listRoute}/${old}`);
    assert.equal(controller.state.checkpoint.value, null);
    detailResponse.resolve(Response.json(checkpointResource));
    await refresh;
    const state = await reachedNewRoute.promise;
    assert.equal(state.checkpoint.value, null);
    assert.equal(state.checkpoint.error, 'NOT_FOUND');
    assert.deepEqual(wrongScopeEvidence, []);
  } finally {
    stop();
  }
});
