import type {
  OVSLifecycleDaemonEvidence,
  OVSLifecycleEvidence,
  OVSLifecyclePreflightEvidence,
  OVSLifecyclePreflightCheck,
} from '../../clients/typescript/public-v1.generated';

export const ovsLifecycleRoute = '/admin/ovs-lifecycle';
export const ovsLifecycleEvidencePath = '/ovs-lifecycle/evidence';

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

const proofStates = ['verified', 'unknown', 'missing', 'contradicted'] as const;
const generationID =
  /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const schemaDigest = /^[0-9a-f]{64}$/;
const ovsVersion = /^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$/;
const platform = /^[a-z0-9][a-z0-9._-]{0,31}$/;
const build = /^[A-Za-z0-9][A-Za-z0-9.:+~_-]{0,127}$/;
const reasonCode = /^[a-z][a-z0-9-]{0,95}$/;
const wireTime = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?Z$/;

const labels: Record<ProofState, string> = {
  verified: 'Verified',
  unknown: 'Unknown',
  missing: 'Missing',
  contradicted: 'Evidence mismatch',
};

export function lifecycleProofLabel(value: ProofState): string {
  return labels[value];
}

const reasons: Record<string, string> = {
  'source-unavailable': 'The observation source is unavailable.',
  'observation-busy':
    'Another observation is in progress. Refresh to request current evidence.',
  'observation-interrupted':
    'The observation ended before it could be verified.',
  'daemon-socket-missing': 'The reviewed local daemon socket was missing.',
  'daemon-executable-mismatch':
    'The running executable differs from the reviewed executable.',
  'running-build-digest-mismatch':
    'The running executable differs from the reviewed build.',
  'running-executable-verified':
    'The process was verified. Its version is unknown.',
  'monitor-binding-unavailable': 'The monitor has no current binding evidence.',
  'reviewed-transition-unavailable': 'The configured transition review could not be verified.',
  'installation-unproven': 'The installed package could not be bound to this review.',
  'installation-unavailable': 'Installed package evidence is unavailable.',
  'transition-not-reviewed': 'The running source does not match the reviewed transition.',
  'required-evidence-unproven': 'Some required evidence is still unknown.',
  'required-evidence-failed': 'Required evidence is missing or differs from the review.',
  'explicit-major-review-required': 'The major version change requires explicit review.',
  'package-source-unproven': 'The package source has not been verified.',
  'custom-package-observe-only': 'Custom packages are supported for observation only.',
  'target-or-generation-unbound': 'The reviewed target or instance generation is unbound.',
};

export function lifecycleReason(value: string | undefined): string | undefined {
  return value && Object.hasOwn(reasons, value) ? reasons[value] : undefined;
}

export const lifecyclePreflightLabels: Record<OVSLifecyclePreflightEvidence['state'], string> = {
  'unknown': 'Unknown',
  'evidence-current': 'Evidence current',
  'missing-prerequisites': 'Prerequisites missing',
  'unsupported': 'Unsupported',
};

export const lifecycleCheckLabels: Record<OVSLifecyclePreflightCheck['key'], string> = {
  'ovsdb-server': 'OVS database server',
  'ovs-vswitchd': 'OVS switch daemon',
  'native-schema': 'Native OVSDB schema',
  'instance-generation': 'Reviewed instance generation',
  'target-artifacts': 'Target package artifacts',
  'live-management-path': 'Current management path',
  'management-backup-pair': 'Management backup pair',
  'package-recovery': 'Previous package recovery',
  'native-configuration-recovery': 'Native configuration recovery',
  'management-path-recovery': 'Management path recovery',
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

function packageSource(source: unknown): string | undefined {
  if (source === 'deb') return 'DEB package';
  if (source === 'rpm') return 'RPM package';
  if (source === 'custom') return 'Custom build';
}

export function ovsLifecycleView(evidence: OVSLifecycleEvidence) {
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
  const source = packageSource(installed?.source);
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
