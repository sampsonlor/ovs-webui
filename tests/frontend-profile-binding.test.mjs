import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { profileBindingNativeState, profileAttachmentReview, profileBindingPath } from '../frontend/src/profile-binding.ts';
import { checkedProfileOverride, completedProfileOverrideReceipt, profileOverridePath } from '../frontend/src/profile-override.ts';

const id = n => n.toString().repeat(8) + '-0000-4000-8000-000000000000';
const object = { management_id: id(1), ovs_uuid: id(2), instance_generation: id(3), table: 'Port' };
const target = { object, current_vlan_tag: 120, target_revision: 'a'.repeat(64) };
const proof = { port: object, transaction_id: id(4), applied_vlan_tag: 120,
  origin: { profile_id: id(5), profile_revision: id(6), target_revision: 'b'.repeat(64) } };
const port = { ...object, name: 'synthetic-port', access_vlan_profile_target: target };
const review = profileAttachmentReview(proof, port);
const binding = { object, transaction_id: proof.transaction_id, profile_id: proof.origin.profile_id,
  profile_revision: proof.origin.profile_revision, state: 'attached', revision: id(7), vlan_tag: 120, managed_field: 'Port.tag',
  bound_at: '2026-11-01T00:00:00Z' };
const session = { principal_id: id(8), request_epochs: { management: id(9), workspace: id(8) }, csrf_token: 'synthetic-browser-session',
  effective_capabilities: ['workspace.read', 'workspace.write', 'configuration.read', 'inventory.read', 'state.read', 'ovs.port.vlan.write', 'requests.read'] };
const path = '/api/v1' + profileBindingPath(object.management_id);
const resetlessTransport = (handle) => {
  const storage = new Map();
  const fetch = (url, options) => url === '/api/v1/session' ? Response.json(session) : handle(url, options);
  const api = new API(fetch, {
    getItem: key => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, value),
    removeItem: key => storage.delete(key),
  });
  api.session = session;
  return { api, storage };
};
function receipt(pending, effect = 'linked-resource', override = {}) {
  return Response.json({ request_id: pending.request_id, request_domain: pending.request_domain,
    request_epoch: pending.request_epoch, state: 'completed', command_effect: effect,
    resource_ref: effect === 'linked-resource' ? { kind: 'access-vlan-profile-binding', id: binding.revision } : null,
    job_ref: null, correlation_id: id(2), ...override });
}

await test('attach takes a fresh reviewed Port and correlates its exact sealed evidence to the terminal request', async () => {
  assert.equal(profileAttachmentReview(proof, { ...port, ovs_uuid: id(6) }), null);
  assert.equal(profileAttachmentReview(proof, { ...port, access_vlan_profile_target: { ...target, current_vlan_tag: 121 } }), null);
  assert.ok(review);
  const { api, storage } = resetlessTransport((url, options) => {
    const pending = api.pending();
    assert.ok(pending);
    if (url === path) {
      assert.equal(options.method, 'POST');
      assert.equal(options.headers['If-Match'], undefined);
      assert.equal(options.headers['Idempotency-Key'], pending.request_id);
      assert.equal(options.headers['X-OVS-Request-Epoch'], session.request_epochs.management);
      assert.equal([...storage.values()].join('').includes(proof.origin.profile_revision), false);
      assert.equal([...storage.values()].join('').includes(session.csrf_token), false);
      assert.deepEqual(JSON.parse(options.body), { object, profile_id: proof.origin.profile_id, profile_revision: proof.origin.profile_revision,
        transaction_id: proof.transaction_id, target_revision: target.target_revision, request_id: pending.request_id });
      return Response.json(binding, { status: 201 });
    }
    assert.match(url, new RegExp('/requests/' + pending.request_id + '\\?domain=management'));
    assert.equal(options.method, 'GET');
    return receipt(pending);
  });
  assert.deepEqual(await api.changeProfileBinding(review, () => true), binding);
  assert.equal(api.pending(), null);
});

await test('active binding uses authoritative comparison and rejects inconsistent observations', () => {
  const withComparison = (state, tag) => ({
    ...binding, native_comparison: { state, observed_vlan_tag: tag },
  });
  assert.deepEqual(profileBindingNativeState(withComparison('in-sync', binding.vlan_tag)),
    { state: 'in-sync', tag: binding.vlan_tag });
  assert.deepEqual(profileBindingNativeState(withComparison('drifted', 121)), { state: 'drifted', tag: 121 });
  assert.deepEqual(profileBindingNativeState(withComparison('unsupported', null)), { state: 'unsupported' });
  assert.deepEqual(profileBindingNativeState(withComparison('unknown', null)), { state: 'unknown' });
  assert.deepEqual(profileBindingNativeState(withComparison('drifted', binding.vlan_tag)), { state: 'unknown' });
  assert.deepEqual(profileBindingNativeState(withComparison('in-sync', -1)), { state: 'unknown' });
  assert.deepEqual(profileBindingNativeState(binding), { state: 'unknown' });
});

