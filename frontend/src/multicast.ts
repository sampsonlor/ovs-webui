import { label, type Locale } from './preferences';

export function multicastMessage(code: string | null | undefined, locale: Locale = 'en-US'): string {
  const messages: Record<string, [string, string]> = {
    MULTICAST_OBSERVATION_STALE: [
      'This configuration observation is not current. Wait for a fresh native source before preparing a change.',
      '此配置观测已过期。请等待最新的原生数据后再准备变更。',
    ],
    CONFIGURATION_WITHHELD: [
      'Your current permissions do not allow review of this configuration.',
      '当前权限无法查看此配置。',
    ],
    MULTICAST_GROUP_SOURCE_UNAVAILABLE: [
      'A qualified native group observation source is not configured. Group membership is unavailable.',
      '当前未配置符合要求的原生组观测来源，组成员关系不可用。',
    ],
    MULTICAST_GROUP_OBSERVATION_UNPROVEN: [
      'The native group observation could not be verified. Group membership is unavailable.',
      '无法验证原生组观测，组成员关系不可用。',
    ],
    MULTICAST_SNOOPING_DISABLED: [
      'Snooping is disabled. The native group table is unavailable.',
      '侦听已禁用，原生组表不可用。',
    ],
    MULTICAST_ASSOCIATION_STALE: [
      'The Bridge observation is stale. Current group membership is unavailable.',
      '网桥观测已过期，当前组成员关系不可用。',
    ],
    MULTICAST_ASSOCIATION_CHANGED: [
      'The Bridge or connected Port association changed while reading. Current group membership is unavailable.',
      '读取期间网桥或相连端口的关系发生变化，当前组成员关系不可用。',
    ],
    MULTICAST_PORT_ASSOCIATION_UNPROVEN: [
      'A native group could not be matched to a current Port. Group membership is unavailable.',
      '无法将原生组关联到当前端口，组成员关系不可用。',
    ],
    MULTICAST_NATIVE_FORWARDING_REVIEW_REQUIRED: [
      'Snooping changes multicast forwarding on this Bridge. Review group listeners, router ports and management connectivity before applying.',
      '侦听会改变此网桥的组播转发。请在应用前检查组监听方、路由器端口和管理连通性。',
    ],
    SAFE_APPLY_REQUIRED: [
      'This change requires Safe Apply, management reachability and explicit confirmation.',
      '此变更需要安全应用、管理连通性和明确确认。',
    ],
    CAPABILITY_DENIED: [
      'Your current permissions allow review but do not allow multicast changes.',
      '当前权限允许查看组播配置，变更需要额外授权。',
    ],
    MULTICAST_AUTHORITY_REQUIRED: [
      'This Bridge needs independent local authorization before a multicast change is available.',
      '变更此网桥的组播配置需要单独的本地授权。',
    ],
    MULTICAST_SCHEMA_UNSUPPORTED: [
      'This OVS schema does not provide a supported snooping configuration.',
      '当前 OVS 架构不支持此侦听配置。',
    ],
    MULTICAST_ADVANCED_POLICY_UNQUALIFIED: [
      'Advanced multicast flooding or policy settings are present. This combination remains read-only and its native values are preserved.',
      '检测到高级组播泛洪或策略设置。此组合只供查看，原生值会保留。',
    ],
    MULTICAST_ORIGINAL_UNQUALIFIED: [
      'The captured native settings are outside the qualified range. Review the original values before changing them.',
      '记录的原生设置超出已验证范围，请在变更前审阅原始值。',
    ],
    MULTICAST_BRIDGE_COMBINATION_UNQUALIFIED: [
      'Multicast changes with spanning tree have not been qualified.',
      '组播与生成树的组合尚未通过变更验证。',
    ],
    MULTICAST_ISOLATION_COMBINATION_UNQUALIFIED: [
      'Multicast changes with protected Ports have not been qualified.',
      '组播与受保护端口的组合尚未通过变更验证。',
    ],
    MULTICAST_FOREIGN_DOMAIN_UNQUALIFIED: [
      'Review the controller, Mirror and exporter dependencies. This combination has not been qualified.',
      '请审阅控制器、镜像和导出器依赖。此组合尚未通过验证。',
    ],
    MULTICAST_PORT_COMBINATION_UNQUALIFIED: [
      'Multicast changes with Bond, LACP or QoS dependencies have not been qualified.',
      '涉及 Bond、LACP 或 QoS 依赖的组播变更尚未通过验证。',
    ],
    MULTICAST_DEPENDENCY_CHANGED: [
      'Connected objects or configuration changed. Discard this intent and review the current Bridge.',
      '关联对象或配置已变更。请丢弃此意图并查看当前网桥。',
    ],
    FIELD_CONFLICT: [
      'Live multicast configuration changed after capture. Discard this intent and review the current Bridge.',
      '记录后运行中的组播配置已变更。请丢弃此意图并查看当前网桥。',
    ],
    AUTHORITY_POLICY_CHANGED: [
      'Multicast authorization changed. Review current permissions and local ownership before preparing a new change.',
      '组播授权已变更。请查看当前权限和本地归属后重新准备变更。',
    ],
    GENERATION_RECONCILIATION_REQUIRED: [
      'The OVS instance changed. Review current identities before preparing a new change.',
      'OVS 实例已变更，请核对当前标识后准备新变更。',
    ],
  };
  const message = code && Object.hasOwn(messages, code) ? messages[code] : undefined;
  return message ? label(locale, ...message) : label(locale,
    'Review fresh Bridge and Port details, permissions and supported native dependencies before preparing a change.',
    '准备变更前，请查看最新的网桥和端口详情、权限以及受支持的原生依赖。',
  );
}
