<script lang="ts">
  import type { ResourceRef } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import { controller, navigate, type Model } from './model';
  import { observationStatus } from './management-observation';
  import { has } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import { bondQuery, bondURL, bondsRoute, inventoryTables, switchingRoute } from './switching-read';
  import { vlanOverviewRoute } from './vlan-overview';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const isBonds = $derived(model.path === bondsRoute);
  const permitted = $derived(has(model.session, 'inventory.read') && (!isBonds || has(model.session, 'state.read')));
  const load = $derived(isBonds ? model.switchingBonds : model.switchingOverview);
  const overview = $derived(!isBonds && model.sessionReady && permitted ? model.switchingOverview.value : null);
  const bonds = $derived(isBonds && model.sessionReady && permitted ? model.switchingBonds.value : null);
  const routeQuery = $derived(model.query);
  const query = $derived(bondQuery(routeQuery));
  let filter = $state('');
  $effect(() => { filter = query.filter; });
  const numbers = $derived(new Intl.NumberFormat(locale));
  const configuration = $derived(has(model.session, 'configuration.read'));
  const views = [
    { title: 'Bridges', zh: '网桥', path: '/switching/bridges' },
    { title: 'Ports', zh: '端口', path: '/switching/ports' },
    { title: 'Interfaces', zh: '接口', path: '/switching/interfaces' },
  ];
  const statesZh: Record<string, string> = {
    unknown: '未知',
    confirmed: '已核对',
    'reconciliation-required': '需要重新核对',
    'complete-for-selected-columns': '已覆盖选定列',
  };
  const reasonsZh: Record<string, string> = {
    OVSDB_RESYNCING: '正在等待当前 OVSDB 观测。',
    OVSDB_UNAVAILABLE: 'OVSDB 提供方不可用。',
    OVSDB_OBSERVATION_EXPIRED: 'OVSDB 观测已过期。',
    INSTANCE_RECONCILIATION_REQUIRED: '需要重新核对 OVS 实例身份。',
    MANAGEMENT_RECOVERY_RECONCILIATION_REQUIRED: '恢复后需要核对管理数据。',
    CURSOR_EXPIRED: '观察快照已变更或过期，请返回第一页。',
    RESPONSE_SHAPE_INVALID: '无法验证当前清单响应。',
  };
  function availability(value: string) {
    if (value === 'complete') return t('Available', '可用');
    if (value === 'degraded') return t('Degraded', '已降级');
    if (value === 'unavailable') return t('Unavailable', '不可用');
    return t(value, '未知');
  }
  function evidenceState(value: string) {
    return t(value, Object.hasOwn(statesZh, value) ? statesZh[value] : '未知');
  }
  function reason(code: string) {
    return t(code, Object.hasOwn(reasonsZh, code) ? reasonsZh[code] : '当前观测原因未知。');
  }
  function name(ref: ResourceRef) {
    return typeof ref.name === 'string' && ref.name ? ref.name : ref.id.slice(0, 8);
  }
  function configured(value: string) {
    if (!configuration) return t('Withheld', '无权查看');
    return value === 'unknown' || !value ? t('Unknown', '未知') : value;
  }
  function submit(event: SubmitEvent) {
    event.preventDefault();
    navigate(bondURL(filter.trim()));
  }
</script>

