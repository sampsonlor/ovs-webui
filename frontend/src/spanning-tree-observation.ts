import type { InventoryField } from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences';

const protocol: Record<string, string> = {
  disabled: '已禁用',
  stp: 'STP',
  rstp: 'RSTP',
  "invalid-both-enabled": 'STP 和 RSTP 同时启用',
  unknown: '未知',
};

const availability: Record<string, string> = {
  known: '已知',
  invalid: '无效',
  withheld: '未获授权',
  unsupported: '不支持',
  unknown: '未知',
  unset: '使用原生默认值',
};

const ownership: Record<string, string> = {
  "externally-controlled": '外部控制',
  withheld: '未获授权',
  unknown: '未知',
};

const participation: Record<string, string> = {
  "excluded-bond": '排除 Bond 端口',
  "excluded-internal": '排除内部端口',
  "enabled-by-default": '默认启用',
  "enabled-explicitly": '显式启用',
  "disabled-on-port": '已在此端口禁用',
};

const runtime: Record<string, string> = {
  blocking: '阻塞',
  disabled: '已禁用',
  forwarding: '转发',
  learning: '学习',
  listening: '侦听',
  alternate: '替代',
  designated: '指定',
  root: '根',
  discarding: '丢弃',
  backup: '备用',
};

const reasons: Record<string, string> = {
  PORT_PARTICIPATION_UNVERIFIED: '无法验证端口参与状态。',
  CONFIGURATION_WITHHELD: '当前权限无法查看配置。',
  SPANNING_TREE_OBSERVATION_STALE: '生成树观测已过期。',
  NATIVE_BOND_EXCLUDED: '原生生成树排除 Bond 端口。',
  NATIVE_INTERNAL_EXCLUDED: '原生生成树排除内部端口。',
  INTERFACE_TYPE_UNVERIFIED: '无法验证接口类型。',
  MIRROR_OUTPUT_NOT_OBSERVED: '未观测到镜像输出关系。',
  NATIVE_DEFAULT: '使用原生默认值。',
  NATIVE_VALUE_INVALID: '原生值无效。',
  NATIVE_VALUE_UNAVAILABLE: '原生值不可用。',
  SCHEMA_COLUMN_UNAVAILABLE: '当前架构列不可用。',
  SCHEMA_TYPE_UNSUPPORTED: '当前架构列类型不受支持。',
  SPANNING_TREE_SCHEMA_UNSUPPORTED: '当前原生架构不支持此配置。',
  SPANNING_TREE_WRITE_GATE_PENDING: '生成树写入尚未通过准入。',
};

const fields: Record<string, string> = {
  stp_enable: '启用 STP',
  rstp_enable: '启用 RSTP',
  "stp-system-id": 'STP 系统 ID',
  "stp-priority": 'STP 优先级',
  "stp-hello-time": 'STP Hello 间隔',
  "stp-max-age": 'STP 最大老化时间',
  "stp-forward-delay": 'STP 转发延迟',
  "rstp-address": 'RSTP 地址',
  "rstp-priority": 'RSTP 优先级',
  "rstp-ageing-time": 'RSTP 老化时间',
  "rstp-force-protocol-version": 'RSTP 强制协议版本',
  "rstp-max-age": 'RSTP 最大老化时间',
  "rstp-forward-delay": 'RSTP 转发延迟',
  "rstp-transmit-hold-count": 'RSTP 发送保持计数',
  "stp-enable": '启用端口 STP',
  "stp-port-num": 'STP 端口编号',
  "stp-port-priority": 'STP 端口优先级',
  "stp-path-cost": 'STP 路径开销',
  "rstp-enable": '启用端口 RSTP',
  "rstp-port-num": 'RSTP 端口编号',
  "rstp-port-priority": 'RSTP 端口优先级',
  "rstp-path-cost": 'RSTP 路径开销',
  "rstp-port-admin-edge": 'RSTP 管理边缘端口',
  "rstp-port-auto-edge": 'RSTP 自动边缘端口',
  "rstp-port-mcheck": 'RSTP 协议迁移检查',
  stp_bridge_id: 'STP 网桥 ID',
  stp_designated_root: 'STP 指定根',
  stp_root_path_cost: 'STP 根路径开销',
  rstp_bridge_id: 'RSTP 网桥 ID',
  rstp_root_id: 'RSTP 根 ID',
  rstp_root_path_cost: 'RSTP 根路径开销',
  rstp_designated_id: 'RSTP 指定网桥 ID',
  rstp_designated_port_id: 'RSTP 指定端口 ID',
  rstp_bridge_port_id: 'RSTP 网桥端口 ID',
  stp_port_id: 'STP 端口 ID',
  stp_state: 'STP 端口状态',
  stp_sec_in_state: 'STP 状态持续时间（秒）',
  stp_role: 'STP 端口角色',
  rstp_port_id: 'RSTP 端口 ID',
  rstp_port_role: 'RSTP 端口角色',
  rstp_port_state: 'RSTP 端口状态',
  rstp_designated_bridge_id: 'RSTP 指定网桥 ID',
  rstp_designated_path_cost: 'RSTP 指定路径开销',
};

