<script lang="ts">
  import { onMount, type Snippet } from 'svelte';
  import type { Port } from '../../clients/typescript/public-v1.generated';
  import { controller, navigate, type Model } from './model';
  import { browserPreferenceStorage, label, type Locale } from './preferences';
  import {
    canReadPortFavorites, currentFavoritePortPage, favoriteFromPort, favoritePortOnPage, maxPortFavorites,
    portFavoriteStorageKey, readPortFavorites, samePortFavorite, savePortFavorites, type PortFavorite,
    type PortFavoriteVerification,
  } from './port-favorites';

  type RowAction = { saved: boolean; change: () => void };
  let { model, tick, locale, filter, children }: {
    model: Model; tick: number; locale: Locale; filter: string;
    children: Snippet<[(port: Port) => RowAction | null]>;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const storage = browserPreferenceStorage();
  const owner = $derived(model.sessionReady && canReadPortFavorites(model.session) ? model.session?.principal_id ?? null : null);
  const currentPage = $derived(owner ? currentFavoritePortPage(model.ports, tick) : null);
  let loadedOwner = $state<string | null>(null);
  let stored = $state<PortFavorite[]>([]);
  let feedback = $state('');
  let verifying = $state(false);
  let mounted = true;
  const favorites = $derived(owner && loadedOwner === owner ? stored : []);

  $effect(() => {
    loadedOwner = owner;
    stored = readPortFavorites(storage, owner);
    feedback = '';
  });

  onMount(() => {
    function updateFavorites(event: StorageEvent) {
      if (owner && event.storageArea === storage && (event.key === null || event.key === portFavoriteStorageKey(owner))) {
        stored = readPortFavorites(storage, owner);
        feedback = '';
      }
    }
    window.addEventListener('storage', updateFavorites);
    return () => {
      mounted = false;
      window.removeEventListener('storage', updateFavorites);
    };
  });

  function approvedScope() {
    const start = controller.state;
    const session = start.session;
    const active = () => {
      const current = controller.state;
      return mounted && owner === session?.principal_id && current.path === '/ports' &&
        current.query === start.query && current.sessionReady && canReadPortFavorites(current.session) &&
        current.session?.principal_id === session?.principal_id && current.session?.csrf_token === session?.csrf_token &&
        current.session?.request_epochs.management === session?.request_epochs.management;
    };
    return active() && session ? { principal: session.principal_id, active } : null;
  }

  async function change(favorite: PortFavorite, save: boolean) {
    const scope = approvedScope();
    if (!scope) return;
    const apply = () => {
      if (!scope.active() ||
        (save && !favoritePortOnPage(currentFavoritePortPage(controller.state.ports, performance.now()), favorite))) return;
      const current = readPortFavorites(storage, scope.principal);
      const exists = current.some(item => samePortFavorite(item, favorite));
      if (exists === save) { stored = current; return; }
      if (save && current.length >= maxPortFavorites) {
        feedback = t('Remove a favorite before adding another.', '请先移除一个收藏，再添加新的端口。');
        return;
      }
      const next = save ? [...current, favorite] : current.filter(item => !samePortFavorite(item, favorite));
      if (!savePortFavorites(storage, scope.principal, next)) {
        feedback = t('This browser could not save your favorites.', '当前浏览器无法保存收藏。');
        return;
      }
      stored = next;
      feedback = '';
    };
    try {
      if (navigator.locks) await navigator.locks.request(`ovs.port-favorites.v1.${scope.principal}`, apply);
      else apply();
    } catch {
      if (scope.active()) feedback = t('This browser could not save your favorites.', '当前浏览器无法保存收藏。');
    }
  }

  function rowAction(port: Port): RowAction | null {
    const favorite = favoriteFromPort(port);
    if (!storage || !owner || loadedOwner !== owner || !favorite || !favoritePortOnPage(currentPage, favorite)) return null;
    const saved = favorites.some(item => samePortFavorite(item, favorite));
    return { saved, change: () => { void change(favorite, !saved); } };
  }

  function verificationMessage(result: Exclude<PortFavoriteVerification, 'verified'>) {
    switch (result) {
      case 'withheld': return t('Current permissions do not allow this Port to be opened.', '当前权限无权打开该端口。');
      case 'missing': return t('This exact Port identity is unavailable in the current inventory.', '当前库存中无法访问该确切端口标识。');
      case 'changed': return t('The inventory context changed. Review the favorite again.', '库存范围已变更，请重新核对收藏。');
      case 'busy': return t('A favorite Port is already being verified.', '正在核对另一条端口收藏。');
      case 'unavailable': return t('Current evidence could not verify this Port.', '当前证据无法核实该端口。');
    }
  }

  async function open(favorite: PortFavorite) {
    const scope = approvedScope();
    if (!scope || verifying) return;
    verifying = true;
    feedback = '';
    try {
      const result = await controller.verifyFavoritePort(favorite);
      if (!scope.active() || !readPortFavorites(storage, scope.principal).some(item => samePortFavorite(item, favorite))) return;
      if (result === 'verified') navigate(`/ports/${favorite.id}`);
      else feedback = verificationMessage(result);
    } finally {
      verifying = false;
    }
  }
</script>

{#if owner && (favorites.length || feedback)}
  <section class="panel favorites" aria-labelledby="port-favorites-heading">
    <h2 id="port-favorites-heading">{t('Favorite Ports', '收藏的端口')}</h2>
    {#if feedback}<p class="notice" role="status">{feedback}</p>{/if}
    {#if favorites.length}
      <ul>
        {#each favorites as favorite (favorite.generation + favorite.id)}
          {@const port = favoritePortOnPage(currentPage, favorite)}
          {@const retained = currentPage && currentPage.instance_generation !== favorite.generation}
          {@const hidden = port && !`${port.name} ${port.management_id}`.toLowerCase().includes(filter.toLowerCase())}
          <li>
            {#if port}<strong>{port.name}</strong>
            {:else}<code>{favorite.id}</code>{/if}
            <small>
              {retained ? t('Previous OVS generation', '此前的 OVS 实例代次')
                : hidden ? t('Hidden by the current filter', '被当前筛选隐藏')
                : port ? t('On this inventory page', '在当前库存分页')
                : currentPage ? t('Outside the current inventory page', '当前库存分页之外')
                : t('Current inventory page unavailable', '当前库存分页不可用')}
            </small>
            <div class="actions">
              {#if !retained}
                <button type="button" disabled={verifying} onclick={() => void open(favorite)}
                  aria-label={t(`Verify and open favorite Port ${port?.name ?? favorite.id}`, `核实并打开收藏的端口 ${port?.name ?? favorite.id}`)}>
                  {t('Verify and open', '核实并打开')}
                </button>
              {/if}
              <button type="button" onclick={() => void change(favorite, false)}
                aria-label={t(`Remove favorite Port ${port?.name ?? favorite.id}`, `移除收藏的端口 ${port?.name ?? favorite.id}`)}>
                {t('Remove favorite', '移除收藏')}
              </button>
            </div>
          </li>
        {/each}
      </ul>
    {/if}
  </section>
{/if}
{@render children(rowAction)}

<style>
  .favorites ul { list-style: none; margin: 0; padding: 0; }
  .favorites li { padding-block: .75rem; overflow-wrap: anywhere; }
  .favorites li + li { border-top: 1px solid var(--border); }
</style>
