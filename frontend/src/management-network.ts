import type { ManagementNetworkObservation, Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import type { Load } from './model.ts';
import { has } from './policy.ts';
import { observationValidityMS } from './management-observation.ts';

export const managementNetworkRoute = '/admin/management-network';

export const managementNetworkReasons = {
  MANAGEMENT_NETWORK_SCOPE_UNCONFIGURED: ['The host has no approved Interface for this view.', '主机尚未为此页面指定已批准的接口。'],
  MANAGEMENT_NETWORK_OBSERVATION_UNAVAILABLE: ['A current OVS observation is unavailable.', '暂时无法取得当前 OVS 观测。'],
  MANAGEMENT_NETWORK_OVS_OBSERVATION_STALE: ['The OVS observation has expired.', 'OVS 观测已过期。'],
  MANAGEMENT_NETWORK_GENERATION_UNPROVEN: ['The approved Interface belongs to an unverified OVS instance.', '尚未核实已批准接口所属的 OVS 实例。'],
  MANAGEMENT_NETWORK_INTERFACE_UNPROVEN: ['The Interface no longer matches the approved OVS identity.', '接口与已批准的 OVS 身份不再匹配。'],
  MANAGEMENT_NETWORK_LINUX_ASSOCIATION_UNAVAILABLE: ['A Linux device sample is unavailable.', '暂时无法取得 Linux 设备样本。'],
  MANAGEMENT_NETWORK_LINUX_ASSOCIATION_STALE: ['The Linux device sample has expired.', 'Linux 设备样本已过期。'],
  MANAGEMENT_NETWORK_LINK_INCARNATION_UNPROVEN: ['The Linux device was sampled. Its continuity and management path remain unverified.', '已采集 Linux 设备样本。设备连续性与管理路径仍待核实。'],
} as const;

type ObservationReason = keyof typeof managementNetworkReasons;
type State = ManagementNetworkObservation['state'];
type LinuxAssociation = ManagementNetworkObservation['linux_association'];
type ObservationShape = readonly [State, LinuxAssociation, boolean, ManagementNetworkObservation['source']['freshness']];
const shapes: Record<ObservationReason, ObservationShape> = {
  MANAGEMENT_NETWORK_SCOPE_UNCONFIGURED: ['unconfigured', 'unavailable', false, 'unavailable'],
  MANAGEMENT_NETWORK_OBSERVATION_UNAVAILABLE: ['unavailable', 'unavailable', false, 'unavailable'],
  MANAGEMENT_NETWORK_OVS_OBSERVATION_STALE: ['stale', 'unavailable', false, 'stale'],
  MANAGEMENT_NETWORK_GENERATION_UNPROVEN: ['unbound', 'unavailable', false, 'unavailable'],
  MANAGEMENT_NETWORK_INTERFACE_UNPROVEN: ['unbound', 'unavailable', false, 'unavailable'],
  MANAGEMENT_NETWORK_LINUX_ASSOCIATION_UNAVAILABLE: ['unbound', 'unavailable', true, 'fresh'],
  MANAGEMENT_NETWORK_LINUX_ASSOCIATION_STALE: ['stale', 'stale', true, 'fresh'],
  MANAGEMENT_NETWORK_LINK_INCARNATION_UNPROVEN: ['unbound', 'observed', true, 'fresh'],
};

export function canObserveManagementNetwork(session: Session | null): boolean {
  return has(session, 'state.read') && has(session, 'inventory.read');
}

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function timestamp(value: unknown): value is string {
  return typeof value === 'string' && Number.isFinite(Date.parse(value));
}

function isReason(reason: unknown): reason is ObservationReason {
  return typeof reason === 'string' && Object.hasOwn(shapes, reason);
}

export type ManagementNetworkView = {
  state: State;
  reason: ObservationReason;
  interfaceID: string | null;
  generation: string | null;
  ovsObservedAt: string | null;
  linuxObservedAt: string | null;
  validForMS: number;
};

export function checkedManagementNetwork(value: unknown): ManagementNetworkView | null {
  if (!record(value) || value.resource_kind !== 'management_network' || !isManagementID(value.id) ||
      !isReason(value.reason) || !Array.isArray(value.allowed_actions) || value.allowed_actions.length ||
      !record(value.source) || value.source.authority !== 'management-network-binding') return null;

  const validForMS = observationValidityMS(value.valid_for_ms);
  if (validForMS === null) return null;
  const [state, linuxAssociation, scoped, freshness] = shapes[value.reason];
  const source = value.source;
  if (value.state !== state || value.linux_association !== linuxAssociation || source.freshness !== freshness) return null;
  const linuxObservedAt = value.linux_observed_at;
  if (linuxAssociation === 'observed' ? !timestamp(linuxObservedAt) : linuxObservedAt !== null) return null;

  if (!scoped) {
    if (value.interface_ref !== undefined || value.instance_generation !== null || value.sequence !== '0' ||
        source.provider_id !== 'manager' || source.confidence !== 'unknown' || source.observed_at !== null) return null;
    return { state, reason: value.reason, interfaceID: null, generation: null, ovsObservedAt: null, linuxObservedAt: null, validForMS };
  }
  const ref = value.interface_ref;
  if (!record(ref) || ref.kind !== 'interface' || !isManagementID(ref.id) || !isManagementID(value.instance_generation) ||
      typeof value.sequence !== 'string' || !/^(?:0|[1-9][0-9]{0,19})$/.test(value.sequence) ||
      source.provider_id !== 'ovsdb' || source.confidence !== 'proven' || !timestamp(source.observed_at)) return null;
  return {
    state, reason: value.reason, interfaceID: ref.id, generation: value.instance_generation,
    ovsObservedAt: source.observed_at, linuxObservedAt: typeof linuxObservedAt === 'string' ? linuxObservedAt : null, validForMS,
  };
}

export function managementNetworkDeadline(load: Load<ManagementNetworkView>): number | null {
  return load.status === 'ready' && load.value ? load.received + load.value.validForMS : null;
}

export function currentManagementNetwork(load: Load<ManagementNetworkView>, now: number): ManagementNetworkView | null {
  const deadline = managementNetworkDeadline(load);
  return deadline !== null && now < deadline ? load.value : null;
}
