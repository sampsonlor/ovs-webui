import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import {
  canDraftPortProfile, checkedProfilePortDraftReview, matchesStagedPortProfile,
  portProfileDraftPath, portProfileTarget,
} from '../frontend/src/profile-port-draft.ts';

const owner = '11111111-1111-4111-8111-111111111111';
const port = '22222222-2222-4222-8222-222222222222';
const generation = '33333333-3333-4333-8333-333333333333';
const candidateID = '44444444-4444-4444-8444-444444444444';
const changed = '55555555-5555-4555-8555-555555555555';
const binding = { management_id: port, ovs_uuid: owner, table: 'Port', instance_generation: generation };
const target = { object: binding, current_vlan_tag: 10, target_revision: 'a'.repeat(64) };
const profile = { id: owner, revision: changed, name: 'Synthetic', vlan_tag: 20, version: 1, managed_field: 'Port.tag' };
const review = { profile, target, candidate_id: candidateID, candidate_revision: owner };
const candidate = {
  id: candidateID, revision: changed, instance_generation: generation, state: 'dirty', consumed_by: null,
  intents: [{ intent_id: owner, operation: 'port.vlan.set', object: binding,
    before: { vlan_mode: 'access', tag: 10, trunks: [], cvlans: [] },
    value: { vlan_mode: 'access', tag: 20, trunks: [], cvlans: [] } }],
};

function fixture(fetch) {
  const values = new Map();
  const api = new API(fetch, {
    getItem: key => values.get(key) ?? null,
    setItem: (key, data) => values.set(key, data),
    removeItem: key => values.delete(key),
  });
  api.session = {
    principal_id: owner, request_epochs: { workspace: owner, management: owner }, csrf_token: 'fixture',
    effective_capabilities: ['workspace.read', 'workspace.write', 'configuration.read', 'inventory.read', 'state.read', 'ovs.port.vlan.write'],
  };
  return api;
}

await test('Port review validates exact identity and distinct current and proposed values', () => {
  assert.deepEqual(checkedProfilePortDraftReview(review, port), review);
  assert.equal(checkedProfilePortDraftReview(review, changed), null);
  assert.equal(checkedProfilePortDraftReview({...review,profile:{...profile,vlan_tag:10}}, port), null);
  assert.deepEqual(portProfileTarget({...binding,access_vlan_profile_target:target}, port), target);
  assert.equal(portProfileTarget({...binding,instance_generation:owner,access_vlan_profile_target:target}, port), null);
  assert.equal(matchesStagedPortProfile(candidate, review), true);
  assert.equal(matchesStagedPortProfile({...candidate,state:'empty'}, review), false);
  assert.equal(matchesStagedPortProfile({...candidate,instance_generation:owner}, review), false);
  assert.equal(matchesStagedPortProfile({...candidate,intents:[{...candidate.intents[0],value:{vlan_mode:'trunk',tag:20}}]}, review), false);
});

await test('typed Profile staging sends exact ETag and immutable review selection without native apply', async () => {
  let writes = 0;
  const api = fixture(async (url, request) => {
    const headers = new Headers(request.headers);
    assert.equal(url, '/api/v1' + portProfileDraftPath(port));
    assert.equal(request.method, 'PATCH');
    const body = JSON.parse(String(request.body));
    assert.equal(headers.get('Idempotency-Key'), body.request_id);
    assert.equal(headers.get('If-Match'), '"' + review.candidate_revision + '"');
    assert.equal(headers.get('X-OVS-Request-Epoch'), owner);
    assert.deepEqual({profile_id:body.profile_id,profile_revision:body.profile_revision,target_revision:body.target_revision},
      {profile_id:profile.id,profile_revision:profile.revision,target_revision:target.target_revision});
    writes++;
    return Response.json(candidate);
  });
  await assert.rejects(api.command(portProfileDraftPath(port),'PATCH','workspace',{}), /PROFILE_REVIEW_CHANGED/);
  await assert.rejects(api.stagePortProfile(review, () => false), /PROFILE_REVIEW_CHANGED/);
  api.session.effective_capabilities = api.session.effective_capabilities.filter(capability => capability !== 'state.read');
  assert.equal(canDraftPortProfile(api.session), false);
  await assert.rejects(api.stagePortProfile(review, () => true), /PROFILE_REVIEW_CHANGED/);
  api.session.effective_capabilities.push('state.read');
  assert.equal((await api.stagePortProfile(review, () => true)).id, candidateID);
  assert.equal(api.pending(), null);
  assert.equal(writes, 1);
});

await test('unrelated Candidate response and receipt cannot clear a Profile stage request', async () => {
  let writes = 0;
  let receiptID = owner;
  const api = fixture(async (_url, request) => {
    if (request.method === 'PATCH') {
      writes++;
      return Response.json({...candidate,id:owner});
    }
    const pending = api.pending();
    return Response.json({
      request_id:pending.request_id, request_domain:'workspace', request_epoch:owner,
      state:'completed', command_effect:'linked-resource', job_ref:null, correlation_id:changed,
      resource_ref:{kind:'candidate',id:receiptID},
    });
  });
  await assert.rejects(api.stagePortProfile(review, () => true), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  assert.equal(api.pending().expected_candidate_id, candidateID);
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  receiptID = candidateID;
  assert.equal((await api.recover()).resource_ref.id, candidateID);
  assert.equal(api.pending(), null);
  assert.equal(writes, 1);
});

await test('bound reapply acknowledges only Candidate provenance matching the pinned historical recipe', async () => {
  const pinned = { ...review, binding_revision: generation };
  const origin = { binding_revision: generation, profile_id: profile.id, profile_revision: profile.revision,
    target_revision: target.target_revision };
  const staged = { ...candidate, intents: [{ ...candidate.intents[0], access_vlan_profile_origin: origin }] };
  assert.equal(matchesStagedPortProfile(candidate, pinned), false);
  assert.equal(matchesStagedPortProfile({ ...staged, intents: [{ ...staged.intents[0],
    access_vlan_profile_origin: { ...origin, profile_revision: owner } }] }, pinned), false);
  let writes = 0;
  const api = fixture(async (url, request) => {
    if (url === '/api/v1/session') return Response.json(api.session);
    assert.equal(url, '/api/v1' + portProfileDraftPath(port));
    assert.equal(request.method, 'PATCH');
    const body = JSON.parse(String(request.body));
    assert.deepEqual({ binding_revision: body.binding_revision, profile_id: body.profile_id,
      profile_revision: body.profile_revision, target_revision: body.target_revision }, origin);
    assert.equal(new Headers(request.headers).get('If-Match'), '"' + review.candidate_revision + '"');
    writes++;
    return Response.json(staged);
  });
  api.session.effective_capabilities.push('requests.read');
  assert.deepEqual(await api.stagePortProfile(pinned, () => true), staged);
  assert.equal(api.pending(), null);
  assert.equal(writes, 1);
});
