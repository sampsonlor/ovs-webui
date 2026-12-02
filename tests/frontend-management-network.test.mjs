import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { Controller } from '../frontend/src/model.ts';
import {
  checkedManagementNetwork, currentManagementNetwork, managementNetworkRoute,
} from '../frontend/src/management-network.ts';

const id = '11111111-1111-4111-8111-111111111111';
const generation = '44444444-4444-4444-8444-444444444444';
const at = '2026-12-02T12:00:00Z';
const observed = {
  id, resource_kind: 'management_network', state: 'unbound', sequence: '4',
  reason: 'MANAGEMENT_NETWORK_LINK_INCARNATION_UNPROVEN', allowed_actions: [], valid_for_ms: 100,
  source: { provider_id: 'ovsdb', authority: 'management-network-binding', freshness: 'fresh', confidence: 'proven', observed_at: at },
  interface_ref: { kind: 'interface', id }, instance_generation: generation,
  linux_association: 'observed', linux_observed_at: at,
};
const unconfigured = {
  id, resource_kind: observed.resource_kind, valid_for_ms: 6000, allowed_actions: [], state: 'unconfigured', sequence: '0', reason: 'MANAGEMENT_NETWORK_SCOPE_UNCONFIGURED',
  source: { ...observed.source, provider_id: 'manager', freshness: 'unavailable', confidence: 'unknown', observed_at: null },
  instance_generation: null, linux_association: 'unavailable', linux_observed_at: null,
};
const json = (value, status = 200) =>
  new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } });

await test('Management Network displays only bounded observations and expires a cached projection', () => {
  const view = checkedManagementNetwork({ ...observed, hidden_address: '192.0.2.1' });
  assert.deepEqual(view, {
    state: 'unbound', reason: observed.reason, interfaceID: id, generation, ovsObservedAt: at, linuxObservedAt: at, validForMS: 100,
  });
  assert.equal(checkedManagementNetwork(unconfigured)?.interfaceID, null);
  const staleLinux = checkedManagementNetwork({
    ...observed, state: 'stale', reason: 'MANAGEMENT_NETWORK_LINUX_ASSOCIATION_STALE',
    linux_association: 'stale', linux_observed_at: null,
  });
  assert.equal(staleLinux?.interfaceID, id);
  assert.equal(staleLinux?.linuxObservedAt, null);
  for (const invalid of [
    { ...observed, state: 'reachable' },
    { ...observed, reason: 'constructor' },
    { ...observed, valid_for_ms: 6_001 },
    { ...observed, interface_ref: { kind: 'port', id } },
    { ...observed, instance_generation: null },
    { ...observed, allowed_actions: ['network.route.replace'] },
    { ...observed, linux_association: 'stale' },
    { ...unconfigured, interface_ref: observed.interface_ref },
    { ...unconfigured, interface_ref: null },
  ]) assert.equal(checkedManagementNetwork(invalid), null);
  const load = { status: 'ready', value: view, received: 10 };
  assert.equal(currentManagementNetwork(load, 109), view);
  assert.equal(currentManagementNetwork(load, 110), null);
});

await test('Management Network requests only the approved singleton under both read grants', async () => {
  const calls = [];
  let capabilities = ['state.read', 'inventory.read'];
  let observationStatus = 200;
  const storage = { getItem: () => null, setItem: () => {}, removeItem: () => {} };
  const api = new API(async (url) => {
    calls.push(url);
    if (url.endsWith('/session')) return json({ principal_id: id, effective_capabilities: capabilities });
    return observationStatus === 200 ? json(observed) : json({ code: 'CAPABILITY_DENIED' }, observationStatus);
  }, storage);
  const model = new Controller(api, managementNetworkRoute);
  await model.refresh();
  assert.equal(model.state.managementNetwork.value?.interfaceID, id);
  assert.deepEqual(calls, ['/api/v1/session', '/api/v1/management-network']);

  observationStatus = 403;
  await model.refresh();
  assert.equal(model.state.managementNetwork.value, null);
  assert.equal(model.state.sessionReady, false);

  observationStatus = 200;
  for (const missing of ['state.read', 'inventory.read']) {
    capabilities = ['state.read', 'inventory.read'].filter((item) => item !== missing);
    calls.length = 0;
    const limited = new Controller(api, managementNetworkRoute);
    await limited.refresh();
    assert.deepEqual(calls, ['/api/v1/session']);
    assert.equal(limited.state.managementNetwork.status, 'denied');
  }
  capabilities = ['state.read', 'inventory.read'];
  calls.length = 0;
  await new Controller(api, managementNetworkRoute + '?interface=' + id).refresh();
  assert.deepEqual(calls, ['/api/v1/session']);
});
