import type {
  AccessVLANProfileApplication, AccessVLANProfileBinding, AccessVLANProfileBindingStatus, ObjectBinding, Port, RequestReceipt, Session,
} from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';
import { canReadProfileApplications } from './profile-application-evidence.ts';
import { portProfileTarget, type ProfilePortTarget } from './profile-port-draft.ts';

type AppliedProof = AccessVLANProfileApplication['proof'];
export type InspectedProfileBinding = AccessVLANProfileBinding & Pick<AccessVLANProfileBindingStatus, 'native_comparison'>;

export type ProfileBindingReview =
  | { action: 'attach'; proof: AppliedProof; target: ProfilePortTarget; portName: string }
  | { action: 'detach'; binding: AccessVLANProfileBinding };

export function profileBindingPath(id: string): string | null {
  return isManagementID(id) ? '/ports/' + id + '/access-vlan-profile-binding' : null;
}

export function profileBindingPortID(path: string): string | null {
  const id = path.split('/')[2];
  return id && path === profileBindingPath(id) ? id : null;
}

export function canChangeProfileBinding(session: Session | null): boolean {
  return canReadProfileApplications(session) &&
    ['workspace.write', 'ovs.port.vlan.write', 'requests.read'].every(cap => has(session, cap));
}

export function profileBindingAuthority(session: Session | null): string {
  return session && canReadProfileApplications(session) ? JSON.stringify([
    session.principal_id, session.csrf_token, session.request_epochs.management, session.request_epochs.workspace,
    [...session.effective_capabilities].sort(),
  ]) : '';
}

export function sameProfilePort(a: ObjectBinding, b: ObjectBinding): boolean {
  return a.table === 'Port' && b.table === 'Port' && a.management_id === b.management_id &&
    a.instance_generation === b.instance_generation && a.ovs_uuid === b.ovs_uuid;
}

export function profileBindingPort(port: Port | null, expected: string): ObjectBinding | null {
  return port?.management_id === expected && isManagementID(expected) && isManagementID(port.instance_generation) &&
    typeof port.ovs_uuid === 'string' && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/u.test(port.ovs_uuid)
    ? { management_id: expected, instance_generation: port.instance_generation, ovs_uuid: port.ovs_uuid, table: 'Port' }
    : null;
}

export function checkedProfileBinding(value: unknown, expected: ObjectBinding,
  state: AccessVLANProfileBinding['state'] = 'attached'): AccessVLANProfileBinding | null {
  if (!value || typeof value !== 'object') return null;
  const row = value as AccessVLANProfileBinding;
  return row.state === state && row.object && sameProfilePort(row.object, expected) &&
    [row.revision, row.transaction_id, row.profile_id, row.profile_revision].every(isManagementID) &&
    row.managed_field === 'Port.tag' && Number.isInteger(row.vlan_tag) && row.vlan_tag >= 1 && row.vlan_tag <= 4094 &&
    typeof row.bound_at === 'string' && Number.isFinite(Date.parse(row.bound_at)) ? row : null;
}

export function profileAttachmentReview(proof: AppliedProof, port: Port | null): ProfileBindingReview | null {
  const target = portProfileTarget(port, proof.port.management_id);
  return port && typeof port.name === 'string' && port.name && target && sameProfilePort(target.object, proof.port) &&
    target.current_vlan_tag === proof.applied_vlan_tag ? { action: 'attach', proof, target, portName: port.name } : null;
}

export function profileBindingNativeState(binding: AccessVLANProfileBinding & Partial<Pick<AccessVLANProfileBindingStatus, 'native_comparison'>>):
  { state: 'in-sync' | 'drifted'; tag: number } | { state: 'unsupported' | 'unknown'; tag?: undefined } {
  const current = binding.native_comparison;
  const tag = current?.observed_vlan_tag;
  if (current?.state === 'unsupported' && tag === null) return { state: 'unsupported' };
  if (typeof tag !== 'number' || !Number.isInteger(tag) || tag < 1 || tag > 4094) return { state: 'unknown' };
  const alignment = tag === binding.vlan_tag ? 'in-sync' : 'drifted';
  return current?.state === alignment ? { state: alignment, tag } : { state: 'unknown' };
}

export function sameProfileBinding(a: AccessVLANProfileBinding, b: AccessVLANProfileBinding): boolean {
  return sameProfilePort(a.object, b.object) && a.revision === b.revision && a.profile_id === b.profile_id &&
    a.profile_revision === b.profile_revision && a.vlan_tag === b.vlan_tag && a.transaction_id === b.transaction_id &&
    a.bound_at === b.bound_at;
}

export function profileBindingResult(value: unknown, review: ProfileBindingReview): AccessVLANProfileBinding | null {
  if (review.action === 'detach') {
    const binding = checkedProfileBinding(value, review.binding.object, 'detached');
    return binding && sameProfileBinding(binding, review.binding) ? binding : null;
  }
  const { proof, target } = review;
  const binding = checkedProfileBinding(value, proof.port);
  return binding && binding.transaction_id === proof.transaction_id && binding.profile_id === proof.origin.profile_id &&
    binding.profile_revision === proof.origin.profile_revision && binding.vlan_tag === target.current_vlan_tag ? binding : null;
}

export function completedProfileBindingReceipt(receipt: RequestReceipt, action: ProfileBindingReview['action'], revision?: string): boolean {
  if (receipt.state !== 'completed' || receipt.job_ref !== null || !isManagementID(receipt.correlation_id)) return false;
  if (receipt.command_effect === 'historical-resource') return receipt.resource_ref === null;
  return action === 'attach' && receipt.command_effect === 'linked-resource' &&
    receipt.resource_ref?.kind === 'access-vlan-profile-binding' && isManagementID(receipt.resource_ref.id) &&
    (!revision || receipt.resource_ref.id === revision);
}
