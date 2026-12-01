<script lang="ts">
  import Link from './Link.svelte';
  import { navigate, refPath, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import {
    canOpenSearch, canOpenTopology, searchQuery, searchRoute, searchURL, topologyAnchor,
    topologySelection, topologyURL, type QuerySource,
  } from './navigation-query';

  let { model, locale, expert }: { model: Model; locale: Locale; expert: boolean } = $props();
  const isSearch = $derived(model.path === searchRoute);
  const routeQuery = $derived(model.query);
  const query = $derived(searchQuery(routeQuery));
  const anchor = $derived(topologySelection(model.query));
  const canRead = $derived(model.sessionReady &&
    (isSearch ? canOpenSearch(model.session) : canOpenTopology(model.session)));
  const search = $derived(canRead && isSearch ? model.search.value : null);
  const graph = $derived(canRead && !isSearch ? model.localTopology.value : null);
  const number = $derived(new Intl.NumberFormat(locale));
  let term = $state('');
  $effect(() => { term = query.term; });
  const t = (en: string, zh: string) => label(locale, en, zh);
  const kindLabels: Record<string, readonly [string, string]> = {
    bridge: ['Bridges', '网桥'], port: ['Ports', '端口'], interface: ['Interfaces', '接口'],
    vlan: ['VLAN memberships', 'VLAN 成员关系'], mac: ['MAC addresses', 'MAC 地址'],
    ip: ['IP addresses', 'IP 地址'], job: ['Jobs', '作业'], event: ['Events', '事件'],
    audit: ['Audit records', '审计记录'], neighbor: ['ARP and NDP', 'ARP 与 NDP'],
    lldp: ['LLDP', 'LLDP'], ovsdb: ['OVSDB', 'OVSDB'],
  };
  function kindName(kind: string) { return t(...(kindLabels[kind] ?? [kind, kind] as const)); }
  function availability(value: string) {
    switch (value) {
      case 'complete': return t('Available', '可用');
      case 'degraded': return t('Partial evidence', '证据不完整');
      case 'unavailable': return t('Unavailable', '不可用');
      case 'unknown': return t('Unknown', '未知');
      default: return value;
    }
  }
  function submit(event: SubmitEvent) {
    event.preventDefault();
    const input = term.trim();
    if (input) navigate(searchURL(input));
  }
</script>

{#snippet sourceFacts(source: QuerySource)}
  <span class="muted">
    {source.provider_id} · {source.freshness}
    {#if expert} · {source.authority} · {source.confidence}{/if}
    {#if formatTime(locale, source.observed_at)} · {formatTime(locale, source.observed_at)}{/if}
  </span>
{/snippet}

{#if isSearch}
  <header class="page-heading">
    <div><h1>{t('Search Results', '搜索结果')}</h1></div>
  </header>
  {#if canRead}
    <form class="panel" onsubmit={submit}>
      <label>{t('Search management resources', '搜索管理资源')}
        <input type="search" bind:value={term} maxlength="256" required />
      </label>
      <button type="submit">{t('Search', '搜索')}</button>
    </form>
  {/if}
  {#if !model.sessionReady}
    <p class="notice" role="status">{t('Current session unavailable.', '当前会话不可用。')}</p>
  {:else if !canRead}
    <p class="notice" role="status">{t('Permission denied.', '权限不足。')}</p>
  {:else if !query.term}
    <p class="notice" role="status">{t('Enter a name, identifier, VLAN, MAC or IP address.', '请输入名称、标识、VLAN、MAC 或 IP 地址。')}</p>
  {:else if model.search.status !== 'ready' || !search}
    <div class="notice" role="status">
      {model.search.status === 'loading' ? t('Searching…', '正在搜索…') : t('Search is currently unavailable.', '当前无法搜索。')}
      {#if model.search.error}<p class="mono">{model.search.error}</p>{/if}
      {#if query.cursor}<Link href={searchURL(query.term, query.kind)}>{t('Return to first page', '返回第一页')}</Link>{/if}
    </div>
  {:else}
    <section class="panel" aria-labelledby="search-matches">
      <h2 id="search-matches">{t('Matches', '匹配项')}</h2>
      {#if query.kind}<p><Link href={searchURL(query.term)}>{t('All available resource types', '所有可用资源类型')}</Link></p>{/if}
      {#if search.groups.length === 0}
        <p role="status">{t('No searchable resource types are available for this session and query.', '此会话和查询没有可搜索的资源类型。')}</p>
      {:else}
        {#if search.items.length === 0}
          <p role="status">{search.groups.some((group) => group.availability !== 'complete' || group.truncated)
            ? t('No matches in the available evidence.', '可用证据中没有匹配项。')
            : t('No results match this search.', '没有符合此查询的结果。')}</p>
        {/if}
        {#each search.groups as group (group.kind)}
          <section class="query-group" aria-label={kindName(group.kind)}>
            <h3>{kindName(group.kind)}</h3>
            <p>
              {number.format(group.matched)} · {availability(group.availability)}
              {#if group.reason} <span class="mono">{group.reason}</span>{/if}
              {#if group.truncated} · {t('Bounded results', '结果有上限')}{/if}
            </p>
            {#if expert}<p>{@render sourceFacts(group.source)}</p>{/if}
            {#if !query.kind && (group.matched > 0 || group.availability !== 'complete')}
              <p><Link href={searchURL(query.term, group.kind)}>{t('Search only this type', '仅搜索此类型')}</Link></p>
            {/if}
            <ul class="query-list">
              {#each search.items.filter((item) => item.resource_kind === group.kind) as item (item.id)}
                {@const link = refPath(item.resource_ref)}
                {@const local = topologyAnchor(item.resource_ref)}
                <li>
                  {#if link}<Link href={link}>{item.label}</Link>{:else}<span>{item.label}</span>{/if}
                  {#if local && canOpenTopology(model.session)}
                    <Link href={topologyURL(local)}>{t('Local topology', '本地拓扑')}</Link>
                  {/if}
                  {@render sourceFacts(item.source)}
                  {#if expert}
                    <small class="mono">{item.resource_ref.id}
                      {#if item.ovs_uuid} · {item.ovs_uuid}{/if}
                      {#if item.instance_generation} · {item.instance_generation}{/if}
                    </small>
                  {/if}
                </li>
              {/each}
            </ul>
          </section>
        {/each}
      {/if}
      <div class="actions">
        {#if query.cursor}<Link href={searchURL(query.term, query.kind)}>{t('First page', '第一页')}</Link>{/if}
        {#if search.next_cursor}
          <Link href={searchURL(query.term, query.kind, search.next_cursor)}>{t('Next page', '下一页')}</Link>
        {/if}
      </div>
    </section>
  {/if}
{:else}
  <header class="page-heading">
    <div>
      <h1>{t('Local topology', '本地拓扑')}</h1>
      <p>{t('Direct Bridge, Port and Interface relationships and observations.', '显示网桥、端口、接口的直接关联和观测证据。')}</p>
    </div>
  </header>
  {#if !model.sessionReady}
    <p class="notice" role="status">{t('Current session unavailable.', '当前会话不可用。')}</p>
  {:else if !canRead}
    <p class="notice" role="status">{t('Permission denied.', '权限不足。')}</p>
  {:else if !anchor}
    <p class="notice">{t('Open local topology from a Bridge, Port or Interface.', '请从网桥、端口或接口打开本地拓扑。')} <Link href={searchRoute}>{t('Search', '搜索')}</Link></p>
  {:else if !graph}
    <div class="notice" role="status">
      {model.localTopology.status === 'loading' ? t('Loading local topology…', '正在加载本地拓扑…')
        : t('Local topology is currently unavailable.', '当前无法获取本地拓扑。')}
      {#if model.localTopology.error}<p class="mono">{model.localTopology.error}</p>{/if}
    </div>
  {:else}
    <section class="panel">
      <h2>{graph.anchor?.name ?? t('Topology evidence', '拓扑证据')}</h2>
      <p>{availability(graph.availability)} {graph.reason ?? ''}</p>
      {#if graph.truncated}<p>{t('This view reached its relationship or observation limit.', '此视图已达到关联或观测记录上限。')}</p>{/if}
      {#if graph.anchor}
        {@const selected = refPath(graph.anchor.resource_ref)}
        {#if selected}<p><Link href={selected}>{t('Open selected resource', '打开当前资源')}</Link></p>{/if}
        <h3>{t('Direct relationships', '直接关联')}</h3>
        {#if graph.links.length === 0}<p>{t('No direct relationship is proven in the current view.', '当前视图没有已证实的直接关联。')}</p>{/if}
        <ul class="query-list">
          {#each graph.links as link (link.from.id + '/' + link.to.id)}
            {@const relative = graph.nodes.find((item) => item.resource_ref.id ===
              (link.from.id === anchor.id ? link.to.id : link.from.id))}
            {#if relative}
              {@const detail = refPath(relative.resource_ref)}
              <li>
                <span class="muted">{relative.resource_ref.kind === 'bridge' ? t('Bridge', '网桥')
                  : relative.resource_ref.kind === 'port' ? t('Port', '端口') : t('Interface', '接口')} · </span>
                {#if detail}<Link href={detail}>{relative.name}</Link>{:else}{relative.name}{/if}
                <Link href={topologyURL(relative.resource_ref)}>{t('View its local topology', '查看此资源的本地拓扑')}</Link>
                {@render sourceFacts(link.source)}
                {#if expert}<small class="mono">{relative.resource_ref.id} · {relative.ovs_uuid}</small>{/if}
              </li>
            {/if}
          {/each}
        </ul>
        {#if graph.anchor.resource_ref.kind === 'interface'}
          <h3>{t('Interface observations', '接口观测')}</h3>
          {#if graph.observations.length === 0}
            <p>{t('No current ARP, NDP or LLDP observation is available.', '当前没有可用的 ARP、NDP 或 LLDP 观测。')}</p>
          {/if}
          <ul class="query-list">
            {#each graph.observations as observation (observation.resource_ref.kind + '/' + observation.resource_ref.id)}
              {@const detail = refPath(observation.resource_ref)}
              <li>
                {#if detail}<Link href={detail}>{observation.label}</Link>{:else}{observation.label}{/if}
                <span>{observation.state}</span>
                {@render sourceFacts(observation.source)}
              </li>
            {/each}
          </ul>
        {/if}
      {/if}
      <h3>{t('Evidence sources', '证据来源')}</h3>
      <ul class="query-list">
        {#each graph.sources as source (source.kind)}
          <li>{kindName(source.kind)} · {availability(source.availability)} {source.reason ?? ''} {@render sourceFacts(source.source)}</li>
        {/each}
      </ul>
    </section>
  {/if}
{/if}

<style>
  .query-group { padding-block: 0.75rem; border-top: 1px solid var(--border); }
  .query-list { padding-inline-start: 1.25rem; }
  .query-list li { margin-block: 0.5rem; overflow-wrap: anywhere; }
  .query-list li :global(a) { margin-inline-end: 0.6rem; }
  .query-list li small { display: block; }
</style>
