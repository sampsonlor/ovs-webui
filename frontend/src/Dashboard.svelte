<script lang="ts">
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { checkedRuntime } from './administration';
  import { capabilitiesRoute, healthRoute, observationStatus } from './management-observation';
  import type { Model } from './model';
  import { has } from './policy';
  import { label, type Locale } from './preferences';

  let { model, locale }: { model: Model; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const runtime = $derived(model.sessionReady && model.resource.status === 'ready'
    ? checkedRuntime(model.resource.value) : null);
  const status = $derived(!model.sessionReady
    ? { ...model.resource, status: 'unavailable' as const, value: null, error: 'AUTH_UNAVAILABLE' }
    : model.resource.status === 'ready' && !runtime
      ? { ...model.resource, status: 'unavailable' as const, value: null, error: 'RESPONSE_SHAPE_INVALID' }
      : model.resource);
  const workspace = $derived(model.sessionReady && model.workspace.status === 'ready' ? model.workspace.value : null);
  const candidate = $derived(workspace?.candidate);
  const transaction = $derived(model.transaction.status === 'ready' &&
    model.transaction.value?.id === workspace?.latest_transaction?.id ? model.transaction.value : null);
  const safeApplyStatus: Record<string, [string, string]> = {
    'awaiting-confirmation': ['Awaiting confirmation', '等待确认'],
    confirmed: ['Confirmed', '已确认'],
    'rolled-back': ['Rolled back', '已回滚'],
    'recovery-required': ['Recovery required', '需要恢复'],
  };
  function transactionStatus(value: string) {
    return Object.hasOwn(safeApplyStatus, value) ? t(...safeApplyStatus[value]) : observationStatus(value, locale);
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Overview', '概览')}</p>
    <h1>{t('Management overview', '管理概览')}</h1>
  </div>
</header>
<LoadNotice load={status} {locale} />
{#if runtime}
  <section class="panel">
    <h2>{t('Service readiness', '服务就绪状态')}</h2>
    <dl>
      <dt>{t('Runtime', '运行状态')}</dt>
      <dd><Status value={runtime.state} text={observationStatus(runtime.state, locale)} /></dd>
      <dt>{t('Configuration capability', '配置能力')}</dt>
      <dd>
        {runtime.configuration_ready
          ? t('Available, subject to validation', '可用，变更仍需校验')
          : t('Unavailable', '不可用')}
      </dd>
    </dl>
    {#if model.sessionReady && has(model.session, 'state.read')}
      <div class="actions">
        <Link href={healthRoute}>{t('System Health', '系统健康')}</Link>
        <Link href={capabilitiesRoute}>{t('Capabilities', '能力')}</Link>
      </div>
    {/if}
  </section>
{/if}
<div class="columns">
  {#if model.sessionReady && has(model.session, 'inventory.read')}
    <section class="panel">
      <h2>{t('Switching', '交换配置')}</h2>
      <Link href="/ports">{t('Open Ports →', '打开端口 →')}</Link>
    </section>
  {/if}
  {#if model.sessionReady && has(model.session, 'workspace.read')}
    <section class="panel">
      <h2>{t('Change Control', '变更控制')}</h2>
      <LoadNotice load={model.workspace} {locale} />
      {#if workspace}
        <dl>
          <dt>{t('Staged changes', '已暂存变更')}</dt>
          <dd>{new Intl.NumberFormat(locale).format(candidate?.intents.length ?? 0)}</dd>
          {#if has(model.session, 'configuration.read')}
            <dt>{t('Latest Safe Apply', '最近的安全应用')}</dt>
            <dd>
              {#if transaction}
                <Link href={`/changes/transactions/${transaction.id}`}>{transactionStatus(transaction.safe_apply)}</Link>
              {:else if workspace.latest_transaction}
                {t('Current evidence unavailable', '当前证据不可用')}
              {:else}
                {t('No transaction recorded', '没有事务记录')}
              {/if}
            </dd>
          {/if}
        </dl>
      {/if}
      <Link href="/changes/candidate">{t('Open Candidate →', '打开候选变更 →')}</Link>
    </section>
  {/if}
</div>
