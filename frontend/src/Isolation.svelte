<script lang="ts">
  import type { Model } from './model';
  import type { Port, InventoryField } from '../../clients/typescript/public-v1.generated';
  import { controller } from './model';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { isolationMessage } from './isolation';
  import { observationStatus } from './management-observation';
  import { formatTime, label, type Locale } from './preferences';
  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const detail = $derived(model.path.split('/').length === 4);
  const item = $derived(detail ? model.resource.value as unknown as Port | null : null);
  const page = $derived(!detail ? model.resource.value : null);
  const items = $derived(Array.isArray(page?.items) ? page.items as Port[] : []);
  let desired = $state('protected');
  const field = $derived((item?.fields as Record<string,InventoryField> | undefined)?.protected);
  const source = $derived(observation(item));
  const candidate = $derived(model.workspace.value?.candidate);
  const workspaceConflict = $derived(!!candidate?.intents.length && (candidate.intents.length!==1 || candidate.intents[0].operation!=='port.isolation.set' || candidate.intents[0].object.management_id!==item?.management_id));
  const unavailable = $derived(!desktop || model.busy || !!model.pending || !model.sessionReady || !candidate || !!candidate.consumed_by || workspaceConflict);
  const availability: Record<string, string> = {
    unknown: '未知', unavailable: '不可用', withheld: '未获授权', unsupported: '不支持', unset: '未设置',
  };
  function isolationLabel(port: Port) {
    const f=(port.fields as Record<string,InventoryField> | undefined)?.protected;
    if (f?.availability === 'known' && typeof f.value === 'boolean')
      return f.value ? t('Protected', '受保护') : t('Unprotected', '未受保护');
    const state = f?.availability ?? 'unknown';
    return Object.hasOwn(availability, state) ? t(state, availability[state]) : t('unknown', '未知');
  }
  function observation(port: Port | null) {
    const value = port?.source;
    const current = value && typeof value === 'object' ? value as Record<string,unknown> : {};
    return {
      freshness: typeof current.freshness === 'string' ? current.freshness : 'unknown',
      provider: typeof current.provider_id === 'string' ? current.provider_id : null,
      time: typeof current.observed_at === 'string' ? current.observed_at : null,
    };
  }
  function stage(event: SubmitEvent) {
    event.preventDefault();
    if (!item?.isolation_execution?.available || unavailable) return;
    const existing=model.workspace.value?.candidate?.intents.find(i=>i.operation==='port.isolation.set'&&i.object.management_id===item.management_id);
    void controller.stageNativeIntent({
      intent_id:existing?.intent_id ?? crypto.randomUUID(),operation:'port.isolation.set',
      object:{management_id:item.management_id,ovs_uuid:item.ovs_uuid,instance_generation:item.instance_generation,table:'Port'},
      protected:desired==='protected',
    });
  }
  function next(cursor: string) {
    const query=new URLSearchParams(model.query);query.set('cursor',cursor);
    return '/switching/isolation?'+query;
  }
</script>

