import assert from 'node:assert/strict';
import test from 'node:test';
import { API } from '../frontend/src/api.ts';
import { canCancelInterfaceCounter } from '../frontend/src/diagnostics.ts';

const uuid = (n) => `11111111-1111-4111-8111-${String(n).padStart(12, '0')}`;
const [owner, jobID, port, ack, epoch, unrelated] = [1, 2, 3, 4, 5, 6].map(uuid);
const session = {
  principal_id: owner, effective_capabilities: ['inventory.read', 'diagnostics.active', 'jobs.read', 'jobs.cancel'],
  request_epochs: { management: epoch, workspace: epoch }, csrf_token: 'fixture-only',
};
const job = {
  id: jobID, state: 'running', sequence: '2', resource_kind: 'job', owner_id: owner,
  operation: 'runInterfaceCounterDiagnostic', resource_ref: { kind: 'port', id: port },
  cancellable: true, allowed_actions: ['cancel'],
};
const path = `/jobs/${jobID}/cancellations`;
const json = (value) => Response.json(value);
function apiWith(transport) {
  const values = new Map();
  const api = new API(transport, {
    getItem: (key) => values.get(key) ?? null,
    setItem: (key, value) => values.set(key, value),
    removeItem: (key) => values.delete(key),
  });
  api.session = session;
  return api;
}

await test('cancel uses exact owner, typed counter target, grants, current sequence and manager permission', () => {
  assert.equal(canCancelInterfaceCounter(job, session), true);
  assert.equal(canCancelInterfaceCounter({ ...job, state: 'queued' }, session), true);
  for (const patch of [
    { owner_id: unrelated }, { operation: 'createCapture' }, { id: 'invalid' },
    { state: 'completed' }, { state: 'cancel-requested' }, { state: 'needs-attention' },
    { cancellable: false }, { allowed_actions: [] }, { resource_ref: { kind: 'bridge', id: port } },
    { sequence: 2 }, { resource_kind: 'port' },
  ]) assert.equal(canCancelInterfaceCounter({ ...job, ...patch }, session), false);
  for (const omitted of session.effective_capabilities)
    assert.equal(canCancelInterfaceCounter(job, {
      ...session, effective_capabilities: session.effective_capabilities.filter((cap) => cap !== omitted),
    }), false);
});

await test('reviewed counter cancellation sends an exact management command and clears a verified acknowledgement', async () => {
  const calls = [];
  const api = apiWith(async (url, options) => {
    calls.push(options.method);
    assert.equal(url, '/api/v1' + path);
    const command = JSON.parse(options.body);
    assert.deepEqual(command, { request_id: options.headers['Idempotency-Key'] });
    assert.equal(options.headers['X-OVS-Request-Epoch'], epoch);
    return json({ request_id: command.request_id, request_domain: 'management', request_epoch: epoch,
      resource_ref: { kind: 'job', id: jobID }, job_id: ack });
  });
  await assert.rejects(api.cancelInterfaceCounter(job, () => false), /COUNTER_CANCELLATION_REVIEW_CHANGED/);
  await assert.rejects(api.cancelInterfaceCounter({ ...job, owner_id: unrelated }, () => true),
    /COUNTER_CANCELLATION_REVIEW_CHANGED/);
  assert.equal(api.pending(), null);
  assert.deepEqual(calls, []);
  assert.equal((await api.cancelInterfaceCounter(job, () => true)).job_id, ack);
  assert.equal(api.pending(), null);
  assert.deepEqual(calls, ['POST']);
});

await test('counter cancellation recovers only the original target and acknowledgement without resending', async () => {
  const calls = [];
  let target = unrelated;
  let acknowledgement = ack;
  const api = apiWith(async (url, options) => {
    calls.push(options.method);
    if (options.method === 'POST') throw new TypeError('original reply lost');
    const pending = api.pending();
    assert.equal(url, `/api/v1/requests/${pending.request_id}?domain=management&epoch=${epoch}`);
    return json({ ...pending, state: 'completed',
      resource_ref: { kind: 'job', id: target }, job_ref: { kind: 'job', id: acknowledgement } });
  });
  await assert.rejects(api.cancelInterfaceCounter(job, () => true), /original reply lost/);
  const original = api.pending();
  assert.equal(original.path, path);
  assert.deepEqual(Object.keys(original).sort(), ['path', 'principal_id', 'request_domain', 'request_epoch', 'request_id']);
  await assert.rejects(api.cancelInterfaceCounter(job, () => true), /REQUEST_RECOVERY_REQUIRED/);
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  assert.deepEqual(api.pending(), original);
  target = jobID;
  acknowledgement = jobID;
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  assert.deepEqual(api.pending(), original);
  acknowledgement = ack;
  assert.equal((await api.recover()).resource_ref.id, jobID);
  assert.equal(api.pending(), null);
  assert.deepEqual(calls, ['POST', 'GET', 'GET', 'GET']);
});
