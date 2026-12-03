import { label, type Locale } from './preferences';

type StatusKind = 'observation' | 'evidence' | 'neighbor' | 'confidence';

const localized = {
  observation: {
    available: '可用',
    complete: '完整',
    known: '已知',
    unknown: '未知',
    withheld: '已隐藏',
    partial: '部分可用',
    degraded: '部分可用',
    unavailable: '不可用',
    fresh: '最新',
    stale: '已过期',
  },
  evidence: {
    observed: '已观测',
    learned: '动态学习',
    static: '静态',
  },
  neighbor: {
    incomplete: '未完成',
    reachable: '可达',
    stale: '待确认',
    delay: '延迟探测',
    probe: '探测中',
    failed: '解析失败',
    noarp: '无需 ARP',
    permanent: '永久',
    unknown: '未知',
  },
  confidence: {
    proven: '已验证',
    partial: '部分验证',
    unknown: '未知',
  },
};

export function observationStatus(kind: StatusKind, value: string | null | undefined, locale: Locale): string {
  const states: Record<string, string> = localized[kind];
  if (value && Object.hasOwn(states, value)) return label(locale, value, states[value]);
  return label(locale, 'Unknown', '未知');
}

export function observationNumber(
  value: number | null | undefined,
  locale: Locale,
  fallback = label(locale, 'Unknown', '未知'),
): string {
  return value == null || !Number.isFinite(value) ? fallback : new Intl.NumberFormat(locale).format(value);
}
