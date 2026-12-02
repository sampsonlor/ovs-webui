import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { Controller } from '../frontend/src/model.ts';
import { canReadUserPortLabel, checkedUserPortLabel, userPortLabelPath, validUserPortLabel } from '../frontend/src/port-label.ts';

const port = '11111111-1111-4111-8111-111111111111';
const other = '22222222-2222-4222-8222-222222222222';
const generation = '33333333-3333-4333-8333-333333333333';
const review = { port_id: port, instance_generation: generation, label: '', revision: 'a'.repeat(64) };
const session = {
  principal_id: other, effective_capabilities: ['workspace.read', 'workspace.write', 'inventory.read', 'state.read'],
  request_epochs: { workspace: generation }, csrf_token: 'synthetic-fixture',
};
const json = (value) => new Response(JSON.stringify(value), { headers: { 'Content-Type': 'application/json' } });

await test('only exact current Port label observations and bounded strings are trusted', () => {
  assert.equal(canReadUserPortLabel(session), true);
  for (const required of ['workspace.read', 'inventory.read', 'state.read'])
    assert.equal(canReadUserPortLabel({ ...session,
      effective_capabilities: session.effective_capabilities.filter(capability => capability !== required) }), false);
  assert.deepEqual(checkedUserPortLabel(review, port, generation), review);
  assert.equal(checkedUserPortLabel({ ...review, owner_id: other }, port, generation), null);
  assert.equal(checkedUserPortLabel({ ...review, revision: 'not-strong' }, port, generation), null);
  assert.equal(checkedUserPortLabel(review, other, generation), null);
  assert.equal(checkedUserPortLabel(review, port, other), null);
  assert.equal(validUserPortLabel('网'.repeat(48)), true);
  assert.equal(validUserPortLabel('\u{1F310}'.repeat(48)), true);
  for (const text of ['网'.repeat(49), '\u{1F310}'.repeat(49), ' trailing ', 'two\nlines', '\ud800']) {
    assert.equal(validUserPortLabel(text), false);
  }
});

await test('Port details omit label traffic when any native or workspace read capability is missing', async () => {
  for (const required of ['workspace.read', 'inventory.read', 'state.read']) {
    const calls = [];
    const api = new API(async (path) => {
      calls.push(path);
      if (path === '/api/v1/session') return json({
        ...session, effective_capabilities: session.effective_capabilities.filter(capability => capability !== required),
      });
      if (path === '/api/v1/workspace') return json({ candidate: null });
      if (path === '/api/v1/ports/' + port) return json({ management_id: port });
      return new Response('unavailable', { status: 503 });
    }, { getItem: () => null, setItem: () => {}, removeItem: () => {} });
    const controller = new Controller(api, '/ports/' + port);
    await controller.refresh();
    assert.equal(controller.state.sessionReady, true);
    assert.equal(calls.includes('/api/v1' + userPortLabelPath(port)), false);
  }
});

await test('only an exact completed historical label receipt with null links clears the pending command', async () => {
  const storage = new Map();
  let requestID;
  let state = 'accepted';
  let link = null;
  const api = new API(async (_, input) => {
    if (input.method === 'PATCH') {
      requestID = JSON.parse(input.body).request_id;
      throw new Error('reply lost');
    }
    return json({
      request_id: requestID, request_domain: 'workspace', request_epoch: generation, state,
      command_effect: 'historical-resource', resource_ref: link, job_ref: null, correlation_id: other,
    });
  }, { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value),
    removeItem: key => storage.delete(key) });
  api.session = session;
  await assert.rejects(api.saveUserPortLabel(review, 'label', () => true), /reply lost/);
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  assert.equal(api.pending().request_id, requestID);
  state = 'completed';
  link = { kind: 'port', id: port };
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  assert.equal(api.pending().request_id, requestID);
  link = null;
  await api.recover();
  assert.equal(api.pending(), null);
});

await test('saving locks the reviewed Port and workspace receipt and withholds a mismatched response', async () => {
  const storage = new Map();
  let request;
  let replies = 0;
  const api = new API(async (path, input) => {
    replies++;
    if (input.method === 'PATCH') {
      request = JSON.parse(input.body);
      assert.equal(path, '/api/v1' + userPortLabelPath(port));
      assert.equal(input.headers['If-Match'], '"' + review.revision + '"');
      assert.equal(input.headers['Idempotency-Key'], request.request_id);
      assert.equal(request.expected_generation, generation);
      return json({ ...review, port_id: other, label: request.label });
    }
    assert.equal(path, `/api/v1/requests/${request.request_id}?domain=workspace&epoch=${generation}`);
    return json({
      request_id: request.request_id, request_domain: 'workspace', request_epoch: generation,
      state: 'completed', resource_ref: { kind: 'port', id: port },
    });
  }, { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value),
    removeItem: key => storage.delete(key) });
  api.session = session;
  await assert.rejects(api.saveUserPortLabel(review, '机房南区', () => false), /PORT_LABEL_REVIEW_CHANGED/);
  assert.equal(replies, 0);
  await assert.rejects(api.saveUserPortLabel(review, '机房南区', () => true), /COMMAND_RESPONSE_IDENTITY_MISMATCH/);
  assert.equal(api.pending()?.request_id, request.request_id);
  assert.equal([...storage.values()][0].includes('机房南区'), false);
  await assert.rejects(api.saveUserPortLabel(review, 'duplicate', () => true), /REQUEST_RECOVERY_REQUIRED/);
  await api.recover();
  assert.equal(api.pending(), null);
  assert.equal(replies, 2);
});
