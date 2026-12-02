
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { checkedTLSCertificate, tlsActionAllowed } from '../frontend/src/tls-lifecycle.ts';

const id = '11111111-1111-4111-8111-111111111111';
const wrong = '22222222-2222-4222-8222-222222222222';
const job = '33333333-3333-4333-8333-333333333333';
const confirmJob = '44444444-4444-4444-8444-444444444444';
const epoch = '55555555-5555-4555-8555-555555555555';
const principal = '66666666-6666-4666-8666-666666666666';
const correlation = '77777777-7777-4777-8777-777777777777';
const session = {
  principal_id: principal, csrf_token: 'synthetic-session',
  effective_capabilities: ['access.tls.manage', 'requests.read'],
  request_epochs: { management: epoch, workspace: epoch },
  server_time: '2026-12-02T12:00:00Z', elevated_until: '2026-12-02T12:05:00Z',
};
const page = {
  snapshot_id: epoch, next_cursor: null, instance_generation: null, truncated: false,
  items: [], tls_enrollment: 'managed',
};
const validated = {
  id, revision: 'validated_revision', sequence: '1', resource_kind: 'certificate',
  state: 'validated', hostname: 'fixture.example', fingerprint: 'a'.repeat(64), not_after: '2026-12-03T00:00:00Z',
  source: { provider_id: 'local-tls', authority: 'mgrd', freshness: 'fresh', confidence: 'proven' },
  allowed_actions: ['activateCertificate'], confirmation_deadline: null, tls_served_on_connection: false,
};
const trial = {
  ...validated, revision: 'trial_revision', sequence: '2', state: 'awaiting-confirmation',
  allowed_actions: ['confirmCertificate'], confirmation_deadline: '2026-12-02T12:02:00Z',
  tls_activation_job_ref: { kind: 'job', id: job }, tls_served_on_connection: true,
};
const ready = () => true;
const detail = '/api/v1/certificates/' + id;
const response = (data, status = 200) => new Response(JSON.stringify(data), {
  status, headers: { 'Content-Type': 'application/json' },
});
function client(network) {
  const records = new Map();
  const api = new API(network, {
    getItem: (key) => records.get(key) ?? null,
    setItem: (key, value) => records.set(key, value),
    removeItem: (key) => records.delete(key),
  });
  api.session = session;
  return api;
}
function accepted(request_id, ref = id, job_id = job) {
  return { request_id, request_epoch: epoch, request_domain: 'management', resource_ref: { kind: 'certificate', id: ref },
    job_id, correlation_id: correlation };
}

void test('certificate lifecycle rechecks exact current review, recovery identity, and the next distinct strong ETag', async () => {
  let server = { ...validated, revision: 'new-revision' };
  let writes = 0;
  let request;
  let receiptRef = wrong;
  const api = client(async (url, init) => {
    if (url.endsWith('/certificates?limit=1')) return response(page);
    if (url.endsWith('/session')) return response(session);
    if (url === detail) return response(server);
    if (url.includes('/requests/')) {
      assert.equal(url, '/api/v1/requests/' + request + '?domain=management&epoch=' + epoch);
      return response({ ...accepted(request, receiptRef), state: 'accepted', command_effect: 'linked-resource',
        job_ref: { id: job, kind: 'job' } });
    }
    assert.equal(init.method, 'POST');
    writes++;
    const payload = JSON.parse(init.body);
    const expected = url.endsWith('/activations') ? validated : trial;
    assert.equal(new Headers(init.headers).get('If-Match'), '"' + expected.revision + '"');
    assert.deepEqual(Object.keys(payload), ['request_id']);
    if (url === detail + '/activations') {
      request = payload.request_id;
      server = trial;
      throw new Error('LOST_ACTIVATION_ACK');
    }
    assert.equal(url, detail + '/confirmations');
    assert.notEqual(payload.request_id, request);
    return response(accepted(payload.request_id, id, confirmJob), 202);
  });
  const first = checkedTLSCertificate(validated, id);
  await assert.rejects(api.changeTLSCertificate(first, 'activate', ready), /TLS_REVIEW_CHANGED/);
  assert.equal(writes, 0);
  server = validated;
  await assert.rejects(api.changeTLSCertificate(first, 'activate', ready), /LOST_ACTIVATION_ACK/);
  const pending = api.pending();
  assert.equal(pending.path, '/certificates/' + id + '/activations');
  await assert.rejects(api.recoverTLSCandidate(pending, ready), /RECEIPT_RESOURCE_MISMATCH/);
  assert.deepEqual(api.pending(), pending);
  receiptRef = id;
  const original = await api.recoverTLSCandidate(pending, ready);
  assert.equal(original.state, 'accepted');
  assert.equal(original.job_ref.id, job);
  assert.equal(api.pending(), null);

  server = { ...trial, tls_served_on_connection: false };
  await assert.rejects(api.changeTLSCertificate(checkedTLSCertificate(trial, id), 'confirm', ready), /TLS_REVIEW_CHANGED/);
  assert.equal(writes, 1);
  server = trial;
  const result = await api.changeTLSCertificate(checkedTLSCertificate(trial, id), 'confirm', ready);
  assert.equal(result.job_id, confirmJob);
  assert.equal(api.pending(), null);
  assert.equal(writes, 2);
});

void test('late TLS transport refusal requires explicit rereview and never auto-retries a confirmation', async () => {
  let posts = 0;
  const api = client(async (url, init) => {
    if (url.endsWith('/certificates?limit=1')) return response(page);
    if (url.endsWith('/session')) return response(session);
    if (url === detail) return response(trial);
    assert.equal(url, detail + '/confirmations');
    assert.equal(init.method, 'POST');
    posts++;
    const { request_id } = JSON.parse(init.body);
    return response({ code: 'TLS_FRESH_CONNECTION_REQUIRED', request_id,
      request_domain: 'management', command_effect: 'not-started' }, 409);
  });
  const current = checkedTLSCertificate(trial, id);
  assert.equal(tlsActionAllowed(current, 'confirm', session, 120_000), false);
  assert.equal(tlsActionAllowed(checkedTLSCertificate({ ...trial, tls_activation_job_ref: null }, id), 'confirm', session), false);
  await assert.rejects(api.changeTLSCertificate(current, 'confirm', ready), /TLS_FRESH_CONNECTION_REQUIRED/);
  assert.equal(api.pending(), null);
  assert.equal(posts, 1);
});
