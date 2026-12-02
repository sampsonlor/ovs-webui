import type { Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import type { Load } from './model.ts';
import { has } from './policy.ts';

export const jobsRoute = '/operations/jobs';
const maxAgeMs = 5_000;
const defaultLimit = 100;
const knownFields = new Set(['cursor', 'limit', 'filter', 'object_id', 'job_id', 'correlation_id', 'origin']);
const cursorPattern = /^[A-Za-z0-9_-]{1,4096}$/;
const evidenceCode = /^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$/;

type Origin = 'Manager' | 'External' | 'Unknown';

export type JobListLocation = {
  cursor: string | null;
  limit: number | null;
  filter: string | null;
  object_id: string | null;
  job_id: string | null;
  correlation_id: string | null;
  origin: Origin | null;
};

type JobRow = {
  id: string;
  operation: string;
  state: string;
  reason: string | null;
  updatedAt: string;
};

type JobListPage = { rows: JobRow[]; next: string | null; truncated: boolean };
export type JobListEvidence =
  | { state: 'loading' | 'denied' | 'invalid' | 'expired' | 'stale' | 'unavailable' }
  | { state: 'ready'; page: JobListPage };

export function canReadJobs(session: Session | null): boolean {
  return has(session, 'jobs.read') && isManagementID(session?.principal_id);
}

export function validJobFilter(value: string): boolean {
  return value.length <= 1024 && new TextEncoder().encode(value).length <= 1024;
}

export function jobListLocation(query: string): JobListLocation | null {
  const params = new URLSearchParams(query);
  const fields = [...params.keys()];
  if (fields.some(field => !knownFields.has(field)) || fields.length !== new Set(fields).size) return null;
  const cursor = params.get('cursor');
  const limit = params.get('limit');
  const filter = params.get('filter');
  const object = params.get('object_id');
  const job = params.get('job_id');
  const correlation = params.get('correlation_id');
  const origin = params.get('origin');
  if (
    (cursor !== null && !cursorPattern.test(cursor)) ||
    (limit !== null && (!/^\+?[0-9]+$/.test(limit) || Number(limit) < 1 || Number(limit) > 500)) ||
    (filter !== null && (!filter || !validJobFilter(filter))) ||
    [object, job, correlation].some(id => id !== null && !isManagementID(id)) ||
    (origin !== null && origin !== 'Manager' && origin !== 'External' && origin !== 'Unknown')
  ) return null;
  return {
    cursor, limit: limit === null ? null : Number(limit), filter,
    object_id: object, job_id: job, correlation_id: correlation, origin,
  };
}

function jobListQuery(location: JobListLocation, cursor = location.cursor): string {
  const params = new URLSearchParams();
  for (const [field, value] of Object.entries({ ...location, cursor })) {
    if (value !== null) params.set(field, String(value));
  }
  return params.size ? `?${params}` : '';
}

export function jobListPath(location: JobListLocation): string {
  return '/jobs' + jobListQuery(location);
}

export function jobListURL(location: JobListLocation, cursor: string | null): string {
  return jobsRoute + jobListQuery(location, cursor);
}

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function code(value: unknown): value is string {
  return typeof value === 'string' && evidenceCode.test(value);
}

function time(value: unknown): value is string {
  return typeof value === 'string' && Number.isFinite(Date.parse(value));
}

function jobRow(item: unknown, session: Session, location: JobListLocation, filter: string): JobRow | null {
  if (!record(item) || item.resource_kind !== 'job' || !isManagementID(item.id) ||
    item.owner_id !== session.principal_id || !code(item.capability) || !has(session, item.capability) ||
    !code(item.operation) || !code(item.state) || !time(item.updated_at) ||
    (item.reason_code !== '' && item.reason_code !== undefined && !code(item.reason_code))) return null;
  if ((location.job_id && item.id !== location.job_id) ||
    (location.object_id && (!record(item.resource_ref) || item.resource_ref.id !== location.object_id)) ||
    (location.correlation_id && item.correlation_id !== location.correlation_id) ||
    (location.origin && location.origin !== 'Manager') || !item.operation.toLowerCase().includes(filter)) return null;
  return {
    id: item.id, operation: item.operation, state: item.state,
    reason: typeof item.reason_code === 'string' && item.reason_code ? item.reason_code : null,
    updatedAt: item.updated_at,
  };
}

export function jobListEvidence(
  load: Load<unknown>, session: Session | null, sessionReady: boolean, location: JobListLocation | null, now: number,
): JobListEvidence {
  if (!sessionReady) return { state: 'loading' };
  if (!session || !canReadJobs(session) || load.status === 'denied') return { state: 'denied' };
  if (!location) return { state: 'invalid' };
  if (load.status === 'loading') return { state: 'loading' };
  if (location.cursor && load.error === 'CURSOR_EXPIRED') return { state: 'expired' };
  const value = load.value;
  if (load.status !== 'ready' || !record(value) || !isManagementID(value.snapshot_id) ||
    value.coverage !== 'authorized-retained-records' || !record(value.source) ||
    value.source.provider_id !== 'mgrd' || value.source.authority !== 'durable-evidence' ||
    !time(value.source.observed_at)) return { state: 'unavailable' };
  if (value.source.freshness === 'stale' || now - load.received > maxAgeMs) return { state: 'stale' };
  if (value.source.freshness !== 'fresh' || value.source.confidence !== 'proven' ||
    !Array.isArray(value.items) || value.items.length > (location.limit ?? defaultLimit) ||
    (value.next_cursor !== null && (typeof value.next_cursor !== 'string' ||
      !cursorPattern.test(value.next_cursor) || value.next_cursor === location.cursor)) ||
    typeof value.truncated !== 'boolean' || value.truncated !== (value.next_cursor !== null))
    return { state: 'unavailable' };

  // SQLite lower() folds ASCII for the native operation-code filter.
  const filter = location.filter?.replace(/[A-Z]/g, character => character.toLowerCase()) ?? '';
  const rows: JobRow[] = [];
  for (const item of value.items) {
    const row = jobRow(item, session, location, filter);
    if (!row) return { state: 'unavailable' };
    rows.push(row);
  }
  if (new Set(rows.map(row => row.id)).size !== rows.length) return { state: 'unavailable' };
  return { state: 'ready', page: { rows, next: value.next_cursor, truncated: value.truncated } };
}
