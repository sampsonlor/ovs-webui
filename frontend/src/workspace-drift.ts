import type { DiffField, Gate, Session, Workspace } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import type { Load } from './model.ts';
import { has } from './policy.ts';

export const workspaceDriftRoute = '/changes/drift';
const reviewFreshnessMs = 5_000;

export function canReadWorkspaceDrift(session: Session | null): boolean {
  return has(session, 'workspace.read');
}

type EvidenceState =
  | 'loading' | 'withheld' | 'unavailable' | 'empty'
  | 'stale' | 'truncated' | 'unknown';

type Review = {
  id: string;
  revision: string;
  snapshot: string;
  generation: string;
  currentRevision: string;
  checks: Gate[];
  fields: DiffField[];
};

export type WorkspaceDrift =
  | { state: EvidenceState }
  | { state: 'clear' | 'conflict' | 'reconciliation-required'; review: Review };

function revision(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0 && value.length <= 256;
}

export function workspaceDrift(
  load: Load<Workspace>,
  session: Session | null,
  sessionReady: boolean,
  now: number,
): WorkspaceDrift {
  if (!sessionReady) return { state: 'loading' };
  if (!canReadWorkspaceDrift(session) || load.status === 'denied') return { state: 'withheld' };
  if (load.status === 'loading') return { state: 'loading' };
  if (load.status !== 'ready' || !load.value) return { state: 'unavailable' };
  const workspaceEpoch = load.value.request_epochs?.workspace;
  if (!isManagementID(workspaceEpoch) || workspaceEpoch !== session?.request_epochs?.workspace)
    return { state: 'withheld' };
  if (now - load.received > reviewFreshnessMs) return { state: 'stale' };

  const { candidate } = load.value;
  if (candidate === null) return { state: 'empty' };
  if (!Array.isArray(candidate?.intents)) return { state: 'unknown' };
  if (candidate.state === 'stale') return { state: 'stale' };
  if (candidate.diff_truncated === true || candidate.state === 'review-limited')
    return { state: 'truncated' };
  if (candidate.state === 'empty' && candidate.intents.length === 0) return { state: 'empty' };

  const { id, diff, checks, conflict_snapshot_id, current_instance_generation, current_config_revision } = candidate;
  if (
    candidate.diff_truncated !== false || candidate.intents.length === 0 || candidate.consumed_by !== null ||
    !isManagementID(id) || !revision(candidate.revision) || !isManagementID(conflict_snapshot_id) ||
    !isManagementID(current_instance_generation) || !revision(current_config_revision) ||
    !Array.isArray(diff) || !Array.isArray(checks)
  ) return { state: 'unknown' };

  const intentIDs = new Set(candidate.intents.map(intent => intent?.intent_id));
  if ([...intentIDs].some(id => !isManagementID(id)) || intentIDs.size !== candidate.intents.length ||
    diff.some(field => !field || !intentIDs.has(field.intent_id ?? '') || typeof field.conflict !== 'boolean' ||
      typeof field.field !== 'string' || field.current === undefined || !field.object) ||
    checks.some(gate => !gate || typeof gate.state !== 'string' || typeof gate.code !== 'string' ||
      (gate.intent_id !== undefined && !intentIDs.has(gate.intent_id)))
  ) return { state: 'unknown' };

  const blocked = checks.filter(gate => gate.state !== 'allowed');
  const affected = new Set(diff.filter(field => field.conflict).map(field => field.intent_id));
  const review = {
    id, revision: candidate.revision, snapshot: conflict_snapshot_id,
    generation: current_instance_generation, currentRevision: current_config_revision, checks: blocked,
    // Each affected operation needs its contextual fields to interpret native values, such as VLAN mode.
    fields: diff.filter(field => affected.has(field.intent_id)),
  };
  if (candidate.state === 'reconciliation-required') return { state: 'reconciliation-required', review };
  if (candidate.state === 'conflict' || affected.size) return { state: 'conflict', review };
  if (
    (candidate.state === 'dirty' || candidate.state === 'staged') && blocked.length === 0 &&
    candidate.instance_generation === current_instance_generation && revision(candidate.base_config_revision) &&
    new Set(diff.map(field => field.intent_id)).size === intentIDs.size
  ) return { state: 'clear', review };
  return { state: 'unknown' };
}
