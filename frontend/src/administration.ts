import type {
  CertificatePage, ContractInfo, LocalAAAStatus, Resource, RolePage, Runtime, Session, TokenPage, UserPage,
} from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

export const accountRoute = '/administration';
export const settingsRoute = '/admin/settings';
export const aboutRoute = '/admin/about';
export const userAccessRoute = '/admin/access/users';
export const tokensRoute = '/admin/access/api-tokens';
export const tlsRoute = '/admin/access/tls';
export const aaaRoute = '/admin/access/aaa';
export const aaaCapability = 'access.aaa.manage';

type SecurityPages = { users: UserPage; roles: RolePage; tokens: TokenPage; certificates: CertificatePage };
export type SecurityKind = keyof SecurityPages;
export type SecurityPage = { [K in SecurityKind]: { kind: K; data: SecurityPages[K] } }[SecurityKind];

const capability: Record<SecurityKind, string> = {
  users: 'access.users.manage',
  roles: 'access.roles.manage',
  tokens: 'access.tokens.self',
  certificates: 'access.tls.manage',
};
const titles: Record<SecurityKind, [string, string]> = {
  users: ['Users', '用户'], roles: ['Roles', '角色'],
  tokens: ['API Tokens', 'API 令牌'], certificates: ['TLS & Certificates', 'TLS 与证书'],
};
export function securityTitle(locale: Locale, kind: SecurityKind) {
  return label(locale, ...titles[kind]);
}
export function securityKind(path: string, query: string): SecurityKind | null {
  if (path === userAccessRoute) return new URLSearchParams(query).get('view') === 'roles' ? 'roles' : 'users';
  if (path === tokensRoute) return 'tokens';
  if (path === tlsRoute) return 'certificates';
  return null;
}
export function canReadSecurity(session: Session | null, kind: SecurityKind): boolean {
  return !!session?.effective_capabilities.includes(capability[kind]);
}
export function securityCapability(kind: SecurityKind) { return capability[kind]; }

export function securityQuery(query: string) {
  const input = new URLSearchParams(query);
  return {
    filter: (input.get('filter') ?? '').trim().slice(0, 128),
    cursor: (input.get('cursor') ?? '').length <= 4096 ? input.get('cursor') ?? '' : '',
  };
}

function securityParams(query: { filter: string; cursor?: string }) {
  const params = new URLSearchParams();
  if (query.filter) params.set('filter', query.filter);
  if (query.cursor) params.set('cursor', query.cursor);
  return params;
}
export function securityURL(kind: SecurityKind, filter = '', cursor = '') {
  const params = securityParams({ filter, cursor });
  if (kind === 'roles') params.set('view', kind);
  return (kind === 'tokens' ? tokensRoute : kind === 'certificates' ? tlsRoute : userAccessRoute) +
    (params.size ? '?' + params : '');
}
export function securityEndpoint(kind: SecurityKind, query: string) {
  const params = securityParams(securityQuery(query));
  params.set('limit', '25');
  return `/${kind}?${params}`;
}

