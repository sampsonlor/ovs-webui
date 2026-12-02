<script lang="ts">
  import { untrack } from 'svelte';
  import type { EndpointObservation, EndpointPage, Resource, ResourceRef } from '../../clients/typescript/public-v1.generated';
  import { controller, navigate, refPath, type Model } from './model';
  import Link from './Link.svelte';
  import ObservationBadge from './ObservationBadge.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import { endpointReason, endpointSources, endpointsPath, endpointsRoute } from './endpoints';
  import { fdbPortResolution, fdbReason } from './fdb';
  import { lldpIdentifier, lldpReason } from './lldp';
  import { neighborFamily, neighborsReason } from './neighbors';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const number = (value: number | null | undefined, fallback?: string) => observationNumber(value, locale, fallback);

  const detail = $derived(model.path.startsWith(endpointsRoute + '/'));
  const observedItem = $derived(detail && model.resource.status === 'ready' ? model.resource.value as Resource | null : null);
  const entry = $derived(observedItem?.source.freshness === 'fresh' ? observedItem.endpoint : undefined);
  const page = $derived(!detail && model.resource.status === 'ready' ? model.resource.value as unknown as EndpointPage | null : null);
  const currentPage = $derived(page?.freshness === 'fresh' && (page.availability === 'complete' || page.availability === 'degraded'));
  const rows = $derived(currentPage ? (page?.items ?? []) : []);
  const routeQuery = $derived(new URLSearchParams(model.query));
  const filtered = $derived(['mac', 'ip', 'vlan', 'bridge', 'port', 'filter'].some((key) => routeQuery.has(key)));
  const macPattern = '([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}|([0-9a-fA-F]{2}-){5}[0-9a-fA-F]{2}';
  let querySnapshot: string | undefined;
  let queryInput = $state(untrack(() => filterInput(model.query)));
  let invalidVlan = $state(false);

  function filterInput(query: string) {
    const params = new URLSearchParams(query);
    return {
      mac: params.get('mac') ?? '',
      ip: params.get('ip') ?? '',
      vlan: params.get('vlan') ?? '',
      bridge: params.get('bridge') ?? '',
      port: params.get('port') ?? '',
      limit: params.get('limit') ?? '25',
    };
  }

  $effect(() => {
    if (model.query === querySnapshot) return;
    querySnapshot = model.query;
    queryInput = filterInput(model.query);
    invalidVlan = false;
  });

  function search(event: SubmitEvent) {
    event.preventDefault();
    const vlan = queryInput.vlan.trim();
    if (vlan && (!/^[0-9]+$/.test(vlan) || Number(vlan) > 4095)) {
      invalidVlan = true;
      return;
    }
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(queryInput)) {
      if (value.trim()) params.set(key, value.trim());
    }
    navigate(endpointsPath(params.toString()));
  }

  function endpointTitle(endpoint: EndpointObservation) {
    if (endpoint.basis === 'lldp') {
      const advertisement = endpoint.evidence[0];
      return advertisement?.system_name || (advertisement?.chassis_id ? lldpIdentifier(advertisement.chassis_id, locale) : t('LLDP observation', 'LLDP 观测'));
    }
    return endpoint.mac ?? endpoint.addresses[0] ?? t('Endpoint observation', '端点观测');
  }

  function vlanPath(endpoint: EndpointObservation) {
    const params = new URLSearchParams({ vlan: String(endpoint.vlan) });
    if (endpoint.bridge_ref?.kind === 'bridge' && refPath(endpoint.bridge_ref)) params.set('bridge', endpoint.bridge_ref.id);
    if (endpoint.port_ref?.kind === 'port' && refPath(endpoint.port_ref)) params.set('port', endpoint.port_ref.id);
    return endpointsPath(params.toString());
  }

  function sourceReason(kind: keyof typeof endpointSources, reason: string) {
    if (reason === 'OVS_ASSOCIATION_STALE') return endpointReason(reason, locale);
    if (kind === 'fdb') return fdbReason(reason, locale);
    if (kind === 'neighbor') return neighborsReason(reason, locale);
    if (kind === 'lldp') return lldpReason(reason, locale);
    return t('Unknown source', '来源未知');
  }

  const evidenceLinks: Record<string, [string, string]> = {
    fdb_entry: ['FDB evidence', 'FDB 证据'],
    neighbor: ['ARP/NDP evidence', 'ARP/NDP 证据'],
    lldp_neighbor: ['LLDP evidence', 'LLDP 证据'],
  };
  const scopeLabels = {
    bridge: ['Bridge', '网桥'],
    port: ['Port', '端口'],
    interface: ['Interface', '接口'],
  } as const;
  const loadReason = $derived(endpointReason(model.resource.error, locale));

  function sourceLabel(kind: keyof typeof endpointSources) {
    return Object.hasOwn(endpointSources, kind) ? endpointSources[kind] : t('Unknown source', '来源未知');
  }
