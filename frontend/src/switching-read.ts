import type { BondPage, ResourceRef, Source } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';

export const switchingRoute = '/switching';
export const bondsRoute = '/switching/bonds';
const limit = 25;
export const inventoryTables = ['Bridge', 'Port', 'Interface'] as const;
type NativeTable = (typeof inventoryTables)[number];
type Observation = { availability: string; reason: string; source: Source };
export type SwitchingOverview = Observation & {
  reconciliation: string;
  generation: string | null;
  coverage: string;
  rows: Partial<Record<NativeTable, number>>;
};
export type SwitchingBonds = BondPage & Observation;

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}
function source(value: unknown): value is Source {
  return record(value) && typeof value.provider_id === 'string' && typeof value.authority === 'string' &&
    typeof value.freshness === 'string' && typeof value.confidence === 'string' &&
    (value.observed_at === null || typeof value.observed_at === 'string');
}
function observation(value: Record<string, unknown>): Observation | null {
  return typeof value.availability === 'string' && typeof value.reason === 'string' && source(value.source)
    ? { availability: value.availability, reason: value.reason, source: value.source } : null;
}
function reference(value: unknown, kind: 'bridge' | 'interface'): value is ResourceRef {
  return record(value) && value.kind === kind && isManagementID(value.id);
}
function cursorValue(value: unknown): value is string {
  return typeof value === 'string' && /^[A-Za-z0-9_-]{1,4096}$/.test(value);
}

export function checkedSwitchingOverview(value: unknown): SwitchingOverview | null {
  if (!record(value) || value.resource_kind !== 'inventory' ||
      typeof value.reconciliation_state !== 'string' || !record(value.coverage) ||
      typeof value.coverage.state !== 'string' ||
      (value.instance_generation !== null && !isManagementID(value.instance_generation))) return null;
  const evidence = observation(value);
  if (!evidence) return null;
  const rows: SwitchingOverview['rows'] = {};
  if (evidence.availability === 'complete' && evidence.source.freshness === 'fresh' &&
      value.reconciliation_state === 'confirmed' && value.coverage.state === 'complete-for-selected-columns' &&
      record(value.coverage.row_counts)) {
    for (const kind of inventoryTables) {
      const count = value.coverage.row_counts[kind];
      if (typeof count === 'number' && Number.isSafeInteger(count) && count >= 0) rows[kind] = count;
    }
  }
  return { ...evidence, reconciliation: value.reconciliation_state, generation: value.instance_generation,
    coverage: value.coverage.state, rows };
}

export function bondQuery(query: string) {
  const params = new URLSearchParams(query);
  const cursor = params.get('cursor');
  return { filter: (params.get('filter') ?? '').trim().slice(0, 128), cursor: cursorValue(cursor) ? cursor : '' };
}
function bondParams(filter: string, cursor: string) {
  const params = new URLSearchParams();
  if (filter) params.set('filter', filter);
  if (cursorValue(cursor)) params.set('cursor', cursor);
  return params;
}
export function bondURL(filter = '', cursor = '') {
  const params = bondParams(filter, cursor);
  return bondsRoute + (params.size ? '?' + params : '');
}
export function bondEndpoint(query: string) {
  const { filter, cursor } = bondQuery(query);
  const params = bondParams(filter, cursor);
  params.set('limit', String(limit));
  return '/bonds?' + params;
}

export function checkedSwitchingBonds(value: unknown): SwitchingBonds | null {
  if (!record(value) || !observation(value) || !isManagementID(value.snapshot_id) ||
      !isManagementID(value.instance_generation) || typeof value.truncated !== 'boolean' ||
      (value.next_cursor !== null && !cursorValue(value.next_cursor)) ||
      !Array.isArray(value.items) || value.items.length > limit) return null;
  if (!value.items.every((row) => record(row) && isManagementID(row.management_id) && row.kind === 'bond' &&
      row.instance_generation === value.instance_generation && typeof row.name === 'string' &&
      typeof row.lacp === 'string' && typeof row.bond_mode === 'string' && reference(row.bridge_ref, 'bridge') &&
      Array.isArray(row.member_refs) && row.member_refs.length >= 2 && row.member_refs.length <= 128 &&
      row.member_refs.every((member) => reference(member, 'interface')))) return null;
  if (new Set(value.items.map((row) => row.management_id)).size !== value.items.length) return null;
  return value as SwitchingBonds;
}
