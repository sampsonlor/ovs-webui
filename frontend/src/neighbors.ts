import { label, type Locale } from './preferences';

export const neighborsRoute = '/visibility/neighbors';

export const neighborScopes = [
  ['bridge_id', 'Bridge ID', '网桥 ID'],
  ['port_id', 'Port ID', '端口 ID'],
  ['interface_id', 'Interface ID', '接口 ID'],
] as const;

export function neighborsPath(query: string, cursor?: string | null): string {
  const params = new URLSearchParams(query);
  if (!params.has('limit')) params.set('limit', '25');
  if (cursor) params.set('cursor', cursor);
  else params.delete('cursor');
  return neighborsRoute + '?' + params;
}

const reasons: Record<string, [string, string]> = {
  NEIGHBORS_RESYNCING: ['Waiting for a current neighbor observation.', '正在等待最新的邻居表观测。'],
  NEIGHBORS_EXPIRED: ['The retained neighbor observation has expired. Refresh to read the current table.', '保留的邻居表观测已过期，请刷新以读取当前邻居表。'],
  NEIGHBORS_SCOPE_CHANGED: ['The managed Interface scope changed. Waiting for a new neighbor observation.', '受管接口范围已变更，正在等待新的邻居表观测。'],
  NEIGHBORS_NO_PROVEN_SCOPE: ['No managed Linux Interface could be verified for this scope.', '无法验证此范围内的受管 Linux 接口。'],
  NEIGHBORS_PARTIAL_COVERAGE: ['Some eligible Interfaces could not be observed. This table has partial coverage.', '部分符合条件的接口无法观测，列表仅覆盖已观测的部分。'],
  NEIGHBORS_TRUNCATED: ['The neighbor collection reached its entry limit. Some entries are omitted from this snapshot.', '邻居表采集已达到条目上限，此快照省略了部分条目。'],
  NEIGHBORS_DUMP_TIMEOUT: ['The Linux neighbor table could not be read within the collection time limit.', '未能在采集时限内读取 Linux 邻居表。'],
  NEIGHBORS_DUMP_UNAVAILABLE: ['The Linux neighbor table is unavailable.', 'Linux 邻居表不可用。'],
  NEIGHBORS_DUMP_UNPROVEN: ['The neighbor observation could not be verified against the current Interfaces.', '无法根据当前接口验证邻居表观测。'],
  NEIGHBORS_DUMP_BUDGET: ['The Linux neighbor collection exceeded its observation limit.', 'Linux 邻居表采集超出观测上限。'],
  NEIGHBORS_INVALID_BINDINGS: ['The managed Interface identities could not be verified.', '无法验证受管接口标识。'],
  OVS_ASSOCIATION_STALE: ['Wait for a fresh OVS observation to verify the managed Interface scope.', '正在等待最新的 OVS 观测以验证受管接口范围。'],
};

export function neighborsReason(code: string, locale: Locale = 'en-US'): string {
  const message = Object.hasOwn(reasons, code) ? reasons[code] : undefined;
  return message ? label(locale, ...message)
    : label(locale, 'Current neighbor coverage is limited for this scope.', '此范围内的邻居表观测覆盖有限。');
}

export function neighborFamily(family: string | undefined, locale: Locale = 'en-US'): string {
  return family === 'ipv4' ? 'IPv4 / ARP' : family === 'ipv6' ? 'IPv6 / NDP' : label(locale, 'Unknown', '未知');
}
