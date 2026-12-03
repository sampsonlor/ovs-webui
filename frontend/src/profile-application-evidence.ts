import type { AccessVLANProfileApplication, AccessVLANProfileOrigin, Session, Transaction } from '../../clients/typescript/public-v1.generated';
import { checkedAccessVLANProfiles } from './access-vlan-profile.ts';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export type ConfirmedProfileSelection = { id: string; revision: string };
export type ConfirmedProfileFilter = ConfirmedProfileSelection & { principal: string; workspaceEpoch: string };
export type ConfirmedProfileRevisionStatus = 'current' | 'outdated' | 'unknown';

export function confirmedProfileRevisionStatus(origin: Pick<AccessVLANProfileOrigin, 'profile_id' | 'profile_revision'>,
  catalog: unknown): ConfirmedProfileRevisionStatus {
  const profile = checkedAccessVLANProfiles(catalog)?.items.find(item => item.id === origin.profile_id);
  if (!profile) return 'unknown';
  return profile.revision === origin.profile_revision ? 'current' : 'outdated';
}

export function canReadProfileApplications(session: Session | null): boolean {
  return ['configuration.read', 'workspace.read', 'inventory.read', 'state.read'].every(cap => has(session, cap));
}

export function confirmedProfileFilterFor(session: Session | null, filter: ConfirmedProfileFilter | null): ConfirmedProfileFilter | null {
  return session && filter && canReadProfileApplications(session) && filter.principal === session.principal_id &&
    filter.workspaceEpoch === session.request_epochs.workspace ? filter : null;
}

export function profileApplicationScope(
  path: string, session: Session | null, transaction: Transaction | null | undefined,
): string {
  if (!session || !transaction || transaction.safe_apply !== 'confirmed' ||
      transaction.commit_outcome !== 'committed' || transaction.applied_outcome !== 'applied' ||
      !isManagementID(transaction.id) || path !== '/changes/transactions/' + transaction.id ||
      !canReadProfileApplications(session)) {
    return '';
  }
  return JSON.stringify([
    transaction.id, transaction.instance_generation, session.principal_id, session.csrf_token,
    session.request_epochs.workspace,
  ]);
}

function object(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {};
}

function vlanTag(value: unknown): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= 1 && value <= 4094;
}

export function profileApplicationEvidence(
  value: unknown, transaction: Transaction,
): AccessVLANProfileApplication | null {
  const application = object(value);
  const proof = object(application.proof);
  const origin = object(proof.origin);
  const port = object(proof.port);
  const comparison = object(application.comparison);
  if (proof.transaction_id !== transaction.id ||
      transaction.candidate_id && proof.candidate_id !== transaction.candidate_id ||
      transaction.candidate_revision && proof.candidate_revision !== transaction.candidate_revision ||
      transaction.validation_id && proof.validation_id !== transaction.validation_id ||
      ![proof.validation_id, proof.candidate_id, proof.candidate_revision, proof.intent_id,
        origin.profile_id, origin.profile_revision, port.management_id].every(isManagementID) ||
      typeof origin.target_revision !== 'string' || !/^[a-f0-9]{64}$/u.test(origin.target_revision) ||
      port.table !== 'Port' || port.instance_generation !== transaction.instance_generation ||
      typeof port.ovs_uuid !== 'string' || !/^[a-f0-9]{8}(?:-[a-f0-9]{4}){3}-[a-f0-9]{12}$/u.test(port.ovs_uuid) ||
      typeof proof.confirmed_at !== 'string' || !Number.isFinite(Date.parse(proof.confirmed_at)) ||
      !vlanTag(proof.applied_vlan_tag)) {
    return null;
  }
  const observed = comparison.observed_vlan_tag;
  switch (comparison.state) {
    case 'matches':
      if (comparison.reason !== 'PROFILE_TAG_MATCHES' || observed !== proof.applied_vlan_tag) return null;
      break;
    case 'drifted':
      if (comparison.reason !== 'PROFILE_TAG_DIFFERS' || !vlanTag(observed) || observed === proof.applied_vlan_tag) return null;
      break;
    case 'unknown':
      if (observed !== null || !['PROFILE_GENERATION_CHANGED', 'PROFILE_BINDING_CHANGED', 'PROFILE_CURRENT_UNAVAILABLE'].includes(String(comparison.reason))) return null;
      break;
    case 'unsupported':
      if (observed !== null || comparison.reason !== 'PROFILE_CURRENT_UNSUPPORTED') return null;
      break;
    default:
      return null;
  }
  return value as AccessVLANProfileApplication;
}
