<script lang="ts">
  import { untrack } from 'svelte';
  import type { Neighbor, NeighborPage } from '../../clients/typescript/public-v1.generated';
  import { controller, navigate, refPath, type Model } from './model';
  import Link from './Link.svelte';
  import ObservationBadge from './ObservationBadge.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import { neighborFamily, neighborScopes, neighborsPath, neighborsReason, neighborsRoute } from './neighbors';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const number = (value: number | null | undefined, fallback?: string) => observationNumber(value, locale, fallback);
  const detail = $derived(model.path.startsWith(neighborsRoute + '/'));
  const observedItem = $derived(detail && model.resource.status === 'ready' ? model.resource.value as unknown as Neighbor | null : null);
  const item = $derived(observedItem?.source.freshness === 'fresh' ? observedItem : null);
  const page = $derived(!detail && model.resource.status === 'ready' ? model.resource.value as unknown as NeighborPage | null : null);
  const source = $derived(observedItem?.source ?? page?.source);
  const currentPage = $derived(page && model.resource.status === 'ready' && page.source?.freshness === 'fresh' &&
    (page.availability === 'complete' || page.availability === 'degraded'));
  const rows = $derived(currentPage && page ? page.items as Neighbor[] : []);
  let querySnapshot: string | undefined;
  let filter = $state(untrack(() => new URLSearchParams(model.query).get('filter') ?? ''));
  let family = $state('');
  let limit = $state('25');
  let scopes = $state({ bridge_id: '', port_id: '', interface_id: '' });

  $effect(() => {
    if (model.query === querySnapshot) return;
    querySnapshot = model.query;
    const params = new URLSearchParams(model.query);
    filter = params.get('filter') ?? '';
    family = params.get('family') ?? '';
    limit = params.get('limit') ?? '25';
    scopes = {
      bridge_id: params.get('bridge_id') ?? '',
      port_id: params.get('port_id') ?? '',
      interface_id: params.get('interface_id') ?? '',
    };
  });

  function search(event: SubmitEvent) {
    event.preventDefault();
    const params = new URLSearchParams({ limit });
    if (filter.trim()) params.set('filter', filter.trim());
    if (family) params.set('family', family);
    for (const [key] of neighborScopes) {
      if (scopes[key].trim()) params.set(key, scopes[key].trim());
    }
    navigate(neighborsPath(params.toString()));
  }

  function download() {
    if (!currentPage || !page) return;
    const query = new URLSearchParams(model.query);
    if (!query.has('limit')) query.set('limit', '25');
    const exported = {
      exported_at: new Date().toISOString(),
      query: Object.fromEntries(query),
      page,
    };
    const url = URL.createObjectURL(new Blob([JSON.stringify(exported, null, 2) + '\n'], { type: 'application/json' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = 'ovs-webui-neighbors-page.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }
</script>

{#if detail}
  <div class="breadcrumbs">
    <Link href={neighborsPath(model.query, new URLSearchParams(model.query).get('cursor'))}>{t('Neighbors', '邻居表')}</Link>
    <span>› {item?.address ?? t('Neighbor', '邻居条目')}</span>
  </div>
{/if}
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Visibility', '可视化')}</p>
    <h1>{detail ? item?.address ?? t('Neighbor', '邻居条目') : t('Neighbors', '邻居表')}</h1>
    <p>{t('Review the Linux ARP and NDP cache on managed Interfaces.', '查看受管接口上的 Linux ARP 和 NDP 缓存。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh neighbors', '刷新邻居表')}</button>
</header>

<ObservationNotice
  load={model.resource} {locale}
  message={model.resource.error.startsWith('NEIGHBORS_') || model.resource.error === 'OVS_ASSOCIATION_STALE'
    ? neighborsReason(model.resource.error, locale) : undefined}
/>
{#if model.resource.error === 'CURSOR_EXPIRED'}
  <p class="notice warning" role="status">{t('The neighbor snapshot changed or expired. Restart from the first page to review this scope.', '邻居表快照已变更或过期，请从此范围的第一页重新查看。')}</p>
  <Link href={neighborsPath(model.query)}>{t('First neighbor page', '邻居表第一页')}</Link>
{/if}
{#if detail && model.resource.error === 'NOT_FOUND'}
  <p class="notice warning" role="status">{t('This neighbor identity is no longer in the current table. Review the current entries for its Interface.', '当前邻居表中已没有此条目，请查看其接口上的当前条目。')}</p>
{/if}
{#if source}
  <div class="summary" role="region" aria-label={t('Neighbor observation source', '邻居表观测来源')}>
    <ObservationBadge value={source.freshness} {locale} />
    <span>{t('Source', '来源')} {source.authority}</span>
    {#if source.observed_at}<span>{t('Sampled', '采样时间')} <time datetime={source.observed_at}>{formatTime(locale, source.observed_at) ?? t('Unknown', '未知')}</time></span>{/if}
  </div>
  {#if source.freshness !== 'fresh'}
    <p class="notice warning" role="status">{t('Current neighbor observations are unavailable.', '当前邻居表观测不可用。')}</p>
  {/if}
{/if}

{#if !detail}
  <form class="neighbor-filters" aria-label={t('Neighbor filters', '邻居表筛选')} onsubmit={search}>
    <div>
      <label for="neighbor-filter">{t('IP, MAC, or Interface', 'IP、MAC 或接口')}</label>
      <input id="neighbor-filter" type="search" bind:value={filter} maxlength="1024" />
    </div>
    {#each neighborScopes as [key, english, chinese] (key)}
      <div>
        <label for={`neighbor-${key}`}>{t(english, chinese)}</label>
        <input id={`neighbor-${key}`} bind:value={scopes[key]} maxlength="36" placeholder={t('All', '全部')} />
      </div>
    {/each}
    <div>
      <label for="neighbor-family">{t('Address family', '地址族')}</label>
      <select id="neighbor-family" bind:value={family}>
        <option value="">{t('IPv4 and IPv6', 'IPv4 和 IPv6')}</option>
        <option value="ipv4">IPv4 / ARP</option>
        <option value="ipv6">IPv6 / NDP</option>
      </select>
    </div>
    <div>
      <label for="neighbor-limit">{t('Page size', '每页条目数')}</label>
      <select id="neighbor-limit" bind:value={limit}>
        {#each [1, 10, 25, 50] as size}<option value={String(size)}>{number(size)}</option>{/each}
        {#if !['1', '10', '25', '50'].includes(limit)}<option value={limit}>{number(Number(limit), limit)}</option>{/if}
      </select>
    </div>
    <button type="submit">{t('Apply filter', '应用筛选条件')}</button>
    <button type="button" onclick={() => navigate(neighborsPath(''))}>{t('Clear filters', '清空筛选条件')}</button>
  </form>
{/if}

{#if page}
  <div class="summary">
    <ObservationBadge value={page.availability ?? 'unavailable'} {locale} />
    {#if currentPage}<span>{t(`${number(rows.length)} entries on this page`, `本页 ${number(rows.length)} 条`)}</span>{/if}
    {#if page.coverage}<span>{t(
      `${number(page.coverage.observed_interfaces)} of ${number(page.coverage.eligible_interfaces)} eligible Interfaces observed`,
      `已观测 ${number(page.coverage.observed_interfaces)} 个接口，共 ${number(page.coverage.eligible_interfaces)} 个符合条件`,
    )}</span>{/if}
  </div>
  {#if page.reason}<p class="notice warning" role="status">{neighborsReason(page.reason, locale)}</p>{/if}
  {#if page.truncated && page.reason !== 'NEIGHBORS_TRUNCATED'}
    <p class="notice warning" role="status">{t('The neighbor collection reached its entry limit. Some entries are omitted from this snapshot.', '邻居表采集已达到条目上限，此快照省略了部分条目。')}</p>
  {/if}
  {#if currentPage}
    <p class="muted">{t('Neighbor state describes the kernel cache at the sample time.', '邻居状态反映采样时内核缓存中的状态。')}</p>
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the neighbor cache.) -->
    <div class="table-scroll" role="region" aria-label={t('Linux ARP and NDP neighbors', 'Linux ARP 和 NDP 邻居')} tabindex="0">
      <table>
        <caption>{t('Reported Linux ARP and NDP entries', 'Linux ARP 和 NDP 报告的条目')}</caption>
        <thead><tr><th scope="col">{t('Address', '地址')}</th><th scope="col">{t('Family', '地址族')}</th><th scope="col">MAC</th><th scope="col">{t('Neighbor state', '邻居状态')}</th><th scope="col">{t('Interface', '接口')}</th><th scope="col">{t('Bridge / Port', '网桥 / 端口')}</th></tr></thead>
        <tbody>
          {#each rows as row (row.id)}
            <tr>
              <th scope="row"><Link href={neighborsRoute + '/' + encodeURIComponent(row.id) + model.query}>{row.address ?? t('Unknown address', '地址未知')}</Link></th>
              <td>{neighborFamily(row.family, locale)}</td>
              <td class="mono">{row.mac ?? t('Unreported', '未报告')}</td>
              <td><ObservationBadge value={row.state} {locale} neighbor /></td>
              <td>
                {#if row.interface_ref && refPath(row.interface_ref)}<Link href={refPath(row.interface_ref)!}>{row.interface_name ?? t('Interface', '接口')}</Link>{:else}{row.interface_name ?? t('Interface unknown', '接口未知')}{/if}
                {#if expert}<small>ifindex {row.ifindex ?? t('Unknown', '未知')}</small>{/if}
              </td>
              <td>
                {#if row.bridge_ref && refPath(row.bridge_ref)}<Link href={refPath(row.bridge_ref)!}>{row.bridge_name ?? t('Bridge', '网桥')}</Link>{:else}{t('Bridge unknown', '网桥未知')}{/if}
                <small>{#if row.port_ref && refPath(row.port_ref)}<Link href={refPath(row.port_ref)!}>{row.port_name ?? t('Port', '端口')}</Link>{:else}{t('Port unknown', '端口未知')}{/if}</small>
              </td>
            </tr>
          {:else}
            <tr><td colspan="6">{page.availability === 'complete' && !page.truncated ? t('No ARP or NDP entries match this scope.', '此范围内没有符合条件的 ARP 或 NDP 条目。') : t('No entries are available in the observed portion of this scope.', '在此范围已观测的部分中没有可用条目。')}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <nav class="actions neighbor-pages" aria-label={t('Neighbor pages', '邻居表分页')}>
      <Link href={neighborsPath(model.query)}>{t('First neighbor page', '邻居表第一页')}</Link>
      {#if page.next_cursor}<Link href={neighborsPath(model.query, page.next_cursor)}>{t('Next neighbor page', '邻居表下一页')}</Link>{/if}
      <span>{page.next_cursor ? t('More entries in this snapshot.', '此快照还有更多条目。') : page.truncated ? t('End of the collected portion.', '已到达采集范围末尾。') : t('End of this snapshot.', '已到达此快照末尾。')}</span>
      <button onclick={download}>{t('Download this page as JSON', '下载本页 JSON')}</button>
    </nav>
    <p class="muted">{t('The JSON download contains this page with its scope, sample time, coverage and pagination metadata.', '下载的 JSON 包含本页数据和范围、采样时间、覆盖范围及分页信息。')}</p>
  {:else if source?.freshness === 'fresh'}
    <p class="notice warning" role="status">{t('Current neighbor observations are unavailable.', '当前邻居表观测不可用。')}</p>
  {/if}
  {#if expert}
    <details>
      <summary>{t('Neighbor coverage and source', '邻居表覆盖范围和来源')}</summary>
      <dl>
        <dt>{t('Snapshot', '快照')}</dt><dd class="mono">{page.snapshot_id}</dd>
        <dt>{t('Generation', '实例世代')}</dt><dd class="mono">{page.instance_generation ?? t('Unknown', '未知')}</dd>
        <dt>{t('Provider', '提供方')}</dt><dd>{source?.provider_id ?? t('Unknown', '未知')}</dd>
        <dt>{t('Confidence', '验证程度')}</dt>
        <dd title={source?.confidence}>{observationStatus('confidence', source?.confidence, locale)}</dd>
        <dt>{t('Coverage scope', '覆盖范围')}</dt>
        <dd>
          {#if locale === 'zh-CN' && page.coverage?.scope === 'managed-linux-interfaces'}
            受管 Linux 接口 <code>{page.coverage.scope}</code>
          {:else}{page.coverage?.scope ?? t('Unknown', '未知')}{/if}
        </dd>
        <dt>{t('Matching entries', '符合条件的条目数')}</dt><dd>{number(page.coverage?.matched_entries)}</dd>
        <dt>{t('Collection limit', '采集上限')}</dt><dd>{number(page.coverage?.max_entries)}</dd>
        <dt>{t('Collection truncated', '采集已截断')}</dt><dd>{page.truncated ? t('Yes', '是') : t('No', '否')}</dd>
        <dt>{t('Reason', '原因')}</dt><dd>{#if page.reason}<code>{page.reason}</code>{:else}{t('None', '无')}{/if}</dd>
      </dl>
    </details>
  {/if}
{:else if item}
  <section class="panel" aria-label={t('Neighbor observation', '邻居条目观测')}>
    <h2>{t('Neighbor cache entry', '邻居缓存条目')}</h2>
    <dl>
      <dt>{t('Address', '地址')}</dt><dd class="mono">{item.address ?? t('Unknown', '未知')}</dd>
      <dt>{t('Family', '地址族')}</dt><dd>{neighborFamily(item.family, locale)}</dd>
      <dt>MAC</dt><dd class="mono">{item.mac ?? t('Unreported', '未报告')}</dd>
      <dt>{t('Neighbor state', '邻居状态')}</dt><dd><ObservationBadge value={item.state} {locale} neighbor /></dd>
      <dt>{t('Linux ifindex', 'Linux 接口索引（ifindex）')}</dt><dd>{item.ifindex ?? t('Unknown', '未知')}</dd>
    </dl>
  </section>
  <section class="panel" aria-label={t('Neighbor Interface scope', '邻居条目接口范围')}>
    <h2>{t('Bridge → Port → Interface', '网桥 → 端口 → 接口')}</h2>
    <div class="topology">
      {#if item.bridge_ref && refPath(item.bridge_ref)}<Link href={refPath(item.bridge_ref)!}>{item.bridge_name ?? t('Bridge', '网桥')}</Link>{:else}<span>{t('Bridge unknown', '网桥未知')}</span>{/if}
      <span>→</span>
      {#if item.port_ref && refPath(item.port_ref)}<Link href={refPath(item.port_ref)!}>{item.port_name ?? t('Port', '端口')}</Link>{:else}<span>{t('Port unknown', '端口未知')}</span>{/if}
      <span>→</span>
      {#if item.interface_ref && refPath(item.interface_ref)}<Link href={refPath(item.interface_ref)!}>{item.interface_name ?? t('Interface', '接口')}</Link>{:else}<span>{item.interface_name ?? t('Interface unknown', '接口未知')}</span>{/if}
    </div>
    {#if item.interface_ref}<Link href={neighborsPath('interface_id=' + encodeURIComponent(item.interface_ref.id))}>{t("Review this Interface's neighbors", '查看此接口的邻居条目')}</Link>{/if}
  </section>
  {#if expert}
    <details>
      <summary>{t('Neighbor identity and source', '邻居条目标识与来源')}</summary>
      <dl>
        <dt>{t('Neighbor management ID', '邻居条目管理 ID')}</dt><dd class="mono">{item.id}</dd>
        <dt>{t('Interface management ID', '接口管理 ID')}</dt><dd class="mono">{item.interface_ref?.id ?? t('Unknown', '未知')}</dd>
        <dt>{t('Provider', '提供方')}</dt><dd>{item.source.provider_id}</dd>
        <dt>{t('Authority', '数据来源标识')}</dt><dd>{item.source.authority}</dd>
        <dt>{t('Confidence', '验证程度')}</dt>
        <dd title={item.source.confidence}>{observationStatus('confidence', item.source.confidence, locale)}</dd>
      </dl>
    </details>
  {/if}
{/if}

<style>
  h1 { overflow-wrap: anywhere; }
  .neighbor-filters { display: flex; align-items: end; flex-wrap: wrap; gap: .75rem; margin-block: 1rem; }
  .neighbor-filters > div { display: grid; gap: .25rem; min-width: 0; }
  .neighbor-filters input { width: 13rem; max-width: 100%; }
  .neighbor-filters select { max-width: 100%; }
  .neighbor-pages { margin-block: 1rem; }
  th, td { vertical-align: top; }
  th:first-child, td:nth-child(3) { overflow-wrap: anywhere; min-width: 10rem; }
  @media (max-width: 600px) {
    .neighbor-filters > div { width: 100%; }
    .neighbor-filters input, .neighbor-filters select { width: 100%; }
  }
</style>
