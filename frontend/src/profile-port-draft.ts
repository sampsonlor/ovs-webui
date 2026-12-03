import type { AccessVLANProfile, Candidate, Port, Session } from '../../clients/typescript/public-v1.generated';
import { canReadAccessVLANProfiles, checkedAccessVLANProfile } from './access-vlan-profile.ts';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

type PortBinding = { management_id: string; ovs_uuid: string; table: 'Port'; instance_generation: string };

export type ProfilePortTarget = {
  object: PortBinding;
  current_vlan_tag: number;
  target_revision: string;
};

export type ProfilePortDraftReview = {
  profile: AccessVLANProfile;
  target: ProfilePortTarget;
  candidate_id: string;
  candidate_revision: string;
  binding_revision?: string;
};

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const revision = /^[0-9a-f]{64}$/;

function record(value: unknown): Record<string, unknown> | null {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null;
}

function binding(value: unknown): PortBinding | null {
  const row = record(value);
  if (!row || row.table !== 'Port' || !isManagementID(row.management_id) ||
    typeof row.ovs_uuid !== 'string' || !uuid.test(row.ovs_uuid) || !isManagementID(row.instance_generation)) return null;
  return { management_id: row.management_id, ovs_uuid: row.ovs_uuid, table: row.table, instance_generation: row.instance_generation };
}

function sameBinding(a: PortBinding, b: PortBinding) {
  return a.management_id === b.management_id && a.ovs_uuid === b.ovs_uuid && a.instance_generation === b.instance_generation;
}

function checkedTarget(value: unknown): ProfilePortTarget | null {
  const row = record(value);
  const object = binding(row?.object);
  if (!row || !object || typeof row.current_vlan_tag !== 'number' || !Number.isInteger(row.current_vlan_tag) ||
    row.current_vlan_tag < 1 || row.current_vlan_tag > 4094 ||
    typeof row.target_revision !== 'string' || !revision.test(row.target_revision)) return null;
  return { object, current_vlan_tag: row.current_vlan_tag, target_revision: row.target_revision };
}

export function portProfileTarget(port: Port | null, expected: string): ProfilePortTarget | null {
  const target = checkedTarget(port?.access_vlan_profile_target);
  return target && port && port.management_id === expected && target.object.management_id === expected &&
    target.object.ovs_uuid === port.ovs_uuid && target.object.instance_generation === port.instance_generation ? target : null;
}

export function sameProfilePortTarget(a: ProfilePortTarget, b: ProfilePortTarget) {
  return sameBinding(a.object, b.object) && a.target_revision === b.target_revision && a.current_vlan_tag === b.current_vlan_tag;
}

export function sameProfileRevision(a: AccessVLANProfile, b: AccessVLANProfile) {
  return a.id === b.id && a.revision === b.revision && a.version === b.version && a.name === b.name && a.vlan_tag === b.vlan_tag;
}

export function canDraftPortProfile(session: Session | null) {
  return canReadAccessVLANProfiles(session) && has(session, 'workspace.write') && has(session, 'state.read') && has(session, 'ovs.port.vlan.write');
}

export function portProfileDraftPath(id: string) {
  return isManagementID(id) ? '/ports/' + id + '/access-vlan-profile-draft' : null;
}

export function isPortProfileDraftPath(path: string) {
  const id = path.split('/')[2];
  return !!id && path === portProfileDraftPath(id);
}

export function checkedProfilePortDraftReview(value: unknown, expectedPort: string): ProfilePortDraftReview | null {
  const row = record(value);
  if (!row) return null;
  const target = checkedTarget(row.target);
  const profile = checkedAccessVLANProfile(row.profile);
  if (!profile || !target || target.object.management_id !== expectedPort || target.current_vlan_tag === profile.vlan_tag ||
    !isManagementID(row.candidate_id) || !isManagementID(row.candidate_revision) ||
    (row.binding_revision !== undefined && !isManagementID(row.binding_revision))) return null;
  return { profile, target, candidate_id: row.candidate_id, candidate_revision: row.candidate_revision,
    ...(row.binding_revision ? { binding_revision: row.binding_revision } : {}) };
}

export function isReviewedEmptyCandidate(candidate: Candidate | null | undefined): candidate is Candidate {
  return !!candidate && isManagementID(candidate.id) && isManagementID(candidate.revision) &&
    candidate.state === 'empty' && candidate.consumed_by === null &&
    Array.isArray(candidate.intents) && candidate.intents.length === 0;
}

export function matchesStagedPortProfile(value: unknown, review: ProfilePortDraftReview): boolean {
  const result = record(value);
  if (!result || result.id !== review.candidate_id || !isManagementID(result.revision) ||
    result.revision === review.candidate_revision || result.state !== 'dirty' || result.consumed_by !== null ||
    result.instance_generation !== review.target.object.instance_generation ||
    !Array.isArray(result.intents) || result.intents.length !== 1) return false;
  const intent = record(result.intents[0]);
  const object = binding(intent?.object);
  const before = record(intent?.before);
  const desired = record(intent?.value);
  const origin = record(intent?.access_vlan_profile_origin);
  return intent?.operation === 'port.vlan.set' && isManagementID(intent.intent_id) &&
    !!object && sameBinding(object, review.target.object) &&
    (!review.binding_revision || (origin?.binding_revision === review.binding_revision &&
      origin.profile_id === review.profile.id && origin.profile_revision === review.profile.revision &&
      origin.target_revision === review.target.target_revision)) &&
    accessTag(before, review.target.current_vlan_tag) && accessTag(desired, review.profile.vlan_tag);
}

function accessTag(value: Record<string, unknown> | null, tag: number) {
  return !!value && value.vlan_mode === 'access' && value.tag === tag &&
    Array.isArray(value.trunks) && value.trunks.length === 0 &&
    Array.isArray(value.cvlans) && value.cvlans.length === 0;
}
