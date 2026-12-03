<script lang="ts">
  import type { Bridge, BridgePage, ResourceRef, Source } from '../../clients/typescript/public-v1.generated';
  import { isManagementID } from './checkpoints';
  import { bridgeListPath } from './interface-query';
  import { controller, refPath, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const list = $derived(model.path === '/bridges');
  const page = $derived(list && model.resource.status === 'ready' && Array.isArray(model.resource.value?.items)
    ? model.resource.value as BridgePage & { source?: Source; availability?: string; reason?: string }
    : null);
  const id = $derived(model.path.split('/')[2]);
  const bridge = $derived(!list && model.resource.status === 'ready' && model.resource.value?.resource_kind === 'bridge' &&
    model.resource.value.management_id === id && model.resource.value.id === id && isManagementID(id)
    ? model.resource.value as Bridge : null);
  const portRefs = $derived(Array.isArray(bridge?.port_refs) ? bridge.port_refs : null);
  const portLinks = $derived((portRefs ?? []).flatMap((ref: ResourceRef) => {
    const href = ref?.kind === 'port' && isManagementID(ref.id) ? refPath(ref) : null;
    return href ? [{ href, name: typeof ref.name === 'string' ? ref.name : ref.id }] : [];
  }));

  function datapath(bridge: Bridge) {
    const field = (bridge.fields as Record<string, { availability?: string }> | undefined)?.datapath_type;
    if (field?.availability === 'withheld') return t('Withheld', '已隐藏');
    if (bridge.datapath_type === 'default') return t('Native default', '原生默认值');
    return typeof bridge.datapath_type === 'string' && bridge.datapath_type && bridge.datapath_type !== 'unknown'
      ? bridge.datapath_type : t('Unknown', '未知');
  }
</script>

{#snippet observation(source: Source | undefined)}
  <Status value={source?.freshness} text={observationStatus('observation', source?.freshness, locale)} />
  {#if source?.observed_at}
    <span>{t('Observed', '观测时间')} <time datetime={source.observed_at}>
      {formatTime(locale, source.observed_at) ?? source.observed_at}
    </time></span>
  {/if}
  {#if expert && source}
    <span class="muted">{source.provider_id} · {source.authority} · {source.confidence}</span>
  {/if}
{/snippet}

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Switching', '交换')}</p>
    <h1>{list ? t('Bridges', '网桥列表') : t('Bridge', '网桥')}</h1>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh resource', '刷新资源')}</button>
</header>

{#if list}
  <p>{t('Select a Bridge to review its Interfaces, or', '选择网桥查看其接口，也可以')}
    <Link href="/interfaces">{t('review all Interfaces', '查看所有接口')}</Link>.</p>
{/if}
<LoadNotice load={model.resource} {locale} />

{#if page}
  <div class="summary">
    {@render observation(page.source)}
    <Status value={page.availability} text={observationStatus('observation', page.availability, locale)} />
    {#if expert && page.reason}<code>{page.reason}</code>{/if}
  </div>
  {#if page.source?.freshness === 'stale'}
    <p role="status" class="notice warning">{t('Showing the last observed Bridges.', '当前显示上次观测到的网桥。')}</p>
  {/if}
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the inventory table.) -->
  <div class="table-scroll" tabindex="0" role="region" aria-label={t('Bridge inventory', '网桥清单')}>
    <table>
      <thead>
        <tr><th scope="col">{t('Bridge', '网桥')}</th>
          <th scope="col">{t('Datapath type', '数据路径类型')}</th>
          <th scope="col">{t('Interfaces', '接口')}</th></tr>
      </thead>
      <tbody>
        {#each page.items as item}
          {@const itemID = item.management_id === item.id && isManagementID(item.id) ? item.id : null}
          <tr>
            <th scope="row">
              {#if itemID}<Link href={'/bridges/' + itemID}>{item.name}</Link>{:else}{t('Bridge identity unavailable', '网桥标识不可用')}{/if}
              {#if expert && itemID}<small class="mono">{itemID}</small>{/if}
            </th>
            <td>{datapath(item)}</td>
            <td>{#if itemID}<Link href={'/interfaces?bridge_id=' + itemID}>{t('Review Interfaces', '查看接口')}</Link>{:else}—{/if}</td>
          </tr>
        {:else}
          <tr><td colspan="3">{t('No authorized Bridges in this result.', '此结果中没有可查看的网桥。')}</td></tr>
        {/each}
      </tbody>
    </table>
  </div>
  <nav class="actions" aria-label={t('Bridge pages', '网桥分页')}>
    <Link href={bridgeListPath(model.query)}>{t('First Bridges page', '网桥首页')}</Link>
    {#if typeof page.next_cursor === 'string'}
      <Link href={bridgeListPath(model.query, page.next_cursor)}>{t('Next Bridges page', '网桥下一页')}</Link>
    {/if}
    <span>{page.truncated ? t('More Bridges exist in this server snapshot.', '此服务器快照还有更多网桥。')
      : t('End of this Bridge snapshot.', '已到达此网桥快照末尾。')}</span>
  </nav>
{:else if bridge}
  <section class="panel" aria-labelledby="bridge-details">
    <h2 id="bridge-details">{bridge.name}</h2>
    <div class="summary">{@render observation(bridge.source)}</div>
    {#if bridge.source?.freshness === 'stale'}
      <p role="status" class="notice warning">{t('Showing the last observation for this Bridge.', '当前显示此网桥的上次观测。')}</p>
    {/if}
    <dl>
      <dt>{t('Datapath type', '数据路径类型')}</dt><dd>{datapath(bridge)}</dd>
      {#if expert}
        <dt>{t('Management ID', '管理标识')}</dt><dd class="mono">{bridge.management_id}</dd>
        <dt>OVS UUID</dt><dd class="mono">{bridge.ovs_uuid}</dd>
        <dt>{t('Instance generation', '实例代次')}</dt><dd class="mono">{bridge.instance_generation}</dd>
      {/if}
    </dl>
    <p><Link href={'/interfaces?bridge_id=' + bridge.management_id}>{t('Review Interfaces on this Bridge →', '查看本网桥的接口 →')}</Link></p>
    <h3>{t('Ports', '端口')}</h3>
    {#if portLinks.length}
      <ul>
        {#each portLinks as port}<li><Link href={port.href}>{port.name}</Link></li>{/each}
      </ul>
    {/if}
    {#if !portRefs}<p>{t('Port relationships are unavailable.', '端口关系不可用。')}</p>
    {:else if !portRefs.length}<p>{t('No Ports in this observation.', '此观测中没有端口。')}</p>
    {:else if portRefs.length !== portLinks.length}<p>{t('Some Port identities are unavailable.', '部分端口标识不可用。')}</p>{/if}
    {#if expert}
      <details>
        <summary>{t('Authorized native resource', '已授权的原生资源')}</summary>
        <pre>{JSON.stringify(bridge, null, 2)}</pre>
      </details>
    {/if}
  </section>
  <nav class="actions" aria-label={t('Related Bridge views', '网桥相关页面')}>
    <Link href={'/switching/spanning-tree/' + bridge.management_id}>{t('Review STP / RSTP', '查看 STP / RSTP')}</Link>
    <Link href={'/visibility/telemetry/' + bridge.management_id}>{t('Review Telemetry', '查看遥测')}</Link>
    <Link href={'/visibility/statistics?bridge_id=' + bridge.management_id}>{t('Review Bridge statistics', '查看网桥统计')}</Link>
    <Link href={'/visibility/fdb?bridge=' + bridge.management_id}>{t('Review Bridge FDB', '查看网桥转发表')}</Link>
    <Link href={'/visibility/endpoints?bridge=' + bridge.management_id}>{t('Review Bridge endpoints', '查看网桥端点')}</Link>
  </nav>
{:else if model.resource.status === 'ready'}
  <p role="status" class="notice warning">{t('Bridge evidence is unavailable. Refresh and try again.', '网桥证据不可用。请刷新后重试。')}</p>
{/if}
