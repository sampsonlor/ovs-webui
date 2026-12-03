import type {
  Interface,
  InventoryField,
} from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

export const interfaceFields = [
  ['type', 'Native type', '原生类型'],
  ['ofport', 'OpenFlow port', 'OpenFlow 端口'],
  ['admin_state', 'OVS admin state', 'OVS 管理状态'],
  ['link_state', 'OVS link state', 'OVS 链路状态'],
  ['mtu', 'Observed MTU', '观测 MTU'],
  ['mtu_request', 'Requested MTU', '请求的 MTU'],
  ['ifindex', 'Interface index', '接口索引'],
  ['link_speed', 'Link speed (bit/s)', '链路速率（bit/s）'],
  ['duplex', 'Duplex', '双工模式'],
  ['error', 'Provider error', '提供程序错误'],
] as const;

export function field(
  resource: Interface,
  name: string,
): InventoryField | undefined {
  return resource.fields?.[name];
}
export function availability(resource: Interface, name: string): string {
  return field(resource, name)?.availability ?? 'unavailable';
}
export function observation(resource: Interface, name: string, locale: Locale = 'en-US'): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  const value = field(resource, name);
  if (!value) return t('Unavailable', '不可用');
  if (value.availability === 'withheld') return t('Withheld', '已隐藏');
  if (value.availability !== 'known') return t('Unknown', '未知');
  const native = Array.isArray(value.value) ? value.value : [value.value];
  if (native.length === 0 || native[0] === null || native[0] === undefined) {
    return (
      (
        {
          mtu_request: t('Not requested (native default)', '未请求（原生默认值）'),
          ofport: t('Not assigned', '未分配'),
          error: t('No provider error reported', '提供程序未报告错误'),
        } as Record<string, string>
      )[name] ?? t('Not reported', '未报告')
    );
  }
  if (native.length !== 1) return t('Unknown native shape', '原生数据格式未知');
  if (name === 'type' && native[0] === '') return t('system (native default)', 'system（原生默认值）');
  if (name === 'ofport' && String(native[0]) === '-1')
    return t('-1 · allocation failed', '-1 · 分配失败');
  if (name === 'error') return t('Provider reported an error', '提供程序报告错误');
  if (!['string', 'number', 'boolean'].includes(typeof native[0]))
    return t('Unknown native shape', '原生数据格式未知');
  return String(native[0]);
}
export function deviceObservation(resource: Interface, key: string, locale: Locale = 'en-US'): string {
  const value = field(resource, 'status');
  if (!value || value.availability !== 'known')
    return observation(resource, 'status', locale);
  if (
    !value.value ||
    typeof value.value !== 'object' ||
    Array.isArray(value.value)
  )
    return label(locale, 'Unknown', '未知');
  const native = (value.value as Record<string, unknown>)[key];
  return typeof native === 'string' ? native : label(locale, 'Not reported', '未报告');
}
export function pciAssociation(resource: Interface, locale: Locale = 'en-US'): string {
  const bus = deviceObservation(resource, 'bus_info');
  // A native bus string is the sole evidence. Names/type do not prove a PCI device.
  if (/^(?:pci:)?[0-9a-f]{4}:[0-9a-f]{2}:[0-9a-f]{2}\.[0-7]$/i.test(bus)) return bus;
  if (bus === 'Unavailable') return label(locale, bus, '不可用');
  if (bus === 'Unknown') return label(locale, bus, '未知');
  if (bus === 'Withheld') return label(locale, bus, '已隐藏');
  return label(locale, 'Not proven', '未证实');
}

const linuxReasons: Record<string, readonly [string, string]> = {
  OVS_ASSOCIATION_STALE: ['The OVS association is stale. Refresh after the provider recovers.', 'OVS 关联已过期，请在提供程序恢复后刷新。'],
  OVS_DEVICE_BINDING_UNPROVEN: ['This Interface has no proven Linux device association. Userspace and tunnel devices may have no kernel link.', '此接口的 Linux 设备关联尚未证实。用户态或隧道设备可能没有内核链路。'],
  OVS_DEVICE_BINDING_CHANGED: ['The device association changed during refresh. Refresh to review the current Interface.', '设备关联在刷新时发生变化，请重新查看当前接口。'],
  LINUX_IFINDEX_MISMATCH: ['Linux and OVS report different device identities. Host values are unavailable until they agree.', 'Linux 和 OVS 报告的设备标识不一致。主机数据将在标识一致后恢复。'],
  LINUX_DEVICE_CHANGED: ['The Linux device changed during refresh. Refresh to review its current identity.', 'Linux 设备在刷新时发生变化，请重新查看设备标识。'],
  LINUX_DEVICE_NOT_FOUND: ['The associated Linux device is not present.', '当前没有找到关联的 Linux 设备。'],
  LINUX_OBSERVATION_PENDING: ['Waiting for a shared Linux sample for this Interface.', '正在等待此接口的共享 Linux 样本。'],
  LINUX_PROVIDER_BUSY: ['The shared Linux sampler is busy. Check again after the next collection.', '共享 Linux 采样器繁忙，请在下次采集后查看。'],
  LINUX_OBSERVATION_TIMEOUT: ['The Linux sample did not finish in time. Check again after the next collection.', 'Linux 采样未在时限内完成，请在下次采集后查看。'],
  LINUX_OBSERVATION_EXPIRED: ['The shared Linux sample has expired. Refresh to check for a newer sample.', '共享 Linux 样本已过期，请刷新以查看新样本。'],
};

export function linuxReason(resource: Interface, locale: Locale = 'en-US'): string {
  const code = resource.linux_device?.reason;
  return code && Object.hasOwn(linuxReasons, code)
    ? label(locale, ...linuxReasons[code])
    : label(locale, 'Linux device observations are unavailable.', 'Linux 设备观测不可用。');
}

export function linuxObservation(resource: Interface, key: string, locale: Locale = 'en-US'): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  const device = resource.linux_device;
  if (!device || device.availability !== 'known') return t('Unavailable', '不可用');
  if (
    device.source.freshness !== 'fresh' ||
    device.source.confidence !== 'proven'
  )
    return t('Unknown', '未知');
  const f = device.fields[key];
  if (!f || f.availability === 'unavailable') return t('Unavailable', '不可用');
  if (f.availability !== 'known') return t('Unknown', '未知');
  if (key === 'carrier')
    return typeof f.value === 'boolean'
      ? f.value
        ? t('Up (1)', '已连接（1）')
        : t('Down (0)', '已断开（0）')
      : t('Unknown', '未知');
  if (key === 'operstate' && f.value === 'unknown') return t('unknown (reported)', '未知（设备报告）');
  if (typeof f.value === 'number' && Number.isSafeInteger(f.value)) {
    if (key === 'speed_mbps') return `${f.value} Mbit/s`;
    if (key === 'mtu') return t(`${f.value} bytes`, `${f.value} 字节`);
    return String(f.value);
  }
  return typeof f.value === 'string' ? f.value : t('Unknown', '未知');
}
