import type { NativeVlan, ResourceRef, Session, Source } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';
import { vlanTransferURL } from './vlan-transfer.ts';

export const vlanOverviewRoute = '/switching/vlans';
const portLimit = 25;
const vlanMax = 4095;
export type VlanPort = {
  id: string;
  generation: string;
  name: string;
  bridge: ResourceRef;
  availability: string;
  reason: string;
  native: NativeVlan | null;
};
export type VlanPortPage = {
  availability: string;
  source: Source;
  reason: string;
  ports: VlanPort[];
  next: string | null;
  truncated: boolean;
};
type PortMembership = {
  mode: string;
  defaultMode: boolean;
  tag: number | null;
  trunks: readonly number[] | null;
  customers: readonly number[] | null;
};

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}
function isSource(value: unknown): value is Source {
  return record(value) && typeof value.provider_id === 'string' && typeof value.authority === 'string' &&
    typeof value.freshness === 'string' && typeof value.confidence === 'string' &&
    (value.observed_at === null || typeof value.observed_at === 'string');
}
function validCursor(value: unknown): value is string {
  return typeof value === 'string' && /^[A-Za-z0-9_-]{1,4096}$/.test(value);
}
function vlanID(value: unknown): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= 0 && value <= vlanMax;
}
function nativeSet(value: unknown): value is number[] {
  return Array.isArray(value) && value.length <= vlanMax + 1 && value.every(vlanID) &&
    value.length === new Set(value).size;
}
function nativeVlan(value: unknown): value is NativeVlan {
  return record(value) && (value.vlan_mode === null || typeof value.vlan_mode === 'string') &&
    (value.tag === null || vlanID(value.tag)) && nativeSet(value.trunks) && nativeSet(value.cvlans);
}
export function vlanNumber(value: string): number | null {
  return /^[0-9]{1,4}$/.test(value) && vlanID(Number(value)) ? Number(value) : null;
}
export function canBrowseVlanPorts(session: Session | null) {
  return has(session, 'inventory.read') && has(session, 'state.read');
}
export function vlanOverviewQuery(query: string) {
  const params = new URLSearchParams(query);
  const vlan = params.get('vlan') ?? '';
  const cursor = params.get('cursor') ?? '';
  return {
    filter: (params.get('filter') ?? '').trim().slice(0, 128),
    vlan,
    cursor,
    invalid: !!vlan && vlanNumber(vlan) === null || !!cursor && !validCursor(cursor),
  };
}
export function vlanOverviewURL(filter = '', vlan = '', cursor = '') {
  const params = new URLSearchParams();
  if (filter) params.set('filter', filter);
  if (vlan) params.set('vlan', vlan);
  if (validCursor(cursor)) params.set('cursor', cursor);
  return vlanOverviewRoute + (params.size ? '?' + params : '');
}
export function vlanOverviewEndpoint(query: string) {
  const { filter, cursor, invalid } = vlanOverviewQuery(query);
  return invalid ? null : vlanTransferURL(filter, cursor, true);
}

export function checkedVlanPort(value: unknown, generation: string, configuration: boolean): VlanPort | null {
  if (!record(value) || !isManagementID(value.management_id) || value.instance_generation !== generation ||
      typeof value.name !== 'string' || !record(value.bridge_ref) ||
      value.bridge_ref.kind !== 'bridge' || !isManagementID(value.bridge_ref.id)) return null;
  const port = { id: value.management_id, generation, name: value.name, bridge: value.bridge_ref as ResourceRef };
  if (!configuration) return { ...port, availability: 'withheld', reason: '', native: null };
  if (!record(value.vlan) || typeof value.vlan.availability !== 'string')
    return { ...port, availability: 'unknown', reason: 'VLAN_REPRESENTATION_INVALID', native: null };
  const reason = typeof value.vlan.reason === 'string' ? value.vlan.reason : '';
  if (value.vlan.availability !== 'known') return { ...port, availability: value.vlan.availability, reason, native: null };
  if (!nativeVlan(value.vlan.native) || !isSource(value.vlan.source) || value.vlan.source.freshness !== 'fresh')
    return { ...port, availability: 'unknown', reason: 'CURRENT_VLAN_EVIDENCE_REQUIRED', native: null };
  return { ...port, availability: 'known', reason, native: value.vlan.native };
}
export function checkedVlanPortPage(value: unknown, configuration: boolean): VlanPortPage | null {
  if (!record(value) || !isSource(value.source) || typeof value.availability !== 'string' ||
      !isManagementID(value.instance_generation) || !Array.isArray(value.items) ||
      value.items.length > portLimit || typeof value.truncated !== 'boolean' ||
      (value.next_cursor !== null && !validCursor(value.next_cursor))) return null;
  const reason = typeof value.reason === 'string' ? value.reason : '';
  const current = value.availability === 'complete' && value.source.freshness === 'fresh';
  const ports: VlanPort[] = [];
  const ids = new Set<string>();
  if (current) {
    for (const item of value.items) {
      const port = checkedVlanPort(item, value.instance_generation, configuration);
      if (!port || ids.has(port.id)) return null;
      ids.add(port.id);
      ports.push(port);
    }
  }
  return { availability: value.availability, source: value.source, reason, ports,
    next: current ? value.next_cursor : null, truncated: value.truncated };
}

export function portMembership(native: NativeVlan): PortMembership | null {
  const mode = native.vlan_mode ?? (native.tag === null ? 'trunk' : 'access');
  const tagged = mode === 'access' || mode === 'native-tagged' || mode === 'native-untagged' || mode === 'dot1q-tunnel';
  const trunk = mode === 'trunk' || mode === 'native-tagged' || mode === 'native-untagged';
  if (!tagged && !trunk) return null;
  return { mode, defaultMode: native.vlan_mode === null, tag: tagged ? native.tag : null,
    trunks: trunk ? native.trunks : null, customers: mode === 'dot1q-tunnel' ? native.cvlans : null };
}
export function explicitVlanMatch(membership: PortMembership, vlan: number) {
  return membership.tag === vlan || membership.trunks?.includes(vlan) === true ||
    membership.customers?.includes(vlan) === true;
}
export function explicitVlanRanges(values: readonly number[]) {
  const ranges: { first: number; last: number }[] = [];
  for (const id of [...values].sort((a, b) => a - b)) {
    const last = ranges.at(-1);
    if (last && id === last.last + 1) last.last = id;
    else ranges.push({ first: id, last: id });
  }
  return {
    text: ranges.slice(0, 12).map(({first, last}) => first === last ? String(first) : first + '–' + last).join(', '),
    summarized: ranges.length > 12,
  };
}
