import assert from 'node:assert/strict';
import test from 'node:test';
import { API } from '../frontend/src/api.ts';
import { Controller } from '../frontend/src/model.ts';
import { jobListEvidence, jobListLocation, jobListPath, jobListURL, validJobFilter } from '../frontend/src/jobs-page.ts';

const uuid = (n) => `11111111-1111-4111-8111-${String(n).padStart(12, '0')}`;
const [owner, id, object, correlation, snapshot, epoch, other] = [1, 2, 3, 4, 5, 6, 7].map(uuid);
const session = {
  principal_id: owner, effective_capabilities: ['jobs.read', 'diagnostics.active'], csrf_token: 'fixture-only',
  request_epochs: { management: epoch, workspace: epoch },
};
const at = '2026-12-02T00:00:00Z';
const source = { provider_id: 'mgrd', authority: 'durable-evidence', observed_at: at, freshness: 'fresh', confidence: 'proven' };
const job = {
  id, resource_kind: 'job', owner_id: owner, operation: 'runInterfaceCounterDiagnostic',
  capability: 'diagnostics.active', state: 'running', updated_at: at, reason_code: 'diagnostic-admitted',
  resource_ref: { kind: 'port', id: object }, correlation_id: correlation, credential_id: 'private-fixture',
};
const page = {
  snapshot_id: snapshot, coverage: 'authorized-retained-records', source, items: [job],
  next_cursor: 'sealed_next_page', truncated: true,
};
const scope = `?filter=Counter&object_id=${object}&job_id=${id}&correlation_id=${correlation}&origin=Manager&limit=2`;
const original = scope + '&cursor=sealed_previous_page';
const load = (value) => ({ status: 'ready', value, error: '', received: 100 });
const evidence = (value, path = '', identity = session, now = 102) =>
  jobListEvidence(load(value), identity, true, jobListLocation(path), now);
const toParams = (path) => Object.fromEntries(new URL(path, 'https://localhost').searchParams);

await test('Native Jobs retain the exact current filter and limit when following or restarting a cursor', () => {
  const loc = jobListLocation(original);
  assert.deepEqual(toParams(jobListPath(loc)), toParams('/jobs' + original));
  assert.deepEqual(toParams(jobListURL(loc, 'sealed_next_page')), {
    ...toParams('/jobs' + scope), cursor: 'sealed_next_page',
  });
  assert.deepEqual(toParams(jobListURL(loc, null)), toParams('/jobs' + scope));
  assert.equal(jobListPath(jobListLocation('')), '/jobs');
  assert.equal(jobListLocation('?limit=%2B025').limit, 25);
  assert.equal(jobListLocation('?filter=%20Counter%20').filter, ' Counter ');
  assert.equal(validJobFilter('é'.repeat(512)), true);
  assert.equal(validJobFilter('é'.repeat(513)), false);
  for (const query of [
    '?cursor=opaque.token', '?cursor=', '?cursor=a&cursor=b', '?filter=', '?limit=501', '?limit=0', '?limit=2.0',
    '?unknown=true', '?object_id=abc', '?job_id=../../job', '?correlation_id=all', '?origin=manager',
  ]) assert.equal(jobListLocation(query), null);
});

await test('Native Jobs distinguish retention truncation, empty scope, stale, expired and unavailable results', () => {
  assert.deepEqual(evidence(page, scope), {
    state: 'ready', page: { rows: [{ id, operation: job.operation, state: job.state,
      reason: job.reason_code, updatedAt: at }], next: page.next_cursor, truncated: true },
  });
  const empty = { ...page, items: [], next_cursor: null, truncated: false };
  assert.deepEqual(evidence(empty, '?origin=External'), {
    state: 'ready', page: { rows: [], next: null, truncated: false },
  });
  assert.deepEqual(evidence(page, '?origin=External'), { state: 'unavailable' });
  assert.deepEqual(evidence(page, '?filter=someOtherJob'), { state: 'unavailable' });
  assert.deepEqual(evidence(page, `?object_id=${other}`), { state: 'unavailable' });
  assert.deepEqual(evidence(page, '', session, 5_101), { state: 'stale' });
  assert.deepEqual(evidence({ ...page, source: { ...source, freshness: 'stale' } }), { state: 'stale' });
  assert.deepEqual(evidence({ ...page, truncated: false }), { state: 'unavailable' });
  assert.deepEqual(evidence({ ...page, next_cursor: 'sealed_previous_page' }, original), { state: 'unavailable' });
  assert.deepEqual(evidence({ ...page, items: [job, job] }), { state: 'unavailable' });
  assert.deepEqual(evidence(page, '', { ...session, principal_id: other }), { state: 'unavailable' });
  assert.deepEqual(evidence(page, '', { ...session, effective_capabilities: ['jobs.read'] }), { state: 'unavailable' });
  assert.deepEqual(evidence(page, '', { ...session, effective_capabilities: [] }), { state: 'denied' });
  const expired = { status: 'unavailable', value: null, error: 'CURSOR_EXPIRED', received: 102 };
  assert.deepEqual(jobListEvidence(expired, session, true, jobListLocation(original), 102), { state: 'expired' });
});

await test('only exact valid Jobs list reads use native pagination and detail routes keep their original Job identity', async () => {
  const calls = [];
  const storage = { getItem: () => null, setItem: () => {}, removeItem: () => {} };
  const api = new API(async (url, options) => {
    calls.push([url, options.method]);
    if (url === '/api/v1/session') return Response.json(session);
    if (url === `/api/v1/jobs/${id}`) return Response.json(job);
    return Response.json(page);
  }, storage);
  const direct = new Controller(api, '/operations/jobs' + original);
  await direct.refresh();
  const [native] = calls.find(([url]) => url.startsWith('/api/v1/jobs?'));
  assert.deepEqual(toParams(native), toParams('/jobs' + original));
  assert.equal(direct.state.resource.value.snapshot_id, snapshot);
  calls.length = 0;
  await new Controller(api, '/operations/jobs?filter=Counter?exact').refresh();
  assert.ok(calls.some(([url]) => url.startsWith('/api/v1/jobs?') && toParams(url).filter === 'Counter?exact'));
  calls.length = 0;
  await new Controller(api, '/operations/jobs?cursor=a&cursor=b').refresh();
  assert.ok(calls.every(([url]) => !url.startsWith('/api/v1/jobs')));
  calls.length = 0;
  await new Controller(api, `/operations/jobs/${id}?limit=2&cursor=sealed_next_page`).refresh();
  assert.ok(calls.some(([url, method]) => url === `/api/v1/jobs/${id}` && method === 'GET'));
});
