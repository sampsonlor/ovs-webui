import assert from 'node:assert/strict';
import { test } from 'node:test';
import { API } from '../frontend/src/api.ts';
import { checkpointRestoreReview } from '../frontend/src/checkpoint-restore.ts';
import { Controller } from '../frontend/src/model.ts';

const checkpointID = '11111111-1111-4111-8111-111111111111';
const sourceID = '22222222-2222-4222-8222-222222222222';
const sourceMember = '33333333-3333-4333-8333-333333333333';
const generation = '44444444-4444-4444-8444-444444444444';
const destinationID = '55555555-5555-4555-8555-555555555555';
const destinationMember = '66666666-6666-4666-8666-666666666666';
const principal = '77777777-7777-4777-8777-777777777777';
const candidateID = '88888888-8888-4888-8888-888888888888';
const revision = '99999999-9999-4999-8999-999999999999';
const epoch = 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa';
const digest = '8'.repeat(64);
const date = '2026-09-25T05:04:03.001Z';
const route = `/changes/checkpoints/${checkpointID}?destination=${destinationID}`;
const endpoint = '/checkpoints/restore-to-candidate';
const session = {
  principal_id: principal,
  csrf_token: 'fixture',
  request_epochs: { workspace: epoch },
  effective_capabilities: [
    'state.read',
    'configuration.read',
    'inventory.read',
    'configuration.import',
    'workspace.read',
    'workspace.write',
    'ovs.port.vlan.write',
  ],
};
const source = {
  provider_id: 'mgrd',
  authority: 'durable-evidence',
  observed_at: date,
  freshness: 'fresh',
  confidence: 'proven',
};
const resource = {
  id: checkpointID,
  sequence: '18',
  resource_kind: 'checkpoint',
  state: 'confirmed',
  instance_generation: generation,
  allowed_actions: [],
  sha256: digest,
  scope: 'standalone-system',
  source,
  port_ref: { kind: 'port', id: sourceID },
  interface_ref: { kind: 'interface', id: sourceMember },
};
const port = {
  management_id: destinationID,
  name: 'test-port',
  instance_generation: generation,
  config_revision: 'a'.repeat(64),
  kind: 'single',
  local_port: false,
  interface_refs: [{ kind: 'interface', id: destinationMember }],
  vlan_ownership: 'local-managed',
  allowed_operations: ['port.vlan.set'],
  fields: Object.fromEntries(
    ['vlan_mode', 'tag', 'trunks', 'cvlans'].map((name) => [
      name,
      { editable: true },
    ]),
  ),
  vlan: {
    availability: 'known',
    source,
    native: { vlan_mode: 'access', tag: 41, trunks: [], cvlans: [] },
  },
};
const member = {
  id: destinationMember,
  management_id: destinationMember,
  name: 'test-member',
  instance_generation: generation,
  port_ref: { kind: 'port', id: destinationID },
  source,
  local_interface: false,
  interface_type: 'default',
  config_revision: 'b'.repeat(64),
};
const workspace = {
  request_epochs: { workspace: epoch },
  candidate: {
    id: candidateID,
    revision,
    instance_generation: null,
    current_instance_generation: generation,
    intents: [],
    state: 'empty',
  },
};
const expectedBody = {
  checkpoint_id: checkpointID,
  checkpoint_sha256: digest,
  expected_generation: generation,
  mapping: {
    source_id: sourceID,
    destination_id: destinationID,
    destination_member_id: destinationMember,
  },
};

function fixture(overrides = {}) {
  const requests = [];
  const entries = new Map();
  const api = new API(
    async (url, request) => {
      requests.push({ url, request });
      if (request.method === 'POST' || url.startsWith('/api/v1/requests/'))
        return overrides.command(url, request);
      switch (url) {
        case '/api/v1/session':
          return Response.json(overrides.session ?? session);
        case '/api/v1/workspace':
          return Response.json(overrides.workspace ?? workspace);
        case `/api/v1/checkpoints/${checkpointID}`:
          return Response.json(overrides.source ?? resource);
        case '/api/v1/checkpoints':
          return Response.json({
            items: [],
            snapshot_id: checkpointID,
            instance_generation: null,
            next_cursor: null,
            truncated: false,
          });
        case `/api/v1/ports/${destinationID}`:
          return Response.json(overrides.port ?? port);
        case `/api/v1/interfaces/${destinationMember}`:
          return Response.json(overrides.member ?? member);
        default:
          return Response.json(
            { code: 'UNEXPECTED_TEST_REQUEST' },
            { status: 422 },
          );
      }
    },
    {
      getItem: (key) => entries.get(key) ?? null,
      setItem: (key, value) => entries.set(key, value),
      removeItem: (key) => entries.delete(key),
    },
  );
  return { api, requests, controller: new Controller(api, route) };
}

