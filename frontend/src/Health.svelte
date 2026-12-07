<script lang="ts">
  import type { ManagementServiceRestartCommand, Resource } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { canObserveDiagnostics, diagnosticsRoute } from './diagnostics';
  import { formatTime, label, type Locale } from './preferences';
  import {
    capabilitiesRoute,
    componentName,
    managementPlaneRoute,
    observationReason,
    observationStatus,
  } from './management-observation';

  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const managementPlane = $derived(model.path === managementPlaneRoute);
  const t = (en: string, zh: string) => label(locale, en, zh);
  const numbers = $derived(new Intl.NumberFormat(locale));
  let password = $state('');
  let duration = $state<300 | 600 | 900>(300);
  let service = $state<ManagementServiceRestartCommand['service']>('web');
  let armed = $state(false);
  let elevated = $state(false);
  const health = $derived(
    model.resource.status === 'ready'
      ? (model.resource.value as Resource | null)
      : null,
  );
  const components = $derived(health?.components ?? []);
  const debug = $derived(components.find((item) => item.key === 'management-debug'));
  const restart = $derived(components.find((item) => item.key === 'management-restart'));
  const mayDebug = $derived(desktop && has(model.session, 'management.debug.write'));
  const mayRestart = $derived(desktop && has(model.session, 'management.services.control'));
  $effect(() => {
    const expiresAt = model.session?.elevated_until;
    const remaining = typeof expiresAt === 'string' ? Date.parse(expiresAt) - Date.now() : 0;
    const current = remaining > 0;
    elevated = current;
    if (!current) return;
    const timer = window.setTimeout(() => (elevated = false), remaining);
    return () => window.clearTimeout(timer);
  });
  const blocked = $derived(!model.sessionReady || model.busy || !!model.pending);
  const routes = [
    { label: 'Jobs', chinese: '作业', href: '/operations/jobs', permission: 'jobs.read' },
    { label: 'Events', chinese: '事件', href: '/operations/events', permission: 'events.read' },
    { label: 'Audit', chinese: '审计', href: '/operations/audit', permission: 'audit.read' },
    { label: 'Transactions', chinese: '事务', href: '/changes/transactions', permission: 'configuration.read' },
    { label: 'Capabilities', chinese: '能力', href: capabilitiesRoute, permission: 'capabilities.read' },
  ];
  const evidenceLinks = $derived(
    routes.filter((route) => has(model.session, route.permission)),
  );
  async function authorize(event: SubmitEvent) {
    event.preventDefault();
    const secret = password;
    password = '';
    await controller.elevate(secret);
  }
</script>

