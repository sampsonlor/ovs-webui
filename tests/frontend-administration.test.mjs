import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { Controller } from '../frontend/src/model.ts';
import { checkedSecurityPage, securityEndpoint } from '../frontend/src/administration.ts';
import { formatTime, intentCount, readPreferences, savePreferences } from '../frontend/src/preferences.ts';
import { checkedSearch, checkedTopology, searchEndpoint, topologyEndpoint } from '../frontend/src/navigation-query.ts';
import { bondEndpoint, checkedSwitchingBonds, checkedSwitchingOverview } from '../frontend/src/switching-read.ts';

const admin = '11111111-1111-4111-8111-111111111111';
const reader = '22222222-2222-4222-8222-222222222222';
const target = '33333333-3333-4333-8333-333333333333';
const snapshot = '44444444-4444-4444-8444-444444444444';
const fixtureSource = {
  provider_id: 'ovsdb', authority: 'OVSDB', observed_at: null,
  freshness: 'fresh', confidence: 'proven',
};
function storage() {
  const data = new Map();
  return {
    getItem: (key) => data.get(key) ?? null,
    setItem: (key, value) => data.set(key, value),
    removeItem: (key) => data.delete(key),
  };
}
const json = (value, status = 200) =>
  new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } });

void test('display preferences carry browser defaults and preserve account isolation', () => {
  const data = storage();
  data.setItem('ovs.depth', 'expert');
  const anonymous = { locale: 'zh-CN', theme: 'light', depth: 'standard' };
  const signedIn = { locale: 'en-US', theme: 'dark', depth: 'expert' };
  assert.equal(readPreferences(data, null).depth, 'expert');
  assert.ok(savePreferences(data, null, anonymous));
  assert.ok(savePreferences(data, admin, signedIn));
  assert.deepEqual(readPreferences(data, admin), signedIn);
  assert.deepEqual(readPreferences(data, reader), anonymous);
  assert.deepEqual(readPreferences(data, null), anonymous);
  data.setItem('ovs.preferences.v1.' + admin, '{');
  assert.deepEqual(readPreferences(data, admin), anonymous);
  assert.equal(savePreferences(null, reader, anonymous), false);
  assert.equal(formatTime('zh-CN', 'invalid'), null);
  assert.ok(formatTime('zh-CN', '2026-11-02T12:00:00Z'));
  assert.equal(intentCount('en-US', 1), '1 intent');
  assert.equal(intentCount('en-US', 2), '2 intents');
});

void test('administration loads scoped records through their exact capability and discards a revoked view', async () => {
  const calls = [];
  let permission = ['access.users.manage'];
  let status = 200;
  const user = { id: target, username: 'test-account', disabled: false, role_ids: [], revision: '1' };
  const recordPage = { snapshot_id: snapshot, items: [user], next_cursor: null, truncated: false };
  const api = new API(async (url) => {
    calls.push(url);
    if (url.endsWith('/session')) return json({ principal_id: admin, effective_capabilities: permission });
    if (status === 403) return json({ code: 'CAPABILITY_DENIED' }, status);
    return json(recordPage);
  }, storage());
  const controller = new Controller(api, '/admin/access/users?filter=a%26b');
  await controller.refresh();
  assert.equal(controller.state.security.value?.data.items[0]?.id, target);
  assert.deepEqual(calls, ['/api/v1/session', '/api/v1/users?filter=a%26b&limit=25']);
  status = 403;
  await controller.refresh();
  assert.equal(controller.state.security.value, null);
  assert.equal(controller.state.sessionReady, false);
  permission = ['access.tokens.self'];
  const unauthorized = new Controller(api, '/admin/access/users');
  calls.length = 0;
  await unauthorized.refresh();
  assert.deepEqual(calls, ['/api/v1/session']);
  assert.equal(unauthorized.state.security.status, 'denied');
  assert.equal(checkedSecurityPage('users', { ...recordPage, items: [user, user] }), null);
  assert.equal(checkedSecurityPage('tokens', recordPage), null);
  assert.equal(securityEndpoint('roles', '?view=roles&cursor=sealed&limit=100'), '/roles?cursor=sealed&limit=25');
});

void test('search only links authorized result groups and uses bounded encoded parameters', () => {
  assert.equal(searchEndpoint('?q=a%26b&kind=bridge&cursor=sealed&limit=100'), '/search?q=a%26b&kind=bridge&cursor=sealed&limit=25');
  assert.equal(searchEndpoint('?q=a%00b'), null);
  const ref = { kind: 'bridge', id: target };
  const hit = {
    id: target, resource_kind: 'bridge', resource_ref: ref, source: fixtureSource,
    label: 'bridge-a', state: 'observed', instance_generation: snapshot, ovs_uuid: admin,
    sequence: '1', allowed_actions: [],
  };
  const group = { kind: 'bridge', matched: 1, availability: 'complete', source: fixtureSource, truncated: false };
  const page = { snapshot_id: snapshot, instance_generation: snapshot, items: [hit], groups: [group], next_cursor: null, truncated: false };
  assert.deepEqual(checkedSearch(page), page);
  assert.equal(checkedSearch({ ...page, groups: [] }), null);
  assert.equal(checkedSearch({ ...page, instance_generation: admin }), null);
  assert.equal(checkedSearch({ ...page, items: [{ ...hit, resource_ref: { kind: 'job', id: target } }] }), null);
});