await test('lost detach response recovers only the original historical receipt', async () => {
  const detach = { action: 'detach', binding };
  const requests = [];
  let stale = true;
  const { api } = resetlessTransport((url, options) => {
    requests.push(options.method);
    const pending = api.pending();
    if (url === path) {
      assert.equal(options.method, 'PATCH');
      assert.equal(options.headers['If-Match'], '"' + binding.revision + '"');
      assert.deepEqual(JSON.parse(options.body), { request_id: pending.request_id });
      throw new Error('Synthetic disconnect');
    }
    return stale ? receipt(pending) : receipt(pending, 'historical-resource');
  });
  await assert.rejects(api.changeProfileBinding(detach, () => true), /disconnect/);
  const pending = api.pending();
  assert.equal(pending.profile_binding_action, 'detach');
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  assert.deepEqual(api.pending(), pending);
  stale = false;
  assert.equal((await api.recover()).request_id, pending.request_id);
  assert.deepEqual(requests, ['PATCH', 'GET', 'GET']);
  assert.equal(api.pending(), null);
});

await test('a definitive stale response clears only a matching pending identity', async () => {
  for (const matches of [false, true]) {
    const { api } = resetlessTransport(() => Response.json({
      code: 'PROFILE_BINDING_TARGET_CHANGED', command_effect: 'not-started',
      request_id: matches ? api.pending().request_id : id(6), request_domain: 'management',
    }, { status: 409 }));
    await assert.rejects(api.changeProfileBinding(review, () => true), /PROFILE_BINDING_TARGET_CHANGED/);
    assert.equal(api.pending() === null, matches);
  }
});

await test('revocation during authoritative session refresh prevents dispatch', async () => {
  let current = true;
  const values = new Map();
  const api = new API(url => {
    assert.equal(url, '/api/v1/session');
    current = false;
    return Response.json({ ...session, effective_capabilities: ['inventory.read'] });
  }, {
    getItem: key => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
    removeItem: key => values.delete(key),
  });
  api.session = session;
  await assert.rejects(api.changeProfileBinding(review, () => current), /PROFILE_BINDING_AUTHORITY_CHANGED/);
  assert.equal(api.pending(), null);
  await assert.rejects(api.command(profileBindingPath(object.management_id), 'POST', 'management', {}), /PROFILE_BINDING_REVIEW_CHANGED/);
});

await test('Accept Current sends the exact reviewed override precondition and correlates workspace Audit receipt', async () => {
  const observed = { ...target, current_vlan_tag: 121 };
  const view = { object, binding_revision: binding.revision, revision: binding.revision, pinned_vlan_tag: 120,
    override_vlan_tag: null, event_id: null, target: observed };
  const eventID = id(5);
  const result = { ...view, target: null, revision: eventID, event_id: eventID, override_vlan_tag: 121 };
  const calls = [];
  const { api } = resetlessTransport((url, options) => {
    calls.push(options.method);
    const pending = api.pending();
    if (url === '/api/v1' + profileOverridePath(object.management_id)) {
      assert.equal(options.method, 'PATCH');
      assert.equal(options.headers['If-Match'], '"' + view.revision + '"');
      assert.deepEqual(JSON.parse(options.body), { object, binding_revision: binding.revision, action: 'accept-current',
        target_revision: observed.target_revision, observed_vlan_tag: 121, request_id: pending.request_id });
      assert.equal(pending.request_domain, 'workspace');
      return Response.json(result);
    }
    assert.equal(options.method, 'GET');
    assert.match(url, new RegExp('/requests/' + pending.request_id + '\\?domain=workspace'));
    return receipt(pending, 'linked-resource', { resource_ref: { kind: 'access-vlan-profile-override-event', id: eventID } });
  });
  assert.equal(checkedProfileOverride(view, { ...binding, revision: id(6) }), null);
  assert.deepEqual(await api.changeProfileOverride({ binding, view, action: 'accept-current' }, () => true), result);
  assert.equal(api.pending(), null);
  assert.deepEqual(calls, ['PATCH', 'GET']);
  assert.equal(completedProfileOverrideReceipt({ state: 'completed', job_ref: null, correlation_id: id(6),
    command_effect: 'historical-resource', resource_ref: null }), true);
});