{#snippet status(value: string)}
  <Status {value} text={expert ? undefined : observationStatus(value, locale)} />
{/snippet}

<header class="page-heading">
  <div>
    <p class="eyebrow">{managementPlane ? t('Administration', '系统管理') : t('Operations', '运维')}</p>
    <h1>{managementPlane ? t('Management Plane', '管理平面') : t('System Health', '系统健康')}</h1>
    <p>{managementPlane
      ? t('Review management services, temporary Debug and service restart policy.', '查看管理服务、临时调试和服务重启策略。')
      : t('Inspect the management services and their observation sources.', '检查管理服务及其观测来源。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh health', '刷新健康状态')}</button>
</header>
<LoadNotice load={model.resource} {locale} />

{#if health}
  <section class="panel" aria-labelledby="management-health">
    <h2 id="management-health">{t('Management readiness', '管理服务就绪情况')}</h2>
    <dl>
      <dt>{t('Health state', '健康状态')}</dt><dd>{@render status(health.state)}</dd>
      <dt>{t('Observation freshness', '观测时效')}</dt><dd>{@render status(health.source.freshness)}</dd>
      <dt>{t('Authentication readiness', '身份验证就绪情况')}</dt>
      <dd>{health.authentication_ready === true ? t('Ready', '就绪') : t('Readiness not established', '尚未确认就绪')}</dd>
      <dt>{t('Configuration readiness', '配置就绪情况')}</dt>
      <dd>{health.configuration_ready === true ? t('Ready for validation', '可以进行校验') : t('Readiness not established', '尚未确认就绪')}</dd>
      {#if expert}
        {@const observedAt = formatTime(locale, health.source.observed_at)}
        <dt>{t('Provider', '提供方')}</dt><dd>{health.source.provider_id}</dd>
        <dt>{t('Authority', '证据依据')}</dt><dd>{health.source.authority}</dd>
        <dt>{t('Confidence', '置信度')}</dt><dd>{health.source.confidence}</dd>
        <dt>{t('Observed', '观测时间')}</dt>
        <dd>
          {#if observedAt && health.source.observed_at}
            <time datetime={health.source.observed_at}>{observedAt}</time>
          {:else}{t('Not sampled', '尚未采样')}{/if}
        </dd>
      {/if}
    </dl>
  </section>

  <section class="panel">
    <h2 id="health-components-heading">{t('Management components', '管理组件')}</h2>
    {#if !components.length}
      <p>{t('Current component observations are unavailable.', '当前组件观测不可用。')}</p>
    {:else}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll component observations.) -->
      <div class="table-scroll" role="region" aria-labelledby="health-components-heading" tabindex="0">
        <table>
          <thead>
            <tr>
              <th scope="col">{t('Component', '组件')}</th>
              <th scope="col">{t('State', '状态')}</th>
              <th scope="col">{t('Observation', '观测')}</th>
              {#if expert}<th scope="col">{t('Source', '来源')}</th>{/if}
            </tr>
          </thead>
          <tbody>
            {#each components as component (component.key)}
              <tr>
                <th scope="row">{componentName(component.key, locale)}{#if expert}<small>{component.key}</small>{/if}</th>
                <td>{@render status(component.state)}</td>
                <td>
                  {#if component.reason}{observationReason(component.reason, locale)}{/if}
                  {#if component.active !== undefined || component.capacity !== undefined}
                    <div class="activity">
                      {#if component.active !== undefined}
                        {@const active = numbers.format(component.active)}
                        <span>{t(`${active} active`, `活动请求 ${active}`)}</span>
                      {/if}
                      {#if component.capacity !== undefined}
                        {@const capacity = numbers.format(component.capacity)}
                        <span>{t(`${capacity} capacity`, `容量 ${capacity}`)}</span>
                      {/if}
                    </div>
                  {/if}
                  {#if expert && component.reason}<small>{component.reason}</small>{/if}
                </td>
                {#if expert}
                  {@const observedAt = formatTime(locale, component.source.observed_at)}
                  <td>
                    {component.source.provider_id}
                    <small>{component.source.authority}</small>
                    <small>{component.source.freshness} / {component.source.confidence}</small>
                    {#if observedAt && component.source.observed_at}
                      <small><time datetime={component.source.observed_at}>{observedAt}</time></small>
                    {:else}<small>{t('Not sampled', '尚未采样')}</small>{/if}
                  </td>
                {/if}
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  {#if mayDebug || mayRestart}
    <section class="panel" aria-labelledby="management-controls-heading">
      <h2 id="management-controls-heading">{t('Management service controls', '管理服务控制')}</h2>
      {#if !elevated}
        <form onsubmit={authorize}>
          <label for="management-control-password">{t('Confirm your password', '确认密码')}</label>
          <input id="management-control-password" type="password" autocomplete="current-password" required bind:value={password} />
          <button disabled={blocked}>{t('Reauthenticate', '重新验证身份')}</button>
        </form>
      {/if}
      {#if mayDebug && debug}
        <h3>{t('Temporary manager Debug', '管理服务临时调试')}</h3>
        <p>{t('Debug logs use the normal redacted journal and return to the default level at expiry.',
          '调试日志写入常规脱敏日志，调试到期后恢复默认日志级别。')}</p>
        <label for="management-debug-duration">{t('Duration', '时长')}</label>
        <select id="management-debug-duration" bind:value={duration}>
          <option value={300}>{t('5 minutes', '5 分钟')}</option>
          <option value={600}>{t('10 minutes', '10 分钟')}</option>
          <option value={900}>{t('15 minutes', '15 分钟')}</option>
        </select>
        <button disabled={blocked || !elevated} onclick={() => controller.setManagementDebug(duration)}>{t('Enable Debug', '启用调试')}</button>
        {#if debug.state === 'ready'}
          <button disabled={blocked || !elevated} onclick={() => controller.setManagementDebug(0)}>{t('End Debug', '结束调试')}</button>
        {/if}
      {/if}
      {#if mayRestart && restart}
        <h3>{t('Restart a management service', '重启管理组件')}</h3>
        {#if restart.state === 'ready'}
          <p>{t('Restarting an OVS WebUI service can interrupt the console connection. Review the Job after reconnecting.',
            '重启 OVS WebUI 服务可能会中断控制台连接。重新连接后请查看作业。')}</p>
          <label for="management-restart-service">{t('Service', '服务')}</label>
          <select id="management-restart-service" bind:value={service} onchange={() => (armed = false)}>
            <option value="web">{t('OVS WebUI web service', 'OVS WebUI Web 服务')}</option>
            <option value="manager">{t('OVS WebUI manager', 'OVS WebUI 管理服务')}</option>
          </select>
          <label><input type="checkbox" bind:checked={armed} /> {t('I reviewed the selected service', '我已核对所选服务')}</label>
          <button disabled={blocked || !elevated || !armed} onclick={() => {
            armed = false;
            void controller.restartManagementService(service);
          }}>{t('Request restart', '请求重启')}</button>
        {:else}
          <p>{observationReason(restart.reason || 'MANAGEMENT_RESTART_UNAVAILABLE', locale)}</p>
        {/if}
      {/if}
    </section>
  {/if}

  {#if model.sessionReady && (evidenceLinks.length || canObserveDiagnostics(model.session))}
    <nav class="actions" aria-label={t('Related operational evidence', '相关运维证据')}>
      {#if canObserveDiagnostics(model.session)}<Link href={diagnosticsRoute}>{t('Diagnostics', '诊断')}</Link>{/if}
      {#each evidenceLinks as route (route.href)}
        <Link href={route.href}>{t(route.label, route.chinese)}</Link>
      {/each}
    </nav>
  {/if}
{/if}

<style>
  .activity {
    display: flex;
    flex-wrap: wrap;
    gap: 0.25rem 0.75rem;
  }
</style>
