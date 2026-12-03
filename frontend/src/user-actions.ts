import type { Role, Session, User, UserCreateCommand } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export type LocalUserInput = Omit<UserCreateCommand, 'request_id'>;
export const userCreatePath = '/users';
const userPath = /^\/users\/([^/]+)$/;
const passwordPath = /^\/users\/([^/]+)\/password$/;
const revisionPattern = /^[A-Za-z0-9_-]{1,128}$/;
const usernamePattern = /^[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,127}$/;
const capabilityCode = /^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)+$/;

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
export function userPasswordPath(id: unknown): string | null {
  return isManagementID(id) ? `/users/${id}/password` : null;
}
export function userPasswordID(path: string): string | null {
  const id = passwordPath.exec(path)?.[1];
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
  return canOperateUsers(session) && usernamePattern.test(value.username) &&
    roleIDs(value.role_ids) && validPassword(value.password);
}
function validPassword(password: unknown) {
  if (typeof password !== 'string') return false;
  const bytes = new TextEncoder().encode(password).length;
  return bytes >= 12 && bytes <= 1024;
}
export function checkedUser(value: unknown, expected: string): User | null {
  if (!value || typeof value !== 'object') return null;
  const user = value as Record<string, unknown>;
  if (user.id !== expected || !isManagementID(user.id) || typeof user.username !== 'string' ||
      !usernamePattern.test(user.username) || typeof user.disabled !== 'boolean' ||
      typeof user.revision !== 'string' || !revisionPattern.test(user.revision) || !roleIDs(user.role_ids))
    return null;
  const checked: User = {
    id: user.id, username: user.username, disabled: user.disabled, revision: user.revision, role_ids: [...user.role_ids],
  };
  const caps = user.new_session_capabilities;
  if (caps !== undefined) {
    if (!Array.isArray(caps) || caps.length > 128 || new Set(caps).size !== caps.length ||
        (checked.disabled && caps.length > 0) ||
        !caps.every((cap) => typeof cap === 'string' && cap.length <= 128 && cap.trim() === cap &&
          capabilityCode.test(cap))) return null;
    checked.new_session_capabilities = [...caps];
  }
  return checked;
}
export function validUserStatus(user: User, disabled: boolean, session: Session | null) {
  return canOperateUsers(session) && !!checkedUser(user, user.id) && disabled !== user.disabled &&
    (!disabled || user.id !== session?.principal_id);
}
export function validUserRoleUpdate(user: User, roles: readonly string[], session: Session | null) {
  return canOperateUsers(session) && has(session, 'access.roles.manage') &&
    !!checkedUser(user, user.id) && user.id !== session?.principal_id && roleIDs(roles) &&
    (roles.length !== user.role_ids.length || roles.some((role) => !user.role_ids.includes(role)));
}
export function validUserPasswordReset(user: User, password: string, session: Session | null) {
  return canOperateUsers(session) && !!checkedUser(user, user.id) &&
    user.id !== session?.principal_id && validPassword(password);
}
