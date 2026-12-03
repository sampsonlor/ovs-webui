<script lang="ts">
  import type { LinkLACPDiagnosticCommand } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LinkLACPResult from './LinkLACPResult.svelte';
  import InterfaceCounterResult from './InterfaceCounterResult.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { controller, navigate, type Model } from './model';
  import { label, type Locale } from './preferences';
  import { has } from './policy';
  import { healthRoute } from './management-observation';
  import { supportBundleRoute } from './support-bundles';
  import { capturePermission, captureRoute } from './packet-capture';
  import {
    canObserveDiagnostics,
    canSampleInterfaceCounters,
    diagnosticResultID,
    diagnosticsRoute,
    diagnosticTargetQuery,
    diagnosticTargets,
    diagnosticTemplate,
    type DiagnosticTargetKind,
    type DiagnosticTemplate,
  } from './diagnostics';

  let { model, expert, mobile, locale }: { model: Model; expert: boolean; mobile: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let selectedID = $state('');
  let duration = $state<LinkLACPDiagnosticCommand['sample_seconds']>(5);
  let portLimit = $state(10);
  const template = $derived(diagnosticTemplate(model.query, model.session));
  const counters = $derived(template === 'interface-counters');
  const scope = $derived(diagnosticTargetQuery(model.query, template));
  const resultID = $derived(diagnosticResultID(model.query));
  const mayObserve = $derived(model.sessionReady && canObserveDiagnostics(model.session));
  const maySample = $derived(model.sessionReady && canSampleInterfaceCounters(model.session));
  const allowed = $derived(counters ? maySample : mayObserve);
  const targets = $derived(model.resource.status === 'ready' && allowed
    ? diagnosticTargets(model.resource.value, scope.kind)
    : null);
  const selected = $derived(targets?.find(({ ref }) => ref.id === selectedID));
  const next = $derived(typeof model.resource.value?.next_cursor === 'string' ? model.resource.value.next_cursor : '');

  function targetPage(kind: DiagnosticTargetKind, filter: string, cursor = '', selectedTemplate: DiagnosticTemplate = template) {
    const query = new URLSearchParams({ kind });
    if (selectedTemplate === 'interface-counters') query.set('template', selectedTemplate);
    if (filter) query.set('filter', filter);
    if (cursor) query.set('cursor', cursor);
    return `${diagnosticsRoute}?${query}`;
  }

  function filterTargets(event: SubmitEvent) {
    event.preventDefault();
    const form = event.currentTarget as HTMLFormElement;
    const data = new FormData(form);
    navigate(targetPage(counters || data.get('kind') === 'port' ? 'port' : 'bridge', String(data.get('filter') ?? '').trim()));
  }

  function chooseTemplate(event: Event) {
    const choice = (event.currentTarget as HTMLSelectElement).value;
    if (choice === 'interface-counters' && maySample)
      navigate(targetPage('port', scope.kind === 'port' ? scope.filter : '', '', choice));
    else if (choice === 'link-lacp' && mayObserve)
      navigate(targetPage(scope.kind, scope.filter, '', choice));
  }

  function run(event: SubmitEvent) {
    event.preventDefault();
    if (!selected || !allowed || mobile) return;
    if (counters) void controller.runInterfaceCounters(selected.ref, duration);
    else void controller.runLinkLACP(selected.ref, duration, portLimit);
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Operations', '运维')}</p>
    <h1>{t('Diagnostics', '诊断')}</h1>
    {#if !resultID}
      <p>{counters
        ? t('Observe Interface counter changes on a managed Port.', '观测受管端口的接口计数器变化。')
        : t('Observe link state and LACP on a managed Bridge or Port.', '观测受管网桥或端口的链路与 LACP 状态。')}</p>
    {/if}
  </div>
  {#if allowed}<button onclick={() => controller.refresh()}>{resultID ? t('Refresh result', '刷新结果') : t('Refresh targets', '刷新目标')}</button>{/if}
</header>

{#if !resultID && (mayObserve && maySample || !allowed && (mayObserve || maySample))}
  <label for="diagnostic-template">{t('Diagnostic template', '诊断模板')}</label>
  <select id="diagnostic-template" value={template} onchange={chooseTemplate}>
    {#if mayObserve}<option value="link-lacp">{t('Link and LACP', '链路与 LACP')}</option>{/if}
    {#if maySample}<option value="interface-counters">{t('Interface counters', '接口计数器')}</option>{/if}
  </select>
{/if}

{#if allowed && resultID}
  {#if counters}
    <InterfaceCounterResult load={model.interfaceCounterResult} {expert} {locale} />
  {:else}
    <LinkLACPResult load={model.linkLACPResult} {expert} {locale} />
  {/if}
{:else if allowed}
  <section class="panel" aria-labelledby="diagnostic-template-heading">
    <h2 id="diagnostic-template-heading">{counters ? t('Interface counters', '接口计数器') : t('Link and LACP', '链路与 LACP')}</h2>
    {#if counters}
      <p>{t('This Active Job compares two adjacent shared OVSDB samples for up to four Interfaces on the selected Port.',
        '此主动诊断作业比较相邻的两次共享 OVSDB 采样，最多覆盖所选端口的四个接口。')}</p>
    {:else}
      <p>{t('This read-only Job samples the current OVSDB observation within the selected time budget.',
        '此只读作业在所选时限内采集当前 OVSDB 观测数据。')}</p>
    {/if}
    {#if mobile}
      <p>{t('Use a tablet or desktop to start a diagnostic.', '请使用平板或桌面设备启动诊断。')}</p>
    {:else}
      <form class="actions" onsubmit={filterTargets} aria-label={t('Filter diagnostic targets', '筛选诊断目标')}>
        {#if !counters}
          <div>
            <label for="diagnostic-kind">{t('Target type', '目标类型')}</label>
            <select id="diagnostic-kind" name="kind" value={scope.kind}>
              <option value="bridge">{t('Bridge', '网桥')}</option>
              <option value="port">{t('Port', '端口')}</option>
            </select>
          </div>
        {/if}
        <label>{t('Target name', '目标名称')} <input name="filter" maxlength="128" value={scope.filter} /></label>
        <button>{t('Find targets', '查找目标')}</button>
      </form>
      <LoadNotice load={model.resource} {locale} />
      {#if model.resource.status === 'ready' && !targets}
        <p class="notice warning" role="status">{t('Current inventory evidence is unavailable. Refresh targets before starting a diagnostic.',
          '当前清单证据不可用。请刷新目标后再启动诊断。')}</p>
      {:else if targets && !targets.length}
        <p role="status">{scope.kind === 'bridge'
          ? t('No authorized Bridges match this page.', '本页没有符合条件的已授权网桥。')
          : t('No authorized Ports match this page.', '本页没有符合条件的已授权端口。')}</p>
      {/if}
      {#if scope.cursor || next}
        <div class="actions">
          {#if scope.cursor}<Link href={targetPage(scope.kind, scope.filter)}>{t('First target page', '目标列表首页')}</Link>{/if}
          {#if targets && next}<Link href={targetPage(scope.kind, scope.filter, next)}>{t('Next target page', '目标列表下一页')}</Link>{/if}
        </div>
      {/if}
      {#if targets?.length}
        <form onsubmit={run} aria-label={counters
          ? t('Run Interface counter diagnostic', '运行接口计数器诊断')
          : t('Run Link and LACP diagnostic', '运行链路与 LACP 诊断')}>
          <label for="diagnostic-target">{scope.kind === 'bridge' ? t('Bridge', '网桥') : t('Port', '端口')}</label>
          <select id="diagnostic-target" bind:value={selectedID} required>
            <option value="">{t('Select a target', '选择目标')}</option>
            {#each targets as target (target.ref.id)}
              <option value={target.ref.id}>{target.name}</option>
            {/each}
          </select>
          {#if expert && selected}<p class="mono">{selected.ref.id}</p>{/if}
          <label for="diagnostic-duration">{counters ? t('Sample budget', '采样时限') : t('Observation budget', '观测时限')}</label>
          <select id="diagnostic-duration" bind:value={duration}>
            {#each [5, 10, 15] as seconds}
              <option value={seconds}>{t(`${seconds} seconds`, `${seconds} 秒`)}</option>
            {/each}
          </select>
          {#if !counters}
            <label for="diagnostic-port-limit">{t('Maximum ports', '最大端口数')}</label>
            <select id="diagnostic-port-limit" bind:value={portLimit}>
              {#each [1, 2, 3, 4, 5, 6, 7, 8, 9, 10] as limit}<option value={limit}>{limit}</option>{/each}
            </select>
          {/if}
          <button class="primary" disabled={!selected || model.busy || !!model.pending}>{t('Run diagnostic', '运行诊断')}</button>
        </form>
      {/if}
    {/if}
  </section>
  <nav class="actions" aria-label={t('Diagnostic evidence', '诊断证据')}>
    {#if has(model.session, 'jobs.read')}<Link href="/operations/jobs">{t('Review Jobs', '查看作业')}</Link>{/if}
    {#if has(model.session, 'state.read')}<Link href={healthRoute}>{t('Review System Health', '查看系统健康')}</Link>{/if}
    {#if has(model.session, 'support_bundle.create')}<Link href={supportBundleRoute}>{t('Support Bundle', '支持包')}</Link>{/if}
    {#if capturePermission(model.session)}<Link href={captureRoute}>{t('Packet Capture', '抓包')}</Link>{/if}
  </nav>
{:else}
  <p class="notice warning" role="status">{t('Current permissions or connection do not allow this diagnostic.', '当前权限或连接状态不允许执行此诊断。')}{#if resultID} <Link href={diagnosticsRoute}>{t('Back to Diagnostics', '返回诊断')}</Link>{/if}</p>
{/if}
