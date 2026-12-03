<script lang="ts">
  import Link from './Link.svelte';
  import CheckpointRestore from './CheckpointRestore.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { canReadCheckpoints, checkpointLocation, checkpointsRoute } from './checkpoints';
  import { canRestoreCheckpoint } from './checkpoint-restore';
  import { controller, refPath, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';

  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const detail = $derived(checkpointLocation(model.path)?.id ?? null);
  const authorized = $derived(model.sessionReady && canReadCheckpoints(model.session));
  const evidence = $derived(authorized && model.checkpoint.status === 'ready'
    ? model.checkpoint.value : null);
  const port = $derived(evidence && refPath({ kind: 'port', id: evidence.portID }));
  const member = $derived(evidence && refPath({ kind: 'interface', id: evidence.interfaceID }));
  const transaction = $derived(evidence && refPath({ kind: 'transaction', id: evidence.id }));
</script>

{#if detail}
  <nav class="breadcrumbs" aria-label={t('Checkpoint navigation', '检查点导航')}>
    <Link href={checkpointsRoute}>{t('Checkpoints', '检查点')}</Link>
  </nav>
{/if}
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Shared Change Control', '变更控制')}</p>
    <h1>{detail ? t('Checkpoint details', '检查点详情') : t('Checkpoints', '检查点')}</h1>
    <p>{t('Review the last confirmed switch configuration checkpoint for your managed access Port VLAN.', '审阅纳管接入端口 VLAN 最近一次确认的交换配置检查点。')}</p>
  </div>
  {#if authorized}<button onclick={() => controller.refresh()}>{t('Refresh checkpoints', '刷新检查点')}</button>{/if}
</header>

{#if !model.sessionReady}
  <p class="notice" role="status">{t('Checkpoint evidence is unavailable.', '检查点证据不可用。')}</p>
{:else if !authorized}
  <p class="notice" role="status">{t('Your current permissions do not allow checkpoint access.', '当前权限不允许访问检查点。')}</p>
{:else if detail && model.checkpoint.status === 'unavailable' && model.checkpoint.error === 'NOT_FOUND'}
  <p class="notice" role="status">{t('This checkpoint is unavailable for the current scope.', '当前范围内无法访问此检查点。')}</p>
{:else if model.checkpoint.status === 'unavailable'}
  <p class="notice" role="status">{t('Checkpoint evidence is unavailable. Refresh to check again.', '检查点证据不可用，请刷新后再试。')}</p>
{:else if model.checkpoint.status !== 'ready'}
  <LoadNotice load={model.checkpoint} {locale} />
{:else if evidence}
  <section class="panel" aria-labelledby="checkpoint-current">
    <h2 id="checkpoint-current">{t('Last confirmed checkpoint', '最近确认的检查点')}</h2>
    <dl>
      <dt>{t('Status', '状态')}</dt><dd><Status value="confirmed" text={t('confirmed', '已确认')} /></dd>
      <dt>{t('Scope', '范围')}</dt><dd>{evidence.scope === 'standalone-system' ? t('Standalone system Port', '独立系统端口') : t('Standalone internal Port', '独立内部端口')} · {t('access VLAN', '接入 VLAN')}</dd>
      <dt>{t('Confirmed at', '确认时间')}</dt><dd><time datetime={evidence.confirmedAt}>{formatTime(locale, evidence.confirmedAt) ?? evidence.confirmedAt}</time></dd>
      {#if port}<dt>{t('Port', '端口')}</dt><dd><Link href={port}>{t('Review Port', '审阅端口')}</Link></dd>{/if}
      {#if member}<dt>{t('Member Interface', '成员接口')}</dt><dd><Link href={member}>{t('Review Interface', '审阅接口')}</Link></dd>{/if}
      {#if transaction}<dt>{t('Source transaction', '来源事务')}</dt><dd><Link href={transaction}>{t('Review confirmed transaction', '审阅已确认事务')}</Link></dd>{/if}
    </dl>
    {#if !detail}<Link href={`${checkpointsRoute}/${evidence.id}`}>{t('View checkpoint details', '查看检查点详情')}</Link>{/if}
  </section>
  {#if detail && canRestoreCheckpoint(model.session)}
    {#key model.path + model.query}
      <CheckpointRestore {model} source={evidence} {desktop} {locale} />
    {/key}
  {/if}
  {#if expert}
    <section class="panel" aria-labelledby="checkpoint-evidence">
      <h2 id="checkpoint-evidence">{t('Checkpoint evidence', '检查点证据')}</h2>
      <dl>
        <dt>{t('Provider', '提供程序')}</dt><dd><code>mgrd</code></dd>
        <dt>{t('Authority', '证据来源')}</dt><dd>{t('Durable evidence', '持久化证据')}</dd>
        <dt>{t('Checkpoint ID', '检查点 ID')}</dt><dd><code>{evidence.id}</code></dd>
        <dt>{t('Transaction sequence', '事务序号')}</dt><dd><code>{evidence.sequence}</code></dd>
        <dt>{t('OVSDB instance generation', 'OVSDB 实例代次')}</dt><dd><code>{evidence.generation}</code></dd>
        <dt>{t('Port management ID', '端口管理 ID')}</dt><dd><code>{evidence.portID}</code></dd>
        <dt>{t('Interface management ID', '接口管理 ID')}</dt><dd><code>{evidence.interfaceID}</code></dd>
        <dt>{t('Scoped checkpoint SHA-256', '检查点范围摘要 SHA-256')}</dt><dd style:overflow-wrap="anywhere"><code>{evidence.digest}</code></dd>
      </dl>
    </section>
  {/if}
{:else}
  <p class="notice" role="status">{t('No verified checkpoint is available for the current scope.', '当前范围没有已验证的检查点。')}</p>
{/if}
