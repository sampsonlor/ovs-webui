import { label, type Locale } from './preferences.ts';

export const healthRoute = '/operations/health';
export const managementPlaneRoute = '/admin/management-plane';
export const capabilitiesRoute = '/admin/capabilities';

export function isManagementHealthRoute(path: string) {
  return path === healthRoute || path === managementPlaneRoute;
}

export function observationValidityMS(value: unknown): number | null {
  return typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= 6_000 ? value : null;
}

export function refreshAtObservationDeadline(deadline: number | null, update: (now: number) => void) {
  if (deadline === null) return;
  const delay = Math.max(0, Math.ceil(deadline - performance.now())) + 1;
  const timer = setTimeout(() => update(performance.now()), delay);
  return () => clearTimeout(timer);
}

const managementID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

export function capabilityPath(id: string): string | null {
  return managementID.test(id) ? capabilitiesRoute + '/' + id : null;
}

const componentNames = new Map<string, [string, string]>([
  ['web', ['Web service', 'Web 服务']],
  ['webd', ['Web service', 'Web 服务']],
  ['manager', ['Management service', '管理服务']],
  ['mgrd', ['Management service', '管理服务']],
  ['web-db', ['Web database', 'Web 数据库']],
  ['manager-db', ['Management database', '管理数据库']],
  ['web-secret-store', ['Web secret store', 'Web 密钥存储']],
  ['manager-secret-store', ['Management secret store', '管理服务密钥存储']],
  ['management-debug', ['Temporary Debug', '临时调试']],
  ['management-restart', ['Service restart policy', '服务重启策略']],
  ['manager-ipc', ['Manager connection', '管理服务连接']],
  ['auth', ['Authentication', '身份验证']],
  ['tls', ['HTTPS', 'HTTPS']],
  ['ovsdb', ['OVSDB provider', 'OVSDB 提供方']],
  ['cache-interface-devices', ['Linux device observations', 'Linux 设备观测']],
  ['cache-statistics', ['Interface statistics', '接口统计']],
  ['cache-neighbors', ['ARP and NDP observations', 'ARP 与 NDP 观测']],
  ['cache-lldp', ['LLDP observations', 'LLDP 观测']],
  ['cache-fdb', ['FDB observations', 'FDB 观测']],
  ['safety-watchdog', ['Safe Apply watchdog', '安全应用监护']],
  ['ipc-auth', ['Authentication queue', '身份验证队列']],
  ['ipc-control', ['Control queue', '控制队列']],
  ['ipc-read', ['Read queue', '读取队列']],
  ['ipc-heavy', ['Background work queue', '后台作业队列']],
  ['ipc-observation', ['Observation queue', '观测队列']],
  ['openflow-provider', ['OpenFlow provider', 'OpenFlow 提供方']],
  ['dpdk-provider', ['DPDK provider', 'DPDK 提供方']],
  ['offload-provider', ['Hardware offload provider', '硬件卸载提供方']],
  ['diagnostics-executor', ['Diagnostics executor', '诊断执行器']],
  ['lifecycle-executor', ['OVS lifecycle executor', 'OVS 生命周期执行器']],
  ['hardware-runtime-evidence', ['Hardware runtime evidence', '硬件运行证据']],
  ['target-authority', ['Target authority', '目标授权']],
  ['candidate-validation', ['Candidate validation', '候选变更校验']],
  ['backup', ['Backup', '备份']],
]);

const reasons = new Map<string, [string, string]>([
  [
    'MANAGEMENT_RESTART_POLICY_DISABLED',
    ['Service restart is disabled by the manager policy.', '管理策略已禁用服务重启。'],
  ],
  [
    'MANAGEMENT_RESTART_UNAVAILABLE',
    ['Service restart is unavailable for this manager.', '当前管理服务无法重启组件。'],
  ],
  ['OVSDB_RESYNCING', ['Waiting for a current OVSDB observation.', '正在等待当前 OVSDB 观测。']],
  ['OVSDB_UNAVAILABLE', ['The OVSDB provider is unavailable.', 'OVSDB 提供方不可用。']],
  ['SAFETY_WATCHDOG_STALE', ['A current watchdog observation is unavailable.', '无法取得当前安全应用监护观测。']],
  ['IPC_QUEUE_PRESSURE', ['Requests are waiting for available capacity.', '请求正在等待可用容量。']],
  ['OPENFLOW_PROVIDER_UNAVAILABLE', ['OpenFlow observations are unavailable.', 'OpenFlow 观测不可用。']],
  ['DPDK_PROVIDER_UNAVAILABLE', ['DPDK observations are unavailable.', 'DPDK 观测不可用。']],
  [
    'OFFLOAD_PROVIDER_UNAVAILABLE',
    ['Hardware offload observations are unavailable.', '硬件卸载观测不可用。'],
  ],
  [
    'DIAGNOSTICS_EXECUTOR_UNAVAILABLE',
    ['The diagnostics executor is unavailable.', '诊断执行器不可用。'],
  ],
  [
    'LIFECYCLE_EXECUTOR_UNAVAILABLE',
    ['OVS lifecycle operations are unavailable.', 'OVS 生命周期操作不可用。'],
  ],
  ['SAFE_APPLY_UNAVAILABLE', ['The Safe Apply recovery path is unavailable.', '安全应用的恢复路径不可用。']],
  [
    'TARGET_AUTHORITY_REQUIRED',
    ['The target needs an explicit authority grant.', '此目标需要明确授权。'],
  ],
  [
    'PREREQUISITE_EVIDENCE_UNAVAILABLE',
    ['Current evidence for a prerequisite is unavailable.', '无法取得某项先决条件的当前证据。'],
  ],
]);

