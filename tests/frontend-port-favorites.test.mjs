import assert from 'node:assert/strict';
import test from 'node:test';
import { API } from '../frontend/src/api.ts';
import { Controller } from '../frontend/src/model.ts';
import {
  canReadPortFavorites, currentFavoritePortPage, favoritePortOnPage, portFavoriteStorageKey,
  readPortFavorites, savePortFavorites, verifiedFavoritePort,
} from '../frontend/src/port-favorites.ts';

const uuid = (n) => `11111111-1111-4111-8111-${String(n).padStart(12, '0')}`;
const [owner, other, generation, snapshot, port, epoch] = [1, 2, 3, 4, 5, 6].map(uuid);
const saved = { id: port, generation };
const allowed = {
  principal_id: owner, effective_capabilities: ['state.read', 'inventory.read'],
  csrf_token: 'fixture-only', request_epochs: { management: epoch, workspace: epoch },
};
const source = {
  provider_id: 'ovsdb', authority: 'ovsdb', freshness: 'fresh', confidence: 'proven', observed_at: '2026-12-02T00:00:00Z',
};
const row = {
  id: port, management_id: port, instance_generation: generation, name: 'current-native-name',
  resource_kind: 'port', source,
};
const current = { snapshot_id: snapshot, instance_generation: generation, items: [row], source, availability: 'complete' };
const load = (value, received = 100) => ({ status: 'ready', value, error: '', received });
function storage() {
  const data = new Map();
  return { getItem: key => data.get(key) ?? null, setItem: (key, value) => { data.set(key, value); }, removeItem: key => data.delete(key) };
}

await test('favorites are local, versioned for an exact authenticated account and store only immutable IDs', () => {
  const local = storage();
  assert.equal(canReadPortFavorites(allowed), true);
  assert.equal(canReadPortFavorites({ ...allowed, effective_capabilities: ['inventory.read'] }), false);
  assert.equal(canReadPortFavorites({ ...allowed, principal_id: 'anonymous' }), false);
  assert.equal(portFavoriteStorageKey(null), null);
  assert.equal(savePortFavorites(local, owner, [{ ...saved, name: 'private name', address: 'not stored' }]), true);
  assert.deepEqual(JSON.parse(local.getItem(portFavoriteStorageKey(owner))), [saved]);
  assert.deepEqual(readPortFavorites(local, other), []);
  assert.deepEqual(readPortFavorites(local, null), []);
  local.setItem(portFavoriteStorageKey(owner), JSON.stringify([
    saved, saved, { id: '../unsafe', generation }, { id: uuid(20), generation, name: 'extra' },
  ]));
  assert.deepEqual(readPortFavorites(local, owner), [saved, { id: uuid(20), generation }]);
  local.setItem(portFavoriteStorageKey(owner), '{invalid');
  assert.deepEqual(readPortFavorites(local, owner), []);
});

await test('current and persisted favorites never bind to a same-name replacement or stale source', () => {
  assert.deepEqual(favoritePortOnPage(currentFavoritePortPage(load(current), 500), saved), row);
  assert.equal(favoritePortOnPage({ ...current, items: [row, row] }, saved), null);
  assert.equal(favoritePortOnPage({ ...current, instance_generation: uuid(13) }, saved), null);
  assert.equal(favoritePortOnPage({ ...current, items: [] }, saved), null);
  assert.equal(currentFavoritePortPage(load({ ...current, source: { ...source, freshness: 'stale' } }), 200), null);
  assert.equal(currentFavoritePortPage(load(current), 5_101), null);
  assert.equal(verifiedFavoritePort({ ...row, id: uuid(10), management_id: uuid(10) }, saved), false);
  assert.equal(verifiedFavoritePort({ ...row, instance_generation: uuid(13) }, saved), false);
  assert.equal(verifiedFavoritePort({ ...row, source: { ...source, confidence: 'partial' } }, saved), false);
});

await test('explicit favorite verification allows one exact read and discards a late old-session result', async () => {
  const reads = [];
  let deliver;
  const pending = new Promise(resolve => { deliver = resolve; });
  const api = new API(async (url, options) => {
    assert.equal(options.method, 'GET');
    reads.push(url);
    return pending;
  }, storage());
  api.session = allowed;
  const controller = new Controller(api, '/ports');
  controller.state = { ...controller.state, sessionReady: true, session: allowed };
  const first = controller.verifyFavoritePort(saved);
  assert.equal(await controller.verifyFavoritePort(saved), 'busy');
  controller.state = {
    ...controller.state, session: { ...allowed, csrf_token: 'different-credential' },
  };
  deliver(Response.json(row));
  assert.equal(await first, 'changed');
  assert.deepEqual(reads, [`/api/v1/ports/${port}`]);
});

await test('favorite verification confirms only the exact current native row and preserves unresolvable entries', async () => {
  let response = Response.json(row);
  const api = new API(async () => response, storage());
  api.session = allowed;
  const controller = new Controller(api, '/ports');
  controller.state = { ...controller.state, sessionReady: true, session: allowed };
  assert.equal(await controller.verifyFavoritePort(saved), 'verified');
  response = Response.json({ ...row, instance_generation: uuid(20) });
  assert.equal(await controller.verifyFavoritePort(saved), 'unavailable');
  response = Response.json({ code: 'NOT_FOUND' }, { status: 404 });
  assert.equal(await controller.verifyFavoritePort(saved), 'missing');
  controller.state = { ...controller.state, sessionReady: false };
  assert.equal(await controller.verifyFavoritePort(saved), 'changed');
});