void test('local topology requires the selected anchor, same generation and direct native relationship', async () => {
  const anchor = { kind: 'bridge', id: target };
  const port = { kind: 'port', id: reader };
  assert.equal(topologyEndpoint('?kind=bridge&id=' + target), '/topology?kind=bridge&id=' + target);
  assert.equal(topologyEndpoint('?kind=bridge&id=../health'), null);
  const anchorNode = { name: 'bridge-a', resource_ref: anchor, source: fixtureSource, instance_generation: snapshot, ovs_uuid: admin };
  const portNode = { ...anchorNode, name: 'port-b', resource_ref: port, ovs_uuid: reader };
  const link = { from: anchor, to: port, kind: 'bridge-port', source: fixtureSource };
  const graph = {
    id: admin, resource_kind: 'local-topology', state: 'complete', sequence: '1', allowed_actions: [], source: fixtureSource,
    scope: 'one-hop-local', availability: 'complete', instance_generation: snapshot,
    anchor: anchorNode, nodes: [anchorNode, portNode], links: [link], observations: [], sources: [], truncated: false,
  };
  assert.deepEqual(checkedTopology(graph, anchor), graph);
  assert.equal(checkedTopology(graph, port), null);
  assert.equal(checkedTopology({ ...graph, links: [{ ...link, from: port }] }, anchor), null);
  assert.equal(checkedTopology({ ...graph, nodes: [anchorNode, { ...portNode, instance_generation: admin }] }, anchor), null);
  const calls = [];
  const controller = new Controller(new API(async (url) => {
    calls.push(url);
    return url.endsWith('/session') ? json({
      principal_id: admin, effective_capabilities: ['state.read', 'inventory.read'],
    }) : json(graph);
  }, storage()), '/visibility/local-topology?kind=bridge&id=' + target);
  await controller.refresh();
  assert.deepEqual(calls, ['/api/v1/session', '/api/v1/topology?kind=bridge&id=' + target]);
  assert.equal(controller.state.localTopology.value?.links.length, 1);
});

void test('approved direct URLs reuse formal inventory and change workflows alongside legacy links', () => {
  const api = new API(async () => { throw new Error('This test only resolves a route.'); }, storage());
  for (const [entry, existing] of [
    ['/switching/bridges', '/bridges'],
    ['/switching/ports/' + target, '/ports/' + target],
    ['/switching/interfaces', '/interfaces'],
    ['/changes/workspace', '/changes/candidate'],
    ['/changes/workspace/diff', '/changes/validations'],
    ['/changes/apply/' + target, '/changes/transactions/' + target],
    ['/admin/configuration', '/admin/configuration-transfer'],
    ['/switching/spanning-tree', '/switching/spanning-tree'],
    ['/switching/portside', '/switching/portside'],
  ]) {
    const controller = new Controller(api, entry + '?filter=test');
    assert.equal(controller.state.path, existing, entry);
    assert.equal(controller.state.query, '?filter=test', entry);
  }
});

void test('switching overview only counts authoritative native rows and keeps unknown distinct from zero', async () => {
  const inventory = {
    resource_kind: 'inventory', availability: 'complete', reason: '', source: fixtureSource,
    instance_generation: snapshot, reconciliation_state: 'confirmed',
    coverage: { state: 'complete-for-selected-columns', row_counts: { Bridge: 1, Port: 0 } },
  };
  assert.deepEqual(checkedSwitchingOverview(inventory)?.rows, { Bridge: 1, Port: 0 });
  assert.deepEqual(checkedSwitchingOverview({
    ...inventory, source: { ...fixtureSource, freshness: 'stale' }, availability: 'degraded',
  })?.rows, {});
  const calls = [];
  const controller = new Controller(new API(async (url) => {
    calls.push(url);
    return url.endsWith('/session') ? json({ principal_id: reader, effective_capabilities: ['inventory.read'] })
      : json(inventory);
  }, storage()), '/switching');
  await controller.refresh();
  assert.deepEqual(calls, ['/api/v1/session', '/api/v1/inventory']);
  assert.equal(controller.state.switchingOverview.value?.reconciliation, 'confirmed');
});

void test('Bond browsing preserves encoded scope, proven membership and independent permissions', async () => {
  const row = {
    management_id: target, instance_generation: snapshot, kind: 'bond', name: 'test-bond',
    bridge_ref: { kind: 'bridge', id: admin }, member_refs: [{ kind: 'interface', id: reader }, { kind: 'interface', id: snapshot }],
    bond_mode: 'balance-tcp', lacp: 'active',
  };
  const list = {
    snapshot_id: admin, instance_generation: snapshot, items: [row], next_cursor: null, truncated: false,
    availability: 'complete', reason: '', source: fixtureSource,
  };
  assert.equal(bondEndpoint('?filter=a%26b&cursor=sealed&limit=500'), '/bonds?filter=a%26b&cursor=sealed&limit=25');
  assert.equal(checkedSwitchingBonds(list)?.items[0].name, 'test-bond');
  assert.equal(checkedSwitchingBonds({ ...list, items: [] })?.items.length, 0);
  assert.equal(checkedSwitchingBonds({ ...list, items: [{ ...row, kind: 'single' }] }), null);
  assert.equal(checkedSwitchingBonds({ ...list, items: [{ ...row, instance_generation: admin }] }), null);
  for (const permitted of [true, false]) {
    const calls = [];
    const controller = new Controller(new API(async (url) => {
      calls.push(url);
      return url.endsWith('/session') ? json({
        principal_id: reader, effective_capabilities: permitted ? ['inventory.read', 'state.read'] : ['state.read'],
      }) : json(list);
    }, storage()), '/switching/bonds?filter=a%26b');
    await controller.refresh();
    assert.deepEqual(calls, permitted ? ['/api/v1/session', '/api/v1/bonds?filter=a%26b&limit=25'] : ['/api/v1/session']);
    assert.equal(controller.state.switchingBonds.status, permitted ? 'ready' : 'denied');
  }
});
