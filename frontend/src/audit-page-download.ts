import type { Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import type { Load } from './model.ts';
import { has } from './policy.ts';

const maxAge = 5_000;
const code = /^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$/;
const sealedCursor = /^[A-Za-z0-9_-]{1,4096}$/;
const unixMillis = /^(?:0|[1-9][0-9]{0,17})$/;
const timestamp = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/;
const listFields = new Set(['cursor', 'limit', 'object_id', 'job_id', 'correlation_id', 'origin', 'filter']);
type Origin = 'Manager' | 'External' | 'Unknown';

type Scope = {
  position: 'first-page' | 'continuation-page';
  limit: number;
  object_id: string | null;
  job_id: string | null;
  correlation_id: string | null;
  origin: Origin | null;
  operation_filter_applied: boolean;
};
type AuditRow = {
  id: string;
  operation: string;
  result: string;
  reason_code: string | null;
  origin: Origin;
  occurred_at: string;
};

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function time(value: unknown): value is string {
  return typeof value === 'string' && timestamp.test(value) && Number.isFinite(Date.parse(value));
}

function validOrigin(value: unknown): value is Origin {
  return value === 'Manager' || value === 'External' || value === 'Unknown';
}

function readScope(query: string): { scope: Scope; cursor: string | null; operation: string | null } | null {
  const params = new URLSearchParams(query);
  const keys = [...params.keys()];
  if (keys.length !== new Set(keys).size || keys.some(key => !listFields.has(key))) return null;
  const cursor = params.get('cursor');
  const limit = params.get('limit') ?? '100';
  const object = params.get('object_id');
  const job = params.get('job_id');
  const correlation = params.get('correlation_id');
  const origin = params.get('origin');
  const operation = params.get('filter');
  if ((cursor !== null && !sealedCursor.test(cursor)) || !/^[1-9][0-9]{0,2}$/.test(limit) || Number(limit) > 500 ||
    [object, job, correlation].some(id => id !== null && !isManagementID(id)) ||
    (operation !== null && (operation.length === 0 || new TextEncoder().encode(operation).length > 1024)) || (origin !== null && !validOrigin(origin))) return null;
  return {
    scope: {
      position: cursor ? 'continuation-page' : 'first-page', limit: Number(limit),
      object_id: object, job_id: job, correlation_id: correlation, origin, operation_filter_applied: operation !== null,
    },
    cursor, operation,
  };
}

function auditRow(item: unknown, scope: Scope, operation: string | null): AuditRow | null {
  if (!record(item) || item.resource_kind !== 'audit' || item.state !== 'recorded' ||
    !isManagementID(item.id) || !validOrigin(item.origin) || !time(item.occurred_at) ||
    typeof item.operation !== 'string' || !code.test(item.operation) ||
    typeof item.result !== 'string' || !code.test(item.result)) return null;
  if (item.reason_code !== undefined && (typeof item.reason_code !== 'string' || !code.test(item.reason_code))) return null;
  if ((scope.origin && scope.origin !== item.origin) ||
    (scope.job_id && scope.job_id !== item.job_id) ||
    (scope.correlation_id && scope.correlation_id !== item.correlation_id) ||
    (operation && !item.operation.toLowerCase().includes(operation)) ||
    (scope.object_id && (!Array.isArray(item.object_refs) || !item.object_refs.some(ref => record(ref) && ref.id === scope.object_id))))
    return null;
  return {
    id: item.id, operation: item.operation, result: item.result, reason_code: item.reason_code ?? null,
    origin: item.origin, occurred_at: item.occurred_at,
  };
}

export function auditPageReview(
  load: Load<unknown>, session: Session | null, sessionReady: boolean, path: string, query: string, now: number,
) {
  if (!sessionReady || !session || !has(session, 'audit.read') || path !== '/operations/audit' ||
    load.status !== 'ready' || now - load.received > maxAge) return null;
  const selection = readScope(query);
  const page = load.value;
  if (!selection || !record(page) || !isManagementID(page.snapshot_id) ||
    page.coverage !== 'authorized-retained-records' || page.export_format !== 'json' ||
    !record(page.source) || !record(page.retention) || !Array.isArray(page.items) ||
    page.items.length > selection.scope.limit || typeof page.truncated !== 'boolean' ||
    (page.next_cursor !== null && (typeof page.next_cursor !== 'string' || !sealedCursor.test(page.next_cursor))) ||
    page.truncated !== (page.next_cursor !== null)) return null;
  const { source, retention } = page;
  if (source.provider_id !== 'mgrd' || source.authority !== 'durable-evidence' || source.freshness !== 'fresh' ||
    source.confidence !== 'proven' || !time(source.observed_at) ||
    typeof retention.days !== 'number' || !Number.isSafeInteger(retention.days) || retention.days < 1 ||
    typeof retention.max_records !== 'number' || !Number.isSafeInteger(retention.max_records) || retention.max_records < 1 ||
    typeof retention.pruned_through_unix_ms !== 'string' || !unixMillis.test(retention.pruned_through_unix_ms) ||
    retention.protected_records_retained !== true) return null;

  const operation = selection.operation?.replace(/[A-Z]/g, character => character.toLowerCase()) ?? null;
  const rows: AuditRow[] = [];
  for (const item of page.items) {
    const row = auditRow(item, selection.scope, operation);
    if (!row) return null;
    rows.push(row);
  }
  if (new Set(rows.map(row => row.id)).size !== rows.length) return null;
  const pageContent = {
    scope: selection.scope, has_next_page: page.next_cursor !== null, truncated: page.truncated,
    retention: { days: retention.days, max_records: retention.max_records, pruned_through_unix_ms: retention.pruned_through_unix_ms },
    records: rows,
  };
  return {
    // First-page polling emits a new transport snapshot for unchanged records.
    reviewKey: JSON.stringify([session.principal_id, session.csrf_token, session.request_epochs.management, selection.cursor, selection.operation, pageContent]),
    document: {
      format: 'ovs-webui.audit-page.v1', coverage: 'authorized-retained-records',
      snapshot_id: page.snapshot_id, observed_at: source.observed_at,
      ...pageContent,
    },
  };
}
