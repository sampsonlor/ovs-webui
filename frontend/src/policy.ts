import type {
  Candidate,
  Interface,
  NativeVlan,
  Port,
  Session,
  Transaction,
  Validation,
} from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

export const standardModes = [
  'access',
  'trunk',
  'native-tagged',
  'native-untagged',
] as const;
export const vlanModes = [...standardModes, 'dot1q-tunnel'] as const;
export function has(session: Session | null, capability: string): boolean {
  return !!session?.effective_capabilities.includes(capability);
}
export function mtuNumber(value: unknown): number | null {
  if (
    !Array.isArray(value) ||
    value.length !== 1 ||
    typeof value[0] !== 'string' ||
    !/^[0-9]+$/.test(value[0])
  )
    return null;
  const n = Number(value[0]);
  return Number.isSafeInteger(n) && n >= 576 && n <= 65535 ? n : null;
}
export function mtuEditReason(
  item: Interface,
  session: Session | null,
  desktop: boolean,
  locale: Locale = 'en-US',
): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  if (!desktop) return t('Use a desktop to prepare a configuration change.', '请使用桌面端准备配置变更。');
  if (
    !has(session, 'workspace.write') ||
    !has(session, 'ovs.interface.mtu.write')
  )
    return t('Current permissions do not allow Interface MTU changes.', '当前权限不允许更改接口 MTU。');
  if (
    item.source.freshness !== 'fresh' ||
    item.fields?.mtu_request?.availability !== 'known'
  )
    return t('MTU configuration is stale, unavailable or withheld.', 'MTU 配置已过期、不可用或已隐藏。');
  if (
    Array.isArray(item.fields?.mtu_request?.value) &&
    item.fields.mtu_request.value.length === 0 &&
    Number.isSafeInteger(item.mtu_default) &&
    (item.fields?.mtu?.availability !== 'known' ||
      mtuNumber(item.fields?.mtu?.value) !== item.mtu_default)
  )
    return t('Automatic MTU is not proven by the current device observation. Review the actual value and Bridge devices.',
      '当前设备观测尚未证实自动 MTU。请检查实际值和网桥设备。');
  if (
    item.mtu_editable !== true ||
    !item.allowed_operations?.includes('interface.mtu.set') ||
    item.fields?.mtu_request?.editable !== true ||
    (mtuNumber(item.fields?.mtu_request?.value) === null &&
      !(
        Array.isArray(item.fields?.mtu_request?.value) &&
        item.fields.mtu_request.value.length === 0 &&
        typeof item.mtu_default === 'number' &&
        Number.isSafeInteger(item.mtu_default) &&
        item.mtu_default >= 576 &&
        item.mtu_default <= 65535
      ))
  )
    return t('MTU editing requires an explicitly authorized standalone internal Interface with a valid request or proven automatic MTU. Local interfaces, Bond members, other types and unproven defaults are read-only.',
      '编辑 MTU 需要明确授权的独立内部接口，并且请求值有效或自动 MTU 已证实。本地接口、Bond 成员、其他类型和未证实的默认值仅供查看。');
  return '';
}
export function vlanText(v: NativeVlan | null, locale: Locale = 'en-US'): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  if (!v) return t('Unknown / withheld', '未知或已隐藏');
  if (v.vlan_mode === 'dot1q-tunnel') {
    const customers = v.cvlans.length ? v.cvlans.join(', ') : t('all customer VLANs (empty set)', '全部客户 VLAN（空集合）');
    return t(`QinQ · service VLAN ${v.tag ?? '—'} · customer VLANs ${customers}`,
      `QinQ · 服务 VLAN ${v.tag ?? '—'} · 客户 VLAN ${customers}`);
  }
  const mode = v.vlan_mode ?? t('Native default', '原生默认值');
  const trunks = v.trunks.length ? v.trunks.join(', ') : t('all VLANs (empty set)', '全部 VLAN（空集合）');
  const summary = t(`${mode} · tag ${v.tag ?? '—'} · trunks ${trunks}`,
    `${mode} · VLAN 标签 ${v.tag ?? '—'} · Trunk ${trunks}`);
  return v.cvlans.length ? `${summary} · CVLANs ${v.cvlans.join(', ')}` : summary;
}
export function policingNumber(value: unknown): number | null {
  if (typeof value !== 'string' || !/^(0|[1-9][0-9]*)$/.test(value))
    return null;
  const n = Number(value);
  return Number.isSafeInteger(n) && n >= 0 && n <= 1000000 ? n : null;
}
export function policingEditReason(
  item: Interface,
  session: Session | null,
  desktop: boolean,
  locale: Locale = 'en-US',
): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  if (!desktop) return t('Use a desktop to prepare a configuration change.', '请使用桌面端准备配置变更。');
  if (
    !has(session, 'workspace.write') ||
    !has(session, 'ovs.interface.policing.write')
  )
    return t('Current permissions do not allow Interface policing changes.', '当前权限不允许更改接口限速配置。');
  const names = [
    'ingress_policing_rate',
    'ingress_policing_burst',
    'ingress_policing_kpkts_rate',
    'ingress_policing_kpkts_burst',
  ];
  if (
    item.source.freshness !== 'fresh' ||
    names.some((name) => item.fields?.[name]?.availability !== 'known')
  )
    return t('Policing configuration is stale, unavailable or withheld.', '限速配置已过期、不可用或已隐藏。');
  const values = names.map((name) =>
    policingNumber(item.fields?.[name]?.value),
  );
  if (
    item.policing_editable !== true ||
    item.policing_ownership !== 'local-exclusive' ||
    !item.allowed_operations?.includes('interface.policing.set') ||
    ['ingress_policing_rate', 'ingress_policing_kpkts_rate'].some(
      (name) => item.fields?.[name]?.editable !== true,
    ) ||
    values.some((n) => n === null) ||
    values[1] !== 0 ||
    values[3] !== 0 ||
    values[2]! > 1000 ||
    (values[0] !== 0 && values[2] !== 0)
  )
    return t('Editing requires exclusive ingress management on a standalone internal Interface with native default bursts. Other types, custom bursts, offload and external control remain read-only.',
      '编辑需要对独立内部接口的入站限速拥有独占管理权，并使用原生默认突发量。其他类型、自定义突发量、卸载和外部控制仅供查看。');
  if (item.linux_ingress_policing?.availability !== 'known')
    return t('Linux ingress observation is unavailable or partial. Refresh and review before preparing a change.',
      'Linux 入站观测不可用或不完整。请先刷新并审阅，再准备变更。');
  return '';
}
export function editReason(
  p: Port,
  session: Session | null,
  desktop: boolean,
  locale: Locale = 'en-US',
): string {
  const t = (en: string, zh: string) => label(locale, en, zh);
  if (!desktop) return t('Use a desktop to prepare a configuration change.', '请使用桌面端准备配置变更。');
  if (!has(session, 'workspace.write') || !has(session, 'ovs.port.vlan.write'))
    return t('Current permissions do not allow VLAN changes.', '当前权限不允许更改 VLAN。');
  if (p.vlan.source.freshness !== 'fresh' || p.vlan.availability !== 'known')
    return t('VLAN observation is stale, unavailable or withheld.', 'VLAN 观测已过期、不可用或已隐藏。');
  if (!p.allowed_operations.includes('port.vlan.set')) {
    const authority = typeof p.vlan_ownership === 'string' ? p.vlan_ownership : t('unknown', '未知');
    return t(`VLAN authority: ${authority}. This field group is read-only.`, `VLAN 管理权为 ${authority}，这些字段仅供查看。`);
  }
  const fields = p.fields as Record<string, { editable?: boolean }> | undefined;
  if (
    !['vlan_mode', 'tag', 'trunks', 'cvlans'].every(
      (f) => fields?.[f]?.editable === true,
    )
  )
    return t('The server has not made every VLAN field editable.', '服务端尚未开放全部 VLAN 字段的编辑权限。');
  const native = p.vlan.native;
  if (
    !native ||
    !vlanModes.some((m) => m === native.vlan_mode) ||
    (native.vlan_mode === 'dot1q-tunnel'
      ? p.qinq_editable !== true ||
        native.tag === null ||
        native.trunks.length > 0
      : native.cvlans.length > 0) ||
    native.cvlans.some((v) => v < 1 || v > 4094) ||
    (native.tag !== null && (native.tag < 1 || native.tag > 4094)) ||
    native.trunks.some((v) => v < 1 || v > 4094)
  ) {
    return t('This native configuration or QinQ context has not passed the supported editing gates.', '当前原生配置或 QinQ 环境尚未满足编辑条件。');
  }
  return '';
}
export function applyReady(
  c: Candidate | null,
  v: Validation | null,
  session: Session | null,
  desktop: boolean,
): boolean {
  return !!(
    desktop &&
    has(session, 'configuration.apply') &&
    c &&
    c.intents.length > 0 &&
    c.intents.every((i) => {
      const capability = (
        {
          'port.vlan.set': 'ovs.port.vlan.write',
          'bond.configure': 'ovs.port.bond.write',
          'port.lacp.set': 'ovs.port.bond.write',
          'bridge.create-isolated': 'ovs.bridge.create',
          'bridge.delete-isolated': 'ovs.bridge.delete',
          'port.create-internal': 'ovs.port.internal.create',
          'port.delete-internal': 'ovs.port.internal.delete',
          'interface.mtu.set': 'ovs.interface.mtu.write',
          'interface.mtu.clear': 'ovs.interface.mtu.write',
          'interface.policing.set': 'ovs.interface.policing.write',
          'bridge.spanning-tree.configure': 'ovs.bridge.spanning-tree.write',
          'port.isolation.set': 'ovs.port.isolation.write',
          'mirror.session.create':'ovs.mirror.write',
          'mirror.session.configure':'ovs.mirror.write',
          'mirror.session.delete':'ovs.mirror.write',
          'qos.configure': 'ovs.qos.write',
          'qos.detach': 'ovs.qos.write',
          'qos.attach': 'ovs.qos.write',
          'qos.create': 'ovs.qos.write',
          'telemetry.exporter.set': 'ovs.telemetry.write',
          'telemetry.exporter.clear': 'ovs.telemetry.write',
          'tunnel.static.create':'ovs.tunnel.static.write',
          'tunnel.static.configure':'ovs.tunnel.static.write',
          'tunnel.static.delete':'ovs.tunnel.static.write',
 'bridge.multicast.configure':'ovs.bridge.multicast.write',
          'port.create': 'ovs.topology.write',
          'bond.create': 'ovs.topology.write',
          'port.delete': 'ovs.topology.write',
          'bridge.delete-tree': 'ovs.topology.write',
          'port.move': 'ovs.topology.write',
          'bond.members.set': 'ovs.topology.write',
          'interface.ofport.set': 'ovs.topology.write',
          'interface.ofport.clear': 'ovs.topology.write',
          'interface.patch.connect': 'ovs.topology.write',
          'interface.patch.disconnect': 'ovs.topology.write',
        } as Record<string, string>
      )[i.operation];
      return !!capability && has(session, capability);
    }) &&
    v &&
    c.state === 'dirty' &&
    !c.consumed_by &&
    c.safe_apply_available &&
    !c.diff_truncated &&
    v.state === 'passed' &&
    v.usable === true &&
    v.execution_ready === true &&
    c.id === v.candidate_id &&
    c.revision === v.candidate_revision
  );
}
const knownSafety = new Set([
  'preparing',
  'awaiting-confirmation',
  'rollback-requested',
  'rolling-back',
  'confirmed',
  'rolled-back',
  'not-committed',
  'recovery-required',
  'rollback-conflict',
]);
export function decisionReady(
  t: Transaction | null,
  session: Session | null,
  action: 'confirm' | 'rollback',
): boolean {
  return !!(
    t &&
    knownSafety.has(t.safe_apply) &&
    t.allowed_actions.includes(action) &&
    has(
      session,
      action === 'confirm' ? 'configuration.confirm' : 'configuration.rollback',
    ) &&
    (action !== 'confirm' ||
      (t.safe_apply === 'awaiting-confirmation' &&
        t.knowledge === 'known' &&
        t.applied_outcome === 'applied' &&
        t.health === 'healthy'))
  );
}
export function remaining(
  t: Transaction,
  receivedAt: number,
  now: number,
): number | null {
  if (!t.confirmation_deadline) return null;
  const seconds =
    (Date.parse(t.confirmation_deadline) -
      Date.parse(t.server_time) -
      Math.max(0, now - receivedAt)) /
    1000;
  return Number.isFinite(seconds) ? Math.max(0, Math.ceil(seconds)) : null;
}
export function vlanNumbers(text: string, locale: Locale = 'en-US'): number[] {
  if (!text.trim()) return [];
  const tokens = text.split(',').map((s) => s.trim());
  if (tokens.some((s) => !/^[0-9]{1,4}$/.test(s)))
    throw new Error(label(locale, 'Use comma-separated VLAN IDs from 1 to 4094.', '请输入以逗号分隔的 VLAN ID，范围为 1–4094。'));
  const values = tokens.map(Number);
  if (
    values.some((n) => n < 1 || n > 4094) ||
    new Set(values).size !== values.length
  )
    throw new Error(label(locale, 'VLAN IDs must be unique and between 1 and 4094.', 'VLAN ID 不可重复，范围为 1–4094。'));
  return values.sort((a, b) => a - b);
}