await test('checkpoint restore resolves the exact authorized standalone Port and current sole member before producing a review', async () => {
  const prepared = fixture();
  await prepared.controller.refresh();
  const review = checkpointRestoreReview(prepared.controller.state);
  assert.deepEqual(review.command, expectedBody);
  assert.equal(review.candidate.revision, revision);
  assert.ok(prepared.requests.every(({ request }) => request.method === 'GET'));
  for (const overrides of [
    { source: { ...resource, source: { ...source, freshness: 'stale' } } },
    { member: { ...member, interface_type: 'internal' } },
    { member: { ...member, port_ref: { kind: 'port', id: sourceID } } },
    { port: { ...port, vlan_ownership: 'externally-controlled' } },
    {
      workspace: {
        ...workspace,
        candidate: { ...workspace.candidate, state: 'conflict' },
      },
    },
    { workspace: { ...workspace, request_epochs: { workspace: generation } } },
    {
      session: {
        ...session,
        effective_capabilities: session.effective_capabilities.filter(
          (cap) => cap !== 'configuration.import',
        ),
      },
    },
  ]) {
    const sample = fixture(overrides);
    await sample.controller.refresh();
    assert.equal(checkpointRestoreReview(sample.controller.state), null);
    await sample.controller.restoreCheckpoint(review.key);
    assert.ok(sample.requests.every(({ request }) => request.method === 'GET'));
  }
});

await test('checkpoint restore submits one If-Match Candidate command and recovers only the original scoped Candidate', async () => {
  let acceptedID = sourceID;
  let original;
  const { api, controller, requests } = fixture({
    command(url, request) {
      if (request.method === 'POST') {
        const body = JSON.parse(request.body);
        assert.deepEqual(body, {
          ...expectedBody,
          request_id: request.headers['Idempotency-Key'],
        });
        assert.equal(url, `/api/v1${endpoint}`);
        assert.equal(request.headers['If-Match'], `"${revision}"`);
        assert.equal(request.headers['X-OVS-Request-Epoch'], epoch);
        original = {
          request_id: body.request_id,
          request_domain: 'workspace',
          request_epoch: epoch,
        };
        throw new Error('Synthetic lost reply');
      }
      assert.equal(
        url,
        `/api/v1/requests/${original.request_id}?domain=workspace&epoch=${epoch}`,
      );
      return Response.json({
        ...original,
        state: 'completed',
        resource_ref: { kind: 'candidate', id: acceptedID },
      });
    },
  });
  await controller.refresh();
  const review = checkpointRestoreReview(controller.state);
  await controller.restoreCheckpoint(review.key);
  assert.equal(api.pending().expected_candidate_id, candidateID);
  await controller.restoreCheckpoint(review.key);
  await assert.rejects(api.recover(), /RECEIPT_RESOURCE_MISMATCH/);
  assert.equal(api.pending().request_id, original.request_id);
  acceptedID = candidateID;
  assert.deepEqual((await api.recover()).resource_ref, {
    kind: 'candidate',
    id: candidateID,
  });
  assert.equal(api.pending(), null);
  assert.equal(
    requests.filter(({ request }) => request.method === 'POST').length,
    1,
  );
});

await test(
  'checkpoint restore cancels dispatch if the route, session or permission changes before the command lock is awarded',
  { timeout: 5000 },
  async () => {
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      value: {},
    });
    try {
      for (const change of ['route', 'session', 'permission']) {
        const waiting = Promise.withResolvers();
        const ready = Promise.withResolvers();
        Object.defineProperty(navigator, 'locks', {
          configurable: true,
          value: {
            request: async (_scope, _options, run) => {
              waiting.resolve();
              await ready.promise;
              return run({});
            },
          },
        });
        const overrides = {};
        const { api, controller, requests } = fixture(overrides);
        await controller.refresh();
        const stage = controller.restoreCheckpoint(
          checkpointRestoreReview(controller.state).key,
        );
        await waiting.promise;
        if (change === 'route') {
          controller.go('/changes/checkpoints');
        } else {
          overrides.session =
            change === 'session'
              ? { ...session, csrf_token: 'new-fixture-session' }
              : {
                  ...session,
                  effective_capabilities: session.effective_capabilities.filter(
                    (cap) => cap !== 'configuration.import',
                  ),
                };
          await controller.refresh();
        }
        ready.resolve();
        await stage;
        assert.ok(
          requests.every(({ request }) => request.method === 'GET'),
          change,
        );
        assert.equal(api.pending(), null, change);
      }
    } finally {
      delete navigator.locks;
      delete globalThis.window;
    }
  },
);
