import type { Port, PortsPage, Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import type { Load } from './model.ts';
import { has } from './policy.ts';

export type PortFavorite = { id: string; generation: string };
export type PortFavoriteVerification = 'verified' | 'withheld' | 'missing' | 'unavailable' | 'changed' | 'busy';
type FavoriteStorage = Pick<Storage, 'getItem' | 'setItem'>;
export const maxPortFavorites = 32;
const freshnessMs = 5_000;

export function canReadPortFavorites(session: Session | null): boolean {
  return has(session, 'state.read') && has(session, 'inventory.read') && isManagementID(session?.principal_id);
}

export function portFavoriteStorageKey(principal: string | null): string | null {
  return isManagementID(principal) ? `ovs.port-favorites.v1.${principal}` : null;
}

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

export function isPortFavorite(value: unknown): value is PortFavorite {
  return record(value) && isManagementID(value.id) && isManagementID(value.generation);
}

export function samePortFavorite(first: PortFavorite, second: PortFavorite): boolean {
  return first.id === second.id && first.generation === second.generation;
}

export function readPortFavorites(storage: FavoriteStorage | null, principal: string | null): PortFavorite[] {
  const key = portFavoriteStorageKey(principal);
  if (!storage || !key) return [];
  try {
    const text = storage.getItem(key);
    if (!text || text.length > 4096) return [];
    const raw: unknown = JSON.parse(text);
    if (!Array.isArray(raw)) return [];
    const saved: PortFavorite[] = [];
    for (const value of raw.slice(0, maxPortFavorites)) {
      if (isPortFavorite(value) && !saved.some(item => samePortFavorite(item, value)))
        saved.push({ id: value.id, generation: value.generation });
    }
    return saved;
  } catch {
    return [];
  }
}

export function savePortFavorites(storage: FavoriteStorage | null, principal: string | null, favorites: readonly PortFavorite[]): boolean {
  const key = portFavoriteStorageKey(principal);
  if (!storage || !key || favorites.length > maxPortFavorites || !favorites.every(isPortFavorite)) return false;
  try {
    storage.setItem(key, JSON.stringify(favorites.map(({ id, generation }) => ({ id, generation }))));
    return true;
  } catch {
    return false;
  }
}

function freshInventorySource(value: unknown): boolean {
  return record(value) && value.provider_id === 'ovsdb' && value.authority === 'ovsdb' &&
    value.freshness === 'fresh' && value.confidence === 'proven' &&
    typeof value.observed_at === 'string' && Number.isFinite(Date.parse(value.observed_at));
}

export function currentFavoritePortPage(load: Load<PortsPage>, now: number): PortsPage | null {
  const page = load.value;
  return load.status === 'ready' && now - load.received <= freshnessMs && page?.availability === 'complete' &&
    isManagementID(page.snapshot_id) && isManagementID(page.instance_generation) && Array.isArray(page.items) &&
    freshInventorySource(page.source) ? page : null;
}

export function favoriteFromPort(port: Port): PortFavorite | null {
  return isManagementID(port.management_id) && isManagementID(port.instance_generation)
    ? { id: port.management_id, generation: port.instance_generation }
    : null;
}

export function verifiedFavoritePort(value: unknown, favorite: PortFavorite): boolean {
  return isPortFavorite(favorite) && record(value) && value.id === favorite.id && value.management_id === favorite.id &&
    value.instance_generation === favorite.generation && value.resource_kind === 'port' &&
    typeof value.name === 'string' && value.name.length > 0 && freshInventorySource(value.source);
}

export function favoritePortOnPage(page: PortsPage | null, favorite: PortFavorite): Port | null {
  if (!page || page.instance_generation !== favorite.generation) return null;
  const matches = page.items.filter(item => item?.management_id === favorite.id);
  return matches.length === 1 && verifiedFavoritePort(matches[0], favorite) ? matches[0] : null;
}
