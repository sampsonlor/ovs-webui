import type {
  NavigationCoverage,
  NavigationLocalTopology,
  NavigationSearchGroup,
  NavigationSearchHit,
  NavigationSearchPage,
  NavigationTopologyNode,
  ResourceRef,
  Session,
  Source,
} from '../../clients/typescript/public-v1.generated';
import { has } from './policy.ts';

export const searchRoute = '/search';
export const localTopologyRoute = '/visibility/local-topology';
const limit = 25;
export type SearchKind = NavigationSearchHit['resource_kind'];
const kinds: readonly SearchKind[] = ['bridge', 'port', 'interface', 'vlan', 'mac', 'ip', 'job', 'event', 'audit'];
type NativeKind = 'bridge' | 'port' | 'interface';
export type TopologyAnchor = ResourceRef & { kind: NativeKind };
export type QuerySource = Source;
export type SearchPage = Omit<NavigationSearchPage, 'groups'> & {
  groups: (NavigationSearchGroup & { kind: SearchKind })[];
};
type TopologyNode = Omit<NavigationTopologyNode, 'resource_ref'> & { resource_ref: TopologyAnchor };
export type LocalTopology = Omit<NavigationLocalTopology, 'anchor' | 'nodes'> & {
  anchor: TopologyNode | null; nodes: TopologyNode[];
};

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const managementID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const nativeKind = (kind: unknown): kind is NativeKind =>
  kind === 'bridge' || kind === 'port' || kind === 'interface';
const searchKind = (kind: unknown): kind is SearchKind =>
  kinds.some((candidate) => kind === candidate);
const record = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === 'object' && !Array.isArray(value);
const text = (value: unknown, max: number): value is string =>
  typeof value === 'string' && value.length > 0 && value.length <= max;
const tagged = (value: unknown, pattern: RegExp): value is string =>
  typeof value === 'string' && pattern.test(value);
const cursorValue = (value: unknown): value is string => tagged(value, /^[A-Za-z0-9_-]{1,4096}$/);
const optional = (value: unknown): value is string | undefined => value === undefined || text(value, 128);
const allowedHit = {
  bridge: 'bridge', port: 'port', interface: 'interface', vlan: 'port',
  mac: 'endpoint', ip: 'endpoint', job: 'job', event: 'event', audit: 'audit',
} satisfies Record<SearchKind, string>;

export function canOpenSearch(session: Session | null) { return has(session, 'state.read'); }
export function canOpenTopology(session: Session | null) {
  return has(session, 'state.read') && has(session, 'inventory.read');
}
export function searchQuery(query: string) {
  const params = new URLSearchParams(query);
  const input = (params.get('q') ?? '').trim();
  const kind = params.get('kind');
  const cursor = params.get('cursor');
  const term = input.length <= 256 && !/[\p{Cc}\p{Cf}]/u.test(input) ? input : '';
  return { term, kind: searchKind(kind) ? kind : null, cursor: cursorValue(cursor) ? cursor : '' };
}
function searchParams(term: string, kind: SearchKind | null, cursor: string) {
  const params = new URLSearchParams();
  if (term) params.set('q', term);
  if (kind) params.set('kind', kind);
  if (cursorValue(cursor)) params.set('cursor', cursor);
  return params;
}
export function searchURL(term: string, kind: SearchKind | null = null, cursor = '') {
  const params = searchParams(term, kind, cursor);
  return searchRoute + (params.size ? '?' + params : '');
}
export function searchEndpoint(query: string): string | null {
  const selection = searchQuery(query);
  if (!selection.term) return null;
  const params = searchParams(selection.term, selection.kind, selection.cursor);
  params.set('limit', String(limit));
  return searchRoute + '?' + params;
}

export function topologyAnchor(ref: ResourceRef | null): TopologyAnchor | null {
  return ref && nativeKind(ref.kind) && managementID.test(ref.id) ? { kind: ref.kind, id: ref.id } : null;
}
export function topologySelection(query: string): TopologyAnchor | null {
  const params = new URLSearchParams(query);
  return topologyAnchor({ kind: params.get('kind') ?? '', id: params.get('id') ?? '' });
}
export function topologyURL(anchor: TopologyAnchor, path = localTopologyRoute) {
  return path + '?' + new URLSearchParams({ kind: anchor.kind, id: anchor.id });
}
export function topologyEndpoint(query: string): string | null {
  const anchor = topologySelection(query);
  return anchor ? topologyURL(anchor, '/topology') : null;
}
const equal = (left: ResourceRef, right: ResourceRef) => left.kind === right.kind && left.id === right.id;
const key = (ref: ResourceRef) => ref.kind + ':' + ref.id;