const managementID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
function isObject(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}
export function checkedLocalAAA(value: unknown): LocalAAAStatus | null {
  if (!isObject(value) || value.resource_kind !== 'aaa' || typeof value.id !== 'string' ||
      !managementID.test(value.id) || value.sequence !== '0' || !Array.isArray(value.allowed_actions) ||
      value.allowed_actions.length !== 0 || !Array.isArray(value.active_chain) ||
      value.active_chain.length !== 1 || value.active_chain[0] !== 'local' ||
      value.fallback_mode !== 'manual-local-sign-in' || value.tacacs_status !== 'unavailable' ||
      value.tacacs_reason !== 'AUTH_PROVIDER_UNAVAILABLE' || value.provider_test !== 'not-supported' ||
      !isObject(value.source) || value.source.provider_id !== 'manager-auth' ||
      value.source.authority !== 'local-auth-policy' || value.source.freshness !== 'fresh' ||
      value.source.confidence !== 'proven' || typeof value.source.observed_at !== 'string' ||
      !Number.isFinite(Date.parse(value.source.observed_at))) return null;
  const signedInAt = value.local_admin_sign_in_at;
  if (signedInAt !== undefined) {
    if (value.state !== 'local-only' || typeof signedInAt !== 'string') return null;
    const issued = new Date(signedInAt);
    if (!Number.isFinite(issued.valueOf()) || issued.toISOString().replace('.000Z', 'Z') !== signedInAt ||
        issued.valueOf() > Date.parse(value.source.observed_at)) return null;
  }
  if ((value.state === 'local-only' && value.local_administrator === 'present') ||
      (value.state === 'degraded' && value.local_administrator === 'missing')) return value as LocalAAAStatus;
  return null;
}
function ids(value: unknown) {
  return Array.isArray(value) && value.length <= 128 && value.every((item) =>
    typeof item === 'string' && managementID.test(item));
}
function strings(value: unknown) {
  return Array.isArray(value) && value.length <= 128 && value.every((item) =>
    typeof item === 'string' && item.length <= 128);
}
function goodRow(kind: SecurityKind, row: unknown) {
  if (!isObject(row) || typeof row.id !== 'string' || !managementID.test(row.id)) return false;
  switch (kind) {
    case 'users':
      return typeof row.username === 'string' && typeof row.disabled === 'boolean' && ids(row.role_ids);
    case 'roles':
      return typeof row.name === 'string' && strings(row.capabilities);
    case 'tokens':
      return typeof row.name === 'string' && typeof row.revoked === 'boolean' &&
        typeof row.expires_at === 'string' && strings(row.scopes);
    case 'certificates':
      return row.resource_kind === 'certificate' && typeof row.state === 'string' &&
        typeof row.hostname === 'string' && typeof row.fingerprint === 'string' &&
        typeof row.not_after === 'string';
  }
}
export function checkedSecurityPage(kind: SecurityKind, value: unknown): SecurityPage | null {
  if (!isObject(value) || typeof value.snapshot_id !== 'string' ||
      !managementID.test(value.snapshot_id) || typeof value.truncated !== 'boolean' ||
      (value.next_cursor !== null && (typeof value.next_cursor !== 'string' || value.next_cursor.length > 4096)) ||
      !Array.isArray(value.items) || value.items.length > 25 ||
      !value.items.every((row) => goodRow(kind, row)) ||
      new Set(value.items.map((row) => row.id)).size !== value.items.length) return null;
  return { kind, data: value } as SecurityPage;
}

export function checkedContract(value: unknown): ContractInfo | null {
  return isObject(value) && value.major === 1 && typeof value.version === 'string' &&
    value.openapi_url === '/api/v1/openapi.json' && typeof value.service_state === 'string' &&
    strings(value.request_domains) ? value as ContractInfo : null;
}

export function checkedRuntime(value: unknown): Runtime | null {
  return isObject(value) && typeof value.state === 'string' && typeof value.scope === 'string' &&
    typeof value.configuration_ready === 'boolean' && typeof value.authentication_ready === 'boolean'
    ? value as Runtime : null;
}

export function checkedRuntimeBuild(value: unknown): Resource | null {
  if (!isObject(value) || value.resource_kind !== 'about' || typeof value.id !== 'string' ||
      !managementID.test(value.id) || value.sequence !== '1' || !Array.isArray(value.allowed_actions) ||
      value.allowed_actions.length !== 0 || !isObject(value.source) ||
      value.source.provider_id !== 'ovs-webd' || value.source.authority !== 'matched-ipc-build' ||
      typeof value.source.observed_at !== 'string' || !Number.isFinite(Date.parse(value.source.observed_at))) return null;

  const build = value.runtime_build;
  if (value.state === 'unknown' && build === undefined &&
      value.source.freshness === 'unknown' && value.source.confidence === 'unknown') return value as Resource;
  if (value.state !== 'ready' || value.source.freshness !== 'fresh' || value.source.confidence !== 'proven' ||
      !isObject(build) || typeof build.version !== 'string' || !/^[0-9][0-9A-Za-z.+:~-]{0,95}$/.test(build.version) ||
      typeof build.source_revision !== 'string' || !/^[0-9a-f]{40}$/.test(build.source_revision)) return null;

  return value as Resource;
}

export function runtimeSchema(runtime: Runtime | null, store: 'manager' | 'web'): number | null {
  if (!isObject(runtime?.storage)) return null;
  const value = runtime.storage[store];
  return isObject(value) && typeof value.schema_version === 'number' &&
    Number.isSafeInteger(value.schema_version) && value.schema_version >= 0 ? value.schema_version : null;
}
