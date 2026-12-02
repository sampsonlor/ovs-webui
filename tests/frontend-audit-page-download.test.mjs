import assert from 'node:assert/strict';
import test from 'node:test';
import { auditPageReview } from '../frontend/src/audit-page-download.ts';

const uuid = (n) => `11111111-1111-4111-8111-${String(n).padStart(12, '0')}`;
const [principal, snapshot, item, object, epoch, correlation, job] = [1, 2, 3, 4, 5, 6, 7].map(uuid);
const observed = '2026-12-02T01:02:03Z';
const session = {
  principal_id: principal, csrf_token: 'private-fixture-value', request_epochs: { management: epoch },
  effective_capabilities: ['audit.read'],
};
const row = {
  id: item, resource_kind: 'audit', state: 'recorded', occurred_at: observed,
  origin: 'Manager', operation: 'cancelJob', result: 'cancel-requested', reason_code: 'ACK',
  object_refs: [{ kind: 'port', id: object }], job_id: job, correlation_id: correlation,
  actor_id: 'actor-only', credential_id: 'credential-only', request_epoch: 'request-epoch-only',
  source: { exposed_only_in_manager: 'unused-shape' }, received_metadata: { target: 'body-only' },
};
const resource = {
  snapshot_id: snapshot, source: { provider_id: 'mgrd', authority: 'durable-evidence',
    freshness: 'fresh', confidence: 'proven', observed_at: observed },
  export_format: 'json', coverage: 'authorized-retained-records', items: [row],
  retention: { days: 180, max_records: 500_000, protected_records_retained: true, pruned_through_unix_ms: '0' },
  next_cursor: 'next_sealed_payload', truncated: true,
};
const load = (value) => ({ status: 'ready', value, received: 100, error: '' });
const evidence = (value, query = '', current = session, now = 102) =>
  auditPageReview(load(value), current, true, '/operations/audit', query, now);

await test('Audit export is the exact authorized page projection, with retention and explicit continuation', () => {
  const query = `?cursor=sealed_input&limit=25&object_id=${object}&job_id=${job}&correlation_id=${correlation}&origin=Manager&filter=cancel`;
  const { document, reviewKey } = evidence(resource, query);
  assert.equal(document.format, 'ovs-webui.audit-page.v1');
  assert.equal(document.coverage, 'authorized-retained-records');
  assert.equal(document.snapshot_id, snapshot);
  assert.deepEqual(document.scope, {
    position: 'continuation-page', limit: 25, object_id: object, job_id: job,
    correlation_id: correlation, origin: 'Manager', operation_filter_applied: true,
  });
  assert.equal(document.has_next_page, true);
  assert.equal(document.truncated, true);
  assert.deepEqual(document.records, [{
    id: item, operation: 'cancelJob', result: 'cancel-requested', reason_code: 'ACK', origin: 'Manager',
    occurred_at: observed,
  }]);
  for (const hidden of ['sealed_input', 'next_sealed_payload', 'credential-only', 'actor-only', 'private-fixture-value',
    'request-epoch-only', 'body-only', 'unused-shape', '"cancel"'])
    assert.ok(!JSON.stringify(document).includes(hidden));
  const empty = evidence({ ...resource, items: [], truncated: false, next_cursor: null });
  assert.deepEqual(empty.document.records, []);
  assert.equal(empty.document.has_next_page, false);
  const scopedEmpty = evidence({ ...resource, items: [], truncated: false, next_cursor: null }, '?filter=unicode%20%CE%BB');
  assert.equal(scopedEmpty.document.scope.operation_filter_applied, true);
  assert.ok(!JSON.stringify(scopedEmpty.document).includes('unicode'));

  const refreshed = evidence({ ...resource, snapshot_id: uuid(8), next_cursor: 'rotated_cursor' }, query);
  assert.equal(refreshed.reviewKey, reviewKey);
  assert.equal(refreshed.document.snapshot_id, uuid(8));
  assert.notEqual(evidence(resource, query.replace('sealed_input', 'different')).reviewKey, reviewKey);
  assert.notEqual(evidence(resource, query.replace('filter=cancel', 'filter=Job')).reviewKey, reviewKey);
  assert.notEqual(evidence(resource, query, { ...session, csrf_token: 'new-context' }).reviewKey, reviewKey);
  assert.notEqual(evidence({ ...resource, items: [{ ...row, result: 'cancelled' }] }, query).reviewKey, reviewKey);
});

await test('Audit export withholds stale, unauthorized, malformed and scope-mismatched pages', () => {
  assert.equal(evidence(resource, '', { ...session, effective_capabilities: ['events.read'] }), null);
  assert.equal(evidence(resource, '', session, 5_101), null);
  assert.equal(auditPageReview(load(resource), session, false, '/operations/audit', '', 102), null);
  assert.equal(auditPageReview(load(resource), session, true, `/operations/audit/${item}`, '', 102), null);
  for (const query of [
    '?cursor=malformed.token', '?limit=5000', '?limit=25&limit=25', '?unbound=a',
    '?origin=External', '?filter=something-else', '?filter=non%20code', `?object_id=${job}`,
  ]) assert.equal(evidence(resource, query), null);
  for (const patch of [
    { coverage: 'full-history' }, { export_format: 'zip' }, { truncated: false },
    { retention: null }, { source: { ...resource.source, freshness: 'stale' } },
    { items: [{ ...row, resource_kind: 'event' }] }, { items: [{ ...row, operation: 'unexpected free text' }] },
    { items: [row, row] },
  ]) assert.equal(evidence({ ...resource, ...patch }), null);
});
