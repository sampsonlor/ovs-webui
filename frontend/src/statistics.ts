import type { StatisticRates, Statistics, StatisticSample } from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences';

export const statisticsRoute = '/visibility/statistics';

export const statisticCounters = [
  ['rx_bytes', 'Received bytes', '接收字节数', 'bytes'],
  ['tx_bytes', 'Transmitted bytes', '发送字节数', 'bytes'],
  ['rx_packets', 'Received packets', '接收包数', 'packets'],
  ['tx_packets', 'Transmitted packets', '发送包数', 'packets'],
  ['rx_errors', 'Receive errors', '接收错误数', 'errors'],
  ['tx_errors', 'Transmit errors', '发送错误数', 'errors'],
  ['rx_dropped', 'Receive drops', '接收丢包数', 'packets'],
  ['tx_dropped', 'Transmit drops', '发送丢包数', 'packets'],
] as const;

export const statisticScopes = [
  ['bridge_id', 'Bridge ID', '网桥 ID'],
  ['port_id', 'Port ID', '端口 ID'],
  ['interface_id', 'Interface ID', '接口 ID'],
] as const;

export function statisticsPath(query: string, cursor?: string | null) {
  const params = new URLSearchParams(query);
  if (!params.has('limit')) params.set('limit', '25');
  if (cursor) params.set('cursor', cursor);
  else params.delete('cursor');
  return statisticsRoute + '?' + params;
}

export function counterValue(value: unknown, locale: Locale = 'en-US'): string {
  return typeof value === 'string' && /^(0|[1-9][0-9]{0,19})$/.test(value) ? value : label(locale, 'Unknown', '未知');
}

export function rateValue(value: unknown, locale: Locale = 'en-US'): string {
  if (typeof value !== 'number' || !Number.isFinite(value) || value < 0) return label(locale, 'Unknown', '未知');
  if (value > 0 && value < 0.001) return '<0.001';
  return new Intl.NumberFormat(locale, { maximumFractionDigits: 3 }).format(value);
}

export function rateFor(statistics: Statistics | undefined, key: string) {
  if (!statistics || statistics.source.freshness !== 'fresh' || statistics.state !== 'observed') return null;
  return key in statistics.rates ? statistics.rates[key as keyof StatisticRates] : null;
}

const discontinuities: Record<string, [string, string]> = {
  reset: ['Counter reset', '计数器已重置'],
  'counter-reset': ['Counter reset', '计数器已重置'],
  counter_reset: ['Counter reset', '计数器已重置'],
  'first-sample': ['First sample', '首个样本'],
  'initial-sample': ['First sample', '首个样本'],
  'source-changed': ['Observation source changed', '观测来源已变更'],
  'identity-changed': ['Interface identity changed', '接口身份已变更'],
  'generation-changed': ['Provider restarted', '提供方已重启'],
  'collection-gap': ['Collection gap', '采集间断'],
  'sample-gap': ['Collection gap', '采集间断'],
  'collector-gap': ['Collection gap', '采集间断'],
  'association-changed': ['Interface attachment changed', '接口归属已变更'],
  'schema-changed': ['Native schema changed', '原生架构已变更'],
  'counter-unavailable': ['Some counters are unreported', '部分计数未报告'],
  'counter-missing': ['Some counters are unreported', '部分计数未报告'],
  'missing-counters': ['Some counters are unreported', '部分计数未报告'],
  'clock-discontinuity': ['Observation clock changed', '观测时钟已变更'],
};

const reasons: Record<string, [string, string]> = {
  STATISTICS_RESYNCING: ['Waiting for the shared collector to establish a current sample.', '正在等待共享采集器提供当前样本。'],
  STATISTICS_UNAVAILABLE: ['A current statistics sample is unavailable.', '当前统计样本不可用。'],
  STATISTICS_SOURCE_CHANGED: ['The observation source changed. A new rate baseline is required.', '观测来源已变更，需要建立新的速率基线。'],
  STATISTICS_SCHEMA_UNSUPPORTED: ['Traffic statistics are unsupported by the current source.', '当前来源不支持流量统计。'],
  STATISTICS_COUNTERS_UNREPORTED: ['Some traffic counters were unreported.', '部分流量计数未报告。'],
  STATISTICS_OBSERVATION_EXPIRED: ['The retained sample has expired. Current traffic rates are unavailable.', '保留的样本已过期，当前流量速率不可用。'],
  OVSDB_UNAVAILABLE: ['The statistics source is disconnected.', '统计数据源已断开。'],
  STATISTICS_OBJECT_BUDGET: ['Statistics collection reached its object limit.', '统计采集达到对象数量上限。'],
  INVALID_STATISTICS_SELECTION: ['Check the selected Bridge, Port, or Interface management IDs.', '请核对所选网桥、端口或接口的管理 ID。'],
};

export function statisticsReason(code: string, locale: Locale = 'en-US') {
  const message = Object.hasOwn(reasons, code) ? reasons[code] : undefined;
  return message ? label(locale, ...message)
    : label(locale, 'Statistics coverage is limited for this observation.', '此统计观测的覆盖范围有限。');
}

export function sampleState(sample: Pick<StatisticSample, 'reset' | 'discontinuity' | 'coalesced'>, locale: Locale = 'en-US') {
  const states: string[] = [];
  if (sample.reset) states.push(label(locale, ...discontinuities.reset));
  if (sample.discontinuity) {
    const key = sample.discontinuity.toLowerCase();
    const message = Object.hasOwn(discontinuities, key) ? discontinuities[key] : undefined;
    const description = message ? label(locale, ...message) : label(locale, 'Rate continuity interrupted', '速率计算已中断');
    if (!states.includes(description)) states.push(description);
  }
  if (sample.coalesced) states.push(label(locale, 'Collection slots skipped', '部分采集时段已跳过'));
  return states.length ? states.join(' · ') : label(locale, 'Continuous', '连续');
}

export function statisticState(value: unknown, locale: Locale): string {
  if (value === 'observed') return label(locale, 'observed', '已观测');
  if (value === 'unsupported') return label(locale, 'unsupported', '不支持');
  return label(locale, 'unknown', '未知');
}

const units = { bytes: '字节', packets: '包', errors: '次错误' } as const;

export function statisticUnit(unit: keyof typeof units, locale: Locale, perSecond = false): string {
  if (!perSecond) return label(locale, unit, units[unit]);
  return label(locale, unit + '/s', units[unit] + '/秒');
}
