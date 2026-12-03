<script lang="ts">
  import { untrack } from 'svelte';
  import type {
    Statistic,
    StatisticPage,
  } from '../../clients/typescript/public-v1.generated';
  import { controller, navigate, refPath, type Model } from './model';
  import Link from './Link.svelte';
  import ObservationBadge from './ObservationBadge.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import {
    counterValue,
    rateFor,
    rateValue,
    sampleState,
    statisticCounters,
    statisticScopes,
    statisticState,
    statisticUnit,
    statisticsPath,
    statisticsReason,
    statisticsRoute,
  } from './statistics';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const number = (value: number | null | undefined, fallback?: string) => observationNumber(value, locale, fallback);
  const counter = (value: unknown) => counterValue(value, locale);
  const rateText = (value: unknown) => rateValue(value, locale);
  type StatisticsPage = StatisticPage & { items: Statistic[] };
  const byteRateKeys = ['rx_bytes', 'tx_bytes'] as const;
  const detail = $derived(model.path.startsWith(statisticsRoute + '/'));
  const item = $derived(detail ? model.resource.value as unknown as Statistic | null : null);
  const page = $derived(!detail ? model.resource.value as unknown as StatisticsPage | null : null);
  const statistics = $derived(item?.statistics);
  const source = $derived(statistics?.source ?? item?.source ?? page?.source);
  const history = $derived(statistics?.history ?? []);
  const maxByteRate = $derived(Math.max(0, ...history.flatMap(sample => [sample.rates.rx_bytes ?? 0, sample.rates.tx_bytes ?? 0])));
  let querySnapshot: string | undefined;
  let filter = $state(untrack(() => new URLSearchParams(model.query).get('filter') ?? ''));
  let limit = $state('25');
  let scopes = $state({ bridge_id: '', port_id: '', interface_id: '' });
  const scopeParams = $derived(new URLSearchParams(model.query));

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
    for (const [key] of statisticScopes) if (scopes[key].trim()) params.set(key, scopes[key].trim());
    navigate(statisticsPath(params.toString()));
  }

  function detailPath(id: string) {
    return statisticsRoute + '/' + encodeURIComponent(id) + model.query;
  }

  function timeLabel(value: string) {
    const date = new Date(value);
    if (!Number.isFinite(date.getTime())) return t('Unknown', '未知');
    return new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', second: '2-digit' }).format(date);
  }

  function width(value: number | null) {
    return value !== null && Number.isFinite(value) && value >= 0 && maxByteRate > 0
      ? value / maxByteRate * 100 : 0;
  }

</script>

