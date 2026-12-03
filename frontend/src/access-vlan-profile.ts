import type { AccessVLANProfile, AccessVLANProfileList, Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export const accessVLANProfilePath = '/access-vlan-profiles';
export const accessVLANProfileKind = 'access-vlan-profile';

export type AccessVLANProfileDraft = Pick<AccessVLANProfile, 'name' | 'vlan_tag'>;

export function accessVLANProfileID(path: string): string | null {
  if (!path.startsWith(accessVLANProfilePath + '/')) return null;
  const id = path.slice(accessVLANProfilePath.length + 1);
  return isManagementID(id) ? id : null;
}

export function isAccessVLANProfileCommand(path: string) {
  return path === accessVLANProfilePath || accessVLANProfileID(path) !== null;
}

export function canReadAccessVLANProfiles(session: Session | null) {
  return has(session, 'workspace.read') && has(session, 'configuration.read') && has(session, 'inventory.read');
}

export function validAccessVLANProfile(draft: AccessVLANProfileDraft) {
  return draft.name.length > 0 && Array.from(draft.name).length <= 64 &&
    !/(?:^\p{White_Space}|\p{White_Space}$|\p{Cc})/u.test(draft.name) &&
    Number.isInteger(draft.vlan_tag) && draft.vlan_tag >= 1 && draft.vlan_tag <= 4094;
}

export function checkedAccessVLANProfile(value: unknown): AccessVLANProfile | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const p = value as Record<string, unknown>;
  if (
    !isManagementID(p.id) || !isManagementID(p.revision) || p.managed_field !== 'Port.tag' ||
    typeof p.version !== 'number' || !Number.isInteger(p.version) || p.version < 1 || p.version > 16 ||
    typeof p.name !== 'string' || typeof p.vlan_tag !== 'number' ||
    !validAccessVLANProfile({ name: p.name, vlan_tag: p.vlan_tag })
  ) return null;
  return {
    id: p.id, revision: p.revision, version: p.version, managed_field: p.managed_field, name: p.name, vlan_tag: p.vlan_tag,
  };
}

export function checkedAccessVLANProfiles(value: unknown): AccessVLANProfileList | null {
  if (!value || typeof value !== 'object' || !('items' in value) || !Array.isArray(value.items) ||
    value.items.length > 32) return null;
  const seen = new Set<string>();
  const items: AccessVLANProfile[] = [];
  for (const item of value.items) {
    const profile = checkedAccessVLANProfile(item);
    if (!profile || seen.has(profile.id)) return null;
    seen.add(profile.id);
    items.push(profile);
  }
  return { items };
}
