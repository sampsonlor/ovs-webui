import { label, type Locale } from './preferences';

export const lldpRoute = '/visibility/lldp';

export function lldpPath(query: string, cursor?: string | null): string {
  const params = new URLSearchParams(query);
  if (!params.has('limit')) params.set('limit', '25');
  if (cursor) params.set('cursor', cursor);
  else params.delete('cursor');
  return lldpRoute + '?' + params;
}

const reasons: Record<string, [string, string]> = {
  LLDP_PROVIDER_DISABLED: ['Passive LLDP capture is disabled. An administrator can opt in managed Interfaces.', '被动 LLDP 采集已禁用。管理员可以为受管接口启用采集。'],
  LLDP_CAPTURE_UNAVAILABLE: ['Passive LLDP capture is unavailable for this scope.', '此范围的被动 LLDP 采集不可用。'],
  LLDP_CAPTURE_PARTIAL: ['Some configured Interfaces could not be observed. This capture has partial coverage.', '部分已配置接口无法观测，采集仅覆盖已经观测的部分。'],
  LLDP_CAPTURE_TRUNCATED: ['Some advertisements could not be retained because the capture reached a resource limit.', '采集达到资源上限，部分通告无法保留。'],
  LLDP_SCOPE_NOT_COVERED: ['No opted-in managed Interface could be verified for this capture scope.', '此范围内无法验证已启用 LLDP 采集的受管接口。'],
  LLDP_RESYNCING: ['Waiting for a current LLDP capture observation.', '正在等待最新的 LLDP 采集结果。'],
  LLDP_EXPIRED: ['The LLDP capture observation has expired. Refresh to read current advertisements.', 'LLDP 观测已过期，请刷新以读取当前通告。'],
  OVS_ASSOCIATION_STALE: ['Wait for a fresh OVS observation to verify the managed LLDP Interface scope.', '正在等待最新的 OVS 观测以验证受管 LLDP 接口范围。'],
  INVALID_LLDP_FILTER: ['Check the LLDP filters.', '请检查 LLDP 筛选条件。'],
  INVALID_LLDP_SELECTION: ['Check the selected Bridge, Port, or Interface management IDs.', '请核对所选网桥、端口或接口的管理 ID。'],
};

export function lldpReason(code: string, locale: Locale = 'en-US'): string {
  const message = Object.hasOwn(reasons, code) ? reasons[code] : undefined;
  return message ? label(locale, ...message) : label(locale, 'Current LLDP coverage is limited for this scope.', '此范围内的 LLDP 观测覆盖有限。');
}

export function lldpIdentifier(id: { encoding: string; value: string } | undefined, locale: Locale = 'en-US'): string {
  if (!id) return label(locale, 'Unknown', '未知');
  return id.encoding === 'hex' ? label(locale, 'Hex ', '十六进制 ') + id.value : id.value;
}

export function lldpEncoding(encoding: string, locale: Locale): string {
  switch (encoding) {
    case 'text': return label(locale, 'text', '文本');
    case 'hex': return label(locale, 'hex', '十六进制');
    case 'mac': return label(locale, 'mac', 'MAC 地址');
    default: return label(locale, 'Unknown', '未知');
  }
}
