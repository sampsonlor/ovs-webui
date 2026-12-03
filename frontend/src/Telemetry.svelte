<script lang="ts">
  import { untrack } from 'svelte';
  import type {
    Resource,
    TelemetryExporter,
    TelemetryPage,
    TelemetrySetting,
  } from '../../clients/typescript/public-v1.generated';
  import { controller, navigate, type Model } from './model';
  import Link from './Link.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import { has } from './policy';
  import Status from './Status.svelte';
  import TelemetryExporterEditor from './TelemetryExporterEditor.svelte';
  import { telemetryLabels, telemetrySettingLabels, type TelemetryProtocol } from './telemetry';

  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const number = (value: number | null | undefined, fallback?: string) => observationNumber(value, locale, fallback);

  const route = '/visibility/telemetry';
  const protocols = ['sflow', 'netflow', 'ipfix'] satisfies TelemetryProtocol[];
  const names = {
    ...telemetrySettingLabels,
    header: 'Sample header size (bytes)',
    agent: 'sFlow agent device',
    engine_type: 'Engine type',
    engine_id: 'Engine ID',
    add_id_to_interface: 'Include engine ID in Interface numbers',
    cache_active_timeout: 'Cache active timeout (s)',
    cache_max_flows: 'Cache flow limit',
    stats_interval: 'Statistics interval (s)',
    template_interval: 'Template interval (s)',
    'enable-tunnel-sampling': 'Tunnel sampling',
    'enable-input-sampling': 'Input sampling',
    'enable-output-sampling': 'Output sampling',
  };
  const settingLabelsZh: Record<keyof typeof names, string> = {
    sampling: '采样率',
    polling: '轮询间隔（秒）',
    active_timeout: '活动超时（秒）',
    obs_domain_id: '观测域 ID',
    obs_point_id: '观测点 ID',
    header: '样本报头大小（字节）',
    agent: 'sFlow 代理设备',
    engine_type: '引擎类型',
    engine_id: '引擎 ID',
    add_id_to_interface: '在接口编号中包含引擎 ID',
    cache_active_timeout: '缓存活动超时（秒）',
    cache_max_flows: '缓存流数量上限',
    stats_interval: '统计间隔（秒）',
    template_interval: '模板间隔（秒）',
    'enable-tunnel-sampling': '隧道采样',
    'enable-input-sampling': '入方向采样',
    'enable-output-sampling': '出方向采样',
  };
  const basic = Object.keys(telemetrySettingLabels);
  const states: Record<TelemetryExporter['state'], [string, string]> = {
    configured: ['Configured', '已配置'],
    unconfigured: ['Not configured', '未配置'],
    unsupported: ['Unsupported', '不支持'],
    unknown: ['Unknown', '未知'],
  };
  const reasons: Record<string, [string, string]> = {
    TELEMETRY_REFERENCE_CONFIGURED: ['OVSDB reports an attached exporter.', 'OVSDB 报告已关联的导出器。'],
    TELEMETRY_REFERENCE_UNSET: ['The native Bridge reference is empty.', '原生网桥引用为空。'],
    TELEMETRY_SCHEMA_UNSUPPORTED: ['This exporter is unavailable with the observed OVSDB schema.', '当前观测到的 OVSDB 架构不支持此导出器。'],
    TELEMETRY_REFERENCE_UNKNOWN: ['The native Bridge reference could not be verified.', '无法验证原生网桥引用。'],
    TELEMETRY_EXPORTER_ROW_UNAVAILABLE: ['The referenced exporter record is unavailable.', '引用的导出器记录不可用。'],
  };

  const detail = $derived(model.path.startsWith(route + '/'));
  const item = $derived(detail ? (model.resource.value as unknown as Resource | null) : null);
  const page = $derived(!detail ? (model.resource.value as unknown as TelemetryPage | null) : null);
  const source = $derived(item?.source ?? page?.source);
  const stale = $derived(source?.freshness === 'stale');
  const write = $derived(item?.telemetry_write);
  const authorized = $derived(!!write && has(model.session, 'configuration.read') && has(model.session, 'inventory.read') &&
    has(model.session, 'workspace.write') && has(model.session, 'ovs.telemetry.write'));
  const hasAvailableExporter = $derived(!!write && Object.values(write.protocols).some(status => status.available));
  let filter = $state(untrack(() => new URLSearchParams(model.query).get('filter') ?? ''));
  let previousQuery: string | undefined;

  $effect(() => {
    if (model.query !== previousQuery) {
      filter = new URLSearchParams(model.query).get('filter') ?? '';
      previousQuery = model.query;
    }
  });

  function bridgeName(bridge: Resource) {
    return typeof bridge.name === 'string' && bridge.name ? bridge.name : bridge.id;
  }

  function filterPage(event: SubmitEvent) {
    event.preventDefault();
    const query = new URLSearchParams({ limit: '25' });
    if (filter.trim()) query.set('filter', filter.trim());
    navigate(route + '?' + query);
  }

  function pagePath(cursor?: string) {
    const query = new URLSearchParams(model.query);
    if (!query.has('limit')) query.set('limit', '25');
    if (cursor) query.set('cursor', cursor);
    else query.delete('cursor');
    return route + '?' + query;
  }

  function exporterState(state: TelemetryExporter['state'] | undefined) {
    return state && Object.hasOwn(states, state) ? t(...states[state]) : t('Unknown', '未知');
  }

  function exporterReason(code: string) {
    return Object.hasOwn(reasons, code) ? t(...reasons[code]) : code;
  }

  function settings(exporter: TelemetryExporter, showNative: boolean) {
    const reported = new Map(Object.entries(exporter.settings));
    return (Object.keys(names) as (keyof typeof names)[]).flatMap((name) => {
      const field = reported.get(name);
      return field && (showNative || basic.includes(name)) ? [{name, label: t(names[name], settingLabelsZh[name]), field}] : [];
    });
  }

  function settingValue(field: TelemetrySetting) {
    if (field.state === 'unset') return t('Unset', '未设置');
    if (field.state === 'unsupported') return t('Unsupported', '不支持');
    if (field.state !== 'known' || field.value === null) return t('Unknown', '未知');
    if (typeof field.value === 'boolean') return field.value ? t('On', '开启') : t('Off', '关闭');
    return String(field.value);
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Visibility', '可视化')}</p>
    <h1>{t('Telemetry', '遥测')}</h1>
    <p>{t('Review sFlow, NetFlow and IPFIX configured on each Bridge.', '查看各网桥配置的 sFlow、NetFlow 和 IPFIX。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh telemetry', '刷新遥测')}</button>
</header>

<ObservationNotice load={model.resource} {locale} />
{#if stale}
  <p class="notice warning" role="status">{t('Stale telemetry observation. Refresh to check the current configuration.', '遥测观测已过期，请刷新以查看当前配置。')}</p>
{/if}
{#if page || item}
  <p class="notice">
    {#if authorized && hasAvailableExporter}
      {#if desktop}{t('Stage exporter changes for Candidate review and Safe Apply.', '将导出器变更暂存到候选配置，供审查和安全应用。')}{:else}{t('Use a desktop to stage exporter changes.', '请在桌面端暂存导出器变更。')}{/if}
    {:else}
      {t('Read-only Bridge exporter configuration.', '网桥导出器配置仅供查看。')}
    {/if}
    <span>{t('Collector delivery is unverified.', '尚未验证采集器是否收到数据。')}</span>
  </p>
{/if}

{#if page}
  <form class="filter-bar" onsubmit={filterPage}>
    <label for="telemetry-filter">{t('Bridge name', '网桥名称')}</label>
    <input id="telemetry-filter" type="search" bind:value={filter} maxlength="1024" />
    <button type="submit">{t('Filter Bridges', '筛选网桥')}</button>
  </form>
  {#if source}
    <p class="muted">
      {t('Observation', '观测')} <Status value={observationStatus('observation', source.freshness, locale)} neutral />
      {#if source.observed_at}<time datetime={source.observed_at}>{formatTime(locale, source.observed_at) ?? t('Unknown', '未知')}</time>{/if}
    </p>
  {/if}
  <section class="bridge-list" aria-label={t('Telemetry Bridges', '遥测网桥')}>
    {#each page.items as bridge (bridge.id)}
      <article class="panel">
        <h2><Link href={`${route}/${encodeURIComponent(bridge.id)}`}>{bridgeName(bridge)}</Link></h2>
        <dl>
          {#each protocols as protocol (protocol)}
            {@const exporter = bridge.native_telemetry?.exporters[protocol]}
            <dt>{telemetryLabels[protocol]}</dt>
            <dd>
              <Status value={exporterState(exporter?.state)} neutral />
              {#if exporter?.state === 'configured'}
                <span class="muted">{exporter.target_count === null ? t('Target count unknown', '目标数量未知') : t(`${number(exporter.target_count)} collector ${exporter.target_count === 1 ? 'target' : 'targets'}`, `${number(exporter.target_count)} 个采集器目标`)}</span>
              {/if}
            </dd>
          {/each}
        </dl>
      </article>
    {:else}
      <p class="notice">{t('No Bridges match this telemetry view.', '此遥测视图中没有符合条件的网桥。')}</p>
    {/each}
  </section>
  {#if page.next_cursor || new URLSearchParams(model.query).has('cursor')}
    <nav class="actions" aria-label={t('Telemetry pages', '遥测分页')}>
      <Link href={pagePath()}>{t('First telemetry page', '遥测第一页')}</Link>
      {#if page.next_cursor}<Link href={pagePath(page.next_cursor)}>{t('Next telemetry page', '遥测下一页')}</Link>{/if}
    </nav>
  {/if}
{:else if item}
  <section class="panel" aria-label={t('Bridge telemetry overview', '网桥遥测概览')}>
    <h2>{bridgeName(item)}</h2>
    <div class="actions">
      <Link href={`/bridges/${encodeURIComponent(item.id)}`}>{t('Review Bridge', '查看网桥')}</Link>
      <Link href={route}>{t('All telemetry Bridges', '所有遥测网桥')}</Link>
    </div>
    <dl>
      <dt>{t('Observation', '观测')}</dt><dd><Status value={observationStatus('observation', item.source.freshness, locale)} neutral /></dd>
      <dt>{t('Observed at', '观测时间')}</dt>
      <dd>
        {#if item.source.observed_at}<time datetime={item.source.observed_at}>{formatTime(locale, item.source.observed_at) ?? t('Unknown', '未知')}</time>{:else}{t('Unknown', '未知')}{/if}
      </dd>
      {#if expert}
        <dt>{t('Provider', '提供方')}</dt><dd>{item.source.provider_id}</dd>
        <dt>{t('Authority', '数据来源标识')}</dt><dd>{item.source.authority}</dd>
        <dt>{t('Bridge management ID', '网桥管理 ID')}</dt><dd class="mono">{item.id}</dd>
      {/if}
    </dl>
  </section>
  {#if item.native_telemetry}
    {#if authorized && desktop && hasAvailableExporter && model.workspace.value?.candidate?.intents.length}
      <p class="notice" role="status">{t('Review the current Candidate before staging an exporter change.', '请先审查当前候选配置，再暂存导出器变更。')}</p>
    {/if}
    <section class="columns" aria-label={t('Bridge exporters', '网桥导出器')}>
      {#each protocols as protocol (protocol)}
        {@const exporter = item.native_telemetry.exporters[protocol]}
        <article class="panel" aria-labelledby={`telemetry-${protocol}`}>
          <h3 id={`telemetry-${protocol}`}>{telemetryLabels[protocol]}</h3>
          <Status value={exporterState(exporter.state)} neutral />
          {#if protocol === 'ipfix'}<p class="muted">{t('Bridge sampling', '网桥采样')}</p>{/if}
          {#if exporter.state === 'configured'}
            <dl>
              <dt>{t('Collector targets', '采集器目标')}</dt>
              <dd>
                {#if exporter.targets_state === 'known' || exporter.targets_state === 'limited'}
                  {#if exporter.targets?.length}
                    <ul class="targets">
                      {#each exporter.targets as target (target)}<li class="mono">{target}</li>{/each}
                    </ul>
                  {:else if exporter.target_count === 0}{t('None configured', '未配置目标')}{:else}{t('Unknown', '未知')}{/if}
                  {#if exporter.targets_state === 'limited'}
                    <span class="muted">{t(`Showing ${number(exporter.targets?.length ?? 0)} of ${number(exporter.target_count, 'unknown')} targets.`, `显示 ${number(exporter.targets?.length ?? 0)} 个目标，共 ${number(exporter.target_count)} 个。`)}</span>
                  {/if}
                {:else}{t('Unknown', '未知')}{/if}
              </dd>
              {#each settings(exporter, expert) as {name, label, field} (name)}
                <dt>{label}</dt><dd>{settingValue(field)}</dd>
              {/each}
            </dl>
          {/if}
          {#if expert}
            <dl>
              <dt>{t('Reason', '原因')}</dt><dd title={exporter.reason}>{exporterReason(exporter.reason)}</dd>
              {#if exporter.native_uuid}<dt>{t('Native UUID', '原生 UUID')}</dt><dd class="mono">{exporter.native_uuid}</dd>{/if}
            </dl>
          {/if}
          {#if authorized && desktop && !stale && write}
            {#key write.object.ovs_uuid + '/' + write.object.instance_generation}
              <TelemetryExporterEditor {protocol} object={write.object} status={write.protocols[protocol]} {model} />
            {/key}
          {/if}
        </article>
      {/each}
    </section>
  {:else}
    <p class="notice warning" role="status">{t('Exporter configuration is unavailable for this Bridge.', '此网桥的导出器配置不可用。')}</p>
  {/if}
{:else if detail}
  <Link href={route}>{t('All telemetry Bridges', '所有遥测网桥')}</Link>
{:else if new URLSearchParams(model.query).has('cursor')}
  <Link href={pagePath()}>{t('First telemetry page', '遥测第一页')}</Link>
{/if}

<style>
  .filter-bar { display: flex; align-items: center; flex-wrap: wrap; gap: .7rem; margin: 1rem 0; }
  .filter-bar input { min-width: min(100%, 12rem); }
  .bridge-list { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 19rem), 1fr)); gap: 1rem; }
  .bridge-list article { margin-bottom: 0; }
  nav.actions { margin-top: 1rem; }
  dd > span.muted { display: block; margin-top: .35rem; }
  .targets { margin: 0; padding: 0; list-style: none; }
  .targets li { overflow-wrap: anywhere; }
</style>