function translated(locale: Locale, entries: Record<string, string>, key: string, fallback = key): string {
  return locale === 'zh-CN' && Object.hasOwn(entries, key) ? entries[key] : fallback;
}

export function treeProtocol(locale: Locale, value: string): string {
  return translated(locale, protocol, value, Object.hasOwn(protocol, value) ? value : label(locale, 'unknown', '未知'));
}

export function treeAvailability(locale: Locale, value: string): string {
  return translated(locale, availability, value, Object.hasOwn(availability, value) ? value : label(locale, 'unknown', '未知'));
}

export function treeOwnership(locale: Locale, value: string): string {
  return translated(locale, ownership, value, Object.hasOwn(ownership, value) ? value : label(locale, 'unknown', '未知'));
}

export function treeParticipation(locale: Locale, field: InventoryField): string {
  if (field.availability !== 'known') return treeAvailability(locale, field.availability);
  const value = field.value;
  if (typeof value !== 'string' || !Object.hasOwn(participation, value)) return label(locale, 'unknown', '未知');
  return translated(locale, participation, value, value.replaceAll('-', ' '));
}

export function treeObservationReason(locale: Locale, reason: string | undefined): string {
  return reason ? translated(locale, reasons, reason) : '';
}

export function treeFieldName(locale: Locale, name: string): string {
  return translated(locale, fields, name, name.replaceAll('_', ' ').replaceAll('-', ' '));
}

const stateFields = new Set(['stp_state', 'stp_role', 'rstp_port_state', 'rstp_port_role']);

export function treeNativeValue(field: InventoryField): string | undefined {
  if (field.availability !== 'known') return undefined;
  return typeof field.value === 'string' || typeof field.value === 'boolean' ? String(field.value) : undefined;
}

export function treeFieldValue(locale: Locale, name: string, field: InventoryField): string {
  switch (field.availability) {
    case 'unset': return label(locale, 'Native default (unset)', '原生默认值（未设置）');
    case 'withheld': return label(locale, 'Withheld', '未获授权');
    case 'unsupported': return label(locale, 'Unsupported', '不支持');
    case 'known': {
      const value = field.value;
      if (typeof value === 'boolean') return value ? label(locale, 'true', '是') : label(locale, 'false', '否');
      if (typeof value !== 'string') return label(locale, 'Unknown', '未知');
      if (!stateFields.has(name)) return value;
      const key = value.toLowerCase();
      if (!Object.hasOwn(runtime, key)) return label(locale, 'Unknown', '未知');
      return translated(locale, runtime, key, value);
    }
    default: return label(locale, 'Unknown', '未知');
  }
}
