import type {
  AccessVLANProfileBinding, AccessVLANProfileOverride, AccessVLANProfileOverrideEvent, ObjectBinding, RequestReceipt,
} from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { sameProfilePort } from './profile-binding.ts';

export type OverrideAction = 'accept-current' | 'clear';
export type ProfileOverrideReview = { binding: AccessVLANProfileBinding; view: AccessVLANProfileOverride; action: OverrideAction };

const resourceKind = 'access-vlan-profile-override-event';
const targetRevision = /^[0-9a-f]{64}$/u;

export function profileOverridePath(port: string): string | null {
  return isManagementID(port) ? '/ports/' + port + '/access-vlan-profile-override' : null;
}

export function profileOverridePortID(path: string): string | null {
  const port = path.split('/')[2];
  return port && path === profileOverridePath(port) ? port : null;
}

function validTag(value: unknown): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= 1 && value <= 4094;
}

export function checkedProfileOverride(value: unknown, binding: AccessVLANProfileBinding): AccessVLANProfileOverride | null {
  if (!value || typeof value !== 'object') return null;
  const view = value as AccessVLANProfileOverride;
  const target = view.target;
  if (!view.object || !sameProfilePort(view.object, binding.object) || view.binding_revision !== binding.revision ||
    view.pinned_vlan_tag !== binding.vlan_tag || !isManagementID(view.revision) ||
    (view.override_vlan_tag !== null && !validTag(view.override_vlan_tag)) ||
    (view.event_id === null ? view.revision !== binding.revision || view.override_vlan_tag !== null : view.event_id !== view.revision) ||
    (target !== null && (!target?.object || !sameProfilePort(target.object, binding.object) ||
      !validTag(target.current_vlan_tag) || !targetRevision.test(target.target_revision)))) return null;
  return view;
}

export function validProfileOverrideReview(review: ProfileOverrideReview) {
  const view = checkedProfileOverride(review.view, review.binding);
  if (!view) return false;
  return review.action === 'clear' ? view.override_vlan_tag !== null :
    view.target !== null && view.target.current_vlan_tag !== view.pinned_vlan_tag && view.target.current_vlan_tag !== view.override_vlan_tag;
}

export function checkedProfileOverrideResult(value: unknown, review: ProfileOverrideReview): AccessVLANProfileOverride | null {
  const view = checkedProfileOverride(value, review.binding);
  const tag = review.action === 'clear' ? null : review.view.target?.current_vlan_tag;
  return view && view.revision !== review.view.revision && view.event_id === view.revision &&
    view.target === null && view.override_vlan_tag === tag ? view : null;
}

export function checkedProfileOverrideEvent(value: unknown, binding: AccessVLANProfileBinding, id: string): AccessVLANProfileOverrideEvent | null {
  if (!value || typeof value !== 'object') return null;
  const event = value as AccessVLANProfileOverrideEvent;
  const validAction = event.action === 'accept-current' ? validTag(event.override_vlan_tag) &&
    typeof event.target_revision === 'string' && targetRevision.test(event.target_revision) :
    event.action === 'clear' && event.override_vlan_tag === null && event.target_revision === null && validTag(event.prior_vlan_tag);
  return event.id === id && isManagementID(event.owner_id) && event.binding_revision === binding.revision && event.object &&
    sameProfilePort(event.object as ObjectBinding, binding.object) && validAction &&
    (event.prior_vlan_tag === null || validTag(event.prior_vlan_tag)) &&
    typeof event.created_at === 'string' && Number.isFinite(Date.parse(event.created_at)) ? event : null;
}

export function completedProfileOverrideReceipt(receipt: RequestReceipt, event?: string): boolean {
  if (receipt.state !== 'completed' || receipt.job_ref !== null || !isManagementID(receipt.correlation_id)) return false;
  if (receipt.command_effect === 'historical-resource') return receipt.resource_ref === null;
  return receipt.command_effect === 'linked-resource' && receipt.resource_ref?.kind === resourceKind &&
    isManagementID(receipt.resource_ref.id) && (!event || receipt.resource_ref.id === event);
}