function source(value: unknown): value is QuerySource {
  return record(value) && text(value.provider_id, 128) && text(value.authority, 128) &&
    text(value.freshness, 32) && text(value.confidence, 32) &&
    (value.observed_at === null || text(value.observed_at, 64));
}
function coverage(value: unknown): value is NavigationCoverage {
  return record(value) && text(value.kind, 32) && text(value.availability, 32) &&
    optional(value.reason) && typeof value.truncated === 'boolean' && source(value.source);
}
function reference(value: unknown): value is ResourceRef {
  return record(value) && text(value.kind, 32) && tagged(value.id, managementID);
}
function readProjection(value: Record<string, unknown>) {
  return tagged(value.id, managementID) && tagged(value.sequence, /^[0-9]{1,20}$/) &&
    text(value.state, 128) && source(value.source) && Array.isArray(value.allowed_actions) && !value.allowed_actions.length;
}
function hit(value: unknown): value is NavigationSearchHit {
  return record(value) && searchKind(value.resource_kind) &&
    readProjection(value) && text(value.label, 256) &&
    reference(value.resource_ref) && value.resource_ref.kind === allowedHit[value.resource_kind] &&
    (value.instance_generation === null || tagged(value.instance_generation, managementID)) &&
    (nativeKind(value.resource_kind) ? tagged(value.ovs_uuid, uuid) && value.instance_generation !== null : value.ovs_uuid === null);
}
export function checkedSearch(value: unknown): SearchPage | null {
  if (!record(value) || !tagged(value.snapshot_id, managementID) ||
      (value.instance_generation !== null && !tagged(value.instance_generation, managementID)) ||
      !Array.isArray(value.items) || value.items.length > limit || !value.items.every(hit) ||
      !Array.isArray(value.groups) || value.groups.length > kinds.length || typeof value.truncated !== 'boolean' ||
      (value.next_cursor !== null && !cursorValue(value.next_cursor))) return null;
  if (!value.groups.every((item) => record(item) && searchKind(item.kind) &&
      typeof item.matched === 'number' && Number.isSafeInteger(item.matched) && item.matched >= 0 &&
      (item.sources === undefined || Array.isArray(item.sources) && item.sources.length <= 8 && item.sources.every(coverage)) &&
      coverage(item))) return null;
  const groups = new Set(value.groups.map((item) => item.kind));
  const evidence = new Set(['job', 'event', 'audit']);
  const ids = new Set(value.items.map((item) => item.resource_kind + ':' + item.id));
  if (groups.size !== value.groups.length || ids.size !== value.items.length || value.items.some((item) =>
      !groups.has(item.resource_kind) ||
      (evidence.has(item.resource_kind) ? item.instance_generation !== null
        : item.instance_generation === null || item.instance_generation !== value.instance_generation))) return null;
  return value as SearchPage;
}

function node(value: unknown): value is TopologyNode {
  return record(value) && reference(value.resource_ref) && nativeKind(value.resource_ref.kind) &&
    text(value.name, 256) && source(value.source) &&
    tagged(value.instance_generation, managementID) && tagged(value.ovs_uuid, uuid);
}
export function checkedTopology(value: unknown, anchor: TopologyAnchor): LocalTopology | null {
  if (!record(value) || value.scope !== 'one-hop-local' || value.resource_kind !== 'local-topology' ||
      !readProjection(value) || !text(value.availability, 32) ||
      !optional(value.reason) || typeof value.truncated !== 'boolean' ||
      !Array.isArray(value.nodes) || value.nodes.length > 33 || !value.nodes.every(node) ||
      !Array.isArray(value.links) || value.links.length > 32 ||
      !Array.isArray(value.observations) || value.observations.length > 32 ||
      !Array.isArray(value.sources) || value.sources.length > 3 || !value.sources.every(coverage)) return null;
  if (value.anchor === null) {
    if (value.instance_generation !== null || value.nodes.length || value.links.length || value.observations.length ||
        value.availability === 'complete') return null;
    return value as LocalTopology;
  }
  if (!node(value.anchor) || !equal(value.anchor.resource_ref, anchor) || value.anchor.instance_generation !== value.instance_generation ||
      value.nodes.some((item) => item.instance_generation !== value.instance_generation)) return null;
  const refs = new Set(value.nodes.map((item) => key(item.resource_ref)));
  if (refs.size !== value.nodes.length || !refs.has(key(anchor))) return null;
  if (!value.links.every((item) => record(item) && reference(item.from) && reference(item.to) &&
      refs.has(key(item.from)) && refs.has(key(item.to)) && source(item.source) &&
      (equal(item.from, anchor) || equal(item.to, anchor)) &&
      (item.kind === 'bridge-port' && item.from.kind === 'bridge' && item.to.kind === 'port' ||
        item.kind === 'port-interface' && item.from.kind === 'port' && item.to.kind === 'interface'))) return null;
  if (!value.observations.every((item) => record(item) && reference(item.resource_ref) &&
      (item.resource_ref.kind === 'neighbor' || item.resource_ref.kind === 'lldp_neighbor') &&
      anchor.kind === 'interface' && reference(item.interface_ref) && equal(item.interface_ref, anchor) &&
      text(item.label, 256) && text(item.state, 128) && source(item.source))) return null;
  return value as LocalTopology;
}
