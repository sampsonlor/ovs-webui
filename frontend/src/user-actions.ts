import type { Role, Session, User, UserCreateCommand } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export type LocalUserInput = Omit<UserCreateCommand, 'request_id'>;
export const userCreatePath = '/users';
const userPath = /^\/users\/([^/]+)$/;
const revisionPattern = /^[A-Za-z0-9_-]{1,128}$/;
const usernamePattern = /^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,127}$/;

export function canOperateUsers(session: Session | null) {
  return has(session, 'access.users.manage') && has(session, 'requests.read');
}
export function userChangePath(id: unknown) {
  return isManagementID(id) ? `/users/${id}` : null;
}
export function userChangeID(path: string): string | null {
  const id = userPath.exec(path)?.[1];
  return isManagementID(id) ? id : null;
}
function roleIDs(value: unknown): value is string[] {
  return Array.isArray(value) && value.length <= 64 && value.every(isManagementID) &&
    value.length === new Set(value).size;
}
export function canAssignRole(session: Session | null, role: Role) {
  return !!session && canOperateUsers(session) && isManagementID(role.id) &&
    role.capabilities.every((capability) => session.effective_capabilities.includes(capability));
}
export function validCreateUser(value: LocalUserInput, session: Session | null) {
  if (!canOperateUsers(session) || !usernamePattern.test(value.username) || !roleIDs(value.role_ids)) return false;
  const bytes = new TextEncoder().encode(value.password).length;
  return bytes >= 12 && bytes <= 1024;
}
export function checkedUser(value: unknown, expected: string): User | null {
  if (!value || typeof value !== 'object') return null;
  const user = value as Record<string, unknown>;
  if (user.id !== expected || !isManagementID(user.id) || typeof user.username !== 'string' ||
      !usernamePattern.test(user.username) || typeof user.disabled !== 'boolean' ||
      typeof user.revision !== 'string' || !revisionPattern.test(user.revision) || !roleIDs(user.role_ids))
    return null;
  return { id: user.id, username: user.username, disabled: user.disabled, revision: user.revision, role_ids: [...user.role_ids] };
}
export function validUserStatus(user: User, disabled: boolean, session: Session | null) {
  return canOperateUsers(session) && !!checkedUser(user, user.id) && disabled !== user.disabled &&
    (!disabled || user.id !== session?.principal_id);
}
