import type {
  OVSLifecycleDaemonEvidence,
  OVSLifecycleEvidence,
  OVSLifecyclePreflightEvidence,
  OVSLifecyclePreflightCheck,
} from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

export const ovsLifecycleRoute = '/admin/ovs-lifecycle';
export const ovsLifecycleEvidencePath = '/ovs-lifecycle/evidence';
export const ovsLifecyclePreflightPath = '/ovs-lifecycle/preflights';

export function ovsLifecycleRecheckPath(id: string): string | null {
  return generationID.test(id) ? `${ovsLifecyclePreflightPath}/${id}/rechecks` : null;
}

export function originalOVSLifecycleJobID(path: string): string | null {
  const id = path.split('/')[3];
  return id && ovsLifecycleRecheckPath(id) === path ? id : null;
}

export function isOVSLifecyclePreflightPath(path: string): boolean {
  return path === ovsLifecyclePreflightPath || originalOVSLifecycleJobID(path) !== null;
}

export function canRecordOVSLifecycle(session: { effective_capabilities?: readonly string[] } | null): boolean {
  return canReadOVSLifecycle(session) && !!session?.effective_capabilities?.includes('ovs.lifecycle.manage') &&
    session.effective_capabilities.includes('jobs.read');
}

export function lifecycleElevationActive(session: Record<string, unknown> | null, now: number): boolean {
  const expires = session?.elevated_until;
  return typeof expires === 'string' && Date.parse(expires) > now;
}

const comparisonLabels = {
  'recorded-inputs-match': ['Sampled inputs match the original preflight.', '本次采集的输入与原预检一致。'],
  'inspection-scope-changed': ['The reviewed scope, running processes or installed state changed.', '审阅范围、运行进程或安装状态发生变化。'],
  'stage-materials-changed': ['The sampled package or backup materials changed.', '本次采集的软件包或备份材料发生变化。'],
  'staged-inputs-unproven': ['The two preflights lack a complete verified input set.', '两次预检未能取得完整可核验的输入。'],
} as const;

const packagePlanLabels = {
  'reviewed-resolver-inputs-match': ['The reviewed plan matches the sampled packages and installed state.', '已审阅计划与本次采集的软件包和安装状态一致。'],
  'reviewed-resolver-inputs-changed': ['The reviewed plan inputs changed.', '已审阅计划的输入发生变化。'],
  'reviewed-resolver-plan-unavailable': ['The reviewed plan or its inputs could not be verified.', '无法核验已审阅计划或其输入。'],
} as const;

export function lifecyclePackagePlanReason(reason: string, locale: Locale): string {
  const text = Object.hasOwn(packagePlanLabels, reason) ? packagePlanLabels[reason as keyof typeof packagePlanLabels] : null;
  return text ? label(locale, text[0], text[1]) : label(locale, 'Reviewed plan unavailable', '已审阅计划不可用');
}

export function lifecycleComparisonReason(reason: string, locale: Locale): string {
  const copy = Object.hasOwn(comparisonLabels, reason) ? comparisonLabels[reason as keyof typeof comparisonLabels] : null;
  return copy ? label(locale, copy[0], copy[1]) : label(locale, 'Comparison unavailable', '复核结果不可用');
}

type ProofState = OVSLifecycleDaemonEvidence['identity_state'];

export function canReadOVSLifecycle(
  session: { effective_capabilities?: readonly string[] } | null,
): boolean {
  const capabilities = session?.effective_capabilities;
  return (
    Array.isArray(capabilities) &&
    capabilities.includes('state.read') &&
    capabilities.includes('inventory.read')
  );
}

export function canSampleLifecyclePreflight(evidence: OVSLifecycleEvidence | null): boolean {
  return evidence?.package?.state === 'verified' && evidence.binding?.state === 'verified' &&
    !!evidence.preflight?.observed_at;
}