<header class="page-heading">
  <div>
    {#if isBonds}
      <h1>{t('Bonds & LACP', '聚合端口与 LACP')}</h1>
      <p>{t('Inspect Bond Ports, member Interfaces and configured LACP mode.', '查看聚合端口、成员接口和已配置的 LACP 模式。')}</p>
    {:else}
      <h1>{t('Switching Overview', '交换概览')}</h1>
      <p>{t('Inspect the current local OVS inventory.', '查看当前本地 OVS 清单。')}</p>
    {/if}
  </div>
  <button type="button" onclick={() => controller.refresh()} disabled={!model.sessionReady}>{t('Refresh', '刷新')}</button>
</header>

{#if model.sessionReady && permitted}
  <nav class="actions" aria-label={t('Switching inventory views', '交换清单页面')}>
    {#if isBonds}<Link href={switchingRoute}>{t('Switching Overview', '交换概览')}</Link>{/if}
    {#if has(model.session, 'state.read')}
      {#each views as view}<Link href={view.path}>{t(view.title, view.zh)}</Link>{/each}
      <Link href={vlanOverviewRoute}>{t('VLANs', 'VLAN')}</Link>
      {#if !isBonds}<Link href={bondsRoute}>{t('Bonds & LACP', '聚合端口与 LACP')}</Link>{/if}
    {/if}
  </nav>
  {#if isBonds}
    <form class="actions" onsubmit={submit}>
      <label for="bond-filter">{t('Filter Bond Ports by name', '按名称筛选聚合端口')}</label>
      <input id="bond-filter" type="search" bind:value={filter} maxlength="128" />
      <button type="submit">{t('Filter', '筛选')}</button>
    </form>
  {/if}
{/if}

{#if !model.sessionReady}
  <p class="notice" role="status">{t('Current session unavailable.', '当前会话不可用。')}</p>
{:else if !permitted}
  <p class="notice" role="status">{t('Permission denied.', '权限不足。')}</p>
{:else if load.status === 'loading'}
  <p class="notice" role="status">{t('Loading current OVS inventory…', '正在加载当前 OVS 清单…')}</p>
{:else if load.status !== 'ready'}
  <div class="notice" role="status">
    <p>{t('Current OVS inventory is unavailable.', '当前 OVS 清单不可用。')}</p>
    {#if load.error}<p title={load.error}>{reason(load.error)}{#if locale === 'zh-CN'} <code>{load.error}</code>{/if}</p>{/if}
    {#if isBonds && query.cursor}<Link href={bondURL(query.filter)}>{t('Return to first page', '返回第一页')}</Link>{/if}
  </div>
{:else if overview}
  {@const displayedTime = formatTime(locale, overview.source.observed_at)}
  <section class="panel" aria-label={t('OVS inventory evidence', 'OVS 清单证据')}>
    <h2>{t('OVS inventory', 'OVS 清单')}</h2>
    <dl>
      <dt>{t('Status', '状态')}</dt><dd title={overview.availability}>{availability(overview.availability)}</dd>
      <dt>{t('Observed', '观测时间')}</dt>
      <dd>
        {#if displayedTime && overview.source.observed_at}
          <time datetime={overview.source.observed_at}>{displayedTime}</time>
        {:else}{t('Unknown', '未知')}{/if}
      </dd>
      {#if expert}
        <dt>{t('Source', '来源')}</dt><dd>{overview.source.provider_id} · {observationStatus(overview.source.freshness, locale)}</dd>
        <dt>{t('Instance reconciliation', '实例核对')}</dt><dd title={overview.reconciliation}>{evidenceState(overview.reconciliation)}</dd>
        <dt>{t('Instance generation', '实例代次')}</dt><dd class="mono">{overview.generation ?? t('Unknown', '未知')}</dd>
        <dt>{t('Observation coverage', '观测覆盖')}</dt><dd title={overview.coverage}>{evidenceState(overview.coverage)}</dd>
      {/if}
    </dl>
    {#if overview.reason}
      <p class="notice" role="status" title={overview.reason}>{reason(overview.reason)}
        {#if expert && locale === 'zh-CN'}<code>{overview.reason}</code>{/if}
      </p>
    {/if}
    {#if Object.keys(overview.rows).length}
      <h3>{t('Rows in the current native observation', '当前原生观测中的记录数')}</h3>
      <dl>
        {#each inventoryTables as kind, index}
          {@const count = overview.rows[kind]}
          <dt>{t(views[index].title, views[index].zh)}</dt>
          <dd>{count === undefined ? t('Unknown', '未知') : numbers.format(count)}</dd>
        {/each}
      </dl>
    {/if}
  </section>
{:else if bonds}
  <section class="panel">
    <h2 id="current-bonds">{t('Bond Ports', '聚合端口')}</h2>
    {#if bonds.availability !== 'complete' || bonds.source.freshness !== 'fresh'}
      <p class="notice" role="status" title={bonds.reason}>
        {t('Current Bond evidence is unavailable.', '当前聚合端口证据不可用。')}
        {#if bonds.reason}{reason(bonds.reason)}{#if expert && locale === 'zh-CN'} <code>{bonds.reason}</code>{/if}{/if}
      </p>
    {:else if bonds.items.length === 0}
      <p role="status">{t('No Bond Ports match this view.', '没有符合当前条件的聚合端口。')}</p>
    {:else}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll the inventory table.) -->
      <div class="table-scroll" role="region" aria-labelledby="current-bonds" tabindex="0">
        <table>
          <thead><tr>
            <th scope="col">{t('Bond Port', '聚合端口')}</th>
            <th scope="col">{t('Bridge', '网桥')}</th>
            <th scope="col">{t('Member Interfaces', '成员接口')}</th>
            <th scope="col">{t('Bond mode', '聚合模式')}</th>
            <th scope="col">{t('LACP setting', 'LACP 配置')}</th>
          </tr></thead>
          <tbody>
            {#each bonds.items as bond (bond.management_id)}
              <tr>
                <th scope="row"><Link href={`/switching/ports/${bond.management_id}`}>{bond.name}</Link>
                  {#if expert}<small class="mono">{bond.management_id}</small>{/if}
                </th>
                <td><Link href={`/switching/bridges/${bond.bridge_ref.id}`}>{name(bond.bridge_ref)}</Link></td>
                <td><ul>{#each bond.member_refs as member}
                  <li><Link href={`/switching/interfaces/${member.id}`}>{name(member)}</Link></li>
                {/each}</ul></td>
                <td>{configured(bond.bond_mode)}</td>
                <td>{configured(bond.lacp)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    {#if bonds.availability === 'complete' && bonds.source.freshness === 'fresh'}
      <div class="actions">
        {#if query.cursor}<Link href={bondURL(query.filter)}>{t('First page', '第一页')}</Link>{/if}
        {#if bonds.next_cursor}<Link href={bondURL(query.filter, bonds.next_cursor)}>{t('Next page', '下一页')}</Link>{/if}
      </div>
    {/if}
  </section>
{/if}

<style>
  form input { max-inline-size: 25rem; }
  td ul { padding-inline-start: 1.25rem; margin-block: 0; }
</style>
