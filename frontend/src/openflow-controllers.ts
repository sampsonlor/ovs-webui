import type { Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import type { Load } from './model.ts';
import { observationValidityMS } from './management-observation.ts';
import { canReadOpenFlow, canReadOpenFlowRawFields } from './openflow.ts';

export const openFlowControllersRoute = '/switching/openflow/controllers';
const pageLimit = 25;

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function cursorValue(value: unknown): value is string {
  return typeof value === 'string' && value.length <= 4_096 &&
    /^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)?$/.test(value);
}

export function openFlowControllerCursor(query: string): string | null {
  const params = new URLSearchParams(query);
  if (params.size === 0) return '';
  const cursor = params.get('cursor');
  return params.size === 1 && cursorValue(cursor) ? cursor : null;
}

export function openFlowControllerPath(cursor: string): string {
  const query = new URLSearchParams({ limit: String(pageLimit) });
  if (cursor) query.set('cursor', cursor);
  return `/openflow/controllers?${query}`;
}

export function openFlowControllerNext(cursor: string): string {
  return `${openFlowControllersRoute}?${new URLSearchParams({ cursor })}`;
}

type Connection = 'connected' | 'disconnected' | 'unknown';
type Role = 'primary' | 'secondary' | 'equal' | 'unknown';
type Endpoint =
  | { state: 'reported'; target: string }
  | { state: 'withheld' | 'unknown' };
type Controller = {
  id: string;
  bridgeIDs: string[];
  connection: Connection;
  role: Role;
  endpoint: Endpoint;
  observedAt: string;
};
type ControllerPage = {
  rows: Controller[];
  next: string | null;
  truncated: boolean;
};
export type ControllerList =
  | { state: 'loading' | 'denied' | 'unavailable' | 'stale' | 'invalid' }
  | { state: 'ready'; page: ControllerPage };

function controllerEndpoint(value: Record<string, unknown>, allowed: boolean): Endpoint {
  if (!allowed || value.endpoint_state === 'withheld') return { state: 'withheld' };
  const target = value.controller_target;
  // Accept only an active TCP or SSL authority. The UI renders it as plain text.
  if (value.endpoint_state === 'reported' && typeof target === 'string' && target.length <= 300 &&
    /^(?:tcp|ssl):(?:[A-Za-z0-9][A-Za-z0-9.-]*|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?$/.test(target))
    return { state: 'reported', target };
  return { state: 'unknown' };
}

function controllerRow(value: unknown, generation: string, endpoints: boolean): Controller | null {
  if (!record(value) || !isManagementID(value.id) || value.resource_kind !== 'controller' ||
    value.instance_generation !== generation || value.ownership !== 'unknown' ||
    value.runtime_association !== 'endpoint-unverified' ||
    !Array.isArray(value.allowed_actions) || value.allowed_actions.length !== 0 ||
    !Array.isArray(value.bridge_refs) || !record(value.source)) return null;

  const { provider_id, authority, freshness, confidence, observed_at } = value.source;
  if (provider_id !== 'ovsdb' || authority !== 'ovsdb' || freshness !== 'fresh' || confidence !== 'proven' ||
    typeof observed_at !== 'string' || !Number.isFinite(Date.parse(observed_at))) return null;
  const connection = value.connection_state;
  const role = value.reported_role;
  if ((connection !== 'connected' && connection !== 'disconnected' && connection !== 'unknown') ||
    (role !== 'primary' && role !== 'secondary' && role !== 'equal' && role !== 'unknown')) return null;

  const bridgeIDs: string[] = [];
  for (const ref of value.bridge_refs) {
    if (!record(ref) || ref.kind !== 'bridge' || !isManagementID(ref.id)) return null;
    bridgeIDs.push(ref.id);
  }
  if (new Set(bridgeIDs).size !== bridgeIDs.length) return null;
  return { id: value.id, bridgeIDs, connection, role, endpoint: controllerEndpoint(value, endpoints), observedAt: observed_at };
}

function controllerPage(value: unknown, endpoints: boolean, cursor: string): ControllerPage | null {
  if (!record(value) || !isManagementID(value.snapshot_id) || !isManagementID(value.instance_generation) ||
    !Array.isArray(value.items) || value.items.length > pageLimit || typeof value.truncated !== 'boolean' ||
    (value.next_cursor !== null && (!cursorValue(value.next_cursor) || value.next_cursor === cursor))) return null;
  const rows: Controller[] = [];
  for (const item of value.items) {
    const row = controllerRow(item, value.instance_generation, endpoints);
    if (!row) return null;
    rows.push(row);
  }
  if (new Set(rows.map(row => row.id)).size !== rows.length) return null;
  return { rows, next: value.next_cursor, truncated: value.truncated };
}

export function openFlowControllerDeadline(load: Load<unknown>): number | null {
  if (load.status !== 'ready' || !record(load.value)) return null;
  const budget = observationValidityMS(load.value.valid_for_ms);
  return budget === null ? null : load.received + budget;
}

export function openFlowControllerEvidence(
  load: Load<unknown>,
  session: Session | null,
  sessionReady: boolean,
  cursor: string | null,
  now: number,
): ControllerList {
  if (!sessionReady) return { state: 'loading' };
  if (!canReadOpenFlow(session) || load.status === 'denied') return { state: 'denied' };
  if (cursor === null) return { state: 'invalid' };
  if (load.status === 'loading') return { state: 'loading' };
  if (load.error === 'CONTROLLER_OBSERVATION_STALE') return { state: 'stale' };
  const deadline = openFlowControllerDeadline(load);
  if (deadline === null) return { state: 'unavailable' };
  if (now >= deadline) return { state: 'stale' };

  const page = controllerPage(load.value, canReadOpenFlowRawFields(session), cursor);
  return page ? { state: 'ready', page } : { state: 'unavailable' };
}
