<script lang="ts">
  import { untrack } from 'svelte';
  import type { FdbEntryPage, Resource } from '../../clients/typescript/public-v1.generated';
  import { controller, navigate, refPath, type Model } from './model';
  import Link from './Link.svelte';
  import ObservationBadge from './ObservationBadge.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import { fdbPath, fdbPortResolution, fdbReason, fdbRoute } from './fdb';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const number = (value: number | null | undefined, fallback?: string) => observationNumber(value, locale, fallback);
  const detail = $derived(model.path.startsWith(fdbRoute + '/'));
  const observedItem = $derived(detail && model.resource.status === 'ready' ? model.resource.value as Resource | null : null);
  const item = $derived(observedItem?.source.freshness === 'fresh' ? observedItem : null);
  const entry = $derived(item?.fdb);
  const page = $derived(!detail && model.resource.status === 'ready' ? model.resource.value as unknown as FdbEntryPage | null : null);
  const freshness = $derived(observedItem?.source.freshness ?? page?.freshness);
  const authority = $derived(observedItem?.source.authority ?? page?.source);
  const observedAt = $derived(observedItem?.source.observed_at ?? page?.observed_at);
  const currentPage = $derived(page && page.freshness === 'fresh' &&
    (page.availability === 'available' || page.availability === 'degraded'));
  const rows = $derived(currentPage && page ? page.items : []);
  const truncated = $derived(page?.truncated || page?.coverage?.truncated);
  let querySnapshot: string | undefined;
  let filters = $state(untrack(() => {
    const params = new URLSearchParams(model.query);
    return { mac: params.get('mac') ?? '', vlan: params.get('vlan') ?? '', bridge: params.get('bridge') ?? '', port: params.get('port') ?? '' };
  }));
  let limit = $state('25');
  let invalidVlan = $state(false);

  $effect(() => {
    if (model.query === querySnapshot) return;
    querySnapshot = model.query;
    const params = new URLSearchParams(model.query);
    limit = params.get('limit') ?? '25';
    filters = { mac: params.get('mac') ?? '', vlan: params.get('vlan') ?? '', bridge: params.get('bridge') ?? '', port: params.get('port') ?? '' };
    invalidVlan = false;
  });

  function search(event: SubmitEvent) {
    event.preventDefault();
    const vlan = filters.vlan.trim();
    if (vlan && (!/^[0-9]+$/.test(vlan) || Number(vlan) > 4095)) {
      invalidVlan = true;
      return;
    }
    const params = new URLSearchParams({ limit });
    for (const [key, value] of Object.entries(filters)) if (value.trim()) params.set(key, value.trim());
    navigate(fdbPath(params.toString()));
  }

  function download() {
    if (!currentPage || !page) return;
    const query = new URLSearchParams(model.query);
    if (!query.has('limit')) query.set('limit', '25');
    const exported = { exported_at: new Date().toISOString(), query: Object.fromEntries(query), page };
    const url = URL.createObjectURL(new Blob([JSON.stringify(exported, null, 2) + '\n'], { type: 'application/json' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = 'ovs-webui-fdb-page.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }
</script>

{#if detail}
  <div class="breadcrumbs">
    <Link href={fdbPath(model.query, new URLSearchParams(model.query).get('cursor'))}>{t('FDB', '转发表（FDB）')}</Link>
    <span>› {entry?.mac ?? t('FDB entry', 'FDB 条目')}</span>
  </div>
{/if}
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Visibility', '可视化')}</p>
    <h1>{detail ? entry?.mac ?? t('FDB entry', 'FDB 条目') : t('FDB', '转发表（FDB）')}</h1>
    <p>{t('Review the native forwarding database on managed Bridges.', '查看受管网桥的原生转发表。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh FDB', '刷新 FDB')}</button>
</header>

<ObservationNotice
  load={model.resource} {locale}
  message={model.resource.error.startsWith('FDB_') ? fdbReason(model.resource.error, locale) : undefined}
/>
{#if model.resource.error === 'CURSOR_EXPIRED'}
  <p class="notice warning" role="status">{t('The FDB snapshot changed or expired. Restart from the first page to review this scope.', 'FDB 快照已变更或过期，请从此范围的第一页重新查看。')}</p>
  <Link href={fdbPath(model.query)}>{t('First FDB page', 'FDB 第一页')}</Link>
{/if}
{#if detail && model.resource.error === 'NOT_FOUND'}
  <p class="notice warning" role="status">{t('This FDB entry is no longer in the current observation. Review the current entries for its Bridge.', '当前观测中已没有此 FDB 条目，请查看其网桥上的当前条目。')}</p>
{/if}
{#if authority}
  <div class="summary" role="region" aria-label={t('FDB observation source', 'FDB 观测来源')}>
    <ObservationBadge value={freshness} {locale} />
    <span>{t('Source', '来源')} {authority}</span>
    {#if observedAt}<span>{t('Sampled', '采样时间')} <time datetime={observedAt}>{formatTime(locale, observedAt) ?? t('Unknown', '未知')}</time></span>{/if}
  </div>
  {#if freshness !== 'fresh'}<p class="notice warning" role="status">{t('Current FDB observations are unavailable.', '当前 FDB 观测不可用。')}</p>{/if}
{/if}

{#if !detail}
  <form class="fdb-filters" aria-label={t('FDB filters', 'FDB 筛选')} onsubmit={search} oninput={() => invalidVlan = false}>
    <div><label for="fdb-mac">MAC</label><input id="fdb-mac" type="search" bind:value={filters.mac} maxlength="17" pattern={'([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}|([0-9a-fA-F]{2}-){5}[0-9a-fA-F]{2}'} placeholder={t('All', '全部')} /></div>
    <div><label for="fdb-vlan">VLAN</label><input id="fdb-vlan" inputmode="numeric" bind:value={filters.vlan} maxlength="4" placeholder={t('All', '全部')} /></div>
    <div><label for="fdb-bridge">{t('Bridge', '网桥')}</label><input id="fdb-bridge" bind:value={filters.bridge} maxlength="36" placeholder={t('Management ID or all', '填写管理 ID，留空显示全部')} /></div>
    <div><label for="fdb-port">{t('Port', '端口')}</label><input id="fdb-port" bind:value={filters.port} maxlength="36" placeholder={t('Management ID or all', '填写管理 ID，留空显示全部')} /></div>
    <div>
      <label for="fdb-limit">{t('Page size', '每页条目数')}</label>
      <select id="fdb-limit" bind:value={limit}>
        {#each [1, 10, 25, 50] as size}<option value={String(size)}>{number(size)}</option>{/each}
        {#if !['1', '10', '25', '50'].includes(limit)}<option value={limit}>{number(Number(limit), limit)}</option>{/if}
      </select>
    </div>
    <button type="submit">{t('Apply filter', '应用筛选条件')}</button>
    <button type="button" onclick={() => navigate(fdbPath(''))}>{t('Clear filters', '清空筛选条件')}</button>
  </form>
  {#if invalidVlan}<p class="notice warning" role="alert">{t('Enter a VLAN from 0 to 4095.', '请输入 0 到 4095 之间的 VLAN。')}</p>{/if}
{/if}

{#if page}
  <div class="summary">
    <ObservationBadge value={page.availability ?? 'unavailable'} {locale} />
    {#if currentPage}<span>{t(`${number(rows.length)} entries on this page`, `本页 ${number(rows.length)} 条`)}</span>{/if}
    {#if page.coverage}<span>{t(
      `${number(page.coverage.bridges_sampled)} of ${number(page.coverage.bridges_total)} Bridges sampled`,
      `已采样 ${number(page.coverage.bridges_sampled)} 个网桥，共 ${number(page.coverage.bridges_total)} 个`,
    )}</span>{/if}
  </div>
  {#if page.reason}<p class="notice warning" role="status">{fdbReason(page.reason, locale)}</p>{/if}
  {#if truncated && page.reason !== 'truncated'}<p class="notice warning" role="status">{t('Some native FDB entries were omitted from this observation.', '此观测省略了部分原生 FDB 条目。')}</p>{/if}
  {#if currentPage}
    <p class="muted">{t('Last seen estimates use the reported age at sample time. Port links identify the associated logical OVS Port.', '最近出现时间由采样时报告的条目存续时长估算。端口链接指向关联的 OVS 逻辑端口。')}</p>
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll native forwarding entries.) -->
    <div class="table-scroll" role="region" aria-label={t('Forwarding database', '转发表')} tabindex="0">
      <table class="fdb-table">
        <caption>{t('Observed native FDB entries', '观测到的原生 FDB 条目')}</caption>
        <thead><tr><th scope="col">MAC</th><th scope="col">VLAN</th><th scope="col">{t('Bridge', '网桥')}</th><th scope="col">{t('Native port', '原生端口')}</th><th scope="col">{t('Logical Port', '逻辑端口')}</th><th scope="col">{t('Age (s)', '条目存续时长（秒）')}</th><th scope="col">{t('Last seen estimate', '最近出现时间（估算）')}</th></tr></thead>
        <tbody>
          {#each rows as row (row.id)}
            {@const native = row.fdb}
            <tr>
              <th scope="row"><Link href={fdbRoute + '/' + encodeURIComponent(row.id) + model.query}>{native?.mac ?? t('Unknown MAC', 'MAC 地址未知')}</Link></th>
              <td>{native?.vlan ?? t('Unknown', '未知')}</td>
              <td>{#if native?.bridge_ref && refPath(native.bridge_ref)}<Link href={refPath(native.bridge_ref)!}>{native.bridge_name}</Link>{:else}{native?.bridge_name ?? t('Bridge unknown', '网桥未知')}{/if}</td>
              <td>{native?.ofport ?? t('Unreported', '未报告')}</td>
              <td>
                {#if native?.port_resolution === 'resolved' && native.port_ref && refPath(native.port_ref)}
                  <Link href={refPath(native.port_ref)!}>{native.port_name ?? t('Port', '端口')}</Link>
                {:else}
                  <span>{fdbPortResolution(native?.port_resolution, locale)}</span>
                  {#if native?.port_name}<small>{t('Reported native name', '报告的原生名称')} {native.port_name}</small>{/if}
                {/if}
              </td>
              <td>{number(native?.age_seconds, t('Unreported', '未报告'))}</td>
              <td>{#if native?.last_seen_at}<time datetime={native.last_seen_at}>{formatTime(locale, native.last_seen_at) ?? t('Unknown', '未知')}</time>{:else}{t('Unknown', '未知')}{/if}</td>
            </tr>
          {:else}
            <tr><td colspan="7">
              {#if page.availability === 'available' && !truncated}
                {page.coverage?.entries_total === 0 ? t('The observed native FDB is empty.', '观测到的原生 FDB 为空。') : t('No FDB entries match this scope.', '此范围内没有符合条件的 FDB 条目。')}
              {:else}
                {t('No entries are available in the observed portion of this scope.', '在此范围已观测的部分中没有可用条目。')}
              {/if}
            </td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <nav class="actions fdb-pages" aria-label={t('FDB pages', 'FDB 分页')}>
      <Link href={fdbPath(model.query)}>{t('First FDB page', 'FDB 第一页')}</Link>
      {#if page.next_cursor}<Link href={fdbPath(model.query, page.next_cursor)}>{t('Next FDB page', 'FDB 下一页')}</Link>{/if}
      <span>{page.next_cursor ? t('More entries in this snapshot.', '此快照还有更多条目。') : truncated ? t('End of the observed portion.', '已到达观测覆盖范围末尾。') : t('End of this snapshot.', '已到达此快照末尾。')}</span>
      <button onclick={download}>{t('Download this page as JSON', '下载本页 JSON')}</button>
    </nav>
    <p class="muted">{t('The JSON download contains this page with its scope, sample time, coverage and pagination metadata.', '下载的 JSON 包含本页数据和范围、采样时间、覆盖范围及分页信息。')}</p>
  {:else if freshness === 'fresh'}
    <p class="notice warning" role="status">{t('Current FDB observations are unavailable.', '当前 FDB 观测不可用。')}</p>
  {/if}
  {#if expert}
    <details>
      <summary>{t('FDB coverage and source', 'FDB 覆盖范围和来源')}</summary>
      <dl>
        <dt>{t('Snapshot', '快照')}</dt><dd class="mono">{page.snapshot_id}</dd>
        <dt>{t('Generation', '实例世代')}</dt><dd class="mono">{page.instance_generation ?? t('Unknown', '未知')}</dd>
        <dt>{t('Native entries sampled', '已采样原生条目数')}</dt><dd>{number(page.coverage?.entries_sampled)}</dd>
        <dt>{t('Native entries total', '原生条目总数')}</dt><dd>{number(page.coverage?.entries_total)}</dd>
        <dt>{t('Observation truncated', '观测已截断')}</dt><dd>{truncated ? t('Yes', '是') : t('No', '否')}</dd>
        <dt>{t('Reason', '原因')}</dt><dd>{#if page.reason}<code>{page.reason}</code>{:else}{t('None', '无')}{/if}</dd>
      </dl>
    </details>
  {/if}
{:else if item && entry}
  <section class="panel" aria-label={t('FDB entry', 'FDB 条目')}>
    <h2>{t('Native FDB entry', '原生 FDB 条目')}</h2>
    <dl>
      <dt>MAC</dt><dd class="mono">{entry.mac}</dd>
      <dt>VLAN</dt><dd>{entry.vlan}</dd>
      <dt>{t('Native port', '原生端口')}</dt><dd>{entry.ofport ?? t('Unreported', '未报告')}</dd>
      <dt>{t('Age (s)', '条目存续时长（秒）')}</dt><dd>{number(entry.age_seconds, t('Unreported', '未报告'))}</dd>
      <dt>{t('Last seen estimate', '最近出现时间（估算）')}</dt><dd>{#if entry.last_seen_at}<time datetime={entry.last_seen_at}>{formatTime(locale, entry.last_seen_at) ?? t('Unknown', '未知')}</time>{:else}{t('Unknown', '未知')}{/if}</dd>
    </dl>
    <p class="muted">{t('Last seen is estimated from the reported age at sample time.', '最近出现时间由采样时报告的条目存续时长估算。')}</p>
  </section>
  <section class="panel" aria-label={t('FDB Port scope', 'FDB 端口范围')}>
    <h2>{t('Bridge → Port', '网桥 → 端口')}</h2>
    <div class="topology">
      {#if entry.bridge_ref && refPath(entry.bridge_ref)}<Link href={refPath(entry.bridge_ref)!}>{entry.bridge_name}</Link>{:else}<span>{entry.bridge_name}</span>{/if}
      <span>→</span>
      {#if entry.port_resolution === 'resolved' && entry.port_ref && refPath(entry.port_ref)}<Link href={refPath(entry.port_ref)!}>{entry.port_name ?? t('Port', '端口')}</Link>{:else}<span>{fdbPortResolution(entry.port_resolution, locale)}</span>{/if}
    </div>
    {#if entry.bridge_ref}<Link href={fdbPath('bridge=' + encodeURIComponent(entry.bridge_ref.id))}>{t("Review this Bridge's FDB", '查看此网桥的 FDB')}</Link>{/if}
  </section>
  {#if expert}
    <details>
      <summary>{t('FDB identity and source', 'FDB 标识与来源')}</summary>
      <dl>
        <dt>{t('Entry management ID', '条目管理 ID')}</dt><dd class="mono">{item.id}</dd>
        <dt>{t('Port resolution', '端口关联状态')}</dt>
        <dd>
          {#if locale === 'zh-CN'}
            {entry.port_resolution === 'resolved' ? '已关联' : fdbPortResolution(entry.port_resolution, locale)}
            <code>{entry.port_resolution}</code>
          {:else}{entry.port_resolution}{/if}
        </dd>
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
  .fdb-filters { display: flex; align-items: end; flex-wrap: wrap; gap: .75rem; margin-block: 1rem; }
  .fdb-filters > div { display: grid; gap: .25rem; min-width: 0; }
  .fdb-filters input { width: 13rem; max-width: 100%; }
  .fdb-filters select { max-width: 100%; }
  .fdb-pages { margin-block: 1rem; }
  .fdb-table { min-width: 68rem; }
  th, td { vertical-align: top; overflow-wrap: anywhere; }
  @media (max-width: 600px) {
    .fdb-filters > div { width: 100%; }
    .fdb-filters input, .fdb-filters select { width: 100%; }
  }
</style>