</script>

{#snippet scope(kind: keyof typeof scopeLabels, reference: ResourceRef | null | undefined, name: string | null | undefined)}
  {@const href = reference?.kind === kind ? refPath(reference) : null}
  {@const [english, chinese] = scopeLabels[kind]}
  {#if href}
    <Link {href}>{name ?? t(english, chinese)}</Link>
  {:else if name || reference}
    <span>{name ?? reference?.id}</span>
    <small>{t(`Unverified ${english} association`, `${chinese}关联未经验证`)}</small>
  {:else}
    <span>{t('Unknown', '未知')}</span>
  {/if}
{/snippet}

{#if detail}
  <div class="breadcrumbs">
    <Link href={endpointsPath(model.query, routeQuery.get('cursor'))}>{t('Endpoints', '端点')}</Link>
    <span>› {entry ? endpointTitle(entry) : t('Endpoint observation', '端点观测')}</span>
  </div>
{/if}

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Visibility', '可视化')}</p>
    <h1>{detail ? entry ? endpointTitle(entry) : t('Endpoint observation', '端点观测') : t('Endpoints', '端点')}</h1>
    {#if !detail}<p>{t('Review endpoint observations from FDB, ARP/NDP and LLDP by source and managed scope.', '按来源和受管范围查看 FDB、ARP/NDP 和 LLDP 的端点观测。')}</p>{/if}
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh endpoints', '刷新端点')}</button>
</header>

<ObservationNotice
  load={model.resource} {locale}
  message={loadReason === model.resource.error ? undefined : loadReason}
/>
{#if model.resource.error === 'CURSOR_EXPIRED'}
  <p class="notice warning" role="status">{t('The endpoint snapshot changed or expired. Start at the first page to review this scope.', '端点快照已变更或过期，请从此范围的第一页重新查看。')}</p>
  <Link href={endpointsPath(model.query)}>{t('First page', '第一页')}</Link>
{/if}
{#if detail && model.resource.error === 'NOT_FOUND'}
  <p class="notice warning" role="status">{t('This identity is absent from the current endpoint observations.', '当前端点观测中已没有此条目。')}</p>
{/if}

{#if !detail && model.resource.status !== 'denied'}
  <form class="endpoint-filters" aria-label={t('Endpoint filters', '端点筛选')} onsubmit={search} oninput={() => invalidVlan = false}>
    <div>
      <label for="endpoint-mac">MAC</label>
      <input id="endpoint-mac" type="search" bind:value={queryInput.mac} maxlength="17" pattern={macPattern} placeholder={t('All', '全部')} />
    </div>
    <div>
      <label for="endpoint-ip">{t('IP address', 'IP 地址')}</label>
      <input id="endpoint-ip" type="search" bind:value={queryInput.ip} maxlength="45" placeholder={t('IPv4 or IPv6', 'IPv4 或 IPv6')} />
    </div>
    <div>
      <label for="endpoint-vlan">VLAN</label>
      <input id="endpoint-vlan" inputmode="numeric" bind:value={queryInput.vlan} maxlength="4" placeholder={t('All', '全部')} />
    </div>
    <div>
      <label for="endpoint-bridge">{t('Bridge', '网桥')}</label>
      <input id="endpoint-bridge" bind:value={queryInput.bridge} maxlength="36" placeholder={t('Management ID or all', '填写管理 ID，留空显示全部')} />
    </div>
    <div>
      <label for="endpoint-port">{t('Port', '端口')}</label>
      <input id="endpoint-port" bind:value={queryInput.port} maxlength="36" placeholder={t('Management ID or all', '填写管理 ID，留空显示全部')} />
    </div>
    <div>
      <label for="endpoint-limit">{t('Page size', '每页条目数')}</label>
      <select id="endpoint-limit" bind:value={queryInput.limit}>
        {#each [1, 10, 25, 50] as size}
          <option value={String(size)}>{number(size)}</option>
        {/each}
        {#if !['1', '10', '25', '50'].includes(queryInput.limit)}
          <option value={queryInput.limit}>{number(Number(queryInput.limit), queryInput.limit)}</option>
        {/if}
      </select>
    </div>
    <button type="submit">{t('Apply filters', '应用筛选条件')}</button>
    <button type="button" onclick={() => navigate(endpointsPath(''))}>{t('Clear filters', '清空筛选条件')}</button>
  </form>
  {#if invalidVlan}<p class="notice warning" role="alert">{t('Enter a VLAN from 0 to 4095.', '请输入 0 到 4095 之间的 VLAN。')}</p>{/if}
{/if}

{#if page}
  <div class="summary">
    <ObservationBadge value={page.availability ?? 'unavailable'} {locale} />
    {#if page.freshness}<ObservationBadge value={page.freshness} {locale} />{/if}
    {#if currentPage && page.matched !== undefined}<span>{t(`${number(page.matched)} ${page.matched === 1 ? 'observation' : 'observations'} in the retained snapshot`, `保留的快照中有 ${number(page.matched)} 条观测`)}</span>{/if}
  </div>
  {#if page.truncated}
    <p class="notice warning" role="status">{t('The observation limit was reached. Some endpoint evidence may be missing.', '已达到观测上限，部分端点证据可能缺失。')}</p>
  {/if}
  {#if currentPage}
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the endpoint observations.) -->
    <div class="table-scroll" role="region" aria-label={t('Endpoint observations', '端点观测')} tabindex="0">
      <table>
        <caption>{t('Observations grouped by source and verified scope', '按来源和已验证范围分组的观测')}</caption>
        <thead><tr><th scope="col">{t('Observation', '观测')}</th><th scope="col">{t('IP addresses', 'IP 地址')}</th><th scope="col">{t('Bridge / Port', '网桥 / 端口')}</th><th scope="col">VLAN</th><th scope="col">{t('Evidence', '证据')}</th></tr></thead>
        <tbody>
          {#each rows as row (row.id)}
            {@const endpoint = row.endpoint}
            {#if endpoint}
              <tr>
                <th scope="row">
                  <Link href={endpointsRoute + '/' + encodeURIComponent(row.id) + model.query}>{endpointTitle(endpoint)}</Link>
                  <small>{sourceLabel(endpoint.basis)}</small>
                </th>
                <td>
                  {#each endpoint.addresses as address (address)}
                    <small class="mono">{address}</small>
                  {:else}
                    <span>{t('Unreported', '未报告')}</span>
                  {/each}
                </td>
                <td>
                  <div>{@render scope('bridge', endpoint.bridge_ref, endpoint.bridge_name)}</div>
                  <div>{@render scope('port', endpoint.port_ref, endpoint.port_name)}</div>
                  {#if expert && endpoint.interface_ref}
                    <div>{@render scope('interface', endpoint.interface_ref, endpoint.interface_name)}</div>
                  {/if}
                </td>
                <td>{#if endpoint.vlan !== undefined}<Link href={vlanPath(endpoint)}>VLAN {endpoint.vlan}</Link>{:else}{t('Unreported', '未报告')}{/if}</td>
                <td>
                  {number(endpoint.evidence_total)}
                  {#if endpoint.evidence_truncated}<small>{t(`${number(endpoint.evidence.length)} retained here`, `此处保留 ${number(endpoint.evidence.length)} 条`)}</small>{/if}
                </td>
              </tr>
            {/if}
          {:else}
            <tr><td colspan="5">
              {#if page.availability !== 'complete' || page.truncated}
                {t('No endpoint observations are available in the observed portion of this scope.', '此范围已观测的部分没有可用端点观测。')}
              {:else if filtered}
                {t('No endpoint observations match these filters.', '没有符合筛选条件的端点观测。')}
              {:else}
                {t('The observed scope has no endpoint observations.', '已观测范围内没有端点观测。')}
              {/if}
            </td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if page.next_cursor || routeQuery.has('cursor')}
      <nav class="actions" aria-label={t('Endpoint pages', '端点分页')}>
        <Link href={endpointsPath(model.query)}>{t('First page', '第一页')}</Link>
        {#if page.next_cursor}<Link href={endpointsPath(model.query, page.next_cursor)}>{t('Next page', '下一页')}</Link>{/if}
      </nav>
    {/if}
  {:else}
    <p class="notice warning" role="status">{page.freshness === 'stale' ? t('The endpoint observations are stale.', '端点观测已过期。') : t('Current endpoint observations are unavailable for this scope.', '此范围的当前端点观测不可用。')}</p>
  {/if}
  <section class="panel" aria-label={t('Source coverage', '来源覆盖范围')}>
    <h2>{t('Source coverage', '来源覆盖范围')}</h2>
    <div class="source-overview">
      {#each page.sources ?? [] as coverage (coverage.kind)}
        {@const [unit, translatedUnit] = coverage.scope_unit === 'bridge' ? ['Bridges', '网桥'] : ['Interfaces', '接口']}
        <div class="source-summary">
          <h3>{sourceLabel(coverage.kind)}</h3>
          <p class="source-status">
            <ObservationBadge value={coverage.availability} {locale} />
            <ObservationBadge value={coverage.source.freshness} {locale} />
          </p>
          <p>{t(
            `${number(coverage.observed)} of ${number(coverage.eligible)} ${unit} observed`,
            `已观测 ${number(coverage.observed)} 个${translatedUnit}，共 ${number(coverage.eligible)} 个`,
          )}</p>
          {#if coverage.source.observed_at}
            <p class="muted">{t('Sampled', '采样时间')} <time datetime={coverage.source.observed_at}>{formatTime(locale, coverage.source.observed_at) ?? t('Unknown', '未知')}</time></p>
          {/if}
          {#if coverage.scope_reason}<p title={coverage.scope_reason}>{endpointReason(coverage.scope_reason, locale)}</p>{/if}
          {#if coverage.reason}<p title={coverage.reason}>{sourceReason(coverage.kind, coverage.reason)}</p>{/if}
          {#if coverage.truncated}<p>{t('Retained observations reached the source limit.', '已保留的观测达到此来源的上限。')}</p>{/if}
          {#if expert}
            <dl>
              <dt>{t('Provider', '提供方')}</dt><dd>{coverage.source.provider_id}</dd>
              <dt>{t('Authority', '数据来源标识')}</dt><dd>{coverage.source.authority}</dd>
              <dt>{t('Confidence', '验证程度')}</dt><dd title={coverage.source.confidence}>{observationStatus('confidence', coverage.source.confidence, locale)}</dd>
            </dl>
          {/if}
        </div>
      {/each}
    </div>
    {#if expert}
      <details>
        <summary>{t('Snapshot identity', '快照标识')}</summary>
        <dl>
          <dt>{t('Snapshot', '快照')}</dt><dd class="mono">{page.snapshot_id}</dd>
          <dt>{t('Generation', '实例世代')}</dt><dd class="mono">{page.instance_generation ?? t('Unknown', '未知')}</dd>
        </dl>
      </details>
    {/if}
  </section>
{:else if detail && observedItem && !entry}
  <p class="notice warning" role="status">{t('Current endpoint evidence is unavailable.', '当前端点证据不可用。')}</p>
{:else if entry && observedItem}
  <section class="panel" aria-label={t('Endpoint scope', '端点范围')}>
    <h2>{t('Observed scope', '观测范围')}</h2>
    <dl>
      <dt>{t('Source', '来源')}</dt><dd>{sourceLabel(entry.basis)} <ObservationBadge value={observedItem.source.freshness} {locale} /></dd>
      <dt>MAC</dt><dd class="mono">{entry.mac ?? t('Unreported', '未报告')}</dd>
      <dt>{t('IP addresses', 'IP 地址')}</dt>
      <dd>
        {#each entry.addresses as address (address)}
          <span class="mono observed-address">{address}</span>
        {:else}{t('Unreported', '未报告')}{/each}
      </dd>
      <dt>{t('Bridge', '网桥')}</dt><dd>{@render scope('bridge', entry.bridge_ref, entry.bridge_name)}</dd>
      <dt>{t('Port', '端口')}</dt><dd>{@render scope('port', entry.port_ref, entry.port_name)}</dd>
      <dt>{t('Interface', '接口')}</dt><dd>{@render scope('interface', entry.interface_ref, entry.interface_name)}</dd>
      <dt>VLAN</dt><dd>{#if entry.vlan !== undefined}<Link href={vlanPath(entry)}>VLAN {entry.vlan}</Link>{:else}{t('Unreported', '未报告')}{/if}</dd>
    </dl>
  </section>
  <section class="panel" aria-label={t('Endpoint evidence', '端点证据')}>
    <h2>{t('Endpoint evidence', '端点证据')}</h2>
    {#if entry.evidence_truncated}
      <p class="notice warning" role="status">{t(
        `Showing ${number(entry.evidence.length)} of ${number(entry.evidence_total)} retained observations for this endpoint.`,
        `显示此端点保留的 ${number(entry.evidence.length)} 条观测，共 ${number(entry.evidence_total)} 条。`,
      )}</p>
    {/if}
    {#each entry.evidence as evidence (evidence.ref.kind + '/' + evidence.ref.id)}
      {@const caption = Object.hasOwn(evidenceLinks, evidence.ref.kind) ? evidenceLinks[evidence.ref.kind] : undefined}
      {@const href = caption ? refPath(evidence.ref) : null}
      <article class="evidence-item">
        <h3>
          {#if href && caption}<Link {href}>{t(...caption)}</Link>
          {:else}<span>{t('Source evidence', '来源证据')}</span>{/if}
        </h3>
        <p class="source-status">
          <ObservationBadge value={evidence.state} {locale} neighbor={evidence.ref.kind === 'neighbor'} evidence />
          <ObservationBadge value={evidence.source.freshness} {locale} />
        </p>
        {#if !href}<p class="mono">{t(`Reference ${evidence.ref.kind}/${evidence.ref.id} is unavailable.`, `引用 ${evidence.ref.kind}/${evidence.ref.id} 不可用。`)}</p>{/if}
        <dl>
          {#if evidence.source.observed_at}
            <dt>{t('Sampled', '采样时间')}</dt><dd><time datetime={evidence.source.observed_at}>{formatTime(locale, evidence.source.observed_at) ?? t('Unknown', '未知')}</time></dd>
          {/if}
          {#if evidence.mac}<dt>{t('Reported MAC', '报告的 MAC 地址')}</dt><dd class="mono">{evidence.mac}</dd>{/if}
          {#if evidence.ip}<dt>{t('Reported IP', '报告的 IP 地址')}</dt><dd class="mono">{evidence.ip}{#if evidence.family} ({neighborFamily(evidence.family, locale)}){/if}</dd>{/if}
          {#if evidence.vlan !== undefined}<dt>{t('Reported VLAN', '报告的 VLAN')}</dt><dd>{evidence.vlan}</dd>{/if}
          {#if evidence.ofport !== undefined}<dt>{t('Native port', '原生端口')}</dt><dd>{evidence.ofport}</dd>{/if}
          {#if evidence.port_name}<dt>{t('Reported native name', '报告的原生名称')}</dt><dd>{evidence.port_name}</dd>{/if}
          {#if evidence.port_resolution && evidence.port_resolution !== 'resolved'}
            <dt>{t('Port association', '端口关联')}</dt><dd>{fdbPortResolution(evidence.port_resolution, locale)}</dd>
          {/if}
          {#if evidence.chassis_id}<dt>{t('Advertised chassis', '通告的机箱 ID')}</dt><dd class="mono">{lldpIdentifier(evidence.chassis_id, locale)}</dd>{/if}
          {#if evidence.lldp_port_id}<dt>{t('Advertised port', '通告的端口 ID')}</dt><dd class="mono">{lldpIdentifier(evidence.lldp_port_id, locale)}</dd>{/if}
          {#if evidence.system_name}<dt>{t('Advertised system', '通告的系统')}</dt><dd>{evidence.system_name}</dd>{/if}
          {#if evidence.last_seen_at}
            <dt>{evidence.ref.kind === 'fdb_entry' ? t('Last seen estimate', '最近出现时间（估算）') : t('Last seen', '最近出现时间')}</dt>
            <dd><time datetime={evidence.last_seen_at}>{formatTime(locale, evidence.last_seen_at) ?? t('Unknown', '未知')}</time></dd>
          {/if}
          {#if expert}
            {#if evidence.ttl_seconds !== undefined}<dt>{t('Advertised TTL (s)', '通告的 TTL（秒）')}</dt><dd>{number(evidence.ttl_seconds)}</dd>{/if}
            <dt>{t('Provider', '提供方')}</dt><dd>{evidence.source.provider_id}</dd>
            <dt>{t('Authority', '数据来源标识')}</dt><dd>{evidence.source.authority}</dd>
            <dt>{t('Confidence', '验证程度')}</dt><dd title={evidence.source.confidence}>{observationStatus('confidence', evidence.source.confidence, locale)}</dd>
          {/if}
        </dl>
      </article>
    {/each}
  </section>
{/if}

<style>
  h1, dd, .breadcrumbs, .observed-address { overflow-wrap: anywhere; }
  .endpoint-filters { display: flex; align-items: end; flex-wrap: wrap; gap: .75rem; margin-block: 1rem; }
  .endpoint-filters > div { display: grid; gap: .25rem; min-width: 0; }
  .endpoint-filters input { width: 13rem; max-width: 100%; }
  .endpoint-filters select { max-width: 100%; }
  .source-overview { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 15rem), 1fr)); gap: .75rem; }
  .source-summary { min-width: 0; border: 1px solid var(--border); border-radius: 6px; padding: .75rem; overflow-wrap: anywhere; }
  .source-summary h3, .evidence-item h3 { margin-top: 0; }
  .source-status { display: flex; align-items: center; flex-wrap: wrap; gap: .4rem; }
  .evidence-item + .evidence-item { margin-top: 1rem; padding-top: 1rem; border-top: 1px solid var(--border); }
  .table-scroll table { min-width: 43rem; }
  .observed-address { display: block; }
  @media (max-width: 600px) {
    .endpoint-filters > div { width: 100%; }
    .endpoint-filters input, .endpoint-filters select { width: 100%; }
  }
</style>
