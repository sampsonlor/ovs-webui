<script lang="ts">
  import Link from './Link.svelte';
  import VlanMembershipEditor from './VlanMembershipEditor.svelte';
  import { controller, navigate, type Model } from './model';
  import { searchURL } from './navigation-query';
  import { has } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import { canReviewVLANMembership } from './vlan-membership';
  import {
    canBrowseVlanPorts, explicitVlanMatch, explicitVlanRanges, portMembership,
    vlanNumber, vlanOverviewQuery, vlanOverviewURL,
  } from './vlan-overview';

  let { model, locale, expert, desktop }: { model: Model; locale: Locale; expert: boolean; desktop: boolean } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const permitted = $derived(canBrowseVlanPorts(model.session));
  const configuration = $derived(has(model.session, 'configuration.read'));
  const routeQuery = $derived(model.query);
  const query = $derived(vlanOverviewQuery(routeQuery));
  const exact = $derived(configuration ? vlanNumber(query.vlan) : null);
  const page = $derived(model.sessionReady && permitted && !query.invalid ? model.switchingVlans.value : null);
  const current = $derived(page?.availability === 'complete' && page.source.freshness === 'fresh');
  const entries = $derived(page?.ports.map(port => ({
    port, membership: configuration && port.native ? portMembership(port.native) : null,
  })) ?? []);
  const matched = $derived(exact === null ? entries : entries.filter(({membership}) =>
    membership && explicitVlanMatch(membership, exact)));
  const missing = $derived(entries.filter(({membership}) => !membership).length);
  const implicit = $derived(entries.filter(({membership}) =>
    membership?.trunks?.length === 0 || membership?.customers?.length === 0).length);
  const number = $derived(new Intl.NumberFormat(locale));
  let filter = $state('');
  let vlan = $state('');
  let invalid = $state(false);
  $effect(() => {
    filter = query.filter;
    vlan = query.vlan;
    invalid = false;
  });
  function submit(event: SubmitEvent) {
    event.preventDefault();
    const value = configuration ? vlan.trim() : '';
    const parsed = vlanNumber(value);
    invalid = value !== '' && parsed === null;
    if (!invalid) navigate(vlanOverviewURL(filter.trim(), parsed === null ? '' : String(parsed)));
  }
  function vlanStatus(state: string, knownShape: boolean) {
    if (!configuration || state === 'withheld') return t('Withheld by current permissions', '当前权限无权查看');
    if (state === 'unsupported' || knownShape) return t('Unsupported native VLAN mode', '原生 VLAN 模式不受支持');
    if (state === 'unavailable') return t('Unavailable', '不可用');
    return t('Current VLAN fields unknown', '当前 VLAN 字段未知');
  }
  function tagRole(mode: string) {
    if (mode === 'dot1q-tunnel') return t('Service', '服务');
    if (mode === 'access') return t('Access', '接入');
    return t('Native', '原生');
  }
</script>

