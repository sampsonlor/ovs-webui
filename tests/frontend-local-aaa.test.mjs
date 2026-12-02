import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { aaaCapability, aaaRoute, checkedLocalAAA } from '../frontend/src/administration.ts';
import { Controller } from '../frontend/src/model.ts';

const view = {
  id: '25123776-e894-4415-87c2-edddf7cf614e',
  resource_kind: 'aaa',
  state: 'local-only',
  sequence: '0',
  source: {
    provider_id: 'manager-auth', authority: 'local-auth-policy', observed_at: '2026-12-02T12:00:00Z',
    freshness: 'fresh', confidence: 'proven',
  },
  allowed_actions: [],
  active_chain: ['local'],
  local_administrator: 'present',
  fallback_mode: 'manual-local-sign-in',
  tacacs_status: 'unavailable',
  tacacs_reason: 'AUTH_PROVIDER_UNAVAILABLE',
  provider_test: 'not-supported',
};
const json = (value, status = 200) => new Response(JSON.stringify(value), {
  status, headers: { 'Content-Type': 'application/json' },
});

void test('Local AAA reports authoritative admission without suggesting a remote test or write', () => {
  assert.deepEqual(checkedLocalAAA(view), view);
  assert.ok(checkedLocalAAA({ ...view, state: 'degraded', local_administrator: 'missing' }));
  for (const altered of [
    { tacacs_status: 'active' }, { allowed_actions: ['configure'] }, { fallback_mode: 'automatic' },
    { local_administrator: 'missing' }, { source: { ...view.source, freshness: 'stale' } },
  ]) assert.equal(checkedLocalAAA({ ...view, ...altered }), null);
});

void test('Local emergency sign-in evidence is optional and bounded by current authority and observation time', () => {
  const local_admin_sign_in_at = '2026-12-02T11:59:58Z';
  const proved = { ...view, local_admin_sign_in_at };
  assert.deepEqual(checkedLocalAAA(proved), proved);
  for (const value of [
    { ...proved, state: 'degraded', local_administrator: 'missing' },
    { ...proved, local_admin_sign_in_at: '2026-12-02T12:00:01Z' },
    { ...proved, local_admin_sign_in_at: 'invalid' },
    { ...proved, local_admin_sign_in_at: '0' },
    { ...proved, local_admin_sign_in_at: null },
  ]) assert.equal(checkedLocalAAA(value), null);
});

void test('canonical AAA reads only with the exact capability and clears stale policy on failure', async () => {
  let capability = aaaCapability;
  let status = 200;
  const calls = [];
  const api = new API(async (url) => {
    calls.push(url);
    if (url === '/api/v1/session') return json({
      principal_id: '11111111-1111-4111-8111-111111111111', effective_capabilities: [capability],
    });
    return status === 200 ? json(view) : json({ code: 'DOMAIN_SERVICE_UNAVAILABLE' }, status);
  }, { getItem: () => null, setItem: () => {}, removeItem: () => {} });
  const controller = new Controller(api, aaaRoute);
  await controller.refresh();
  assert.deepEqual(calls, ['/api/v1/session', '/api/v1/aaa']);
  assert.deepEqual(controller.state.aaa.value, view);

  status = 503;
  await controller.refresh();
  assert.equal(controller.state.aaa.status, 'unavailable');
  assert.equal(controller.state.aaa.value, null);

  capability = 'access.users.manage';
  const denied = new Controller(api, aaaRoute);
  calls.length = 0;
  await denied.refresh();
  assert.deepEqual(calls, ['/api/v1/session']);
  assert.equal(denied.state.aaa.status, 'denied');
});
