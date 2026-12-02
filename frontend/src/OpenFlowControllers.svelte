<script lang="ts">
  import Link from './Link.svelte';
  import { refreshAtObservationDeadline } from './management-observation';
  import type { Model } from './model';
  import { canReadOpenFlow, openFlowFlowsRoute, openFlowGroupsRoute, openFlowRoute } from './openflow';
  import { formatTime, label, type Locale } from './preferences';
  import {
    openFlowControllerCursor, openFlowControllerDeadline, openFlowControllerEvidence, openFlowControllerNext, openFlowControllersRoute,
    type ControllerList,
  } from './openflow-controllers';

  let { model, expert, locale, tick }: { model: Model; expert: boolean; locale: Locale; tick: number } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const canRead = $derived(model.sessionReady && canReadOpenFlow(model.session));
  const cursor = $derived(openFlowControllerCursor(model.query));
  let expiryTick = $state(0);
  $effect(() => refreshAtObservationDeadline(openFlowControllerDeadline(model.resource), (now) => { expiryTick = now; }));
  const evidence = $derived(openFlowControllerEvidence(model.resource, model.session, model.sessionReady, cursor,
    Math.max(tick, expiryTick, performance.now())));
  const states: Record<Exclude<ControllerList['state'], 'ready'>, [string, string]> = {
    loading: ['Loading controller observations…', '正在读取控制器观测…'],
    denied: ['Current permissions do not allow controller observations.', '当前权限无权查看控制器观测。'],
    unavailable: ['Controller observations are unavailable.', '控制器观测暂不可用。'],
    stale: ['Controller observations have expired. Waiting for fresh evidence.', '控制器观测已过期，正在等待新证据。'],
    invalid: ['This controller page link is invalid.', '控制器分页链接无效。'],
  };
  const connections = {
    connected: ['Connected', '已连接'],
    disconnected: ['Disconnected', '未连接'],
    unknown: ['Unknown', '未知'],
  } as const;
  const roles = {
    primary: ['Primary', '主控制器'],
    secondary: ['Secondary', '备用控制器'],
    equal: ['Equal', '对等'],
    unknown: ['Unknown', '未知'],
  } as const;
</script>

<header class="page-heading">
  <div>
    <h1>{t('Controllers', '控制器')}</h1>
    <p>{t('View configured Controller endpoints and OVSDB reports.', '查看已配置的控制器端点及 OVSDB 报告。')}</p>
  </div>
</header>

{#if canRead}
  <nav class="actions" aria-label={t('OpenFlow views', 'OpenFlow 页面')}>
    <Link href={openFlowRoute}>{t('OpenFlow overview', 'OpenFlow 概览')}</Link>
    <Link href={openFlowFlowsRoute}>{t('Flows', '流表项')}</Link>
    <Link href={openFlowGroupsRoute}>{t('Groups & Meters', '组与计量器')}</Link>
    <Link href={openFlowControllersRoute} current>{t('Controllers', '控制器')}</Link>
  </nav>
{/if}

<section class="panel" aria-labelledby="observed-controllers">
  <h2 id="observed-controllers">{t('Controller observations', '控制器观测')}</h2>
  {#if evidence.state !== 'ready'}
    <p class="notice" role="status">{t(...states[evidence.state])}</p>
  {:else}
    {@const page = evidence.page}
    {#if page.truncated}
      <p class="notice warning" role="status">{t('The controller observation is incomplete.', '当前控制器观测不完整。')}</p>
    {/if}
    {#if page.rows.length === 0}
      <p role="status">{cursor || page.truncated || page.next
        ? t('No controller records are available on this page.', '本页没有可用的控制器记录。')
        : t('The current OVS instance reports no controllers.', '当前 OVS 实例未报告控制器。')}</p>
    {:else}
      <p class="notice">{t(
        'Connection and role come from the OVSDB row. Their association with the configured endpoint and the time of the report are unverified.',
        '连接和角色来自 OVSDB 记录。与当前配置端点的对应关系及报告时间仍待核实。',
      )}</p>
      <ul class="columns controller-list">
        {#each page.rows as row (row.id)}
          {@const connection = connections[row.connection]}
          {@const role = roles[row.role]}
          <li>
            <h3>{t('Controller', '控制器')} <code>{expert ? row.id : row.id.slice(0, 8)}</code></h3>
            <dl>
              <dt>{t('Reported connection', '报告连接状态')}</dt>
              <dd>{t(connection[0], connection[1])}</dd>
              <dt>{t('Reported role', '报告角色')}</dt>
              <dd>{t(role[0], role[1])}</dd>
              <dt>{t('Ownership', '归属')}</dt>
              <dd>{t('Unknown', '未知')}</dd>
              <dt>{t('Configured endpoint', '配置的端点')}</dt>
              <dd>
                {#if row.endpoint.state === 'reported'}<code>{row.endpoint.target}</code>
                {:else if row.endpoint.state === 'withheld'}{t('Withheld', '已隐藏')}
                {:else}{t('Unknown', '未知')}{/if}
              </dd>
              <dt>{t('Associated Bridges', '关联的网桥')}</dt>
              <dd>
                {#if row.bridgeIDs.length}
                  <ul class="bridge-list">
                    {#each row.bridgeIDs as bridge}
                      <li><Link href={`/switching/bridges/${bridge}`}>{t('Bridge', '网桥')} <code>{expert ? bridge : bridge.slice(0, 8)}</code></Link></li>
                    {/each}
                  </ul>
                {:else}
                  {t('No verified Bridge association', '暂无已核实的网桥关联')}
                {/if}
              </dd>
              {#if expert}
                <dt>{t('Source', '来源')}</dt><dd>OVSDB</dd>
                <dt>{t('OVSDB snapshot time', 'OVSDB 快照时间')}</dt><dd>{formatTime(locale, row.observedAt) ?? t('Unknown', '未知')}</dd>
              {/if}
            </dl>
          </li>
        {/each}
      </ul>
    {/if}
    {#if cursor || page.next}
      <nav class="actions" aria-label={t('Controller pages', '控制器分页')}>
        {#if cursor}<Link href={openFlowControllersRoute}>{t('First controller page', '控制器首页')}</Link>{/if}
        {#if page.next}<Link href={openFlowControllerNext(page.next)}>{t('Next controller page', '下一页控制器')}</Link>{/if}
      </nav>
    {/if}
  {/if}
</section>

<style>
  .controller-list,
  .bridge-list {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .controller-list > li {
    border: 1px solid var(--border);
    border-radius: 6px;
    padding: 1rem;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  h3 { margin-top: 0; }
  dl { margin: 0; }
  dt { color: var(--muted); }
  dd {
    margin: 0 0 .75rem;
  }
  dd:last-child { margin-bottom: 0; }
</style>
