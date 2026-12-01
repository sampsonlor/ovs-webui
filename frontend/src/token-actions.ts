import type { RequestReceipt, Session, Token, TokenCommand } from '../../clients/typescript/public-v1.generated';
import { receiptMatches, type RecoveryIdentity } from '../../clients/typescript/recovery.ts';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export const tokenIssuePath = '/tokens';
const revokePath = /^\/tokens\/([^/]+)\/revocations$/;
const tokenSecret = /^ovst_[A-Za-z0-9_-]{43}$/;
const maximumLifetime = 365 * 24 * 60 * 60 * 1000;
export type TokenIssue = Omit<TokenCommand, 'request_id'>;
export type IssuedToken = { id: string; secret: string | null };

export function tokenRevokePath(id: unknown) {
  return isManagementID(id) ? `/tokens/${id}/revocations` : null;
}
export function tokenRevocationID(path: string): string | null {
  const id = revokePath.exec(path)?.[1];
  return isManagementID(id) ? id : null;
}
export function canOperateTokens(session: Session | null) {
  return has(session, 'access.tokens.self') && has(session, 'requests.read');
}
export function tokenElevationRemaining(session: Session | null) {
  const until = session?.elevated_until;
  if (typeof until !== 'string' || !session) return 0;
  const remaining = Date.parse(until) - Date.parse(session.server_time);
  return Number.isFinite(remaining) ? Math.max(0, remaining) : 0;
}
export function canRevokeToken(session: Session | null, token: Token) {
  return canOperateTokens(session) && isManagementID(token.id) && isManagementID(token.principal_id) &&
    token.revoked === false && (token.principal_id === session?.principal_id || has(session, 'access.tokens.manage'));
}
export function tokenScopes(session: Session | null) {
  return [...new Set(session?.effective_capabilities ?? [])].sort();
}
export function validTokenIssue(value: TokenIssue, session: Session | null) {
  if (!session || !canOperateTokens(session) || !value.name || value.name.trim() !== value.name || value.name.length > 128 ||
      value.scopes.length > 128 || new Set(value.scopes).size !== value.scopes.length ||
      !value.scopes.every((scope) => session.effective_capabilities.includes(scope))) return false;
  const now = Date.parse(session.server_time);
  const expiry = Date.parse(value.expires_at);
  return Number.isFinite(now) && Number.isFinite(expiry) && expiry > now && expiry - now <= maximumLifetime;
}
export function tokenIssueDate(value: string) {
  const expiry = Date.parse(value);
  return Number.isFinite(expiry) ? new Date(expiry).toISOString() : '';
}

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}
export function checkedIssuedSecret(value: unknown, expected: TokenIssue): IssuedToken | null {
  if (!record(value)) return null;
  const scopes = value.scopes;
  if (value.secret_available !== true || !isManagementID(value.id) ||
      value.revoked !== false || value.name !== expected.name || typeof value.expires_at !== 'string' ||
      Date.parse(value.expires_at) !== Date.parse(expected.expires_at) ||
      !Array.isArray(scopes) || scopes.length !== expected.scopes.length ||
      new Set(scopes).size !== scopes.length || !expected.scopes.every((scope) => scopes.includes(scope)) ||
      typeof value.secret !== 'string' || !tokenSecret.test(value.secret)) return null;
  return { id: value.id, secret: value.secret };
}
export function tokenIssueReceiptID(value: unknown, identity: RecoveryIdentity): string | null {
  if (!record(value) || 'secret' in value || value.secret_available === true ||
      !receiptMatches(value as RequestReceipt, identity) ||
      value.state !== 'completed' || value.command_effect !== 'linked-resource' || value.job_ref !== null ||
      !isManagementID(value.correlation_id) || !record(value.resource_ref) || value.resource_ref.kind !== 'token' ||
      !isManagementID(value.resource_ref.id)) return null;
  return value.resource_ref.id;
}
