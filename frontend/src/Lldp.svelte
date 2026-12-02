<script lang="ts">
  import { untrack } from 'svelte';
  import type { LldpNeighborPage, Resource } from '../../clients/typescript/public-v1.generated';
  import { controller, navigate, refPath, type Model } from './model';
  import Link from './Link.svelte';
  import ObservationBadge from './ObservationBadge.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import { neighborScopes } from './neighbors';
  import { lldpEncoding, lldpIdentifier, lldpPath, lldpReason, lldpRoute } from './lldp';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const number = (value: number | null | undefined, fallback?: string) => observationNumber(value, locale, fallback);
  const detail = $derived(model.path.startsWith(lldpRoute + '/'));
  const observedItem = $derived(detail && model.resource.status === 'ready' ? model.resource.value as Resource | null : null);
  const item = $derived(observedItem?.source.freshness === 'fresh' ? observedItem : null);
  const advertisement = $derived(item?.lldp);
  const page = $derived(!detail && model.resource.status === 'ready' ? model.resource.value as unknown as LldpNeighborPage | null : null);
  const source = $derived(observedItem?.source ?? page?.source);
  const currentPage = $derived(page && page.source?.freshness === 'fresh' &&
    (page.availability === 'complete' || page.availability === 'degraded'));
  const rows = $derived(currentPage && page ? page.items : []);
  let querySnapshot: string | undefined;
  let filter = $state(untrack(() => new URLSearchParams(model.query).get('filter') ?? ''));
  let limit = $state('25');
  let scopes = $state({ bridge_id: '', port_id: '', interface_id: '' });

  $effect(() => {
    if (model.query === querySnapshot) return;
    querySnapshot = model.query;
    const params = new URLSearchParams(model.query);
    filter = params.get('filter') ?? '';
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
    for (const [key] of neighborScopes) {
      if (scopes[key].trim()) params.set(key, scopes[key].trim());
    }
    navigate(lldpPath(params.toString()));
  }

  function download() {
    if (!currentPage || !page) return;
    const query = new URLSearchParams(model.query);
    if (!query.has('limit')) query.set('limit', '25');
    const exported = { exported_at: new Date().toISOString(), query: Object.fromEntries(query), page };
    const url = URL.createObjectURL(new Blob([JSON.stringify(exported, null, 2) + '\n'], { type: 'application/json' }));
    const link = document.createElement('a');
    link.href = url;
    link.download = 'ovs-webui-lldp-page.json';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 0);
  }
</script>

