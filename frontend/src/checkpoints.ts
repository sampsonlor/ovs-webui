import type { Session } from '../../clients/typescript/public-v1.generated';
import { has } from './policy.ts';

export const checkpointsRoute = '/changes/checkpoints';
export const checkpointPath = '/checkpoints';
export const checkpointRestorePath = `${checkpointPath}/restore-to-candidate`;
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

export function checkpointLocation(path: string): { id: string | null } | null {
  if (path === checkpointsRoute) return { id: null };
  const id = path.slice(checkpointsRoute.length + 1);
  return path.startsWith(`${checkpointsRoute}/`) && uuid.test(id) ? { id } : null;
}

export function canReadCheckpoints(session: Session | null): boolean {
  return has(session, 'configuration.read') && has(session, 'inventory.read');
}

export type CheckpointEvidence = {
  id: string;
  generation: string;
  digest: string;
  sequence: string;
  confirmedAt: string;
  scope: 'standalone-system' | 'standalone-internal';
  portID: string;
  interfaceID: string;
};

function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown> : null;
}

export function isManagementID(value: unknown): value is string {
  return typeof value === 'string' && uuid.test(value);
}

function refID(value: unknown, kind: 'port' | 'interface'): string | null {
  const ref = record(value);
  return ref?.kind === kind && isManagementID(ref.id) ? ref.id : null;
}

function checkpointDetail(value: unknown, expectedID: string): CheckpointEvidence | undefined {
  const item = record(value);
  if (!item) return;
  const source = record(item.source);
  const portID = refID(item.port_ref, 'port');
  const interfaceID = refID(item.interface_ref, 'interface');
  const confirmedAt = source?.observed_at;
  if (
    !isManagementID(expectedID) || item.id !== expectedID || item.resource_kind !== 'checkpoint' ||
    item.state !== 'confirmed' || !isManagementID(item.instance_generation) ||
    typeof item.sha256 !== 'string' || !/^[0-9a-f]{64}$/.test(item.sha256) ||
    typeof item.sequence !== 'string' || !/^[1-9][0-9]{0,18}$/.test(item.sequence) ||
    !Array.isArray(item.allowed_actions) || item.allowed_actions.length !== 0 ||
    (item.scope !== 'standalone-system' && item.scope !== 'standalone-internal') ||
    !portID || !interfaceID || source?.provider_id !== 'mgrd' ||
    source.authority !== 'durable-evidence' || source.freshness !== 'fresh' ||
    source.confidence !== 'proven' || typeof confirmedAt !== 'string' ||
    !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/.test(confirmedAt) ||
    !Number.isFinite(Date.parse(confirmedAt))
  ) return;
  return {
    id: expectedID, generation: item.instance_generation, digest: item.sha256,
    sequence: item.sequence, confirmedAt, scope: item.scope, portID, interfaceID,
  };
}

// null means the Manager confirmed there was no eligible checkpoint. Invalid or
// stale evidence is kept distinct and must never be rendered as an empty result.
export function checkpointEvidence(value: unknown, expectedID: string | null): CheckpointEvidence | null | undefined {
  if (expectedID !== null) return checkpointDetail(value, expectedID);

  const page = record(value);
  if (!page || !isManagementID(page.snapshot_id) || !Array.isArray(page.items) ||
      page.next_cursor !== null || page.truncated !== false) return;
  if (page.items.length === 0 && page.instance_generation === null) return null;
  if (page.items.length !== 1) return;
  const item = checkpointDetail(page.items[0], page.snapshot_id);
  if (item?.generation === page.instance_generation) return item;
}
