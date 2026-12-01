import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { canRevokeToken, tokenRevokePath, validTokenIssue } from '../frontend/src/token-actions.ts';

const principal = '11111111-1111-4111-8111-111111111111';
const epoch = '22222222-2222-4222-8222-222222222222';
const tokenID = '33333333-3333-4333-8333-333333333333';
const foreign = '44444444-4444-4444-8444-444444444444';
const jobID = '55555555-5555-4555-8555-555555555555';
const session = {
  principal_id: principal, csrf_token: 'synthetic-csrf',
  request_epochs: { management: epoch, workspace: epoch },
  effective_capabilities: ['access.tokens.self', 'requests.read', 'state.read'],
  server_time: '2026-12-01T12:00:00Z', elevated_until: '2026-12-01T12:05:00Z',
};
const issue = { name: 'Synthetic client credential', scopes: ['state.read'], expires_at: '2026-12-02T12:00:00.000Z' };
const token = { ...issue, id: tokenID, principal_id: principal, revoked: false };
const secret = 'ovst_' + 'x'.repeat(43);
const created = { ...token, secret, secret_available: true };
const json = (value, status = 200) =>
  new Response(JSON.stringify(value), { status, headers: { 'Content-Type': 'application/json' } });
const active = () => true;

function client(transport, claims = session) {
  const stored = new Map();
  const api = new API(transport, {
    getItem: (key) => stored.get(key) ?? null,
    setItem: (key, value) => stored.set(key, value),
    removeItem: (key) => stored.delete(key),
  });
  api.session = claims;
  return { api, stored };
}
function receipt(request, ref = tokenID, job = null) {
  return {
    request_id: request, request_domain: 'management', request_epoch: epoch,
    state: 'completed', command_effect: 'linked-resource', correlation_id: foreign,
    resource_ref: { kind: 'token', id: ref }, job_ref: job,
  };
}

void test('issue reveals only the initial secret with a matching durable original receipt', async () => {
  const calls = [];
  let request;
  const { api, stored } = client(async (url, init) => {
    calls.push([init.method, url]);
    if (init.method === 'POST') {
      const body = JSON.parse(init.body);
      const headers = new Headers(init.headers);
      request = body.request_id;
      assert.equal(headers.get('Idempotency-Key'), request);
      assert.equal(headers.get('X-OVS-Request-Epoch'), epoch);
      assert.deepEqual(body, { ...issue, request_id: request });
      const [persisted] = [...stored.values()];
      assert.deepEqual(JSON.parse(persisted), {
        principal_id: principal, path: '/tokens', request_id: request, request_domain: 'management', request_epoch: epoch,
      });
      return json(created, 201);
    }
    assert.equal(request, api.pending().request_id);
    return json(receipt(request));
  });
  assert.deepEqual(await api.issueToken(issue, active), { id: tokenID, secret });
  assert.deepEqual(calls, [
    ['POST', '/api/v1/tokens'],
    ['GET', '/api/v1/requests/' + request + '?domain=management&epoch=' + epoch],
  ]);
  assert.equal(stored.size, 0);
});

void test('a lost token response keeps its original request and recovers via GET without secret replay', async () => {
  let request;
  let posts = 0;
  const { api, stored } = client(async (_url, init) => {
    if (init.method === 'POST') {
      posts++;
      request = JSON.parse(init.body).request_id;
      throw new Error('LOST_RESPONSE');
    }
    return json(receipt(request));
  });
  await assert.rejects(api.issueToken(issue, active), /LOST_RESPONSE/);
  assert.equal(api.pending().request_id, request);
  assert.equal([...stored.values()][0].includes(secret), false);
  await assert.rejects(api.issueToken(issue, active), /REQUEST_RECOVERY_REQUIRED/);
  assert.deepEqual(await api.recover(), receipt(request));
  assert.equal(api.pending(), null);
  assert.equal(posts, 1);
});

void test('token acknowledgement rejects mismatched metadata and a lost view never receives the secret', async () => {
  let request;
  const wrong = client(async (_url, init) => {
    if (init.method === 'POST') {
      request = JSON.parse(init.body).request_id;
      return json(created, 201);
    }
    return json(receipt(request, foreign));
  }).api;
  await assert.rejects(wrong.issueToken(issue, active), /RECEIPT_RESOURCE_MISMATCH/);
  assert.ok(wrong.pending());
  let stillCurrent = true;
  const navigated = client(async (_url, init) => {
    if (init.method === 'POST') {
      request = JSON.parse(init.body).request_id;
      return json(created, 201);
    }
    stillCurrent = false;
    return json(receipt(request));
  }).api;
  assert.deepEqual(await navigated.issueToken(issue, () => stillCurrent), { id: tokenID, secret: null });
  assert.ok(navigated.pending());
  assert.equal((await navigated.recover()).resource_ref.id, tokenID);
  const replayed = client(async (_url, init) => json(receipt(JSON.parse(init.body).request_id))).api;
  assert.deepEqual(await replayed.issueToken(issue, active), { id: tokenID, secret: null });
});

void test('token writes require elevation, receipt access, scope ceiling and exact revocation owner and target', async () => {
  assert.equal(validTokenIssue({ ...issue, scopes: ['configuration.apply'] }, session), false);
  assert.equal(validTokenIssue({ ...issue, expires_at: session.server_time }, session), false);
  assert.equal(validTokenIssue({ ...issue, expires_at: '2027-12-04T12:00:00Z' }, session), false);
  assert.equal(canRevokeToken(session, { ...token, principal_id: foreign }), false);
  assert.equal(canRevokeToken({ ...session, effective_capabilities: [...session.effective_capabilities, 'access.tokens.manage'] },
    { ...token, principal_id: foreign }), true);
  assert.equal(canRevokeToken({ ...session, effective_capabilities: ['access.tokens.self'] }, token), false);
  const unverified = client(() => { throw new Error('Unexpected request'); }, { ...session, elevated_until: session.server_time });
  await assert.rejects(unverified.api.issueToken(issue, active), /TOKEN_REVIEW_CHANGED/);
  assert.equal(unverified.stored.size, 0);

  let request;
  let calls = 0;
  const revoked = client(async (url, init) => {
    calls++;
    if (init.method === 'POST') {
      assert.equal(url, '/api/v1' + tokenRevokePath(tokenID));
      request = JSON.parse(init.body).request_id;
      const evidence = receipt(request, foreign);
      return json({ ...evidence, job_id: jobID }, 202);
    }
    return json(receipt(request, tokenID, { kind: 'job', id: jobID }));
  }).api;
  await assert.rejects(revoked.revokeToken({ ...token, principal_id: foreign }, active), /TOKEN_REVIEW_CHANGED/);
  assert.equal(calls, 0);
  await assert.rejects(revoked.revokeToken(token, active), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  assert.ok(revoked.pending());
  assert.equal((await revoked.recover()).resource_ref.id, tokenID);
  assert.equal(revoked.pending(), null);
  assert.equal(calls, 2);
});
