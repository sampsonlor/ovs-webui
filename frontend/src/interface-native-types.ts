import type { Interface } from '../../clients/typescript/public-v1.generated';
import { field } from './interface-observation.ts';
import { label as localize, type Locale } from './preferences.ts';

export function nativeTypeContext(item: Interface, locale: Locale = 'en-US'): {
  label: string;
  detail: string;
  patch: boolean;
} {
  const t = (en: string, zh: string) => localize(locale, en, zh);
  const f = field(item, 'type');
  if (f?.availability === 'withheld')
    return {
      label: t('Withheld', '已隐藏'),
      detail: t('Configuration read permission is required for native type and configured associations.',
        '查看原生类型和已配置的关联需要配置读取权限。'),
      patch: false,
    };
  if (f?.availability !== 'known' || typeof f.value !== 'string')
    return {
      label: t('Unknown', '未知'),
      detail: t('The provider has no readable native type observation.', '提供程序没有可读的原生类型观测。'),
      patch: false,
    };
  const type = f.value;
  let label: string;
  let detail: string;
  if (type === '' || type === 'system') {
    label = type === '' ? t('System (native default)', '系统设备（原生默认值）') : t('System', '系统设备');
    detail = t('Uses the system device type. A physical NIC or hardware role requires independent device evidence.',
      '使用系统设备类型。物理网卡和硬件角色需要独立设备证据。');
  } else if (type === 'internal') {
    label = t('Internal', '内部设备');
    detail = t('An OVS internal device. Host association and observed MTU have their own evidence.',
      'OVS 内部设备。主机关联和观测 MTU 各有独立证据。');
  } else if (type === 'patch') {
    label = t('Patch', 'Patch 接口');
    detail = t('Connects configured Interface peers. Reciprocal configuration does not prove packet forwarding.',
      '连接已配置的对端接口。实际转发需要独立验证。');
  } else if (
    [
      'vxlan',
      'geneve',
      'gre',
      'ip6gre',
      'erspan',
      'ip6erspan',
      'gtpu',
      'srv6',
    ].includes(type)
  ) {
    label = t(`Tunnel · ${type}`, `隧道 · ${type}`);
    detail = t('A configured tunnel type. The reported safe options do not prove an operational remote endpoint.',
      '已配置隧道类型。远端是否可用需要运行态证据。');
    const options = field(item, 'options');
    if (
      options?.availability === 'known' &&
      options.value &&
      typeof options.value === 'object' &&
      !Array.isArray(options.value) &&
      ['remote_ip', 'local_ip', 'key'].some(
        (key) => (options.value as Record<string, unknown>)[key] === 'flow',
      )
    ) {
      detail += t(' Reported flow-valued options depend on OpenFlow actions; no fixed peer is inferred.',
        '由流表决定的选项取决于 OpenFlow 动作，对端可能随流量变化。');
    }
  } else if (['dpdk', 'dpdkvhostuser', 'dpdkvhostuserclient'].includes(type)) {
    label = `DPDK · ${type}`;
    detail = t('A configured DPDK type. It grants no hardware association, runtime readiness or tuning authority. Review independent reported device evidence.',
      '已配置 DPDK 类型。请查阅独立设备证据以核对硬件关联、运行就绪情况及调优权限。');
  } else if (type === 'dummy') {
    label = t('Dummy', 'Dummy 设备');
    detail = t('The native dummy device type is reported. It is not evidence of a physical NIC.',
      '报告了原生 Dummy 设备类型，物理网卡需要独立设备证据。');
  } else {
    label = t(`Unrecognized native type · ${type}`, `未识别的原生类型 · ${type}`);
    detail = t('The original native type is preserved. No default type, device role or supported mutation is inferred.',
      '保留提供程序报告的原生类型。默认类型、设备角色及可支持的变更尚未证实。');
  }
  if (f.source?.freshness !== 'fresh' || f.source?.confidence !== 'proven') {
    return {
      label: t(`Last observed: ${label}`, `上次观测：${label}`),
      detail: t(`This type observation is not current. ${detail}`, `此类型的观测已过期。${detail}`),
      patch: type === 'patch',
    };
  }
  return { label, detail, patch: type === 'patch' };
}