<section aria-label={t('Native port isolation', '原生端口隔离')}>
  <p class="eyebrow">{t('Switching', '交换')}</p>
  <h1>{t('Port isolation', '端口隔离')}</h1>
  <p>{t('Protected ports cannot forward to other protected ports on the same Bridge. Unprotected ports can communicate with both groups.', '同一网桥中的受保护端口不能相互转发。未受保护端口可以与两类端口通信。')}</p>
  <p>{t('This controls native OVS switching. It does not provide a firewall or general private VLAN policy.', '此功能控制 OVS 原生端口转发。防火墙和通用私有 VLAN 策略需要独立配置。')}</p>
  <LoadNotice load={model.resource} {locale} />
  {#if !detail}
    <div class="table-scroll"><table>
      <caption>{t('Observed ports in this page', '本页观测到的端口')}</caption>
      <thead><tr><th>{t('Port', '端口')}</th><th>{t('Isolation', '隔离')}</th><th>{t('Observation', '观测')}</th><th>{t('Configuration', '配置')}</th>{#if expert}<th>{t('Management ID', '管理 ID')}</th>{/if}</tr></thead>
      <tbody>{#each items as port (port.management_id)}
        <tr><th scope="row"><Link href={`/switching/isolation/${port.management_id}`}>{port.name}</Link></th><td>{isolationLabel(port)}</td><td>{observationStatus(observation(port).freshness, locale)}</td><td>{port.isolation_execution?.available ? t('Review available', '可供审阅') : isolationMessage(port.isolation_execution?.reason, locale)}</td>{#if expert}<td class="mono">{port.management_id}</td>{/if}</tr>
      {/each}</tbody>
    </table></div>
    {#if page && items.length===0}<p>{t('No ports in this observation.', '此观测中没有端口。')}</p>{/if}
    {#if typeof page?.next_cursor==='string'}<Link href={next(page.next_cursor)}>{t('Next page →', '下一页 →')}</Link>{/if}
  {:else if item}
    <Link href="/switching/isolation">{t('← Port isolation', '← 端口隔离')}</Link>
    <h2>{item.name}</h2>
    <p>{t('Observed configuration:', '观测到的配置')} <strong>{isolationLabel(item)}</strong></p>
    <p>
      {t('Observation:', '观测')} {observationStatus(source.freshness, locale)} · {source.provider ?? t('Unknown provider', '提供方未知')} ·
      {#if source.time}<time datetime={source.time}>{formatTime(locale, source.time) ?? t('Unknown time', '时间未知')}</time>{:else}{t('Unknown time', '时间未知')}{/if}
    </p>
    {#if source.freshness !== 'fresh'}<p class="notice warning" role="status">{t('This observation is not current. Values are last observed; configuration changes are unavailable.', '观测已过期。当前显示上次观测值，配置变更不可用。')}</p>{/if}
    <p><Link href={`/ports/${item.management_id}`}>{t('Review Port details', '查看端口详情')}</Link></p>
    <p><Link href={`/operations/events?object_id=${item.management_id}`}>{t('Port events', '端口事件')}</Link> · <Link href={`/operations/audit?object_id=${item.management_id}`}>{t('Port audit', '端口审计')}</Link></p>
    {#if !desktop}<p>{t('Review mode. Use a desktop to prepare a change.', '当前为查阅模式。请使用桌面端准备变更。')}</p>
    {:else if item.isolation_execution?.available}
      <form onsubmit={stage} aria-label={t('Prepare native isolation change', '准备原生端口隔离变更')}>
        {#if workspaceConflict}<p>{t('Review or remove the existing Candidate intent before preparing this change.', '准备此变更前，请先审阅或移除已有的候选配置意图。')}</p>{/if}
        <fieldset disabled={unavailable}><legend>{t('Native protected Port', '原生端口保护')}</legend>
        <label for="isolation-choice">{t('Desired isolation', '目标隔离状态')}</label><select id="isolation-choice" bind:value={desired}><option value="protected">{t('Protected', '受保护')}</option><option value="unprotected">{t('Unprotected', '未受保护')}</option></select>
        <p>{t('The change is staged for shared Diff, Validation and Safe Apply. Review management connectivity before applying.', '此变更会暂存，随后在共享流程中审阅差异、执行验证和安全应用。应用前请检查管理连通性。')}</p>
        <button class="primary" disabled={field?.availability!=='known'}>{t('Stage isolation change', '暂存隔离变更')}</button>
        </fieldset>
      </form>
    {:else}<p role="status">{t('Configuration unavailable:', '配置变更不可用')} {isolationMessage(item.isolation_execution?.reason, locale)}</p>{#if expert && item.isolation_execution?.reason}<code>{item.isolation_execution.reason}</code>{/if}{/if}
    {#if expert}<dl><dt>{t('Ownership', '归属')}</dt><dd>{item.isolation_execution?.authority ?? t('Unknown', '未知')}</dd><dt>{t('Native field', '原生字段')}</dt><dd>Port.protected</dd><dt>{t('Management ID', '管理 ID')}</dt><dd class="mono">{item.management_id}</dd><dt>{t('Source', '来源')}</dt><dd>{field?.source ? JSON.stringify(field.source) : t('Unknown', '未知')}</dd></dl>{/if}
  {/if}
</section>