const proofStates = ['verified', 'unknown', 'missing', 'contradicted'] as const;
const generationID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const schemaDigest = /^[0-9a-f]{64}$/;
const ovsVersion = /^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$/;
const platform = /^[a-z0-9][a-z0-9._-]{0,31}$/;
const build = /^[A-Za-z0-9][A-Za-z0-9.:+~_-]{0,127}$/;
const reasonCode = /^[a-z][a-z0-9-]{0,95}$/;
const wireTime = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/;

type Copy = readonly [string, string];

const labels: Record<ProofState, Copy> = {
  verified: ['Verified', '已验证'],
  unknown: ['Unknown', '未知'],
  missing: ['Missing', '缺失'],
  contradicted: ['Evidence mismatch', '证据不匹配'],
};

export function lifecycleProofLabel(value: ProofState, locale: Locale = 'en-US'): string {
  const copy = Object.hasOwn(labels, value) ? labels[value] : labels.unknown;
  return label(locale, ...copy);
}

const reasons: Record<string, Copy> = {
  'source-unavailable': ['The observation source is unavailable.', '观测来源不可用。'],
  'observation-busy':
    ['Another observation is in progress. Refresh to request current evidence.', '另一次观测正在进行，请刷新以请求当前证据。'],
  'observation-interrupted':
    ['The observation ended before it could be verified.', '观测在完成验证前中断。'],
  'daemon-socket-missing': ['The reviewed local daemon socket was missing.', '缺少已审阅的本地守护进程套接字。'],
  'daemon-executable-mismatch':
    ['The running executable differs from the reviewed executable.', '运行中的可执行文件与审阅记录不符。'],
  'running-build-digest-mismatch':
    ['The running executable differs from the reviewed build.', '运行中的可执行文件与已审阅的构建不符。'],
  'running-executable-verified':
    ['The process was verified. Its version is unknown.', '进程已验证，版本未知。'],
  'monitor-binding-unavailable': ['The monitor has no current binding evidence.', '监视器缺少当前的绑定证据。'],
  'reviewed-transition-unavailable': ['The configured transition review could not be verified.', '无法验证已配置的版本转换审阅记录。'],
  'installation-unproven': ['The installed package could not be bound to this review.', '无法将已安装软件包绑定到此审阅记录。'],
  'installation-unavailable': ['Installed package evidence is unavailable.', '已安装软件包的证据不可用。'],
  'transition-not-reviewed': ['The running source does not match the reviewed transition.', '当前运行版本与已审阅的起始版本不符。'],
  'required-evidence-unproven': ['Some required evidence is still unknown.', '部分必要证据尚未知。'],
  'required-evidence-failed': ['Required evidence is missing or differs from the review.', '必要证据缺失或与审阅记录不符。'],
  'explicit-major-review-required': ['The major version change requires explicit review.', '主版本变更需要明确审阅。'],
  'package-source-unproven': ['The package source has not been verified.', '软件包来源尚未验证。'],
  'custom-package-observe-only': ['Custom packages are supported for observation only.', '自定义软件包仅支持观测。'],
  'target-or-generation-unbound': ['The reviewed target or instance generation is unbound.', '已审阅目标或实例代次尚未绑定。'],
};

export function lifecycleReason(value: string | undefined, locale: Locale = 'en-US'): string | undefined {
  return value && Object.hasOwn(reasons, value) ? label(locale, ...reasons[value]) : undefined;
}

export const lifecyclePreflightLabels: Record<OVSLifecyclePreflightEvidence['state'], Copy> = {
  'unknown': ['Unknown', '未知'],
  'evidence-current': ['Evidence current', '证据当前有效'],
  'missing-prerequisites': ['Prerequisites missing', '缺少前置条件'],
  'unsupported': ['Unsupported', '不支持'],
};

