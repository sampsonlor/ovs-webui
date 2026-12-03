import { label, type Locale } from './preferences';

export const endpointsRoute = '/visibility/endpoints';

export function endpointsPath(query: string, cursor?: string | null): string {
  const params = new URLSearchParams(query);
  if (!params.has('limit')) params.set('limit', '25');
  if (cursor) params.set('cursor', cursor);
  else params.delete('cursor');
  return endpointsRoute + '?' + params;
}

const reasons: Record<string, [string, string]> = {
  ENDPOINT_COVERAGE_LIMITED: ['Source coverage is incomplete. This observation could not be confirmed.', '来源覆盖不完整，无法确认此观测。'],
  OVSDB_RESYNCING: ['Waiting for current OVS inventory to verify endpoint observations.', '正在等待读取最新的 OVS 清单以验证端点观测。'],
  ENDPOINT_STALE: ['This endpoint observation is stale.', '此端点观测已过期。'],
  INSTANCE_RECONCILIATION_REQUIRED: ['The managed OVS instance identity needs reconciliation.', '需要核对受管 OVS 实例的身份。'],
  INVALID_ENDPOINT_FILTER: ['Check the MAC, IP address, VLAN and exact Bridge or Port management IDs.', '请检查 MAC 地址、IP 地址、VLAN 以及准确的网桥或端口管理 ID。'],
  OVS_ASSOCIATION_STALE: ['Waiting for a fresh OVS observation to verify the managed scope.', '正在等待最新的 OVS 观测以验证受管范围。'],
  VLAN_NOT_REPORTED: ['This source does not report a verified VLAN.', '此来源没有报告经过验证的 VLAN。'],
  IP_NOT_REPORTED: ['This source does not report an IP address for this scope.', '此来源没有报告此范围的 IP 地址。'],
  MAC_NOT_VERIFIED: ['This source does not report a verified MAC address for this scope.', '此来源没有报告此范围内经过验证的 MAC 地址。'],
};

export function endpointReason(code: string, locale: Locale = 'en-US'): string {
  const message = Object.hasOwn(reasons, code) ? reasons[code] : undefined;
  return message ? label(locale, ...message) : code;
}

export const endpointSources = {
  fdb: 'FDB',
  neighbor: 'ARP/NDP',
  lldp: 'LLDP',
} as const;