{#if detail}
  <div class="breadcrumbs">
    <Link href={statisticsPath(model.query, scopeParams.get('cursor'))}>{t('Statistics', '统计')}</Link>
    <span>› {item?.name ?? t('Interface statistics', '接口统计')}</span>
  </div>
{/if}
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Visibility / Statistics', '可视化 / 统计')}</p>
    <h1>{detail ? item?.name ?? t('Interface statistics', '接口统计') : t('Statistics', '统计')}</h1>
    <p>{t('Review traffic reported for each Interface.', '查看各接口报告的流量。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh statistics', '刷新统计')}</button>
</header>

<ObservationNotice
  load={model.resource} {locale}
  message={model.resource.error.startsWith('STATISTICS_') || model.resource.error === 'INVALID_STATISTICS_SELECTION' || model.resource.error === 'OVSDB_UNAVAILABLE'
    ? statisticsReason(model.resource.error, locale) : undefined}
/>
{#if model.resource.error === 'CURSOR_EXPIRED'}
  <p class="notice warning">{t('The page snapshot changed or expired. Restart from the first page to review the selected scope.', '统计快照已变更或过期，请从所选范围的第一页重新查看。')}</p>
{/if}
{#if model.resource.error === 'NOT_FOUND' && detail}
  <p class="notice warning">{t('This Interface identity is no longer available. A same-name replacement has its own statistics.', '此接口标识已不可用。同名的替换接口有自己的统计数据。')}</p>
{/if}
{#if source}
  <div class="summary">
    <ObservationBadge value={source.freshness} {locale} />
    <span>{t('Source', '来源')} {source.authority}</span>
    {#if source.observed_at}<span>{t('Observed', '观测时间')} <time datetime={source.observed_at}>{formatTime(locale, source.observed_at) ?? t('Unknown', '未知')}</time></span>{/if}
  </div>
  {#if source.freshness === 'stale'}
    <p class="notice warning" role="status">{t('Stale statistics. Displayed counters are the last retained observation. Current traffic rates are unavailable.', '统计已过期。页面显示最后保留的计数，当前流量速率不可用。')}</p>
  {:else if source.freshness !== 'fresh'}
    <p class="notice warning" role="status">{t('A current statistics observation is unavailable.', '当前统计观测不可用。')}</p>
  {/if}
{/if}

{#if !detail}
  <form class="statistics-filters" onsubmit={search}>
    <div><label for="statistics-name">{t('Interface name', '接口名称')}</label><input id="statistics-name" type="search" bind:value={filter} maxlength="1024" /></div>
    {#each statisticScopes as [key, english, chinese] (key)}
      <div><label for={`statistics-${key}`}>{t(english, chinese)}</label><input id={`statistics-${key}`} bind:value={scopes[key]} maxlength="36" placeholder={t('All', '全部')} /></div>
    {/each}
    <div><label for="statistics-limit">{t('Page size', '每页条目数')}</label><select id="statistics-limit" bind:value={limit}>{#each [10, 25, 50] as size}<option value={String(size)}>{number(size)}</option>{/each}{#if !['10', '25', '50'].includes(limit)}<option value={limit}>{number(Number(limit), limit)}</option>{/if}</select></div>
    <button type="submit">{t('Apply filter', '应用筛选条件')}</button>
    <button type="button" onclick={() => navigate(statisticsPath(''))}>{t('Clear filters', '清空筛选条件')}</button>
  </form>
  <p class="muted">{t('Port and Bridge scopes show individual member Interfaces.', '端口和网桥范围按成员接口分别显示统计。')}</p>
{/if}

{#if page}
  <div class="summary"><span>{t(`${number(page.items.length)} Interfaces on this page`, `本页有 ${number(page.items.length)} 个接口`)}</span><ObservationBadge value={page.availability} {locale} /></div>
  {#if page.reason}<p class="notice warning" role="status" title={page.reason}>{statisticsReason(page.reason, locale)}</p>{/if}
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll traffic observations.) -->
  <div class="table-scroll" role="region" aria-label={t('Interface statistics', '接口统计')} tabindex="0">
    <table>
      <caption>{t('Reported cumulative Interface traffic', '接口报告的累计流量')}</caption>
      <thead><tr><th>{t('Interface', '接口')}</th><th>{t('Bridge / Port', '网桥 / 端口')}</th><th>{t('Received', '接收')}</th><th>{t('Transmitted', '发送')}</th><th>{t('Errors / drops', '错误 / 丢包')}</th><th>{t('Sample', '样本')}</th></tr></thead>
      <tbody>
        {#each page.items as row (row.id)}
          {@const sample = row.statistics}
          <tr>
            <th scope="row"><Link href={detailPath(row.id)}>{row.name}</Link></th>
            <td>
              {#if row.bridge_ref && refPath(row.bridge_ref)}<Link href={refPath(row.bridge_ref)!}>{row.bridge_name ?? t('Bridge', '网桥')}</Link>{:else}{t('Bridge unknown', '网桥未知')}{/if}
              <small>{#if row.port_ref && refPath(row.port_ref)}<Link href={refPath(row.port_ref)!}>{row.port_name ?? t('Port', '端口')}</Link>{:else}{t('Port unknown', '端口未知')}{/if}</small>
            </td>
            <td>{counter(sample?.counters.rx_bytes)} {statisticUnit('bytes', locale)}<small>{counter(sample?.counters.rx_packets)} {statisticUnit('packets', locale)}</small><small>{rateText(rateFor(sample, 'rx_bytes'))} {statisticUnit('bytes', locale, true)}</small></td>
            <td>{counter(sample?.counters.tx_bytes)} {statisticUnit('bytes', locale)}<small>{counter(sample?.counters.tx_packets)} {statisticUnit('packets', locale)}</small><small>{rateText(rateFor(sample, 'tx_bytes'))} {statisticUnit('bytes', locale, true)}</small></td>
            <td>RX {counter(sample?.counters.rx_errors)} / {counter(sample?.counters.rx_dropped)}<small>TX {counter(sample?.counters.tx_errors)} / {counter(sample?.counters.tx_dropped)}</small></td>
            <td>
              <span class="badge" data-tone="neutral" data-state={sample?.state}>{statisticState(sample?.state, locale)}</span>
              {#if sample?.source.freshness !== 'fresh'}<ObservationBadge value={sample?.source.freshness ?? 'unknown'} {locale} />{/if}
              <small>{#if sample?.sampled_at}<time datetime={sample.sampled_at}>{timeLabel(sample.sampled_at)}</time>{:else}{t('Not sampled', '未采样')}{/if}</small>
              {#if sample && (sample.reset || sample.discontinuity || sample.coalesced)}<small>{sampleState(sample, locale)}</small>{/if}
              {#if expert && sample?.reason}<small class="mono">{sample.reason}</small>{/if}
            </td>
          </tr>
        {:else}
          <tr><td colspan="6">{t('No Interfaces match this statistics scope.', '此统计范围内没有符合条件的接口。')}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
  <nav class="actions statistics-pages" aria-label={t('Statistics pages', '统计分页')}>
    <Link href={statisticsPath(model.query)}>{t('First statistics page', '统计第一页')}</Link>
    {#if page.next_cursor}<Link href={statisticsPath(model.query, page.next_cursor)}>{t('Next statistics page', '统计下一页')}</Link>{/if}
    <span>{page.truncated ? t('More Interfaces exist in this snapshot.', '此快照还有更多接口。') : t('End of this snapshot.', '已到达此快照末尾。')}</span>
  </nav>
  {#if expert}
    <details><summary>{t('Statistics coverage and snapshot', '统计覆盖范围和快照')}</summary><p class="mono">{t('Snapshot', '快照')} {page.snapshot_id} · {t('generation', '实例世代')} {page.instance_generation ?? t('Unknown', '未知')}</p><pre>{JSON.stringify(page.coverage, null, 2)}</pre></details>
  {/if}
{:else if item}
  <section class="panel" aria-label={t('Statistics Interface scope', '统计接口范围')}>
    <h2>{t('Bridge → Port → Interface', '网桥 → 端口 → 接口')}</h2>
    <div class="topology">
      {#if item.bridge_ref && refPath(item.bridge_ref)}<Link href={refPath(item.bridge_ref)!}>{item.bridge_name ?? t('Bridge', '网桥')}</Link>{:else}<span>{t('Bridge unknown', '网桥未知')}</span>{/if}
      <span>→</span>
      {#if item.port_ref && refPath(item.port_ref)}<Link href={refPath(item.port_ref)!}>{item.port_name ?? t('Port', '端口')}</Link>{:else}<span>{t('Port unknown', '端口未知')}</span>{/if}
      <span>→</span><strong>{item.name}</strong>
    </div>
    <div class="actions"><Link href={refPath(item.interface_ref) ?? '/interfaces'}>{t('Review Interface', '查看接口')}</Link></div>
  </section>
  {#if statistics}
    <p class="notice">{t(
      `OVS publishes counters periodically. Rates average changes between manager observations, which are collected every ${number(statistics.interval_ms / 1000)} seconds. The underlying datapath capture time is unavailable.`,
      `OVS 定期发布计数。管理服务每 ${number(statistics.interval_ms / 1000)} 秒采集一次，速率是两次观测之间的平均变化。数据路径的实际采集时间不可用。`,
    )}</p>
    {#if statistics.reason}
      <p class="notice warning" role="status" title={statistics.reason}>{statisticsReason(statistics.reason, locale)}</p>
    {:else if statistics.state !== 'observed'}
      <p class="notice warning" role="status">{statistics.state === 'unsupported' ? t('Traffic statistics are unsupported by the current source.', '当前来源不支持流量统计。') : t('Traffic counters are unavailable in the current observation.', '当前观测的流量计数不可用。')}</p>
    {/if}
    {#if statistics.reset || statistics.discontinuity || statistics.coalesced}
      <p class="notice warning" role="status">{sampleState(statistics, locale)}{t('. Read the next continuous sample before relying on a rate.', '。请查看下一个连续样本后再使用速率。')}</p>
    {/if}
    <section class="panel">
      <h2>{t('Traffic counters', '流量计数')}</h2>
      <p class="muted">{t('Counters are cumulative. Unknown values were unreported.', '计数为累计值。未知表示未报告。')}</p>
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll exact counter values.) -->
      <div class="table-scroll" role="region" aria-label={t('Traffic counters', '流量计数')} tabindex="0">
        <table>
          <caption>{t('Cumulative Interface counters', '接口累计计数')}</caption>
          <thead><tr><th>{t('Counter', '计数项')}</th><th>{t('Reported value', '报告值')}</th><th>{t('Average rate', '平均速率')}</th></tr></thead>
          <tbody>
            {#each statisticCounters as [key, english, chinese, unit] (key)}
              <tr><th scope="row">{t(english, chinese)}{#if expert}<small class="mono">{key}</small>{/if}</th><td class="mono">{counter(statistics.counters[key])} {statisticUnit(unit, locale)}</td><td>{key in statistics.rates ? rateText(rateFor(statistics, key)) + ' ' + statisticUnit(unit, locale, true) : '—'}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
      <p class="muted">{t('Sampled', '采样时间')} {#if statistics.sampled_at}<time datetime={statistics.sampled_at}>{formatTime(locale, statistics.sampled_at) ?? t('Unknown', '未知')}</time>{:else}{t('Unknown', '未知')}{/if}</p>
    </section>
    <section class="panel">
      <h2>{t('Recent traffic trend', '近期流量趋势')}</h2>
      <p class="muted">{t(
        `Up to ${number(statistics.retention_seconds / 60)} minutes of shared memory samples. A manager restart clears this history.`,
        `在共享内存中最多保留 ${number(statistics.retention_seconds / 60)} 分钟的样本。管理服务重启会清除历史记录。`,
      )}</p>
      {#if history.length}
        <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the trend table.) -->
        <div class="table-scroll trend-scroll" role="region" aria-label={t('Recent traffic trend', '近期流量趋势')} tabindex="0">
          <table class="trend-table">
            <caption>{t('Recent traffic samples', '近期流量样本')}</caption>
            <thead><tr><th>{t('Observed at', '观测时间')}</th><th>{t('Receive (bytes/s)', '接收（字节/秒）')}</th><th>{t('Transmit (bytes/s)', '发送（字节/秒）')}</th><th>{t('Receive (packets/s)', '接收（包/秒）')}</th><th>{t('Transmit (packets/s)', '发送（包/秒）')}</th><th>{t('Sample state', '样本状态')}</th></tr></thead>
            <tbody>
              {#each history as sample, index (sample.sampled_at + '/' + index)}
                <tr>
                  <th scope="row"><time datetime={sample.sampled_at} title={sample.sampled_at}>{timeLabel(sample.sampled_at)}</time></th>
                  {#each byteRateKeys as key (key)}
                    {@const rate = sample.rates[key]}
                    <td class="trend-rate">
                      <span class="rate-bar" class:transmit={key === 'tx_bytes'} style:width={width(rate) + '%'} aria-hidden="true"></span>
                      <span class="rate-number">{rateText(rate)}</span>
                    </td>
                  {/each}
                  <td>{rateText(sample.rates.rx_packets)}</td><td>{rateText(sample.rates.tx_packets)}</td>
                  <td>{sampleState(sample, locale)}{#if expert && sample.discontinuity}<small class="mono">{sample.discontinuity}</small>{/if}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {:else}
        <p role="status">{t('Waiting for shared counter samples. Two continuous observations are needed for a rate.', '正在等待共享计数样本。计算速率需要两个连续的观测。')}</p>
      {/if}
    </section>
    {#if expert}
      <details><summary>{t('Statistics identity and source', '统计标识与来源')}</summary>
        <dl><dt>{t('Interface management ID', '接口管理 ID')}</dt><dd class="mono">{item.interface_ref.id}</dd><dt>{t('Native UUID', '原生 UUID')}</dt><dd class="mono">{item.native_uuid}</dd><dt>{t('Provider generation', '提供方实例世代')}</dt><dd class="mono">{item.instance_generation ?? t('Unknown', '未知')}</dd><dt>{t('Provider', '提供方')}</dt><dd>{statistics.source.provider_id}</dd><dt>{t('Authority', '数据来源标识')}</dt><dd>{statistics.source.authority}</dd><dt>{t('Confidence', '验证程度')}</dt><dd>{observationStatus('confidence', statistics.source.confidence, locale)}</dd><dt>{t('Retained samples', '保留样本数')}</dt><dd>{number(statistics.sample_count)}</dd><dt>{t('Reason', '原因')}</dt><dd>{statistics.reason ?? t('None', '无')}</dd><dt>{t('Discontinuity', '连续性中断')}</dt><dd>{statistics.discontinuity ?? t('None', '无')}</dd></dl>
      </details>
    {/if}
  {:else}
    <p class="notice warning" role="status">{t('Traffic counters are unavailable for this Interface.', '此接口的流量计数不可用。')}</p>
  {/if}
{/if}

<style>
  .statistics-filters { display: flex; align-items: end; flex-wrap: wrap; gap: .75rem; margin-block: 1rem; }
  .statistics-filters > div { display: grid; gap: .25rem; min-width: 0; }
  .statistics-filters input { width: 13rem; max-width: 100%; }
  .statistics-filters input[type="search"] { width: 15rem; }
  .statistics-pages { margin-block: 1rem; }
  .trend-scroll { max-height: 26rem; }
  .trend-table { min-width: 60rem; }
  .trend-table th:first-child { min-width: 8rem; white-space: nowrap; overflow-wrap: normal; }
  td, th { vertical-align: top; }
  .trend-rate { min-width: 9rem; position: relative; }
  .rate-bar { position: absolute; inset-inline-start: 0; bottom: .35rem; height: .25rem; background: var(--accent, #0b7664); opacity: .7; max-width: 100%; }
  .rate-bar.transmit { background: #317ba3; }
  .rate-number { position: relative; display: block; padding-bottom: .35rem; }
  .trend-table td:last-child { white-space: normal; min-width: 9rem; }
  @media (max-width: 600px) {
    .statistics-filters > div { width: 100%; }
    .statistics-filters input { width: 100%; }
    .statistics-filters input[type="search"] { width: 100%; }
  }
</style>