export const lifecycleCheckLabels: Record<OVSLifecyclePreflightCheck['key'], Copy> = {
  'ovsdb-server': ['OVS database server', 'OVS 数据库服务'],
  'ovs-vswitchd': ['OVS switch daemon', 'OVS 交换守护进程'],
  'native-schema': ['Native OVSDB schema', '原生 OVSDB schema'],
  'instance-generation': ['Reviewed instance generation', '已审阅的实例代次'],
  'target-artifacts': ['Target package artifacts', '目标软件包制品'],
  'live-management-path': ['Current management path', '当前管理路径'],
  'management-backup-pair': ['Management backup pair', '管理双库备份'],
  'package-recovery': ['Previous package recovery', '原软件包恢复'],
  'installed-package-state': ['Installed OVS packages', '已安装的 OVS 软件包'],
  'transition-package-archives': ['Reviewed upgrade and rollback archives', '已审阅的升级和回退包'],
  'native-configuration-recovery': ['Native configuration recovery', '原生配置恢复'],
  'management-path-recovery': ['Management path recovery', '管理路径恢复'],
};

function proof(value: unknown): ProofState {
  return proofStates.find((state) => value === state) ?? 'unknown';
}

function text(value: unknown, pattern: RegExp): string | undefined {
  return typeof value === 'string' && pattern.test(value) ? value : undefined;
}

function observedAt(value: unknown): string | undefined {
  const time = text(value, wireTime);
  return time && Number.isFinite(Date.parse(time)) ? time : undefined;
}

function daemon(wire: OVSLifecycleDaemonEvidence | undefined) {
  const identity = proof(wire?.identity_state);
  const reviewed = proof(wire?.version_state);
  const version =
    identity === 'verified' && reviewed === 'verified'
      ? text(wire?.version, ovsVersion)
      : undefined;
  return {
    identity,
    versionState:
      reviewed === 'verified' && !version ? ('unknown' as const) : reviewed,
    version,
    reason: text(wire?.reason, reasonCode),
    observedAt: observedAt(wire?.observed_at),
  };
}

function packageSource(source: unknown, locale: Locale): string | undefined {
  if (source === 'deb') return label(locale, 'DEB package', 'DEB 软件包');
  if (source === 'rpm') return label(locale, 'RPM package', 'RPM 软件包');
  if (source === 'custom') return label(locale, 'Custom build', '自定义构建');
}

export function ovsLifecycleView(evidence: OVSLifecycleEvidence, locale: Locale = 'en-US') {
  const database = daemon(evidence.database);
  const switchDaemon = daemon(evidence.switch_daemon);
  const binding = evidence.binding;
  const bindingState = proof(binding?.state);
  const generation =
    bindingState === 'verified'
      ? text(binding?.instance_generation, generationID)
      : undefined;
  const schema =
    bindingState === 'verified'
      ? text(binding?.schema_sha256, schemaDigest)
      : undefined;
  const bindingProven = !!generation && !!schema;

  const installed = evidence.package;
  const packageState = proof(installed?.state);
  const source = packageSource(installed?.source, locale);
  const distribution = text(installed?.distribution, platform);
  const release = text(installed?.os_release, platform);
  const architecture = installed?.architecture;
  const version = text(installed?.version, ovsVersion);
  const packageRelease = text(installed?.package_release, build);
  const verifiedPackage =
    packageState === 'verified' &&
    bindingProven &&
    source &&
    distribution &&
    release &&
    (architecture === 'amd64' || architecture === 'arm64') &&
    version &&
    packageRelease &&
    database.version === version &&
    switchDaemon.version === version
      ? { source, distribution, release, architecture, version, packageRelease }
      : null;

  return {
    database,
    switchDaemon,
    binding: {
      state:
        bindingState === 'verified' && !bindingProven
          ? ('unknown' as const)
          : bindingState,
      generation: bindingProven ? generation : undefined,
      schema: bindingProven ? schema : undefined,
      reason: text(binding?.reason, reasonCode),
      observedAt: observedAt(binding?.observed_at),
    },
    installed: {
      state:
        packageState === 'verified' && !verifiedPackage
          ? ('unknown' as const)
          : packageState,
      build: verifiedPackage,
      observedAt: observedAt(installed?.observed_at),
    },
  };
}
