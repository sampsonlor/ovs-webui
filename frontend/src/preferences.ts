export type Locale = 'en-US' | 'zh-CN';
export type Preferences = {
  locale: Locale;
  theme: 'light' | 'dark';
  depth: 'standard' | 'expert';
};

type StoragePort = Pick<Storage, 'getItem' | 'setItem'>;
export function browserPreferenceStorage(): StoragePort | null {
  try { return window.localStorage; } catch { return null; }
}
const principalPattern =
  /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const key = (principal: string | null) =>
  principal && principalPattern.test(principal)
    ? 'ovs.preferences.v1.' + principal
    : 'ovs.preferences.v1.browser';
const defaults: Preferences = { locale: 'en-US', theme: 'light', depth: 'standard' };

function object(value: string | null): Partial<Preferences> {
  if (!value) return {};
  try {
    const decoded: unknown = JSON.parse(value);
    return decoded && typeof decoded === 'object' ? decoded as Partial<Preferences> : {};
  } catch {
    return {};
  }
}

export function readPreferences(storage: StoragePort | null, principal: string | null): Preferences {
  if (!storage) return { ...defaults };
  try {
    const browser = object(storage.getItem(key(null)));
    const selected = principal ? object(storage.getItem(key(principal))) : {};
    const saved = { ...browser, ...selected };
    return {
      locale: saved.locale === 'zh-CN' ? 'zh-CN' : 'en-US',
      theme: saved.theme === 'light' || saved.theme === 'dark'
        ? saved.theme : storage.getItem('ovs.theme') === 'dark' ? 'dark' : 'light',
      depth: saved.depth === 'standard' || saved.depth === 'expert'
        ? saved.depth : storage.getItem('ovs.depth') === 'expert' ? 'expert' : 'standard',
    };
  } catch {
    return { ...defaults };
  }
}

export function savePreferences(storage: StoragePort | null, principal: string | null, value: Preferences): boolean {
  if (!storage || principal !== null && !principalPattern.test(principal)) return false;
  try {
    storage.setItem(key(principal), JSON.stringify({
      locale: value.locale, theme: value.theme, depth: value.depth,
    }));
    return true;
  } catch {
    return false;
  }
}

export function preferenceKeyChanged(value: string | null, principal: string | null): boolean {
  return value === null || value === key(principal) || value === key(null);
}

export function label(locale: Locale, english: string, chinese: string): string {
  return locale === 'zh-CN' ? chinese : english;
}

const changeStateChinese = new Map<string, string>([
  ['empty', '空'], ['dirty', '已修改'], ['staged', '已暂存'], ['consumed', '已提交'],
  ['preparing', '正在准备'], ['awaiting-confirmation', '等待确认'],
  ['confirmed', '已确认'], ['rollback-requested', '已请求回滚'], ['rolling-back', '正在回滚'],
  ['rolled-back', '已回滚'], ['rollback-conflict', '回滚冲突'], ['recovery-required', '需要恢复'],
  ['known', '已知'], ['unknown', '未知'], ['outcome-unknown', '结果未知'],
  ['not-started', '尚未开始'], ['committed', '已提交'], ['not-committed', '未提交'], ['ambiguous', '无法确定'],
  ['applied', '已生效'], ['not-applied', '未生效'], ['pending', '等待中'],
  ['healthy', '正常'], ['unhealthy', '异常'], ['degraded', '已降级'],
  ['reachable', '可达'], ['unreachable', '不可达'],
]);

export function changeStateLabel(locale: Locale, value: string): string {
  return locale === 'zh-CN' ? changeStateChinese.get(value) ?? value : value;
}

export function formatTime(locale: Locale, value: string | null | undefined): string | null {
  if (!value) return null;
  const date = new Date(value);
  if (!Number.isFinite(date.valueOf())) return null;
  return new Intl.DateTimeFormat(locale, {
    year: 'numeric', month: 'short', day: 'numeric',
    hour: 'numeric', minute: '2-digit', second: '2-digit', timeZoneName: 'short',
  }).format(date);
}

export function intentCount(locale: Locale, count: number): string {
  const number = new Intl.NumberFormat(locale).format(count);
  return locale === 'zh-CN' ? `${number} 项变更意图` : `${number} ${count === 1 ? 'intent' : 'intents'}`;
}
