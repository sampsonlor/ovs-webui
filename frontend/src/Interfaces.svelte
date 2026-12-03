<script lang="ts">
  import { untrack } from 'svelte';
  import type { Model } from './model';
  import { controller, refPath } from './model';
  import { observation } from './interface-observation';
  import { nativeTypes } from './interface-query';
  import { has } from './policy';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let filter = $state(untrack(() => model.interfaceFilter));
  let limit = $state(String(untrack(() => model.interfaceLimit)));
  let typeChoice = $state('all');
  let customType = $state('');
  let linkState = $state('');
  let appliedQuery: string | undefined;
  const page = $derived(model.interfaces.value);
  const canReadType = $derived(has(model.session, 'configuration.read'));
  const bridgePath = $derived(refPath({kind: 'bridge', id: model.interfaceBridgeID}));
  $effect(() => {
    // Only a route change replaces draft controls. Background polling does not.
    const query = model.query;
    if (query === appliedQuery) return;
    appliedQuery = query;
    untrack(() => {
      const q = new URLSearchParams(query);
      filter = q.get('filter') ?? '';
      limit = q.get('limit') ?? '25';
      const type = q.get('native_type');
      typeChoice = type === null ? 'all' : type === '' ? 'empty' : nativeTypes.includes(type) ? `native:${type}` : 'custom';
      customType = type ?? '';
      linkState = q.get('link_state') ?? '';
    });
  });
  function search(event: SubmitEvent) {
    event.preventDefault();
    const nativeType = typeChoice === 'all' ? null : typeChoice === 'empty' ? '' : typeChoice === 'custom' ? customType : typeChoice.slice(7);
    controller.interfacePage(filter.trim(), Number(limit), '', {bridgeID: model.interfaceBridgeID, nativeType, linkState});
  }
  function clear() {
    filter = '';
    limit = '25';
    typeChoice = 'all';
    customType = '';
    linkState = '';
    controller.interfacePage('', 25, '', {bridgeID: '', nativeType: null, linkState: ''});
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Switching / Interfaces', '交换配置 / 接口')}</p>
    <h1>{t('Interfaces', '接口')}</h1>
    <p>{t('Inspect native Interface values and their Bridge → Port relationships.', '查看接口的原生字段及其关联的网桥和端口。')}</p>
  </div>
  <button onclick={() => controller.interfacePage()}>{t('Refresh inventory', '刷新清单')}</button>
</header>
<div class="summary" aria-label={t('Interface Bridge scope', '接口所属网桥范围')}>
  {#if model.interfaceBridgeID}
    <span>{t('Bridge scope:', '网桥范围：')}
      {#if bridgePath}<Link href={bridgePath}>{typeof model.resource.value?.name === 'string' ? model.resource.value.name : t('Selected Bridge', '所选网桥')}</Link>
      {:else}{t('Unresolved Bridge', '无法识别网桥')}{/if}
    </span>
    <button onclick={() => controller.interfacePage(undefined, undefined, '', {bridgeID: '', nativeType: model.interfaceNativeType, linkState: model.interfaceLinkState})}>{t('All Bridges', '全部网桥')}</button>
  {:else}<span>{t('All Bridges', '全部网桥')}</span>{/if}
  <Link href="/bridges">{t('Choose a Bridge →', '选择网桥 →')}</Link>
</div>
{#if model.interfaces.error === 'BRIDGE_SCOPE_NOT_FOUND'}
  <p class="notice warning" role="status">{t('The selected Bridge identity is no longer available. A same-name replacement is a different object. Choose a Bridge or clear this scope.', '所选网桥标识已失效，同名的替换网桥有独立标识。请选择网桥或清除当前范围。')}</p>
{/if}
<form class="inventory-filters" onsubmit={search}>
  <div class="filter-control">
    <label for="interface-filter">{t('Interface name', '接口名称')}</label>
    <input id="interface-filter" type="search" bind:value={filter} maxlength="1024" placeholder={t('Filter all observed Interfaces', '筛选观测到的所有接口')} />
  </div>
  <div class="filter-control">
    <label for="interface-type-filter">{t('Native type', '原生类型')}</label>
    <select id="interface-type-filter" bind:value={typeChoice} disabled={!canReadType}>
      <option value="all">{t('All native types', '全部原生类型')}</option>
      <option value="empty">{t('System default (empty type)', '系统默认（类型为空）')}</option>
      {#each nativeTypes as type}<option value={`native:${type}`}>{type}</option>{/each}
      <option value="custom">{t('Other exact native type', '其他原生类型（精确匹配）')}</option>
    </select>
    {#if typeChoice === 'custom'}
      <label for="interface-custom-type">{t('Exact native type', '精确原生类型')}</label>
      <input id="interface-custom-type" bind:value={customType} maxlength="64" required disabled={!canReadType} />
    {/if}
  </div>
  <div class="filter-control">
    <label for="interface-link-filter">{t('OVS link state', 'OVS 链路状态')}</label>
    <select id="interface-link-filter" bind:value={linkState}>
      <option value="">{t('All OVS link states', '全部 OVS 链路状态')}</option>
      <option value="up">{t('Up', '已连接')}</option>
      <option value="down">{t('Down', '已断开')}</option>
      <option value="unknown">{t('Unknown observation', '观测未知')}</option>
    </select>
  </div>
  <div class="filter-control">
    <label for="interface-limit">{t('Page size', '每页条数')}</label>
    <select id="interface-limit" bind:value={limit}>
      {#each [10, 25, 50, 100] as size}<option value={String(size)}>{observationNumber(size, locale)}</option>{/each}
    </select>
  </div>
  <button type="submit">{t('Apply filter', '应用筛选')}</button>
  <button type="button" onclick={clear}>{t('Clear filters', '清除筛选')}</button>
</form>
{#if !canReadType}
  <p class="notice">{t('Configuration read permission is required for native type filtering. Clear an existing type filter to review the permitted inventory.', '按原生类型筛选需要配置读取权限。清除已有的类型筛选即可查看授权清单。')}</p>
{/if}
<LoadNotice load={model.interfaces} {locale} />
{#if model.interfaces.error === 'CURSOR_EXPIRED'}
  <p class="notice warning">{t('The page snapshot changed or expired. Restart from the first page.', '分页快照已变更或过期，请从第一页重新查看。')}</p>
{/if}
{#if page}
  {@const count = observationNumber(page.items.length, locale)}
  {@const at = page.source?.observed_at}
  <div class="summary">
    <strong>{t(`${count} ${page.items.length === 1 ? 'Interface' : 'Interfaces'} on this page`, `本页 ${count} 个接口`)}</strong>
    <Status value={page.source?.freshness} text={observationStatus('observation', page.source?.freshness, locale)} />
    <Status value={page.availability} text={observationStatus('observation', page.availability, locale)} />
    <span>{t('Observed', '观测时间')}
      {#if at}<time datetime={at}>{formatTime(locale, at) ?? at}</time>{:else}{t('Unknown', '未知')}{/if}
    </span>
  </div>
  {#if page.source?.freshness !== 'fresh'}
    <p class="notice warning" role="status">{t('Stale observation. Refresh before relying on these values.', '观测已过期，请刷新后再参考这些数据。')}</p>
  {/if}
  <p class="muted query-summary">
    {#if model.interfaceFilter}{t(`Server name filter: ${model.interfaceFilter}. `, `服务端名称筛选：${model.interfaceFilter}。`)}{/if}
    {#if model.interfaceNativeType !== null}
      {@const type = model.interfaceNativeType || t('empty (system default)', '空值（系统默认）')}
      {t(`Exact native type: ${type}. `, `精确原生类型：${type}。`)}
    {/if}
    {#if model.interfaceLinkState}{t(`OVS link state: ${model.interfaceLinkState}. `, `OVS 链路状态：${model.interfaceLinkState}。`)}{/if}
    {t('Names use natural numeric ordering. Filters cover the server snapshot, including later pages. Coverage: selected OVSDB fields; Linux observations are available in detail only.', '名称按自然数字顺序排列，筛选覆盖服务端快照的全部页面。这里展示选定的 OVSDB 字段，Linux 观测可在详情中查看。')}
  </p>
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll the inventory.) -->
  <div class="table-scroll" tabindex="0" role="region" aria-label={t('Interfaces inventory', '接口清单')}>
    <table>
      <caption>{t('Native OVS Interface rows · page from one server snapshot', '原生 OVS 接口 · 同一服务端快照的分页')}</caption>
      <thead><tr>
        <th scope="col">{t('Interface', '接口')}</th><th scope="col">{t('Native type', '原生类型')}</th>
        <th scope="col">{t('Bridge / Port', '网桥 / 端口')}</th><th scope="col">{t('OVS state', 'OVS 状态')}</th>
        <th scope="col">MTU</th>{#if expert}<th scope="col">{t('Identity / source', '标识 / 来源')}</th>{/if}
      </tr></thead>
      <tbody>
      {#each page.items as item (item.management_id)}
        <tr>
          <th scope="row">
            <Link href={`/interfaces/${item.management_id}${model.query}`}>{item.name}</Link>
            <small>{item.local_interface === true ? t('Local internal Interface', '本地内部接口')
              : item.port_kind === 'bond' ? t('Bond member Interface', 'Bond 成员接口') : t('Port member Interface', '端口成员接口')}</small>
          </th>
          <td>{observation(item, 'type', locale)}</td>
          <td>
            {#if item.bridge_ref && refPath(item.bridge_ref)}
              <Link href={refPath(item.bridge_ref)!}>{t('Bridge', '网桥')} · {item.bridge_ref.id.slice(0, 8)}</Link>
            {:else}<span>{t('Bridge unknown', '网桥未知')}</span>{/if}
            <small><Link href={`/ports/${item.port_ref.id}`}>{t('Port', '端口')} · {item.port_ref.id.slice(0, 8)}</Link></small>
          </td>
          <td>{t('Admin:', '管理：')} {observation(item, 'admin_state', locale)}
            <small>{t('Link:', '链路：')} {observation(item, 'link_state', locale)}</small>
            <small>{t('OpenFlow port:', 'OpenFlow 端口：')} {observation(item, 'ofport', locale)}</small>
          </td>
          <td>{observation(item, 'mtu', locale)}<small>{t('Requested:', '请求值：')} {observation(item, 'mtu_request', locale)}</small></td>
          {#if expert}
            <td class="mono">{item.management_id}<small>{item.source.provider_id} · {item.source.confidence}</small>
              <small>{t('Ownership:', '管理权：')} {typeof item.ownership === 'string' ? item.ownership : t('unknown', '未知')}</small>
            </td>
          {/if}
        </tr>
      {:else}
        <tr><td colspan={expert ? 6 : 5}>{t('No Interfaces match this filter. This is an observed empty result.', '当前观测中没有符合此筛选条件的接口。')}</td></tr>
      {/each}
      </tbody>
    </table>
  </div>
  {#if expert}
    <details><summary>{t('Inventory coverage and snapshot', '清单覆盖范围与快照')}</summary>
      <p class="mono">{t('Snapshot', '快照')} {page.snapshot_id} · {t('generation', '代次')} {page.instance_generation ?? t('Unknown', '未知')}</p>
      <pre>{JSON.stringify(page.coverage, null, 2)}</pre>
    </details>
  {/if}
{/if}
<div class="actions">
  <button onclick={() => controller.interfacePage()}>{t('First page', '第一页')}</button>
  <button disabled={!page?.next_cursor} onclick={() => controller.interfacePage(model.interfaceFilter, model.interfaceLimit, page!.next_cursor!)}>{t('Next page', '下一页')}</button>
  {#if page}<span>{page.truncated ? t('More Interfaces exist in this snapshot.', '此快照还有更多接口。') : t('End of this snapshot.', '已到此快照的末尾。')}</span>{/if}
</div>
