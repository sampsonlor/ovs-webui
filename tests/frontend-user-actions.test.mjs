import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { canAssignRole, checkedUser, validCreateUser, validUserStatus } from '../frontend/src/user-actions.ts';

const principal = '11111111-1111-4111-8111-111111111111';
const epoch = '22222222-2222-4222-8222-222222222222';
const target = '33333333-3333-4333-8333-333333333333';
const role = '44444444-4444-4444-8444-444444444444';
const job = '55555555-5555-4555-8555-555555555555';
const user = { id: target, revision: 'reviewed-rev_1', username: 'local-reader', disabled: false, role_ids: [role] };
const input = { username: user.username, password: 'ephemeral browser test password', role_ids: [role] };
const session = {
  principal_id: principal, csrf_token: 'synthetic-csrf',
  request_epochs: { management: epoch, workspace: epoch },
  effective_capabilities: ['access.users.manage', 'requests.read', 'state.read'],
  server_time: '2026-12-01T12:00:00Z', elevated_until: '2026-12-01T12:05:00Z',
};
const response = (value, status = 200) => new Response(JSON.stringify(value), {
  status, headers: { 'Content-Type': 'application/json' },
});
const active = () => true;
function client(transport, claims = session) {
  const storage = new Map();
  const api = new API(transport, {
    getItem: (key) => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value),
    removeItem: (key) => storage.delete(key),
  });
  api.session = claims;
  return { api, storage };
}
function receipt(request, id = target) {
  return { request_id: request, request_domain: 'management', request_epoch: epoch,
    state: 'completed', command_effect: 'linked-resource', resource_ref: { kind: 'user', id },
    job_ref: { kind: 'job', id: job }, correlation_id: role };
}

void test('user input and role choices mirror manager policy and strong opaque revisions', () => {
  assert.equal(validCreateUser({ ...input, password: 'é'.repeat(6) }, session), true);
  assert.equal(validCreateUser({ ...input, password: 'é'.repeat(5) }, session), false);
  assert.equal(validCreateUser({ ...input, username: '.unusable' }, session), false);
  assert.equal(validCreateUser({ ...input, role_ids: [role, role] }, session), false);
  assert.equal(canAssignRole(session, { id: role, capabilities: ['state.read'] }), true);
  assert.equal(canAssignRole(session, { id: role, capabilities: ['configuration.apply'] }), false);
  assert.deepEqual(checkedUser(user, target), user);
  assert.equal(checkedUser({ ...user, revision: 'unsafe"etag' }, target), null);
  assert.equal(validUserStatus({ ...user, id: principal }, true, session), false);
  assert.equal(validUserStatus(user, true, session), true);
});

void test('local user creation persists only request identity and recovers loss through GET', async () => {
  let requests = 0;
  let request;
  const { api, storage } = client(async (path, init) => {
    requests++;
    if (init.method === 'POST') {
      assert.equal(path, '/api/v1/users');
      const body = JSON.parse(init.body);
      request = body.request_id;
      assert.equal(body.password === input.password, true);
      const persisted = JSON.parse([...storage.values()][0]);
      assert.deepEqual(persisted, {
        principal_id: principal, path: '/users', request_id: request,
        request_domain: 'management', request_epoch: epoch,
      });
      throw new Error('LOST_ACK');
    }
    assert.equal(path, '/api/v1/requests/' + request + '?domain=management&epoch=' + epoch);
    return response(receipt(request));
  });
  await assert.rejects(api.createLocalUser(input, active), /LOST_ACK/);
  await assert.rejects(api.createLocalUser(input, active), /REQUEST_RECOVERY_REQUIRED/);
  assert.equal((await api.recover()).resource_ref.id, target);
  assert.equal(api.pending(), null);
  assert.equal(requests, 2);
});

void test('account status uses the reviewed ETag and exact role set, and rejects a different target', async () => {
  let request;
  const { api } = client(async (path, init) => {
    if (init.method === 'PATCH') {
      assert.equal(path, '/api/v1/users/' + target);
      assert.equal(new Headers(init.headers).get('If-Match'), '"reviewed-rev_1"');
      const body = JSON.parse(init.body);
      request = body.request_id;
      assert.deepEqual(body, { request_id: request, disabled: true, role_ids: [role] });
      return response({ ...receipt(request, principal), job_id: job }, 202);
    }
    return response(receipt(request));
  });
  await assert.rejects(api.setUserDisabled(user, true, active), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  assert.equal(api.pending().request_id, request);
  assert.equal((await api.recover()).resource_ref.id, target);
  assert.equal(api.pending(), null);
});

void test('unverified or unrecoverable user requests do not dispatch', async () => {
  function blocked(claims) {
    return client(() => { throw new Error('Unexpected transport call'); }, claims).api;
  }
  await assert.rejects(blocked({ ...session, elevated_until: session.server_time }).createLocalUser(input, active), /USER_REVIEW_CHANGED/);
  await assert.rejects(blocked({ ...session, effective_capabilities: ['access.users.manage'] }).setUserDisabled(user, true, active), /USER_REVIEW_CHANGED/);
  await assert.rejects(blocked(session).createLocalUser(input, () => false), /USER_REVIEW_CHANGED/);
});
