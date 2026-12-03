<script lang="ts">
  import type { Model } from './model';
  import type { InventoryField, SpanningTree, SpanningTreeObservationPage } from '../../clients/typescript/public-v1.generated';
  import { untrack } from 'svelte';
  import { controller, navigate } from './model';
  import Link from './Link.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import ObservationBadge from './ObservationBadge.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import { treeAvailability, treeObservationReason, treeOwnership, treeParticipation, treeProtocol } from './spanning-tree-observation';
  import SpanningTreeFields from './SpanningTreeFields.svelte';
  import SpanningTreeValidation from './SpanningTreeValidation.svelte';
  import SpanningTreeEditor from './SpanningTreeEditor.svelte';

  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const detail = $derived(model.path.startsWith('/switching/spanning-tree/'));
  const item = $derived(detail && model.resource.value ? model.resource.value as unknown as SpanningTree : null);
  const page = $derived(!detail && model.resource.value ? model.resource.value as unknown as SpanningTreeObservationPage : null);
  let filter = $state(untrack(() => new URLSearchParams(model.query).get('filter') ?? ''));
  let filterScope: string | undefined;
  $effect(() => {
    const scope = model.path + model.query;
    if (scope !== filterScope) {
      filter = new URLSearchParams(model.query).get('filter') ?? '';
      filterScope = scope;
    }
  });
  function filterPage(event: SubmitEvent) {
    event.preventDefault();
    const query = new URLSearchParams({limit:'25'});
    if (filter) query.set('filter', filter);
    navigate('/switching/spanning-tree?' + query);
  }
  function pagePath(cursor = '') {
    const q = new URLSearchParams(model.query); q.set('limit', q.get('limit') ?? '100');
    if (cursor) q.set('cursor', cursor); else q.delete('cursor');
    return '/switching/spanning-tree?' + q;
  }
  function subset(fields: Record<string, InventoryField>, names: string[]) {
    return Object.fromEntries(Object.entries(fields).filter(([name]) => names.includes(name)));
  }
</script>

<header class="page-heading">
  <div><p class="eyebrow">{t('Switching / Spanning tree', '交换 / 生成树')}</p><h1>STP / RSTP</h1><p>{t('Review configured STP/RSTP settings and the latest reported state.', '查看 STP/RSTP 配置和最新报告的状态。')}</p></div>
  <button onclick={() => controller.refresh()}>{t('Refresh spanning tree', '刷新生成树')}</button>
