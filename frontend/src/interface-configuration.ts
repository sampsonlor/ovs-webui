import type { Interface } from '../../clients/typescript/public-v1.generated';
import { field } from './interface-observation.ts';
import { label, type Locale } from './preferences.ts';

export const configurationFields = [
  ['ofport_request', 'Requested OpenFlow port', '请求的 OpenFlow 端口'],
  ['ingress_policing_rate', 'Ingress bandwidth limit', '入站带宽上限'],
  ['ingress_policing_burst', 'Ingress bandwidth burst', '入站带宽突发量'],
  ['ingress_policing_kpkts_rate', 'Ingress packet limit', '入站包速率上限'],
  ['ingress_policing_kpkts_burst', 'Ingress packet burst', '入站包突发量'],
] as const;

export function configurationObservation(
  resource: Interface,
  name: string,
  locale: Locale = 'en-US',
): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  const f = field(resource, name);
  if (!f || f.availability === 'unavailable') return t('Unavailable', '不可用');
  if (f.availability === 'withheld') return t('Withheld', '已隐藏');
  if (f.availability === 'unsupported') return t('Unsupported', '不支持');
  if (f.availability !== 'known' || f.source?.confidence !== 'proven')
    return t('Unknown', '未知');
  if (!['fresh', 'stale'].includes(f.source.freshness)) return t('Unknown', '未知');
  let result: string;
  if (name === 'ofport_request') {
    if (!Array.isArray(f.value) || f.value.length > 1)
      return t('Unknown native shape', '原生数据格式未知');
    if (f.value.length === 0)
      result = t('Automatic allocation (native empty request)', '自动分配（原生请求为空）');
    else {
      const value = f.value[0];
      if (
        typeof value !== 'string' ||
        !/^[1-9]\d{0,4}$/.test(value) ||
        BigInt(value) > 65279n
      )
        return t('Unknown native shape', '原生数据格式未知');
      result = value;
    }
  } else {
    const units: Record<string, string> = {
      ingress_policing_rate: 'kbit/s',
      ingress_policing_burst: 'kbit',
      ingress_policing_kpkts_rate: 'kpps',
      ingress_policing_kpkts_burst: 'kpackets',
    };
    if (
      !units[name] ||
      typeof f.value !== 'string' ||
      !/^(?:0|[1-9]\d{0,18})$/.test(f.value) ||
      BigInt(f.value) > 9223372036854775807n
    )
      return t('Unknown native shape', '原生数据格式未知');
    result = `${f.value} ${units[name]}`;
    if (f.value === '0')
      result = name.endsWith('_rate')
        ? t(`Disabled (${result})`, `已停用（${result}）`)
        : t(`Native default (${result})`, `原生默认值（${result}）`);
  }
  return f.source.freshness === 'stale' ? t(`Last observed: ${result}`, `上次观测：${result}`) : result;
}
