import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import {
  canOperateRoles, canReviewRole, checkedRole, roleAuthority, roleCapabilityChange,
  roleCapabilityOptions, roleChangeID, roleChangePath, roleCommandPath, roleMutation, roleResultID,
} from '../frontend/src/role-actions.ts';

const principal = '11000000-0000-4000-8000-000000000001';
const target = '11000000-0000-4000-8000-000000000002';
const epoch = '11000000-0000-4000-8000-000000000003';
const other = '11000000-0000-4000-8000-000000000004';
const session = {
  principal_id: principal, csrf_token: 'synthetic-csrf', request_epochs: { management: epoch },
  server_time: '2026-12-01T12:00:00Z', elevated_until: '2026-12-01T12:05:00Z',
  effective_capabilities: ['requests.read', 'access.roles.manage', 'state.read', 'inventory.read'],
};
const role = { id: target, revision: 'current-revision', name: 'Synthetic reader', capabilities: ['state.read'] };

void test('role creation requires current manage and recovery grants and cannot exceed the assignable ceiling', () => {
  const draft = { name: '合成观察角色', capabilities: ['inventory.read', 'state.read'] };
  const plan = roleMutation(session, draft);
  assert.deepEqual(plan, { path: '/roles', method: 'POST', body: draft });
  assert.notEqual(plan.body.capabilities, draft.capabilities);
  assert.equal(roleMutation(session, { name: draft.name, capabilities: [] })?.method, 'POST');
  assert.deepEqual(roleCapabilityOptions(session), ['access.roles.manage', 'inventory.read', 'requests.read', 'state.read']);
  for (const capability of ['requests.read', 'access.roles.manage']) {
    const restricted = { ...session, effective_capabilities: session.effective_capabilities.filter((item) => item !== capability) };
    assert.equal(canOperateRoles(restricted), false);
    assert.equal(roleMutation(restricted, draft), null);
    assert.deepEqual(roleCapabilityOptions(restricted), []);
  }
  assert.equal(roleMutation(session, { ...draft, capabilities: ['configuration.apply'] }), null);
  assert.equal(roleMutation(session, { ...draft, capabilities: ['inventory.read', 'inventory.read'] }), null);
  assert.equal(roleMutation(session, { ...draft, name: '   ' }), null);
  assert.equal(roleMutation(session, { ...draft, name: '名'.repeat(129) }), null);
  assert.equal(roleMutation(session, { ...draft, name: '😀'.repeat(128) })?.method, 'POST');
});

void test('role edits preserve exact identity and revision and decline out-of-ceiling or unchanged roles', () => {
  const draft = { name: role.name, capabilities: ['inventory.read'] };
  assert.deepEqual(roleCapabilityChange(role, draft), { added: ['inventory.read'], removed: ['state.read'] });
  assert.deepEqual(roleMutation(session, draft, role), {
    path: '/roles/' + target, method: 'PATCH', revision: role.revision, body: draft,
  });
  assert.equal(roleMutation(session, role, role), null);
  const outside = { ...role, capabilities: ['access.tls.manage', 'state.read'] };
  assert.equal(canReviewRole(session, outside), false);
  assert.equal(roleMutation(session, draft, outside), null);
  assert.deepEqual(checkedRole({ ...role, future_field: 'preserved externally' }, target), role);
  assert.equal(checkedRole(role, other), null);
  assert.equal(checkedRole({ ...role, revision: 'W/"unsafe"' }, target), null);
  assert.equal(checkedRole({ ...role, capabilities: ['state.read', 'state.read'] }, target), null);
});

void test('role acknowledgements and pending identities bind the exact reviewed scope', () => {
  const path = '/roles/' + target;
  const ref = { kind: 'role', id: target };
  assert.equal(roleChangePath(target), path);
  assert.equal(roleChangeID(path), target);
  assert.equal(roleResultID(path, ref), target);
  assert.equal(roleResultID('/roles', ref), target);
  assert.equal(roleResultID(path, { ...ref, id: other }), null);
  assert.equal(roleResultID(path, { ...ref, kind: 'user' }), null);
  assert.equal(roleCommandPath(path + '/unexpected'), false);
  assert.equal(roleChangePath('../users'), null);
  assert.equal(roleAuthority({ ...session, effective_capabilities: [...session.effective_capabilities].reverse() }), roleAuthority(session));
  assert.notEqual(roleAuthority({ ...session, request_epochs: { management: other } }), roleAuthority(session));
  assert.notEqual(roleAuthority({ ...session, csrf_token: 'changed' }), roleAuthority(session));
  assert.notEqual(roleAuthority({ ...session, principal_id: other }), roleAuthority(session));
});