{#if detail}
  <div class="breadcrumbs">
    <Link href={lldpPath(model.query, new URLSearchParams(model.query).get('cursor'))}>LLDP</Link>
    <span>› {advertisement?.system_name || t('LLDP neighbor', 'LLDP 邻居')}</span>
  </div>
{/if}
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Visibility', '可视化')}</p>
    <h1>{detail ? advertisement?.system_name || t('LLDP neighbor', 'LLDP 邻居') : 'LLDP'}</h1>
    <p>{t('Review LLDP advertisements received on opted-in managed Interfaces.', '查看已启用采集的受管接口收到的 LLDP 通告。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh LLDP', '刷新 LLDP')}</button>
</header>

<ObservationNotice
  load={model.resource} {locale}
  message={model.resource.error.startsWith('LLDP_') || model.resource.error.startsWith('INVALID_LLDP_') || model.resource.error === 'OVS_ASSOCIATION_STALE'
    ? lldpReason(model.resource.error, locale) : undefined}
/>
{#if model.resource.error === 'CURSOR_EXPIRED'}
  <p class="notice warning" role="status">{t('The LLDP snapshot changed or expired. Restart from the first page to review this scope.', 'LLDP 快照已变更或过期，请从此范围的第一页重新查看。')}</p>
  <Link href={lldpPath(model.query)}>{t('First LLDP page', 'LLDP 第一页')}</Link>
{/if}
{#if detail && model.resource.error === 'NOT_FOUND'}
  <p class="notice warning" role="status">{t('This LLDP advertisement is no longer retained. Review the current capture for its Interface.', '已不再保留此 LLDP 通告，请查看其接口的当前采集结果。')}</p>
{/if}
{#if source}
  <div class="summary" role="region" aria-label={t('LLDP observation source', 'LLDP 观测来源')}>
    <ObservationBadge value={source.freshness} {locale} />
    <span>{t('Source', '来源')} {source.authority}</span>
    {#if source.observed_at}<span>{t('Sampled', '采样时间')} <time datetime={source.observed_at}>{formatTime(locale, source.observed_at) ?? t('Unknown', '未知')}</time></span>{/if}
  </div>
  {#if source.freshness !== 'fresh'}
    <p class="notice warning" role="status">{t('Current LLDP observations are unavailable.', '当前 LLDP 观测不可用。')}</p>
  {/if}
{/if}

{#if !detail}
  <form class="lldp-filters" aria-label={t('LLDP filters', 'LLDP 筛选')} onsubmit={search}>
    <div><label for="lldp-filter">{t('Find LLDP advertisements', '查找 LLDP 通告')}</label><input id="lldp-filter" type="search" bind:value={filter} maxlength="1024" /></div>
    {#each neighborScopes as [key, english, chinese] (key)}
      <div>
        <label for={`lldp-${key}`}>{t(english, chinese)}</label>
        <input id={`lldp-${key}`} bind:value={scopes[key]} maxlength="36" placeholder={t('All', '全部')} />
      </div>
    {/each}
    <div>
      <label for="lldp-limit">{t('Page size', '每页条目数')}</label>
      <select id="lldp-limit" bind:value={limit}>
        {#each [1, 10, 25, 50] as size}<option value={String(size)}>{number(size)}</option>{/each}
        {#if !['1', '10', '25', '50'].includes(limit)}<option value={limit}>{number(Number(limit), limit)}</option>{/if}
      </select>
    </div>
    <button type="submit">{t('Apply filter', '应用筛选条件')}</button>
    <button type="button" onclick={() => navigate(lldpPath(''))}>{t('Clear filters', '清空筛选条件')}</button>
  </form>
{/if}

{#if page}
  <div class="summary">
    <ObservationBadge value={page.availability ?? 'unavailable'} {locale} />
    {#if currentPage}<span>{t(`${number(rows.length)} advertisements on this page`, `本页 ${number(rows.length)} 条通告`)}</span>{/if}
    {#if page.coverage}<span>{t(
      `${number(page.coverage.observed_interfaces)} of ${number(page.coverage.configured_interfaces)} opted-in Interfaces observed`,
      `已观测 ${number(page.coverage.observed_interfaces)} 个接口，共 ${number(page.coverage.configured_interfaces)} 个已启用采集`,
    )}</span>{/if}
  </div>
  {#if page.reason}<p class="notice warning" role="status">{lldpReason(page.reason, locale)}</p>{/if}
  {#if page.truncated && page.reason !== 'LLDP_CAPTURE_TRUNCATED'}
    <p class="notice warning" role="status">{t('The LLDP capture reached its entry limit. Some advertisements are omitted from this snapshot.', 'LLDP 采集已达到条目上限，此快照省略了部分通告。')}</p>
  {/if}
  {#if currentPage}
    <p class="muted">{t('Last seen is the received advertisement time. TTL is the lifetime advertised by the sender.', '最近收到时间是接收通告的时间。TTL 是发送方通告的有效期。')}</p>
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll received LLDP advertisements.) -->
    <div class="table-scroll" role="region" aria-label={t('LLDP advertisements', 'LLDP 通告')} tabindex="0">
      <table class="lldp-table">
        <caption>{t('Received LLDP advertisements', '收到的 LLDP 通告')}</caption>
        <thead><tr><th scope="col">{t('Chassis ID', '机箱 ID')}</th><th scope="col">{t('Remote port ID', '远端端口 ID')}</th><th scope="col">{t('System', '系统')}</th><th scope="col">{t('Interface', '接口')}</th><th scope="col">{t('Bridge / Port', '网桥 / 端口')}</th><th scope="col">{t('Advertised TTL', '通告的 TTL')}</th><th scope="col">{t('Last seen', '最近收到时间')}</th></tr></thead>
        <tbody>
          {#each rows as row (row.id)}
            {@const received = row.lldp}
            <tr>
              <th scope="row">
                <Link href={lldpRoute + '/' + encodeURIComponent(row.id) + model.query}>{lldpIdentifier(received?.chassis_id, locale)}</Link>
                {#if expert && received}<small>{t('Subtype', '子类型')} {received.chassis_id.subtype} · <span title={received.chassis_id.encoding}>{lldpEncoding(received.chassis_id.encoding, locale)}</span></small>{/if}
              </th>
              <td>{lldpIdentifier(received?.port_id, locale)}{#if expert && received}<small>{t('Subtype', '子类型')} {received.port_id.subtype} · <span title={received.port_id.encoding}>{lldpEncoding(received.port_id.encoding, locale)}</span></small>{/if}</td>
              <td>{received?.system_name || t('Unreported', '未报告')}</td>
              <td>
                {#if row.interface_ref && refPath(row.interface_ref)}<Link href={refPath(row.interface_ref)!}>{row.interface_name ?? t('Interface', '接口')}</Link>{:else}{row.interface_name ?? t('Interface unknown', '接口未知')}{/if}
                {#if expert}<small>ifindex {row.ifindex ?? t('Unknown', '未知')}</small>{/if}
              </td>
              <td>
                {#if row.bridge_ref && refPath(row.bridge_ref)}<Link href={refPath(row.bridge_ref)!}>{row.bridge_name ?? t('Bridge', '网桥')}</Link>{:else}{t('Bridge unknown', '网桥未知')}{/if}
                <small>{#if row.port_ref && refPath(row.port_ref)}<Link href={refPath(row.port_ref)!}>{row.port_name ?? t('Port', '端口')}</Link>{:else}{t('Port unknown', '端口未知')}{/if}</small>
              </td>
              <td>{received ? number(received.ttl_seconds) + t(' s', ' 秒') : t('Unreported', '未报告')}</td>
              <td>{#if received}<time datetime={received.last_seen_at}>{formatTime(locale, received.last_seen_at) ?? t('Unknown', '未知')}</time>{:else}{t('Unreported', '未报告')}{/if}</td>
            </tr>
          {:else}
            <tr><td colspan="7">{page.availability === 'complete' && !page.truncated ? t('No LLDP advertisements observed within this capture scope.', '此采集范围内没有观测到 LLDP 通告。') : t('No advertisements are available in the observed portion of this capture scope.', '此采集范围已观测的部分没有可用通告。')}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <nav class="actions lldp-pages" aria-label={t('LLDP pages', 'LLDP 分页')}>
      <Link href={lldpPath(model.query)}>{t('First LLDP page', 'LLDP 第一页')}</Link>
      {#if page.next_cursor}<Link href={lldpPath(model.query, page.next_cursor)}>{t('Next LLDP page', 'LLDP 下一页')}</Link>{/if}
      <span>{page.next_cursor ? t('More advertisements in this snapshot.', '此快照还有更多通告。') : page.truncated ? t('End of the captured portion.', '已到达采集范围末尾。') : t('End of this snapshot.', '已到达此快照末尾。')}</span>
      <button onclick={download}>{t('Download this page as JSON', '下载本页 JSON')}</button>
    </nav>
    <p class="muted">{t('The JSON download contains this page with its capture scope, observation times, coverage and pagination metadata.', '下载的 JSON 包含本页数据和采集范围、观测时间、覆盖范围及分页信息。')}</p>
  {:else if source?.freshness === 'fresh'}
    <p class="notice warning" role="status">{t('Current LLDP observations are unavailable.', '当前 LLDP 观测不可用。')}</p>
  {/if}
  {#if expert}
    <details>
      <summary>{t('LLDP coverage and source', 'LLDP 覆盖范围和来源')}</summary>
      <dl>
        <dt>{t('Snapshot', '快照')}</dt><dd class="mono">{page.snapshot_id}</dd>
        <dt>{t('Generation', '实例世代')}</dt><dd class="mono">{page.instance_generation ?? t('Unknown', '未知')}</dd>
        <dt>{t('Provider', '提供方')}</dt><dd>{source?.provider_id ?? t('Unknown', '未知')}</dd>
        <dt>{t('Confidence', '验证程度')}</dt><dd title={source?.confidence}>{observationStatus('confidence', source?.confidence, locale)}</dd>
        <dt>{t('Capture scope', '采集范围')}</dt><dd>{#if locale === 'zh-CN' && page.coverage?.scope === 'opted-in-managed-interfaces'}
          已启用采集的受管接口 <code>{page.coverage.scope}</code>
        {:else}{page.coverage?.scope ?? t('Unknown', '未知')}{/if}</dd>
        <dt>{t('Matching advertisements', '符合条件的通告数')}</dt><dd>{number(page.coverage?.matched_entries)}</dd>
        <dt>{t('Capture limit', '采集上限')}</dt><dd>{number(page.coverage?.max_entries)}</dd>
        <dt>{t('Capture truncated', '采集已截断')}</dt><dd>{page.truncated ? t('Yes', '是') : t('No', '否')}</dd>
        <dt>{t('Reason', '原因')}</dt><dd>{#if page.reason}<code>{page.reason}</code>{:else}{t('None', '无')}{/if}</dd>
      </dl>
    </details>
  {/if}
{:else if item && advertisement}
  <section class="panel" aria-label={t('LLDP advertisement', 'LLDP 通告')}>
    <h2>{t('Received advertisement', '收到的通告')}</h2>
    <dl>
      <dt>{t('Chassis ID', '机箱 ID')}</dt><dd class="mono">{lldpIdentifier(advertisement.chassis_id, locale)}</dd>
      <dt>{t('Remote port ID', '远端端口 ID')}</dt><dd class="mono">{lldpIdentifier(advertisement.port_id, locale)}</dd>
      <dt>{t('System', '系统')}</dt><dd>{advertisement.system_name || t('Unreported', '未报告')}</dd>
      <dt>{t('Advertised TTL', '通告的 TTL')}</dt><dd>{number(advertisement.ttl_seconds) + t(' s', ' 秒')}</dd>
      <dt>{t('Last seen', '最近收到时间')}</dt><dd><time datetime={advertisement.last_seen_at}>{formatTime(locale, advertisement.last_seen_at) ?? t('Unknown', '未知')}</time></dd>
    </dl>
  </section>
  <section class="panel" aria-label={t('LLDP Interface scope', 'LLDP 接口范围')}>
    <h2>{t('Bridge → Port → Interface', '网桥 → 端口 → 接口')}</h2>
    <div class="topology">
      {#if item.bridge_ref && refPath(item.bridge_ref)}<Link href={refPath(item.bridge_ref)!}>{item.bridge_name ?? t('Bridge', '网桥')}</Link>{:else}<span>{t('Bridge unknown', '网桥未知')}</span>{/if}
      <span>→</span>
      {#if item.port_ref && refPath(item.port_ref)}<Link href={refPath(item.port_ref)!}>{item.port_name ?? t('Port', '端口')}</Link>{:else}<span>{t('Port unknown', '端口未知')}</span>{/if}
      <span>→</span>
      {#if item.interface_ref && refPath(item.interface_ref)}<Link href={refPath(item.interface_ref)!}>{item.interface_name ?? t('Interface', '接口')}</Link>{:else}<span>{item.interface_name ?? t('Interface unknown', '接口未知')}</span>{/if}
    </div>
    {#if item.interface_ref}<Link href={lldpPath('interface_id=' + encodeURIComponent(item.interface_ref.id))}>{t("Review this Interface's LLDP capture", '查看此接口的 LLDP 采集结果')}</Link>{/if}
  </section>
  {#if expert}
    <details>
      <summary>{t('LLDP identity and source', 'LLDP 标识与来源')}</summary>
      <dl>
        <dt>{t('Advertisement management ID', '通告管理 ID')}</dt><dd class="mono">{item.id}</dd>
        <dt>{t('Interface management ID', '接口管理 ID')}</dt><dd class="mono">{item.interface_ref?.id ?? t('Unknown', '未知')}</dd>
        <dt>{t('Linux ifindex', 'Linux 接口索引（ifindex）')}</dt><dd>{item.ifindex ?? t('Unknown', '未知')}</dd>
        <dt>{t('Chassis ID subtype / encoding', '机箱 ID 子类型 / 编码')}</dt><dd>{advertisement.chassis_id.subtype} / <span title={advertisement.chassis_id.encoding}>{lldpEncoding(advertisement.chassis_id.encoding, locale)}</span></dd>
        <dt>{t('Remote port ID subtype / encoding', '远端端口 ID 子类型 / 编码')}</dt><dd>{advertisement.port_id.subtype} / <span title={advertisement.port_id.encoding}>{lldpEncoding(advertisement.port_id.encoding, locale)}</span></dd>
        <dt>{t('Provider', '提供方')}</dt><dd>{item.source.provider_id}</dd>
        <dt>{t('Authority', '数据来源标识')}</dt><dd>{item.source.authority}</dd>
        <dt>{t('Confidence', '验证程度')}</dt><dd title={item.source.confidence}>{observationStatus('confidence', item.source.confidence, locale)}</dd>
      </dl>
    </details>
  {/if}
{/if}

<style>
  h1 { overflow-wrap: anywhere; }
  .lldp-filters { display: flex; align-items: end; flex-wrap: wrap; gap: .75rem; margin-block: 1rem; }
  .lldp-filters > div { display: grid; gap: .25rem; min-width: 0; }
  .lldp-filters input { width: 13rem; max-width: 100%; }
  .lldp-filters select { max-width: 100%; }
  .lldp-pages { margin-block: 1rem; }
  .lldp-table { min-width: 72rem; }
  th, td { vertical-align: top; overflow-wrap: anywhere; }
  .lldp-table th:first-child, .lldp-table td:nth-child(2) { min-width: 10rem; }
  @media (max-width: 600px) {
    .lldp-filters > div { width: 100%; }
    .lldp-filters input, .lldp-filters select { width: 100%; }
  }
</style>
