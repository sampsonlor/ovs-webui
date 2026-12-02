import type { Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import type { Load } from './model.ts';
import { has } from './policy.ts';

export const backupRestoreRoute = '/admin/backup-restore';
const inventoryFreshnessMs = 5_000;

export function canReadBackupRestore(session: Session | null): boolean {
  return has(session, 'inventory.read') &&
    (has(session, 'backup.create') || has(session, 'backup.restore'));
}

type Scope = { generation: string; observedAt: string };
export type BackupRestoreEvidence =
  | { state: 'loading' | 'denied' | 'unavailable' }
  | { state: 'current' | 'restore-pending' | 'other-reconciliation' | 'stale'; scope: Scope };

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

export function backupRestoreEvidence(
  load: Load<unknown>,
  session: Session | null,
  sessionReady: boolean,
  now: number,
): BackupRestoreEvidence {
  if (!sessionReady) return { state: 'loading' };
  if (!canReadBackupRestore(session) || load.status === 'denied') return { state: 'denied' };
  if (load.status === 'loading') return { state: 'loading' };

  const item = load.value;
  if (load.status !== 'ready' || !record(item) || item.resource_kind !== 'inventory' ||
    !isManagementID(item.instance_generation) || !record(item.source)) return { state: 'unavailable' };
  const { provider_id, authority, freshness, confidence, observed_at } = item.source;
  if (provider_id !== 'ovsdb' || authority !== 'ovsdb' || typeof observed_at !== 'string' ||
    !Number.isFinite(Date.parse(observed_at)) ||
    (freshness !== 'fresh' && freshness !== 'stale')) return { state: 'unavailable' };

  const scope = { generation: item.instance_generation, observedAt: observed_at };
  if (freshness === 'stale' || now - load.received > inventoryFreshnessMs) return { state: 'stale', scope };
  if (item.reconciliation_state === 'reconciliation-required' && item.availability === 'degraded' &&
    confidence === 'partial') {
    return { state: item.lifecycle_reason === 'management-restore' ? 'restore-pending' : 'other-reconciliation', scope };
  }
  if (item.reconciliation_state === 'confirmed' && item.availability === 'complete' && confidence === 'proven' &&
    typeof item.lifecycle_reason === 'string' && item.lifecycle_reason !== 'management-restore')
    return { state: 'current', scope };
  return { state: 'unavailable' };
}
