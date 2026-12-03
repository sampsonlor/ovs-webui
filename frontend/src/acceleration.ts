import type { RuntimeAccelerationEvidence, Session } from '../../clients/typescript/public-v1.generated';
import { has } from './policy.ts';

export const dpdkRoute = '/visibility/dpdk';
export const offloadRoute = '/visibility/offload';
export type AccelerationKind = 'dpdk' | 'offload';

export function accelerationKind(path: string): AccelerationKind | null {
  return path === dpdkRoute ? 'dpdk' : path === offloadRoute ? 'offload' : null;
}

export function canReadAcceleration(session: Session | null): boolean {
  return has(session, 'state.read') && has(session, 'inventory.read');
}

const dpdkSamples = [
  'init_mode', 'socket_memory_mib', 'configured_pmd_cpus', 'reported_initialized', 'reported_version',
  'pmd_threads', 'rx_queues', 'numa_affinity',
] as const;
const offloadSamples = ['configured', 'tc_policy', 'hardware_support', 'hardware_flows', 'software_fallback'] as const;
const poolSamples = ['persistent_pages', 'free_pages', 'reserved_pages', 'surplus_pages'] as const;

function object(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {};
}

function optionalText(value: unknown): boolean {
  return value === undefined || typeof value === 'string';
}

function sample(value: unknown): boolean {
  const row = object(value);
  const v = row.value;
  return typeof row.state === 'string' && optionalText(row.reason_code) &&
    (v === undefined || typeof v === 'string' || typeof v === 'boolean' || Number.isFinite(v) ||
      Array.isArray(v) && v.every(item => typeof item === 'number' && Number.isFinite(item)));
}

export function validAccelerationEvidence(raw: unknown): raw is RuntimeAccelerationEvidence {
  const evidence = object(raw);
  const ovs = object(evidence.ovs);
  if (!optionalText(ovs.reason_code)) return false;
  if (ovs.state === 'ready') {
    const observed = object(ovs.observation);
    const dpdk = object(observed.dpdk);
    const offload = object(observed.offload);
    if (typeof observed.observed_at !== 'string' || typeof observed.instance_generation !== 'string' ||
        !dpdkSamples.every(key => sample(dpdk[key])) || !offloadSamples.every(key => sample(offload[key]))) return false;
  } else if (ovs.state !== 'stale' && ovs.state !== 'unknown' && ovs.state !== 'unavailable') {
    return false;
  }
  if (evidence.host === undefined) return true;
  const host = object(evidence.host);
  if (!optionalText(host.reason_code) || !optionalText(host.observed_at)) return false;
  if (host.state === 'stale' || host.state === 'unavailable') return true;
  return (host.state === 'observed' || host.state === 'partial') && sample(host.online_numa_nodes) &&
    Array.isArray(host.huge_pages) && host.huge_pages.every(value => {
      const pool = object(value);
      return typeof pool.size_kib === 'number' && Number.isFinite(pool.size_kib) &&
        poolSamples.every(key => sample(pool[key]));
    });
}