const json = (data, status = 200) => new Response(JSON.stringify(data), {
  status, headers: { 'Content-Type': 'application/json' },
});
const job = '11000000-0000-4000-8000-000000000005';
const draft = { name: 'New synthetic role name', capabilities: ['inventory.read'] };
const approved = () => true;
function client(transport, claims = session) {
  const store = new Map();
  const api = new API(transport, {
    getItem: (key) => store.get(key) ?? null, setItem: (key, value) => store.set(key, value),
    removeItem: (key) => store.delete(key),
  });
  api.session = claims;
  return { api, store };
}
function receipt(request, resource = target, jobID = job) {
  return {
    request_id: request, request_domain: 'management', request_epoch: epoch, state: 'completed',
    command_effect: 'linked-resource', resource_ref: { kind: 'role', id: resource },
    job_ref: { kind: 'job', id: jobID }, correlation_id: other,
  };
}

void test('role editor transmits the freshly bound revision and preserves recovery for a mismatched acknowledgement', async () => {
  let request;
  let roleInReceipt = other;
  let calls = 0;
  const { api, store } = client(async (path, init) => {
    calls++;
    if (path === '/api/v1/roles/' + target) {
      if (init.method === 'GET') return json(role);
      assert.equal(init.method, 'PATCH');
      assert.equal(new Headers(init.headers).get('If-Match'), '"current-revision"');
      const body = JSON.parse(init.body);
      request = body.request_id;
      assert.deepEqual(body, { ...draft, request_id: request });
      assert.deepEqual(JSON.parse([...store.values()][0]), {
        principal_id: principal, path: '/roles/' + target, request_id: request,
        request_domain: 'management', request_epoch: epoch,
      });
      return json({ ...receipt(request, other), job_id: job }, 202);
    }
    assert.equal(path, '/api/v1/requests/' + request + '?domain=management&epoch=' + epoch);
    return json(receipt(request, roleInReceipt));
  });
  await assert.rejects(api.changeManagedRole(role, draft, approved), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  const pending = api.pending();
  await assert.rejects(api.recoverManagedRole({ ...pending, path: '/roles' }, approved), /ROLE_REVIEW_CHANGED/);
  await assert.rejects(api.recoverManagedRole(pending, approved), /RECEIPT_RESOURCE_MISMATCH/);
  assert.equal(api.pending().request_id, request);
  roleInReceipt = target;
  assert.equal((await api.recoverManagedRole(pending, approved)).resource_ref.id, target);
  assert.equal(api.pending(), null);
  assert.equal(calls, 4);
});

void test('role writes fail before any mutation on stale review, changed authority or missing elevation', async () => {
  const withoutElevation = { ...session, elevated_until: session.server_time };
  const { api: closed } = client(() => { throw new Error('Unexpected transport'); }, withoutElevation);
  await assert.rejects(closed.createManagedRole(draft, approved), /ROLE_REVIEW_CHANGED/);
  await assert.rejects(closed.command('/roles', 'POST', 'management', draft), /ROLE_REVIEW_CHANGED/);
  const { api } = client(async (path, init) => {
    assert.equal(init.method, 'GET');
    assert.equal(path, '/api/v1/roles/' + target);
    return json({ ...role, revision: 'new-server-revision' });
  });
  await assert.rejects(api.changeManagedRole(role, draft, approved), /ROLE_REVIEW_CHANGED/);
  assert.equal(api.pending(), null);

  const { api: changed } = client(async (path, init) => {
    assert.equal(init.method, 'GET');
    assert.equal(path, '/api/v1/roles/' + target);
    changed.session = { ...session, csrf_token: 'rotated' };
    return json(role);
  });
  await assert.rejects(changed.changeManagedRole(role, draft, approved), /ROLE_REVIEW_CHANGED/);
  assert.equal(changed.pending(), null);
});

void test('role creation only accepts a grant-bound role acknowledgement with a valid linked Job', async () => {
  let responseJob = 'not-an-id';
  const { api } = client(async (path, init) => {
    assert.equal(path, '/api/v1/roles');
    assert.equal(init.method, 'POST');
    assert.equal(new Headers(init.headers).has('If-Match'), false);
    const { request_id: request, ...body } = JSON.parse(init.body);
    assert.deepEqual(body, draft);
    return json({ ...receipt(request), job_id: responseJob }, 202);
  });
  await assert.rejects(api.createManagedRole(draft, approved), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  assert.equal(api.pending().path, '/roles');
  responseJob = job;
  const { api: fresh } = client(async (_, init) =>
    json({ ...receipt(JSON.parse(init.body).request_id), job_id: responseJob }, 202));
  assert.equal((await fresh.createManagedRole(draft, approved)).resource_ref.id, target);
  assert.equal(fresh.pending(), null);
});
