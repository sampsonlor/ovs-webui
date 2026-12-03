import type { TelemetryExporterClearIntent } from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

export type TelemetryProtocol = TelemetryExporterClearIntent['protocol'];

export const telemetryLabels: Record<TelemetryProtocol, string> = {
  sflow: 'sFlow',
  netflow: 'NetFlow',
  ipfix: 'IPFIX',
};

export const telemetrySettingLabels = {
  sampling: 'Sampling rate',
  polling: 'Polling interval (s)',
  active_timeout: 'Active timeout (s)',
  obs_domain_id: 'Observation domain ID',
  obs_point_id: 'Observation point ID',
};

type SettingKey = keyof typeof telemetrySettingLabels;

export const telemetrySettingLabelsZh: Record<SettingKey, string> = {
  sampling: '采样率',
  polling: '轮询间隔（秒）',
  active_timeout: '活动超时（秒）',
  obs_domain_id: '观测域 ID',
  obs_point_id: '观测点 ID',
};

export function telemetrySettingLabel(key: SettingKey, locale: Locale): string {
  return label(locale, telemetrySettingLabels[key], telemetrySettingLabelsZh[key]);
}
type Setting = { key: SettingKey; min: number; max: number; optional: boolean };

export const telemetrySettings: Record<TelemetryProtocol, Setting[]> = {
  sflow: [
    { key: 'sampling', min: 1, max: 4294967295, optional: true },
    { key: 'polling', min: 0, max: 3600, optional: true },
  ],
  netflow: [{ key: 'active_timeout', min: -1, max: 86400, optional: false }],
  ipfix: [
    { key: 'sampling', min: 1, max: 4294967295, optional: true },
    { key: 'obs_domain_id', min: 0, max: 4294967295, optional: true },
    { key: 'obs_point_id', min: 0, max: 4294967295, optional: true },
  ],
};

export const telemetryDiffLabels: Record<string, string> = {
  'sflow exporter': 'sFlow exporter',
  'netflow exporter': 'NetFlow exporter',
  'ipfix exporter': 'IPFIX exporter',
  ...telemetrySettingLabels,
};

export function isTelemetryOperation(operation?: string) {
  return operation === 'telemetry.exporter.set' || operation === 'telemetry.exporter.clear';
}

const telemetryMessages: Record<string, [string, string]> = {
  TELEMETRY_EXPORTER_SAFE_APPLY: ['Exporter change is eligible for Safe Apply.', '此导出器变更符合安全应用条件。'],
  TELEMETRY_WRITE_AVAILABLE: ['Exporter configuration is available.', '可以配置此导出器。'],
  TELEMETRY_WRITE_AUTHORITY_REQUIRED: ['Exporter changes require a write grant for this Bridge.', '变更导出器需要此网桥的写入权限。'],
  TELEMETRY_WRITE_SCHEMA_UNSUPPORTED: ['The current OVS schema does not support protected changes to this exporter.', '当前 OVS 架构不支持对该导出器执行受保护的变更。'],
  TELEMETRY_REFERENCE_SHARED: ['This exporter is referenced by multiple native objects. It can be reviewed here.', '多个原生对象引用了此导出器。可在此查看其配置。'],
  TELEMETRY_CONFIGURATION_UNKNOWN: ['The current exporter configuration could not be verified.', '无法验证当前导出器配置。'],
  TELEMETRY_BRIDGE_UNSUPPORTED: ['This Bridge is outside the supported exporter configuration scope.', '此网桥不在支持的导出器配置范围内。'],
  TELEMETRY_BRIDGE_DEPENDENCY_CHANGED: ['The Bridge configuration changed. Review the current Bridge and stage the exporter change again.', '网桥配置已变更，请查看当前网桥后重新暂存导出器变更。'],
  TELEMETRY_CONFIGURATION_CHANGED: ['The exporter configuration changed. Review its current values and stage the change again.', '导出器配置已变更，请查看当前值后重新暂存。'],
  TELEMETRY_CONFIGURATION_UNCHANGED: ['Change a collector target or setting to continue.', '请修改一个采集器目标或设置后继续。'],
  TELEMETRY_RESTAGE_REQUIRED: ['Discard the current intent and review the exporter again.', '请丢弃当前意图并重新查看导出器。'],
  INVALID_TELEMETRY_TARGETS: ['Enter 1 to 16 unique numeric unicast IP addresses with UDP ports.', '请输入 1 到 16 个互不重复的单播 IP 地址及其 UDP 端口。'],
  INVALID_TELEMETRY_SETTINGS: ['Review the basic settings for this telemetry protocol.', '请检查此遥测协议的基本设置。'],
  INVALID_TELEMETRY_CLEAR: ['Only a currently configured exporter can be disabled.', '只能禁用当前已配置的导出器。'],
  EXTERNALLY_CONTROLLED: ['This Bridge is managed by an external controller.', '此网桥由外部控制器管理。'],
  CAPABILITY_DENIED: ['Your current session cannot change Bridge exporters.', '当前会话无权变更网桥导出器。'],
  OVS_ASSOCIATION_STALE: ['Refresh telemetry and review the current Bridge identity.', '请刷新遥测并核对当前网桥标识。'],
};

export function telemetryMessage(code: string, fallback = code, locale: Locale = 'en-US'): string {
  const message = Object.hasOwn(telemetryMessages, code) ? telemetryMessages[code] : undefined;
  return message ? label(locale, ...message) : fallback;
}

export function collectorTargetKey(target: string) {
  const match = /^(\[[0-9a-fA-F:.]+\]|\d{1,3}(?:\.\d{1,3}){3}):(\d{1,5})$/.exec(target);
  if (!match) return null;
  const [, address, portText] = match;
  let host = address;
  const port = Number(portText);
  if (port < 1 || port > 65535) return null;
  if (host.startsWith('[')) {
    try {
      const canonical = new URL('http://' + host).hostname;
      if (canonical === '[::]' || /^\[(ff|fe[89ab])/.test(canonical)) return null;
      const mapped = /^\[::ffff:([0-9a-f]+):([0-9a-f]+)\]$/.exec(canonical);
      if (!mapped) return `${canonical}:${port}`;
      const high = parseInt(mapped[1], 16);
      const low = parseInt(mapped[2], 16);
      host = [high >> 8, high & 255, low >> 8, low & 255].join('.');
    } catch {
      return null;
    }
  }
  const parts = host.split('.');
  if (parts.some(part => String(Number(part)) !== part || Number(part) > 255)) return null;
  const first = Number(parts[0]);
  if ((first >= 224 && first < 240) || host.startsWith('169.254.') || host === '0.0.0.0' || host === '255.255.255.255') return null;
  return `${host}:${port}`;
}