const healthReasonChinese = new Map([
  ['COMPONENT_EVIDENCE_AMBIGUOUS', '组件观测证据存在歧义。'],
  ['COMPONENT_REASON_UNKNOWN', '组件状态原因未知。'],
  ['COMPONENT_READY', '组件已就绪。'],
  ['DEBUG_ACTIVE', '临时调试已启用。'],
  ['DEBUG_INACTIVE', '临时调试尚未启用。'],
  ['MANAGEMENT_RESTART_POLICY_ENABLED', '管理策略允许服务重启。'],
  ['SAFETY_WATCHDOG_CYCLE_FAILED', '安全应用监护检查失败。'],
  ['SAFETY_WATCHDOG_NOT_CONFIGURED', '尚未配置安全应用监护。'],
  ['SAFETY_WATCHDOG_NOTIFY_FAILED', '安全应用监护通知失败。'],
  ['SAFETY_WATCHDOG_PENDING', '正在等待安全应用监护检查。'],
  ['SAFETY_WATCHDOG_STORAGE_UNAVAILABLE', '安全应用监护存储不可用。'],
  ['SECRET_STORE_NOT_CONFIGURED', '尚未配置密钥存储。'],
  ['SECRET_STORE_STORAGE_UNAVAILABLE', '密钥存储不可用。'],
  ['STORAGE_READ_ONLY', '存储处于只读状态。'],
  ['STORAGE_UNAVAILABLE', '存储不可用。'],
  ['WEB_REQUEST_SERVED', 'Web 服务已响应请求。'],
  ['WEB_STORAGE_ACCESS_LIMITED', 'Web 存储访问受限。'],
  ['WEB_STORAGE_EVIDENCE_UNAVAILABLE', 'Web 存储观测证据不可用。'],
]);

const capabilityNames = new Map<string, [string, string]>([
  ['bridge', ['Bridge inventory', '网桥清单']],
  ['vlan', ['Port VLAN configuration', '端口 VLAN 配置']],
  ['bond', ['Bond and LACP configuration', 'Bond 与 LACP 配置']],
  ['protected', ['Native protected Port configuration', '原生受保护端口配置']],
  ['openflow', ['OpenFlow observation', 'OpenFlow 观测']],
  ['dpdk', ['DPDK observation', 'DPDK 观测']],
  ['offload', ['Offload configuration observation', '卸载配置观测']],
  ['diagnostics', ['Bounded diagnostics', '有界诊断']],
  ['lifecycle', ['OVS lifecycle', 'OVS 生命周期']],
  ['linux-devices', ['Linux Interface observation', 'Linux 接口观测']],
  ['statistics', ['Interface statistics', '接口统计']],
]);

const observationStatuses = new Map([
  ['ready', '就绪'], ['unknown', '未知'], ['unavailable', '不可用'],
  ['degraded', '已降级'], ['stale', '已过期'], ['fresh', '当前'],
  ['disabled', '已禁用'], ['granted', '已授权'], ['denied', '未授权'],
  ['not-required', '无需恢复'], ['resyncing', '正在重新同步'],
]);

const observationAuthorities = new Map([
  ['capability-registry', '能力注册表'],
  ['ovsdb-monitor', 'OVSDB 监控'],
  ['manager-watchdog-cycle', '管理服务监护检查'],
  ['manager-diagnostic-executor', '管理服务诊断执行器'],
  ['manager-runtime', '管理服务运行状态'],
  ['manager-runtime-policy', '管理服务运行策略'],
]);

export function capabilityName(key: string, serverLabel: string, locale: Locale): string {
  const known = capabilityNames.get(key);
  return known?.[0] === serverLabel ? label(locale, ...known) : serverLabel;
}
export function observationStatus(value: string, locale: Locale): string {
  return locale === 'zh-CN' ? observationStatuses.get(value) ?? value : value;
}
export function observationLabel(value: string, locale: Locale = 'en-US'): string {
  if (locale === 'zh-CN') {
    const translated = observationAuthorities.get(value);
    if (translated) return translated;
  }
  const words = value.replaceAll('-', ' ').replaceAll('_', ' ').toLowerCase();
  return words ? words[0].toUpperCase() + words.slice(1) : label(locale, 'Unknown', '未知');
}
export function componentName(key: string, locale: Locale = 'en-US'): string {
  const declared = componentNames.get(key);
  return declared ? label(locale, ...declared) : observationLabel(key, locale);
}
export function observationReason(reason: string, locale: Locale = 'en-US'): string {
  const declared = reasons.get(reason);
  if (declared) return label(locale, ...declared);
  return (locale === 'zh-CN' ? healthReasonChinese.get(reason) : undefined) ?? observationLabel(reason, locale);
}
