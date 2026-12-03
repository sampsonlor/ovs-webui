import { label, type Locale } from './preferences.ts';

export const mirrorOperations = ['mirror.session.create', 'mirror.session.configure', 'mirror.session.delete'] as const;
export function isMirrorOperation(operation?: string) {
  return typeof operation === 'string' && (mirrorOperations as readonly string[]).includes(operation);
}
export function mirrorMessage(code?: string, locale: Locale = 'en-US') {
  const messages: Record<string, readonly [string, string]> = {
    MIRROR_RUNTIME_UNQUALIFIED: ["Mirror changes require a verified OVS build that safely clears cached mirror actions after deletion.", "更改镜像需要经验证的 OVS 构建，确保删除后可安全清除缓存的镜像操作。"],
    CAPABILITY_DENIED: ["Your current permissions allow review but do not allow Mirror changes.", "当前权限可查看镜像，无法更改镜像配置。"],
    MIRROR_NATIVE_IMAGE_UNKNOWN: ["The complete native Mirror configuration could not be read.", "无法读取完整的原生镜像配置。"],
    MIRROR_CONFIGURATION_UNKNOWN: ["The complete native Mirror configuration could not be read.", "无法读取完整的原生镜像配置。"],
    MIRROR_PORT_BINDING_UNPROVEN: ["A selected or output Port no longer has a current native identity.", "所选端口或输出端口的当前原生标识已无法验证。"],
    MIRROR_PARENT_UNPROVEN: ["The current Bridge association for this Mirror session could not be established.", "无法确认此镜像会话关联的当前网桥。"],
    MIRROR_ADVANCED_FILTER_UNQUALIFIED: ["This session uses an advanced native packet filter. Its configuration stays read-only.", "此会话使用高级原生数据包筛选，配置仅供查看。"],
    MIRROR_SCHEMA_OR_GRAPH_UNSUPPORTED: ["This native schema or connected Bridge configuration is outside the supported Mirror workflow.", "此原生架构或关联网桥配置超出当前镜像工作流的支持范围。"],
    MIRROR_AUTHORITY_OR_GRAPH_REQUIRED: ["Current local ownership of the session, Bridge and affected Ports is required before preparing a change.", "准备变更前，需要确认会话、网桥及受影响端口当前均由本地管理。"],
    MIRROR_OBSERVATION_STALE: ["Wait for a fresh native observation before preparing a Mirror change.", "请等到原生观测更新后再准备镜像变更。"],
    MIRROR_PORT_DETAIL_TRUNCATED: ["The connected Port list is incomplete. Review the full native Bridge before preparing a change.", "关联端口清单不完整。请先检查完整的原生网桥。"],
    MIRROR_OUTPUT_SELECTION_CONFLICT: ["A selected Port is reserved as another session’s output. Review the existing Mirror sessions.", "所选端口已保留为其他镜像会话的输出。请检查现有会话。"],
    MIRROR_PORT_ON_OTHER_BRIDGE: ["Every selected and output Port must belong to this same Bridge.", "所选端口和输出端口都必须属于同一个网桥。"],
    MIRROR_LOCAL_INTERNAL_OUTPUT_PROTECTED: ["The Bridge’s local internal Port cannot be reserved as a Mirror output.", "网桥的本地内部端口不能保留为镜像输出。"],
    MIRROR_DEPENDENCY_CHANGED: ["Connected native configuration changed. Discard this draft and review the current Bridge and Mirror sessions.", "关联的原生配置已更改。请丢弃此草稿，并检查当前网桥和镜像会话。"],
    MIRROR_AUTHORITY_REVISION_CHANGED: ["Local Mirror ownership changed. Discard this draft and review current permissions.", "镜像的本地管理权限已更改。请丢弃此草稿并检查当前权限。"],
    TOPOLOGY_AUTHORITY_REQUIRED: ["One of the affected objects has no current local management ownership.", "一个受影响的对象当前没有本地管理授权。"],
    TOPOLOGY_CREATION_GRANT_REQUIRED: ["This session name is not available for local management on the selected Bridge.", "此会话名称在所选网桥上缺少本地管理授权。"],
    HIGH_RISK_TOPOLOGY_SAFE_APPLY_REQUIRED: ["This change requires Safe Apply, management reachability and explicit confirmation.", "此变更需要安全应用、管理路径可达和明确确认。"],
    MANAGEMENT_PATH_AND_SOLE_UPLINK_REVIEW_REQUIRED: ["Review the management path, output Port and sole uplink before applying.", "应用前请检查管理路径、输出端口和唯一上联端口。"],
  };
  const key = code ?? '';
  return Object.hasOwn(messages, key) ? label(locale, ...messages[key]) : label(locale,
    'Review the native selectors, reserved output, local ownership and connected configuration before preparing a Mirror change.',
    '准备镜像变更前，请检查原生选择条件、保留的输出端口、本地管理授权和关联配置。',
  );
}