{#snippet vlanSet(ids: readonly number[] | null, customer: boolean)}
  {#if ids === null}
    {t('Not used in this mode', '此模式下不使用')}
  {:else if ids.length === 0}
    {customer ? t('All customer VLANs · implicit', '所有客户 VLAN · 隐式') : t('All VLANs · implicit', '所有 VLAN · 隐式')}
  {:else}
    {@const ranges = explicitVlanRanges(ids)}
    {ranges.text}
    {#if ranges.summarized}
      {#if exact !== null && ids.includes(exact)}<small>{t(`Includes VLAN ${exact}.`, `包含 VLAN ${exact}。`)}</small>{/if}
      <small>{t('First 12 ranges shown. Open the Port for its full configuration.', '仅显示前 12 个区间，可打开端口查看完整配置。')}</small>
    {/if}
  {/if}
{/snippet}

<header class="page-heading">
  <div>
    <h1>{t('VLANs', 'VLAN')}</h1>
    <p>{t('Review native VLAN configuration by Port. Runtime forwarding requires separate evidence.', '按端口查看原生 VLAN 配置。实际转发需查阅运行证据。')}</p>
  </div>
  <button type="button" onclick={() => controller.refresh()} disabled={!model.sessionReady}>{t('Refresh', '刷新')}</button>
</header>

{#if model.sessionReady && permitted}
  <form class="actions vlan-filters" onsubmit={submit}>
    <div>
      <label for="vlan-port-filter">{t('Filter by Port name', '按端口名称筛选')}</label>
      <input id="vlan-port-filter" type="search" bind:value={filter} maxlength="128" />
    </div>
    {#if configuration}
      <div>
        <label for="vlan-exact-filter">{t('Exact VLAN on this page', '本页精确 VLAN')}</label>
        <input id="vlan-exact-filter" inputmode="numeric" bind:value={vlan} maxlength="4" aria-describedby="vlan-exact-scope" />
      </div>
    {/if}
    <button type="submit">{t('Filter', '筛选')}</button>
  </form>
  {#if configuration}
    <p class="muted" id="vlan-exact-scope">{t('Exact VLAN matches use explicit IDs on the current Port page. Implicit sets are shown separately.', '精确匹配仅使用当前端口页的显式 VLAN 标识，隐式集合单独显示。')}</p>
  {/if}
  {#if invalid}<p class="notice warning" role="alert">{t('Enter a VLAN number from 0 to 4095.', '请输入 0 到 4095 的 VLAN 编号。')}</p>{/if}
{/if}

{#if !model.sessionReady}
  <p class="notice" role="status">{t('Current session unavailable.', '当前会话不可用。')}</p>
{:else if !permitted}
  <p class="notice" role="status">{t('Permission denied.', '权限不足。')}</p>
{:else if query.invalid}
  <p class="notice" role="status">{t('This VLAN view has an invalid filter or page link.', '此 VLAN 视图的筛选条件或分页链接无效。')}
    <Link href={vlanOverviewURL(query.filter)}>{t('Reset VLAN and page', '重置 VLAN 与分页')}</Link>
  </p>
{:else if model.switchingVlans.status === 'loading'}
  <p class="notice" role="status">{t('Loading Port VLAN evidence…', '正在加载端口 VLAN 证据…')}</p>
{:else if !page || !current}
  <div class="notice" role="status">
    <p>{t('Current Port VLAN evidence is unavailable.', '当前端口 VLAN 证据不可用。')}</p>
    {#if page?.reason || model.switchingVlans.error}<p class="mono">{page?.reason || model.switchingVlans.error}</p>{/if}
    {#if query.cursor}<Link href={vlanOverviewURL(query.filter, query.vlan)}>{t('Return to first page', '返回第一页')}</Link>{/if}
  </div>
{:else}
  {#if desktop && canReviewVLANMembership(model.session)}
    {#key `${model.session?.principal_id}:${model.session?.request_epochs.workspace}:${model.query}`}
      <VlanMembershipEditor ports={matched.map(({port}) => port)} {model} {locale} {desktop} />
    {/key}
  {/if}
  <section class="panel">
    <h2>{t('Port VLAN memberships', '端口 VLAN 成员关系')}</h2>
    {#if !configuration}
      <p class="notice" role="status">{t('VLAN configuration is withheld by current permissions.', '当前权限无权查看 VLAN 配置。')}</p>
    {:else if exact !== null}
      <p class="actions">
        <Link href={vlanOverviewURL(query.filter)}>{t('Clear exact VLAN filter', '清除精确 VLAN 筛选')}</Link>
        <Link href={searchURL(`VLAN ${exact} ·`, 'vlan')}>{t('Search VLAN entries across inventory', '在清单中搜索 VLAN 条目')}</Link>
      </p>
      {#if implicit}
        <p>{t(`${number.format(implicit)} Port records on this page use an implicit set. Clear the exact filter to review them.`, `本页有 ${number.format(implicit)} 条端口记录使用隐式集合，可清除精确筛选后查看。`)}</p>
      {/if}
    {/if}
    {#if configuration && missing}
      <p class="notice" role="status">{t(`Partial evidence. VLAN fields are unavailable or unsupported for ${number.format(missing)} Port records on this page.`, `证据不完整。本页有 ${number.format(missing)} 条端口记录缺少可用或受支持的 VLAN 字段。`)}</p>
    {/if}
    {#if expert}
      <p class="muted">{page.source.provider_id} · {page.source.authority} · {formatTime(locale, page.source.observed_at) ?? t('Unknown time', '时间未知')}</p>
    {/if}
    {#if matched.length === 0}
      <p role="status">{exact === null ? t('No Ports match this view.', '没有符合当前条件的端口。') : t('No explicit VLAN matches on this page.', '本页没有显式 VLAN 匹配。')}</p>
    {:else}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll the VLAN review table.) -->
      <div class="table-scroll" tabindex="0" role="region" aria-label={t('Port VLAN membership table', '端口 VLAN 成员关系表')}>
        <table>
          <thead><tr>
            <th scope="col">{t('Port / Bridge', '端口 / 网桥')}</th>
            <th scope="col">{t('VLAN mode', 'VLAN 模式')}</th>
            <th scope="col">{t('Assigned tag', '分配标签')}</th>
            <th scope="col">{t('Trunk VLANs', '中继 VLAN')}</th>
            <th scope="col">{t('Customer VLANs', '客户 VLAN')}</th>
          </tr></thead>
          <tbody>{#each matched as {port, membership} (port.id)}
            <tr>
              <th scope="row">
                <Link href={`/switching/ports/${port.id}`}>{port.name}</Link>
                <small><Link href={`/switching/bridges/${port.bridge.id}`}>{typeof port.bridge.name === 'string' ? port.bridge.name : port.bridge.id.slice(0, 8)}</Link></small>
                {#if expert}<small class="mono">{port.id}</small>{/if}
              </th>
              {#if membership}
                <td>{membership.mode}{#if membership.defaultMode}<small>{t('OVS default', 'OVS 默认')}</small>{/if}</td>
                <td>{membership.tag === null ? '—' : `${tagRole(membership.mode)} · ${membership.tag}`}</td>
                <td>{@render vlanSet(membership.trunks, false)}</td>
                <td>{@render vlanSet(membership.customers, true)}</td>
              {:else}
                <td colspan="4">{vlanStatus(port.availability, port.native !== null)}
                  {#if configuration && expert && port.native}<small class="mono">{port.native.vlan_mode}</small>{/if}
                  {#if expert && port.reason}<small class="mono">{port.reason}</small>{/if}
                </td>
              {/if}
            </tr>
          {/each}</tbody>
        </table>
      </div>
    {/if}
    {#if page.truncated}<p class="muted">{t('More Ports are available. The exact VLAN filter applies separately on each page.', '还有更多端口。精确 VLAN 筛选分别应用于各页。')}</p>{/if}
    <nav class="actions" aria-label={t('Port VLAN pages', '端口 VLAN 分页')}>
      {#if query.cursor}<Link href={vlanOverviewURL(query.filter, query.vlan)}>{t('First page', '第一页')}</Link>{/if}
      {#if page.next}<Link href={vlanOverviewURL(query.filter, query.vlan, page.next)}>{t('Next page', '下一页')}</Link>{/if}
    </nav>
  </section>
{/if}

<style>
  .vlan-filters { align-items: end; }
  table { min-width: 42rem; }
  td small, th small { display: block; margin-block-start: 0.25rem; }
</style>
