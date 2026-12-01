import type { Role, RoleCommand, Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export type RoleDraft = Omit<RoleCommand, 'request_id'>;
export const roleCreatePath = '/roles';
const rolePath = /^\/roles\/([^/]+)$/;
const revision = /^[A-Za-z0-9_-]{1,128}$/;

export function canOperateRoles(session: Session | null): boolean {
  return has(session, 'access.roles.manage') && has(session, 'requests.read');
}

export function roleChangePath(id: unknown): string | null {
  return isManagementID(id) ? `/roles/${id}` : null;
}

export function roleChangeID(path: string): string | null {
  const id = rolePath.exec(path)?.[1];
  return isManagementID(id) ? id : null;
}

export function roleCommandPath(path: string): boolean {
  return path === roleCreatePath || roleChangeID(path) !== null;
}

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function roleName(value: unknown): value is string {
  return typeof value === 'string' && value.trim().length > 0 && Array.from(value).length <= 128;
}

function capabilities(value: unknown): value is string[] {
  return Array.isArray(value) && value.length <= 128 && new Set(value).size === value.length &&
    value.every((scope) => typeof scope === 'string' && scope.length > 0 && scope.length <= 128);
}

export function checkedRole(value: unknown, expected: string): Role | null {
  if (!record(value) || value.id !== expected || !isManagementID(value.id) || !roleName(value.name) ||
      typeof value.revision !== 'string' || !revision.test(value.revision) || !capabilities(value.capabilities)) return null;
  return { id: value.id, revision: value.revision, name: value.name, capabilities: [...value.capabilities] };
}

export function roleCapabilityOptions(session: Session | null): string[] {
  return session && canOperateRoles(session) ? [...new Set(session.effective_capabilities)].sort() : [];
}

export function canReviewRole(session: Session | null, role: Role): boolean {
  return !!session && canOperateRoles(session) && !!checkedRole(role, role.id) &&
    role.capabilities.every((capability) => session.effective_capabilities.includes(capability));
}

export function roleAuthority(session: Session | null): string {
  return canOperateRoles(session) && session ? JSON.stringify([
    session.principal_id, session.csrf_token, session.request_epochs.management, roleCapabilityOptions(session),
  ]) : '';
}

export function roleCapabilityChange(current: Role, draft: RoleDraft) {
  return {
    added: draft.capabilities.filter((capability) => !current.capabilities.includes(capability)),
    removed: current.capabilities.filter((capability) => !draft.capabilities.includes(capability)),
  };
}

export function roleMutation(session: Session | null, draft: RoleDraft, reviewed?: Role) {
  if (!session || !canOperateRoles(session) || !roleName(draft.name) || !capabilities(draft.capabilities) ||
      !draft.capabilities.every((capability) => session.effective_capabilities.includes(capability))) return null;
  const body = { name: draft.name, capabilities: [...draft.capabilities] };
  if (!reviewed) return { path: roleCreatePath, method: 'POST' as const, body };
  const path = roleChangePath(reviewed.id);
  if (!path || !canReviewRole(session, reviewed)) return null;
  const changes = roleCapabilityChange(reviewed, draft);
  if (draft.name === reviewed.name && changes.added.length === 0 && changes.removed.length === 0) return null;
  return { path, method: 'PATCH' as const, body, revision: reviewed.revision };
}

export function roleResultID(path: string, value: unknown): string | null {
  if (!roleCommandPath(path) || !record(value) || value.kind !== 'role' || !isManagementID(value.id)) return null;
  return path === roleCreatePath || roleChangeID(path) === value.id ? value.id : null;
}
