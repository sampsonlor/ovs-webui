import { label, type Locale } from './preferences.ts';

export const qosRateLimit = 4294967288;

export function parseQoSRate(raw: string): number {
  const value = Number(raw);
  return /^[1-9][0-9]*$/.test(raw) && Number.isSafeInteger(value) && value % 8 === 0 && value <= qosRateLimit
    ? value
    : 0;
}

export function isQoSOperation(operation: string | undefined): boolean {
  return operation === 'qos.configure' || operation === 'qos.detach' || operation === 'qos.attach' || operation === 'qos.create';
}

const messages: Record<string, [string, string]> = {
  QOS_CREATION_SCHEMA_UNSUPPORTED: [
    'The current OVSDB schema cannot create an unbound QoS profile with dedicated Queues.',
    '当前 OVSDB schema 无法新建带专用队列的未绑定 QoS 配置。',
  ],
  QOS_CREATION_AUTHORITY_REQUIRED: [
    'An administrator must authorize a profile name before you can create this QoS.',
    '创建 QoS 前，管理员必须先授权该配置名称。',
  ],
  QOS_CREATION_NAME_IN_USE: [
    'The authorized profile name is in use. Choose another available name.',
    '已授权的配置名称正在使用。请选择其他可用名称。',
  ],
  QOS_CREATED_PROFILE_BOUND: [
    'The new profile is bound to a Port. Review the current binding before recovery.',
    '新配置已绑定到端口。请在恢复前审阅当前绑定。',
  ],
  QOS_CREATED_CONFIGURATION_CHANGED: [
    'The new profile or its Queues changed before recovery. Review the current configuration.',
    '新配置或其队列在恢复前发生变化。请审阅当前配置。',
  ],
  EXCLUSIVE_QOS_AUTHORITY_REQUIRED: [
    'An administrator must authorize this Port and QoS pair before rates can be edited.',
    '编辑速率前，管理员必须授权此端口与 QoS 的组合。',
  ],
  QOS_SHARED_PORT_BINDING: [
    'This QoS is shared by multiple Ports. Rate editing requires a dedicated binding.',
    '此 QoS 由多个端口共享。编辑速率需要独占绑定。',
  ],
  QOS_PORT_UNBOUND: [
    'Bind this QoS to a Port before preparing rate changes.',
    '准备速率变更前，请将此 QoS 绑定到端口。',
  ],
  QOS_PORT_BINDING_UNKNOWN: [
    'The current QoS binding could not be verified.',
    '无法核实当前 QoS 绑定。',
  ],
  QOS_QUEUE_SHARING_UNPROVEN: [
    'Rate editing requires each Queue to be dedicated to this QoS.',
    '编辑速率要求每个队列均由此 QoS 独占。',
  ],
  QOS_WRITE_SCHEMA_UNSUPPORTED: [
    'The current OVSDB schema does not support guarded rate editing.',
    '当前 OVSDB schema 不支持受保护的速率编辑。',
  ],
  QOS_DEVICE_BINDING_UNPROVEN: [
    'Rate editing requires a verified, standalone software Port.',
    '编辑速率需要已核实的独立软件端口。',
  ],
  QOS_NATIVE_RATES_UNSUPPORTED: [
    'Rate editing requires explicit, supported rates on the existing QoS and Queues.',
    '编辑速率需要现有 QoS 和队列均配置受支持的显式速率。',
  ],
  EXTERNALLY_CONTROLLED: [
    'This configuration is externally controlled.',
    '此配置由外部控制。',
  ],
  OVS_ASSOCIATION_STALE: [
    'Wait for a fresh OVS observation before preparing the QoS change.',
    '请等待最新 OVS 观测后再准备 QoS 变更。',
  ],
  QOS_DEPENDENCY_CHANGED: [
    'The QoS, Queue or Port dependencies changed. Review the current configuration and stage a new intent.',
    'QoS、队列或端口依赖已发生变化。请审阅当前配置并重新暂存。',
  ],
  QOS_BINDING_CHANGED: [
    'The Port binding changed. Review the current QoS before staging a new intent.',
    '端口绑定已改变。请审阅当前 QoS 后重新暂存。',
  ],
  QOS_ATTACHMENT_DISCIPLINE_UNSUPPORTED: [
    'Attachment requires a supported linear HFSC configuration.',
    '绑定需要受支持的线性 HFSC 配置。',
  ],
  QOS_ATTACHMENT_RUNTIME_UNPROVEN: [
    'Attachment requires verification that the target Linux veth Port is using its unshaped default scheduler.',
    '绑定前，需要确认目标 Linux veth 端口使用未限速的默认调度器。',
  ],
  QOS_ATTACHMENT_CHECK_AT_DISPATCH: [
    'Safe Apply verifies that the target Port starts with the unshaped default and that Linux installs the reviewed HFSC profile.',
    '安全应用会验证目标端口最初使用未限速的默认调度器，并核实 Linux 安装了已审阅的 HFSC 配置。',
  ],
  QOS_DETACHMENT_DISCIPLINE_UNSUPPORTED: [
    'Detachment is available for verified linear HFSC on a Linux veth Port.',
    '已在 Linux veth 端口上核实的线性 HFSC 可以解绑。',
  ],
  QOS_DETACHMENT_RUNTIME_UNPROVEN: [
    'Detachment is unavailable until the installed HFSC scheduler and its Linux veth are verified.',
    '核实已安装的 HFSC 调度器及其 Linux veth 后，才能解绑。',
  ],
  QOS_DETACHMENT_CHECK_AT_DISPATCH: [
    'Safe Apply verifies the current egress scheduler and checks that the same Port returns to its unshaped Linux default.',
    '安全应用会核实当前出口调度器，并检查同一端口是否恢复到未限速的 Linux 默认状态。',
  ],
  QOS_INSTALLED_RATES_CHECK_AT_DISPATCH: [
    'Safe Apply checks the currently installed Linux rates before sending the change.',
    '发送变更前，安全应用会检查 Linux 当前已安装的速率。',
  ],
};

export function qosMessage(code: string, fallback = code, locale: Locale = 'en-US'): string {
  const message = Object.hasOwn(messages, code) ? messages[code] : undefined;
  return message ? label(locale, message[0], message[1]) : fallback;
}
