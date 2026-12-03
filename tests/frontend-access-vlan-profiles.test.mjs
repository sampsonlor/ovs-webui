
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { checkedAccessVLANProfiles, validAccessVLANProfile } from '../frontend/src/access-vlan-profile.ts';

const id = '11111111-1111-4111-8111-111111111111';
const revision = '22222222-2222-4222-8222-222222222222';
const updated = '33333333-3333-4333-8333-333333333333';
const different = '44444444-4444-4444-8444-444444444444';
const session = () => ({
  principal_id: different,
  csrf_token: 'fixture-csrf',
  request_epochs: { workspace: id, management: id },
  effective_capabilities: ['workspace.read', 'workspace.write', 'configuration.read', 'inventory.read'],
});
const initial = { id, revision, version: 1, managed_field: 'Port.tag', name: 'VLAN 模板', vlan_tag: 50 };
const draft = { name: '接入口️', vlan_tag: 120 };

function fixture(fetch) {
  const values = new Map();
  const api = new API(fetch, {
    getItem: key => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
    removeItem: key => values.delete(key),
  });
  api.session = session();
  return api;
}

await test('typed profile lists keep only bounded exact access VLAN definitions', () => {
  assert.deepEqual(checkedAccessVLANProfiles({items:[initial]}), {items:[initial]});
  assert.equal(checkedAccessVLANProfiles({items:[initial, initial]}), null);
  for (const invalid of [
    {...initial, id: 'broken'}, {...initial, version: 17}, {...initial, managed_field: 'Port.trunks'},
    {...initial, vlan_tag: 4095}, {...initial, name: ' leading'}, {...initial, name: 'control\u0000'},
  ]) assert.equal(checkedAccessVLANProfiles({items:[invalid]}), null);
  assert.equal(validAccessVLANProfile({ name: '𠮷'.repeat(64), vlan_tag: 4094 }), true);
  assert.equal(validAccessVLANProfile({ name: '𠮷'.repeat(65), vlan_tag: 4094 }), false);
});

await test('revision requires reviewed exact target, matching scope, strong ETag and stored request identity', async () => {
  let count = 0;
  const api = fixture(async (url, request) => {
    count++;
    assert.equal(url, '/api/v1/access-vlan-profiles/' + id);
    assert.equal(request.method, 'PATCH');
    const headers = new Headers(request.headers);
    const body = JSON.parse(String(request.body));
    assert.deepEqual({name:body.name,vlan_tag:body.vlan_tag}, draft);
    assert.equal(headers.get('If-Match'), '"' + revision + '"');
    assert.equal(headers.get('X-OVS-Request-Epoch'), id);
    assert.equal(headers.get('Idempotency-Key'), body.request_id);
    assert.equal(api.pending()?.request_id, body.request_id);
    return Response.json({...initial,...draft,revision:updated,version:2});
  });
  await assert.rejects(api.command('/access-vlan-profiles','POST','workspace',draft), /PROFILE_REVIEW_CHANGED/);
  await assert.rejects(api.saveAccessVLANProfile(initial,draft,()=>false), /PROFILE_REVIEW_CHANGED/);
  api.session.effective_capabilities = api.session.effective_capabilities.filter(cap => cap !== 'configuration.read');
  await assert.rejects(api.saveAccessVLANProfile(initial,draft,()=>true), /PROFILE_REVIEW_CHANGED/);
  assert.equal(count, 0);
  api.session = session();
  assert.equal((await api.saveAccessVLANProfile(initial,draft,()=>true)).revision, updated);
  assert.equal(api.pending(), null);
  assert.equal(count, 1);
});

await test('an acknowledgement with the wrong ordinal retains the original profile request', async () => {
  const current = {...initial,version:7};
  const api = fixture(async () => Response.json({...current,...draft,revision:updated,version:9}));
  await assert.rejects(api.saveAccessVLANProfile(current,draft,()=>true), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  assert.equal(api.pending().path, '/access-vlan-profiles/' + id);
});

await test('a mismatched mutation and wrong receipt cannot unlock another profile submission', async () => {
  let writes = 0;
  let replies = 0;
  const api = fixture(async (url, request) => {
    if (request.method === 'PATCH') {
      writes++;
      return Response.json({...initial,...draft,id:different,revision:updated,version:2});
    }
    const pending = api.pending();
    assert.equal(url, '/api/v1/requests/' + pending.request_id + '?domain=workspace&epoch=' + id);
    return Response.json({
      request_id: pending.request_id, request_domain: pending.request_domain, request_epoch: pending.request_epoch,
      state:'completed', correlation_id: different, job_ref:null,
      command_effect: ++replies === 2 ? 'unknown' : 'linked-resource',
      resource_ref:{kind:'access-vlan-profile',id:replies === 1 ? different : id},
    });
  });
  await assert.rejects(api.saveAccessVLANProfile(initial,draft,()=>true), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  const pending = api.pending();
  assert.equal(pending.path, '/access-vlan-profiles/' + id);
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  await assert.rejects(api.saveAccessVLANProfile(initial,draft,()=>true), /REQUEST_RECOVERY_REQUIRED/);
  assert.equal(api.pending().request_id, pending.request_id);
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  assert.equal(api.pending().request_id, pending.request_id);
  assert.equal((await api.recover()).resource_ref.id, id);
  assert.equal(api.pending(), null);
  assert.equal(writes, 1);
});
