import type {
  Interface,
  Port,
  Session,
  VLANCheckpointRestoreCommand,
} from '../../clients/typescript/public-v1.generated';
import {
  canReadCheckpoints,
  checkpointLocation,
  checkpointsRoute,
  isManagementID,
} from './checkpoints.ts';
import type { Model } from './model.ts';
import { editReason, has } from './policy.ts';
import {
  canStageVlans,
  vlanTransferQuery,
  vlanTransferTarget,
} from './vlan-transfer.ts';

export function canRestoreCheckpoint(session: Session | null): boolean {
  return (
    canReadCheckpoints(session) &&
    canStageVlans(session) &&
    has(session, 'workspace.read') &&
    has(session, 'state.read')
  );
}

export function checkpointDestinationQuery(query: string) {
  const target = new URLSearchParams(query).get('destination');
  return {
    ...vlanTransferQuery(query),
    target: isManagementID(target) ? target : null,
    invalidTarget: target !== null && !isManagementID(target),
  };
}

export function checkpointDestinationURL(
  source: string,
  filter = '',
  cursor = '',
  target = '',
) {
  const query = new URLSearchParams();
  if (filter) query.set('filter', filter);
  if (cursor) query.set('cursor', cursor);
  if (target) query.set('destination', target);
  return `${checkpointsRoute}/${source}${query.size ? `?${query}` : ''}`;
}

export type CheckpointTarget = {
  portID: string;
  portName: string;
  portRevision: string;
  memberID: string;
  memberName: string;
  memberRevision: string;
  generation: string;
  scope: 'standalone-system' | 'standalone-internal';
};

export function checkpointPortTarget(
  port: Port | null,
  generation: string,
  session: Session | null,
) {
  return port &&
    port.vlan?.source &&
    port.vlan.native?.vlan_mode !== 'dot1q-tunnel' &&
    Array.isArray(port.allowed_operations) &&
    port.vlan_ownership === 'local-managed' &&
    !editReason(port, session, true)
    ? vlanTransferTarget(port, generation)
    : null;
}

export function checkpointTarget(
  port: Port,
  member: Interface,
  generation: string,
  session: Session | null,
): CheckpointTarget | null {
  const target = checkpointPortTarget(port, generation, session);
  if (
    !target ||
    member?.management_id !== target.member ||
    member.id !== target.member ||
    member.instance_generation !== generation ||
    member.port_ref?.kind !== 'port' ||
    member.port_ref.id !== target.id ||
    member.source?.freshness !== 'fresh' ||
    member.local_interface !== false ||
    member.ownership === 'externally-controlled' ||
    !['system', 'default', 'internal'].includes(member.interface_type) ||
    !port.config_revision ||
    !member.config_revision
  )
    return null;
  return {
    portID: target.id,
    portName: port.name,
    portRevision: port.config_revision,
    memberID: target.member,
    memberName: member.name,
    memberRevision: member.config_revision,
    generation,
    scope:
      member.interface_type === 'internal'
        ? 'standalone-internal'
        : 'standalone-system',
  };
}

export function checkpointRestoreReview(model: Model) {
  const {
    session,
    checkpoint,
    checkpointRestoreTarget: loaded,
    workspace,
  } = model;
  const source = checkpoint.status === 'ready' ? checkpoint.value : null;
  const target = loaded.status === 'ready' ? loaded.value : null;
  const candidate =
    workspace.status === 'ready' ? workspace.value?.candidate : null;
  if (
    !model.sessionReady ||
    !session ||
    !canRestoreCheckpoint(session) ||
    !source ||
    !target ||
    !candidate ||
    source.id !== checkpointLocation(model.path)?.id ||
    target.portID !== checkpointDestinationQuery(model.query).target ||
    target.generation !== source.generation ||
    target.scope !== source.scope ||
    !isManagementID(candidate.id) ||
    !isManagementID(candidate.revision) ||
    (candidate.state !== 'empty' && candidate.state !== 'dirty') ||
    candidate.consumed_by ||
    candidate.current_instance_generation !== source.generation ||
    (candidate.instance_generation !== null &&
      candidate.instance_generation !== source.generation) ||
    workspace.value?.request_epochs?.workspace !==
      session.request_epochs.workspace
  )
    return null;
  const command: Omit<VLANCheckpointRestoreCommand, 'request_id'> = {
    checkpoint_id: source.id,
    checkpoint_sha256: source.digest,
    expected_generation: source.generation,
    mapping: {
      source_id: source.portID,
      destination_id: target.portID,
      destination_member_id: target.memberID,
    },
  };
  const key = JSON.stringify([
    model.path,
    model.query,
    session.principal_id,
    session.csrf_token,
    session.request_epochs.workspace,
    source.sequence,
    candidate.id,
    candidate.revision,
    target.portRevision,
    target.memberRevision,
    command,
  ]);
  return { key, source, target, candidate, command };
}
