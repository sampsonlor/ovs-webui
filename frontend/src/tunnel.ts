import type {
  StaticTunnelObservation,
  StaticTunnelNativeOptions,
} from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

export function tunnelOption(
  native:
    | Pick<
        StaticTunnelObservation,
        'configuration' | 'configuration_availability'
      >
    | null
    | undefined,
  key: keyof StaticTunnelNativeOptions,
  locale: Locale = 'en-US',
): string {
  const options = native?.configuration?.options;
  if (options && Object.hasOwn(options, key)) {
    const value = options[key];
    return typeof value === 'string'
      ? value.trim()
        ? value
        : label(locale, 'Empty native value', '原生值为空')
      : label(locale, 'Unknown', '未知');
  }
  return options &&
    native?.configuration_availability === 'known' &&
    key !== 'remote_ip'
    ? label(locale, 'Native default (unset)', '原生默认值（未设置）')
    : label(locale, 'Unknown', '未知');
}

export const tunnelOperations = [
  'tunnel.static.create',
  'tunnel.static.configure',
  'tunnel.static.delete',
] as const;
export function isTunnelOperation(operation?: string) {
  return (
    typeof operation === 'string' &&
    (tunnelOperations as readonly string[]).includes(operation)
  );
}
const messages: Record<string, [string, string]> = {
  CAPABILITY_DENIED: ["Your current permissions allow review but do not allow tunnel changes.",
    "当前权限可以审阅隧道，但无法变更配置。"],
  TUNNEL_RELATION_UNKNOWN: ["The current Bridge, Port and Interface association could not be established.",
    "无法确认当前网桥、端口和接口的关联。"],
  TUNNEL_DYNAMIC_READ_ONLY: ["This tunnel uses flow-controlled endpoints or keys. Review it through its owning controller; this page keeps it read-only.",
    "隧道的端点或键由流表控制，请通过所属控制器审阅。此页面提供只读观测。"],
  TUNNEL_ADVANCED_OPTIONS_READ_ONLY: ["Additional native tunnel options are present. This combination remains read-only and its values are preserved.",
    "该隧道使用其他原生选项。当前可只读查看，并保留原有选项。"],
  TUNNEL_TYPE_UNSUPPORTED: ["This native tunnel type is observable but is outside the supported static configuration workflow.",
    "当前可观测此原生隧道类型，静态配置流程暂无对应支持。"],
  TUNNEL_SCHEMA_UNSUPPORTED: ["This native schema does not provide the required tunnel configuration fields.",
    "当前原生 schema 缺少所需的隧道配置字段。"],
  TUNNEL_SCHEMA_OR_RUNTIME_UNAVAILABLE: ["Current schema and native type support could not be verified.",
    "暂时无法核实当前 schema 和原生类型支持。"],
  TUNNEL_RUNTIME_TYPE_UNAVAILABLE: ["The current OVS daemon does not advertise this native tunnel type.",
    "当前 OVS 进程未报告支持此原生隧道类型。"],
  TUNNEL_AUTHORITY_OR_GRAPH_REQUIRED: ["Local ownership or a supported Bridge and Port configuration is required before preparing a change.",
    "准备变更前，请确认本地管理权以及支持的网桥和端口配置。"],
  TOPOLOGY_AUTHORITY_REQUIRED: ["One of the affected objects has no current local management ownership.",
    "受影响的部分对象缺少当前本地管理权。"],
  TOPOLOGY_CREATION_GRANT_REQUIRED: ["This new name is not currently available for local management on this Bridge.",
    "当前此名称不可用于此网桥的本地管理。"],
  TUNNEL_AUTHORITY_REVISION_CHANGED: ["Local tunnel ownership changed. Discard this draft and review the current objects.",
    "隧道的本地管理权已变化。请丢弃草稿并重新核对当前对象。"],
  TUNNEL_DEPENDENCY_CHANGED: ["The connected native configuration changed. Discard this draft and review the current Bridge, Ports and Interfaces.",
    "关联的原生配置已变化。请丢弃草稿并重新核对当前网桥、端口和接口。"],
  TUNNEL_OBSERVATION_STALE: ["This observation is not current. Wait for fresh native data before preparing a change.",
    "当前观测已过期。请在读取到最新原生数据后准备变更。"],
  TUNNEL_RECEIVE_IDENTITY_IN_USE: ["Another tunnel already uses this receive endpoint and key. Review the existing tunnel first.",
    "已有隧道使用该接收端点和键，请先审阅现有隧道。"],
  TUNNEL_EXISTING_RECEIVE_IDENTITY_UNPROVEN: ["An existing dynamic or advanced tunnel may overlap this endpoint. Its receive identity cannot be safely excluded.",
    "已有动态或高级隧道可能与该端点重叠，无法确认接收配置是否冲突。"],
  TUNNEL_STATIC_REMOTE_IP_REQUIRED: ["Enter a canonical unicast remote IP address; host names and flow-controlled endpoints are not accepted.",
    "请输入规范的单播远端 IP 地址。当前支持静态 IP 端点。"],
  TUNNEL_GRE_IPV4_REQUIRED: ["The native GRE type in this workflow requires an IPv4 endpoint.",
    "此流程中的原生 GRE 隧道需要 IPv4 端点。"],
  TUNNEL_LOCAL_IP_INVALID: ["Review the local IP address. It must use the remote address family and differ from the remote endpoint.",
    "请核对本地 IP。它须与远端使用相同地址族，并且地址不同。"],
  TUNNEL_KEY_OUT_OF_RANGE: ["The key must fit the native tunnel: 24 bits for VXLAN/Geneve or 32 bits for GRE.",
    "键必须符合原生隧道位宽。VXLAN、Geneve 为 24 位，GRE 为 32 位。"],
  TUNNEL_DESTINATION_PORT_INVALID: ["A UDP destination port must be between 1 and 65535. Leave it empty for GRE.",
    "UDP 目的端口须为 1 至 65535。GRE 请留空。"],
  HIGH_RISK_TOPOLOGY_SAFE_APPLY_REQUIRED: ["This change requires Safe Apply, management reachability and explicit confirmation.",
    "此变更需要安全应用、管理连通性和显式确认。"],
  MANAGEMENT_PATH_AND_SOLE_UPLINK_REVIEW_REQUIRED: ["Review the management path, endpoint routing and sole uplink before applying.",
    "应用前请核对管理路径、端点路由和唯一上行。"],
  TOPOLOGY_CONFIGURATION_CHANGED: ["Native configuration changed after capture. Discard this draft and review the current objects.",
    "捕获后的原生配置已变化。请丢弃草稿并重新核对当前对象。"],
  TOPOLOGY_ROOT_POLICY_CHANGED: ["The shared native configuration changed. Review the current topology before restaging.",
    "共享原生配置已变化。请核对当前拓扑后重新暂存。"],
  GENERATION_RECONCILIATION_REQUIRED: ["The OVS instance changed. Review current object identities before preparing a new change.",
    "OVS 实例已变化。准备新变更前请核对当前对象标识。"],
};

export function tunnelMessage(code?: string, locale: Locale = 'en-US') {
  const key = code ?? '';
  return Object.hasOwn(messages, key)
    ? label(locale, ...messages[key])
    : label(locale, 'Review current tunnel values, local ownership and native dependencies before preparing a change.',
      '准备变更前，请核对当前隧道值、本地管理权及原生依赖。');
}
