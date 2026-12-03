import type {
  Interface,
  LinuxPolicingAction,
} from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

export function policingReady(item: Interface): boolean {
  const value = item.linux_ingress_policing;
  return (
    !!value &&
    ['known', 'partial'].includes(value.availability) &&
    value.source.freshness === 'fresh' &&
    value.source.confidence === 'proven' &&
    value.source.authority === 'linux-netlink-observation'
  );
}

export function policingSummary(item: Interface, locale: Locale = 'en-US'): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  const value = item.linux_ingress_policing;
  if (value?.availability === 'withheld')
    return t('Configuration read permission is required to view installed rules.', '查看已安装规则需要配置读取权限。');
  if (policingReady(item)) {
    if (value!.availability === 'partial')
      return t('Partial coverage. Some ingress rules or actions could not be interpreted; an empty list does not establish absence of policing.',
        '覆盖范围不完整。部分入站规则或动作无法解释，仍可能存在未观测到的限速规则。');
    return value!.actions.length
      ? t('Police actions observed in Linux ingress rules.', 'Linux 入站规则中观测到限速动作。')
      : t('No police action observed in the supported Linux ingress rules. This does not establish that traffic is unrestricted.',
        '在受支持的 Linux 入站规则中没有观测到限速动作。其他机制可能仍在限制流量。');
  }
  switch (value?.reason) {
    case 'OVS_ASSOCIATION_STALE':
      return t('The OVS association is stale. Refresh before relying on kernel observations.', 'OVS 关联已过期，请刷新后再参考内核观测。');
    case 'OVS_DEVICE_BINDING_UNPROVEN':
      return t('No proven Linux device association for this Interface type or native ifindex.', '此接口类型或原生索引的 Linux 设备关联尚未证实。');
    case 'OVS_DEVICE_BINDING_CHANGED':
    case 'LINUX_IFINDEX_MISMATCH':
      return t('The Interface and host device identities no longer match. Previous rule values are not shown.', '接口和主机设备的标识已不一致，旧规则数据已撤回。');
    case 'LINUX_POLICING_ACCESS_DENIED':
      return t('The service could not read Linux ingress rules with its current host permissions.', '当前服务的主机权限无法读取 Linux 入站规则。');
    case 'LINUX_OBSERVATION_TIMEOUT':
    case 'LINUX_PROVIDER_BUSY':
      return t('The bounded Linux observation is temporarily unavailable. Refresh to try again.', 'Linux 观测暂不可用，请刷新重试。');
    case 'LINUX_POLICING_DUMP_UNPROVEN':
      return t('The Linux rule read was incomplete or unsupported. No absence or enforcement claim can be made.',
        'Linux 规则读取不完整或不受支持，规则是否存在及生效仍未知。');
    default:
      return t('Linux ingress policing observations are unavailable.', 'Linux 入站限速观测不可用。');
  }
}

export function policingRate(
  action: LinuxPolicingAction,
  field: 'bytes_per_second' | 'packets_per_second',
  locale: Locale = 'en-US',
): string {
  const value = action[field];
  if (value === null) return label(locale, 'Not reported', '未报告');
  if (
    typeof value !== 'string' ||
    !/^(0|[1-9][0-9]{0,19})$/.test(value) ||
    BigInt(value) > BigInt('18446744073709551615')
  )
    return label(locale, 'Unknown', '未知');
  const unit = field === 'bytes_per_second' ? label(locale, 'bytes/s', '字节/秒') : label(locale, 'packets/s', '包/秒');
  return `${value} ${unit}`;
}
