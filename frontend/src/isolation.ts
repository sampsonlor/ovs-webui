import { label, type Locale } from './preferences';

export function isolationMessage(code: string | null | undefined, locale: Locale = 'en-US'): string {
  const messages: Record<string, [string, string]> = {
    PROTECTED_PORT_NATIVE_SEMANTICS_REVIEW_REQUIRED: [
      'Protected ports cannot communicate with other protected ports on this Bridge. Review management connectivity before applying.',
      '同一网桥中的受保护端口不能相互通信。请在应用前检查管理连通性。',
    ],
    SAFE_APPLY_REQUIRED: [
      'This change requires Safe Apply, management reachability and explicit confirmation.',
      '此变更需要安全应用、管理连通性和明确确认。',
    ],
    CAPABILITY_DENIED: [
      'Your current permissions allow review but do not allow isolation changes.',
      '当前权限允许查看隔离配置，变更需要额外授权。',
    ],
    ISOLATION_AUTHORITY_REQUIRED: [
      'This Port needs independent local authorization before an isolation change is available.',
      '变更此端口的隔离配置需要单独的本地授权。',
    ],
    ISOLATION_SCHEMA_UNSUPPORTED: [
      'This native OVS schema does not provide a supported protected Port field.',
      '当前原生 OVS 架构不支持受保护端口字段。',
    ],
    ISOLATION_OBSERVATION_STALE: [
      'The native observation is stale. Wait for fresh data before preparing a change.',
      '原生观测已过期。请等待最新数据后再准备变更。',
    ],
    ISOLATION_SYSTEM_BRIDGE_REQUIRED: [
      'Isolation changes require a supported system Bridge.',
      '变更隔离配置需要受支持的 system 网桥。',
    ],
    ISOLATION_LOCAL_PORT_UNSUPPORTED: [
      'Changing isolation on the Bridge local Port is not supported.',
      '当前无法变更网桥本地端口的隔离配置。',
    ],
    ISOLATION_BRIDGE_COMBINATION_UNQUALIFIED: [
      'Isolation with spanning tree or multicast snooping has not been qualified on this Bridge.',
      '此网桥中的隔离与生成树或组播侦听组合尚未通过变更验证。',
    ],
    ISOLATION_FOREIGN_DOMAIN_UNQUALIFIED: [
      'Review the Bridge controller, Mirror, QoS and exporter dependencies. This combination has not been qualified.',
      '请审阅网桥的控制器、镜像、QoS 和导出器依赖。此组合尚未通过验证。',
    ],
    ISOLATION_MIRROR_RELATION_UNQUALIFIED: [
      'An existing Mirror relationship prevents a qualified isolation change.',
      '现有镜像关系超出了可验证的隔离变更范围。',
    ],
    ISOLATION_OFFLOAD_UNQUALIFIED: [
      'Isolation changes with hardware offload have not been qualified.',
      '与硬件卸载组合的隔离变更尚未通过验证。',
    ],
    ISOLATION_PORT_COMBINATION_UNQUALIFIED: [
      'Isolation changes with Bond, LACP or QoS dependencies have not been qualified.',
      '涉及 Bond、LACP 或 QoS 依赖的隔离变更尚未通过验证。',
    ],
    ISOLATION_VLAN_COMBINATION_UNQUALIFIED: [
      'This VLAN configuration is outside the qualified isolation scope.',
      '此 VLAN 配置超出已验证的隔离范围。',
    ],
    ISOLATION_INTERFACE_COMBINATION_UNQUALIFIED: [
      'This Interface type or association is outside the qualified isolation scope.',
      '此接口类型或关联超出已验证的隔离范围。',
    ],
    FIELD_CONFLICT: [
      'Live isolation changed after this draft was captured. Discard this intent and review the current Port.',
      '记录草稿后运行中的隔离配置已变更。请丢弃此意图并查看当前端口。',
    ],
    ISOLATION_DEPENDENCY_CHANGED: [
      'Connected objects or configuration changed. Discard this intent and review the current Port and Bridge.',
      '关联对象或配置已变更。请丢弃此意图并查看当前端口和网桥。',
    ],
    AUTHORITY_POLICY_CHANGED: [
      'Isolation authorization changed. Discard this intent and review current permissions and local ownership.',
      '隔离授权已变更。请丢弃此意图并检查当前权限和本地归属。',
    ],
    OBJECT_BINDING_CHANGED: [
      'The captured Port identity is no longer current. Review the current Port before preparing a new change.',
      '记录的端口标识已失效。请查看当前端口后准备新变更。',
    ],
    GENERATION_RECONCILIATION_REQUIRED: [
      'The OVS instance changed. Review current identities before preparing a new change.',
      'OVS 实例已变更。请核对当前标识后准备新变更。',
    ],
    NATIVE_CONFIGURATION_UNKNOWN: [
      'Fresh, complete native configuration is required before preparing a reversible change.',
      '准备可回滚的变更需要最新且完整的原生配置。',
    ],
  };
  const message = code && Object.hasOwn(messages, code) ? messages[code] : undefined;
  return message ? label(locale, ...message) : label(locale,
    'Review fresh Port and Bridge details, current permissions and supported dependencies before preparing a change.',
    '准备变更前，请查看最新的端口和网桥详情、当前权限及受支持的依赖。',
  );
}
