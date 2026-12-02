import { label, type Locale } from './preferences';

export const fdbRoute = '/visibility/fdb';

export function fdbPath(query: string, cursor?: string | null): string {
  const params = new URLSearchParams(query);
  if (!params.has('limit')) params.set('limit', '25');
  if (cursor) params.set('cursor', cursor);
  else params.delete('cursor');
  return fdbRoute + '?' + params;
}

const reasons: Record<string, [string, string]> = {
  disabled: ['Native FDB observation is disabled.', '原生 FDB 观测已禁用。'],
  unsupported: ['Native FDB observation is unsupported by the current source.', '当前数据源不支持原生 FDB 观测。'],
  not_ready: ['Waiting for a current native FDB observation.', '正在等待最新的原生 FDB 观测。'],
  timeout: ['The native FDB observation timed out.', '原生 FDB 观测超时。'],
  permission: ['Current authorization does not permit native FDB observation.', '当前权限不允许观测原生 FDB。'],
  source_unavailable: ['The native FDB source is unavailable.', '原生 FDB 数据源不可用。'],
  source_invalid: ['The native FDB source could not be verified.', '无法验证原生 FDB 数据源。'],
  no_managed_bridges: ['No managed Bridges could be verified for this FDB scope.', '无法验证此范围内的受管网桥。'],
  partial: ['Some Bridges or native FDB entries could not be observed. This table has partial coverage.', '部分网桥或原生 FDB 条目无法观测，列表仅覆盖已观测的部分。'],
  truncated: ['The native FDB collection reached its entry limit. Some entries are omitted from this snapshot.', '原生 FDB 采集已达到条目上限，此快照省略了部分条目。'],
  expired: ['The native FDB observation has expired. Refresh to read the current Bridge scope.', '原生 FDB 观测已过期，请刷新以读取当前网桥范围。'],
  epoch_changed: ['The native FDB source changed. Waiting for a new observation.', '原生 FDB 数据源已变更，正在等待新的观测。'],
};

export function fdbReason(code: string, locale: Locale = 'en-US'): string {
  const key = code.startsWith('FDB_') ? code.slice(4).toLowerCase() : code;
  const message = Object.hasOwn(reasons, key) ? reasons[key] : undefined;
  return message ? label(locale, ...message)
    : label(locale, 'Current FDB coverage is limited for this scope.', '此范围内的FDB观测覆盖有限。');
}

export function fdbPortResolution(value: string | undefined, locale: Locale = 'en-US'): string {
  if (value === 'unmapped') return label(locale, 'Unmapped native port', '原生端口未关联');
  if (value === 'ambiguous') return label(locale, 'Ambiguous native port', '原生端口关联不明确');
  return label(locale, 'Managed Port unavailable', '受管端口不可用');
}
