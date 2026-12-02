import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { tlsEnrollment, validTLSCandidateInput } from '../frontend/src/tls-enrollment.ts';

const principal = '11111111-1111-4111-8111-111111111111';
const epoch = '22222222-2222-4222-8222-222222222222';
const certificate = '33333333-3333-4333-8333-333333333333';
const snapshot = '44444444-4444-4444-8444-444444444444';
const job = '55555555-5555-4555-8555-555555555555';
const input = { certificate_pem: 'fixture chain input', private_key_pem: 'fixture transient secret input' };
const session = {
  principal_id: principal, csrf_token: 'synthetic-csrf',
  request_epochs: { management: epoch, workspace: epoch },
  effective_capabilities: ['access.tls.manage', 'requests.read'],
  server_time: '2026-12-02T12:00:00Z', elevated_until: '2026-12-02T12:05:00Z',
};
const ready = () => true;
const page = (mode) => ({
  snapshot_id: snapshot, instance_generation: null, next_cursor: null, truncated: false,
  items: [], tls_enrollment: mode,
});
const reply = (body, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
function client(transport, claims = session) {
  const saved = new Map();
  const api = new API(transport, {
    getItem: (key) => saved.get(key) ?? null,
    setItem: (key, value) => saved.set(key, value),
    removeItem: (key) => saved.delete(key),
  });
  api.session = claims;
  return { api, saved };
}

void test('an unproven endpoint cannot expose an enrollment path', async () => {
  assert.equal(tlsEnrollment(page('managed')), 'managed');
  assert.equal(tlsEnrollment(page('static')), 'static');
  assert.equal(tlsEnrollment(page('future')), 'unavailable');
  assert.equal(validTLSCandidateInput({ ...input, private_key_pem: 'é'.repeat(32768) }), true);
  assert.equal(validTLSCandidateInput({ ...input, private_key_pem: 'é'.repeat(32769) }), false);
  for (const mode of ['static', 'unavailable', undefined]) {
    const { api } = client(async (url, options) => {
      assert.equal(url, '/api/v1/certificates?limit=1');
      assert.equal(options.method, 'GET');
      return reply(page(mode));
    });
    await assert.rejects(api.createTLSCandidate(input, ready), /TLS_ENROLLMENT_UNAVAILABLE/);
    assert.equal(api.pending(), null);
  }
  const { api } = client(() => { throw new Error('unexpected transport'); },
    { ...session, effective_capabilities: ['access.tls.manage'] });
  await assert.rejects(api.createTLSCandidate(input, ready), /TLS_REVIEW_CHANGED/);
  await assert.rejects(api.command('/certificates', 'POST', 'management', input), /TLS_REVIEW_CHANGED/);
});

void test('managed enrollment rechecks the original session and elevation before sending any certificate material', async () => {
  for (const claims of [
    { ...session, request_epochs: { ...session.request_epochs, management: snapshot } },
    { ...session, csrf_token: 'new-csrf' },
    { ...session, effective_capabilities: ['access.tls.manage'] },
    { ...session, elevated_until: session.server_time },
  ]) {
    const urls = [];
    const { api } = client(async (url, options) => {
      urls.push(url);
      assert.equal(options.method, 'GET');
      return url.endsWith('/session') ? reply(claims) : reply(page('managed'));
    });
    await assert.rejects(api.createTLSCandidate(input, ready), /TLS_REVIEW_CHANGED/);
    assert.deepEqual(urls, ['/api/v1/certificates?limit=1', '/api/v1/session']);
    assert.equal(api.pending(), null);
  }
});

void test('an uncertain certificate result preserves only identity and recovers the original with GET', async () => {
  let request;
  let calls = 0;
  let state = 'accepted';
  let jobKind = 'job';
  const { api, saved } = client(async (url, options) => {
    calls++;
    if (url === '/api/v1/certificates?limit=1') return reply(page('managed'));
    if (url === '/api/v1/session') return reply(session);
    if (options.method === 'POST') {
      assert.equal(url, '/api/v1/certificates');
      const payload = JSON.parse(options.body);
      request = payload.request_id;
      assert.equal(payload.private_key_pem === input.private_key_pem, true);
      assert.deepEqual(JSON.parse([...saved.values()][0]), {
        request_id: request, request_epoch: epoch, request_domain: 'management',
        principal_id: principal, path: '/certificates',
      });
      throw new Error('LOST_ACK');
    }
    assert.equal(url, '/api/v1/requests/' + request + '?domain=management&epoch=' + epoch);
    return reply({
      request_id: request, request_epoch: epoch, request_domain: 'management', correlation_id: snapshot,
      state, command_effect: 'linked-resource',
      resource_ref: { kind: 'certificate', id: certificate }, job_ref: { kind: jobKind, id: job },
    });
  });
  await assert.rejects(api.createTLSCandidate(input, ready), /LOST_ACK/);
  const original = api.pending();
  await assert.rejects(api.createTLSCandidate(input, ready), /REQUEST_RECOVERY_REQUIRED/);
  assert.equal((await api.recoverTLSCandidate(original, ready)).state, 'accepted');
  assert.deepEqual(api.pending(), original);
  state = 'completed';
  jobKind = 'certificate';
  await assert.rejects(api.recoverTLSCandidate(original, ready), /RECEIPT_RESOURCE_MISMATCH/);
  assert.deepEqual(api.pending(), original);
  jobKind = 'job';
  const recovered = await api.recoverTLSCandidate(original, ready);
  assert.equal(recovered.resource_ref.id, certificate);
  assert.equal(api.pending(), null);
  assert.equal(calls, 6);
});