</header>
{#if item?.execution?.available}
  <p class="notice">{t('Guarded change · Prepare a Candidate → Diff / Validation → Safe Apply → Event / Audit. Native installation and management reachability are checked separately.', '受保护变更。准备候选变更 → 差异与校验 → 安全应用 → 事件与审计。原生安装和管理连通性会分别验证。')}</p>
{:else if item?.preparation?.available}
  <p class="notice">{t('Draft review only · Prepare a Candidate → Diff / Validation. STP/RSTP execution remains unavailable.', '仅可审阅草稿。准备候选变更 → 差异与校验。STP/RSTP 执行仍不可用。')}</p>
{:else}
  <p class="notice">{t('Observe only · Configuration editing is not available. Configuration changes will use Candidate → Diff / Validation → Safe Apply → Event / Audit.', '仅供观测。配置编辑当前不可用。配置变更采用候选变更 → 差异与校验 → 安全应用 → 事件与审计。')}</p>
{/if}
<ObservationNotice load={model.resource} {locale} />
{#if page}
  <form class="filter-bar" onsubmit={filterPage}><label for="tree-filter">{t('Bridge name', '网桥名称')}</label><input id="tree-filter" type="search" bind:value={filter} maxlength="1024" /><button type="submit">{t('Filter Bridges', '筛选网桥')}</button></form>
  {#if page.source?.freshness !== 'fresh'}<p class="notice warning" role="status">{t('Stale observation. Refresh before relying on reported state.', '观测已过期，请刷新后再使用报告状态。')}</p>{/if}
  <section class="tree-list" aria-label={t('Spanning tree Bridges', '生成树网桥')}>
    {#each page.items as bridge}
      <article class="panel"><h2><Link href={`/switching/spanning-tree/${bridge.management_id}`}>{bridge.name}</Link></h2><dl><dt>{t('Configured protocol', '已配置协议')}</dt><dd>{treeProtocol(locale, bridge.spanning_tree.protocol)}</dd><dt>{t('Configuration availability', '配置可用性')}</dt><dd>{treeAvailability(locale, bridge.spanning_tree.availability)}</dd><dt>{t('Ports in snapshot', '快照端口数')}</dt><dd>{observationNumber(bridge.port_count, locale)}</dd></dl><ObservationBadge value={bridge.source.freshness} {locale} /></article>
    {:else}<p class="notice">{t('No Bridges in this authorized result.', '当前权限范围内没有网桥。')}</p>{/each}
  </section>
  <div class="actions"><Link href={pagePath()}>{t('First spanning tree page', '生成树第一页')}</Link>{#if page.next_cursor}<Link href={pagePath(page.next_cursor)}>{t('Next spanning tree page', '生成树下一页')}</Link>{/if}<span>{page.truncated ? t('More Bridges exist in this snapshot.', '此快照还有更多网桥。') : t('End of this Bridge snapshot.', '已到达网桥快照末尾。')}</span></div>
{:else if item}
  <section class="panel" aria-label={t('Bridge spanning tree intent', '网桥生成树配置')}>
    <h2>{item.name}</h2><div class="actions"><Link href={`/bridges/${item.bridge_ref.id}`}>{t('Review Bridge', '查看网桥')}</Link><Link href={`/interfaces?bridge_id=${item.bridge_ref.id}`}>{t('Review Bridge Interfaces', '查看网桥接口')}</Link><Link href="/switching/spanning-tree">{t('All spanning tree Bridges', '所有生成树网桥')}</Link></div>
    {#if item.source.freshness !== 'fresh'}<p class="notice warning" role="status">{t('Stale observation. Reported values are retained for review; current participation is Unknown.', '观测已过期。保留的报告值可供查阅，当前参与状态未知。')}</p>{/if}
    {#if item.spanning_tree.protocol === 'invalid-both-enabled'}<p class="notice warning" role="alert">{t('STP and RSTP are both configured. This native conflict needs explicit review; no protocol is chosen automatically.', 'STP 和 RSTP 均已配置。请明确审阅此原生冲突，系统不会自动选择协议。')}</p>{/if}
    <dl><dt>{t('Configured protocol', '已配置协议')}</dt><dd><strong>{treeProtocol(locale, item.spanning_tree.protocol)}</strong></dd><dt>{t('Availability', '可用性')}</dt><dd>{treeAvailability(locale, item.spanning_tree.availability)}</dd><dt>{t('Configuration ownership', '配置归属')}</dt><dd>{treeOwnership(locale, item.spanning_tree.ownership)}</dd><dt>{t('Observed by', '观测来源')}</dt><dd>{item.source.provider_id} · {#if item.source.observed_at}<time datetime={item.source.observed_at}>{formatTime(locale, item.source.observed_at) ?? t('Unknown', '未知')}</time>{:else}{t('Unknown', '未知')}{/if} · {observationStatus('observation', item.source.freshness, locale)}</dd></dl>
    <p>{t('Enabling, disabling or changing spanning tree can interrupt management connectivity. Bond, internal and mirror output Ports do not participate in native STP/RSTP. Mirror output associations and unverified Interface types remain Unknown here.', '启用、禁用或更改生成树可能中断管理连接。原生 STP/RSTP 排除 Bond、内部和镜像输出端口。镜像输出关系和未经验证的接口类型显示为未知。')}</p>
    <SpanningTreeFields fields={subset(item.spanning_tree.configuration, ['stp_enable','rstp_enable'])} {expert} {locale} />
  </section>
  <div class="columns"><section class="panel"><h2>{t('Bridge basic parameters', '网桥基本参数')}</h2><SpanningTreeFields fields={expert ? item.spanning_tree.configuration : subset(item.spanning_tree.configuration, ['stp-priority','stp-hello-time','stp-max-age','stp-forward-delay','rstp-priority','rstp-max-age','rstp-forward-delay'])} {expert} {locale} /><p class="muted">{t('Unset parameters retain the native default. A configured value is not evidence that it was applied.', '未设置的参数使用原生默认值。请查看运行态报告以确认配置是否已应用。')}</p></section><section class="panel"><h2>{t('Bridge runtime observations', '网桥运行态观测')}</h2><SpanningTreeFields fields={expert ? item.spanning_tree.runtime : subset(item.spanning_tree.runtime, ['stp_bridge_id','stp_designated_root','rstp_bridge_id','rstp_root_id'])} {expert} {locale} runtime /></section></div>
  <SpanningTreeValidation draftAvailable={item.preparation?.available} executionAvailable={item.execution?.available} validation={item.spanning_tree.parameter_validation} {expert} {locale} />
  <SpanningTreeEditor {model} {item} {desktop} {expert} {locale} />
  <section aria-label={t('Spanning tree Ports', '生成树端口')}><h2>{t('Port participation and runtime', '端口参与及运行状态')}</h2><p>{t('Participation describes Port configuration and native exclusions. An enabled Port participates only when its Bridge protocol is enabled.', '参与状态反映端口配置和原生排除条件。端口与所属网桥的协议均启用时，端口才参与生成树。')}</p>
    {#each item.ports as port}
      <article class="panel"><h3><Link href={`/ports/${port.port_ref.id}`}>{port.name}</Link></h3><dl><dt>{t('STP participation', 'STP 参与状态')}</dt><dd>{treeParticipation(locale, port.spanning_tree.stp_participation)}{#if port.spanning_tree.stp_participation.reason} · <span title={port.spanning_tree.stp_participation.reason}>{treeObservationReason(locale, port.spanning_tree.stp_participation.reason)}</span>{/if}</dd><dt>{t('RSTP participation', 'RSTP 参与状态')}</dt><dd>{treeParticipation(locale, port.spanning_tree.rstp_participation)}{#if port.spanning_tree.rstp_participation.reason} · <span title={port.spanning_tree.rstp_participation.reason}>{treeObservationReason(locale, port.spanning_tree.rstp_participation.reason)}</span>{/if}</dd></dl><SpanningTreeFields fields={expert ? port.spanning_tree.runtime : subset(port.spanning_tree.runtime, ['stp_state','stp_role','rstp_port_state','rstp_port_role'])} {expert} {locale} runtime />{#if expert}<details><summary>{t('Port native configuration', '端口原生配置')}</summary><SpanningTreeFields fields={port.spanning_tree.configuration} {expert} {locale} /></details>{/if}</article>
    {:else}<p class="notice">{t('No Port details in this snapshot.', '此快照没有端口详情。')}</p>{/each}
    {#if item.ports_truncated}<p class="notice warning" role="status">{t('Partial Port detail. The response budget was reached; review the remaining Ports through Bridge inventory.', '已达到响应大小限制，详情仅覆盖部分端口。请在网桥清单中查看其余端口。')}</p>{/if}
  </section>
  {#if expert}<details><summary>{t('Native identity and configuration availability', '原生标识和配置可用性')}</summary><dl><dt>{t('Management ID', '管理 ID')}</dt><dd class="mono">{item.management_id}</dd><dt>{t('OVS UUID', 'OVS UUID')}</dt><dd class="mono">{item.ovs_uuid}</dd><dt>{t('Generation', '实例世代')}</dt><dd class="mono">{item.instance_generation}</dd><dt>{t('Snapshot', '快照')}</dt><dd class="mono">{item.snapshot_id}</dd><dt>{t('Configuration availability', '配置可用性')}</dt><dd>{item.execution?.available ? t('Separate guarded change authorization', '单独授予的受保护变更权限') : treeObservationReason(locale, item.write_reason)}</dd></dl><p>{item.execution?.available ? t('Native verification and Safe Apply are required for execution.', '执行需要原生验证和安全应用。'):item.preparation?.available ? t('STP/RSTP execution is unavailable.', 'STP/RSTP 执行当前不可用。') : t('Configuration editing is unavailable.', '配置编辑当前不可用。')} {t('Standard and Expert have the same permissions and safeguards.', '标准和专家视图使用相同的权限和保护措施。')}</p></details>{/if}
  <p class="muted">{t('Native behavior reference:', '原生行为参考')} <a href="https://www.openvswitch.org/support/dist-docs/ovs-vswitchd.conf.db.5.html" target="_blank" rel="noreferrer">{t('Open vSwitch database manual', 'Open vSwitch 数据库手册')}</a>{t('. Observation does not establish loop prevention across the network.', '。可另行验证网络环路防护效果。')}</p>
{/if}

<style>
  .tree-list { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 18rem), 1fr)); gap: 1rem; }
  .filter-bar { display: flex; flex-wrap: wrap; align-items: center; gap: .7rem; margin: 1rem 0; }
  article.panel { margin-bottom: 1rem; }
</style>