const peerReasons: Record<string, readonly [string, string]> = {
  CONFIGURATION_WITHHELD: ['Configured peer information is withheld.', '已隐藏配置的对端信息。'],
  PATCH_RECIPROCAL_CONFIGURATION: ['Reciprocal configuration observed. This does not prove packet forwarding.', '观测到双方互相配置为对端，实际转发仍需验证。'],
  PATCH_OBSERVATION_STALE: ['The association is not current. Refresh after the provider recovers.', '关联已过期，请在提供程序恢复后刷新。'],
  PATCH_SCHEMA_UNSUPPORTED: ['The discovered schema does not support this association interpretation.', '当前 schema 不支持解释此关联。'],
  NOT_PATCH_INTERFACE: ['This is not a configured patch Interface.', '此接口未配置为 Patch。'],
  PATCH_TYPE_UNKNOWN: ['The native type is unknown.', '原生类型未知。'],
  PATCH_OPTIONS_UNKNOWN: ['The native peer options are unknown.', '原生对端选项未知。'],
  PATCH_PEER_UNSPECIFIED: ['No readable peer name was reported.', '未报告可读取的对端名称。'],
  PATCH_IDENTITY_UNKNOWN: ['The current native name is unknown.', '当前原生名称未知。'],
  PATCH_PEER_SELF: ['The configured peer points to this same Interface.', '配置的对端指向此接口本身。'],
  PATCH_PEER_AMBIGUOUS: ['More than one observed Interface has the configured peer name.', '多个观测接口匹配配置的对端名称。'],
  PATCH_PEER_NOT_FOUND: ['The configured peer is absent from this inventory snapshot.', '此清单快照中没有配置的对端。'],
  PATCH_PEER_TYPE_MISMATCH: ['The named peer is not a configured patch Interface.', '该对端未配置为 Patch 接口。'],
  PATCH_PEER_NOT_RECIPROCAL: ['The named peer does not point back to this Interface.', '对端配置未指回此接口。'],
  PATCH_PEER_RELATION_UNKNOWN: ['The peer has no unique Port and Bridge relationship.', '对端关联的端口或网桥未能唯一确定。'],
  PATCH_DATAPATH_UNKNOWN: ['The Bridge datapath types are unknown.', '网桥数据路径类型未知。'],
  PATCH_DATAPATH_MISMATCH: ['The peers belong to different Bridge datapath types.', '两个对端所属网桥的数据路径类型不同。'],
  PATCH_PEER_IDENTITY_UNAVAILABLE: ['The peer identity is unavailable. No substitute object is selected.', '对端标识不可用，关联保持未确认。'],
};

export function patchPeerReason(item: Interface, locale: Locale = 'en-US'): string {
  const reason = item.patch_peer?.reason;
  return reason && Object.hasOwn(peerReasons, reason)
    ? localize(locale, ...peerReasons[reason])
    : localize(locale, 'The configured peer association is unknown.', '已配置的对端关联未知。');
}

export function currentPatchPeer(item: Interface): boolean {
  const p = item.patch_peer;
  return (
    field(item, 'type')?.availability === 'known' &&
    field(item, 'type')?.value === 'patch' &&
    field(item, 'type')?.source?.freshness === 'fresh' &&
    field(item, 'type')?.source?.confidence === 'proven' &&
    p?.availability === 'known' &&
    p.reason === 'PATCH_RECIPROCAL_CONFIGURATION' &&
    p.source?.freshness === 'fresh' &&
    p.source?.confidence === 'proven' &&
    p.peer_ref?.kind === 'interface' &&
    p.peer_port_ref?.kind === 'port' &&
    p.peer_bridge_ref?.kind === 'bridge'
  );
}
