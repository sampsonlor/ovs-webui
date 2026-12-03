<script lang="ts">
  import { tick } from 'svelte';
  import type { QoSCreateIntent, QoSCreateStatus } from '../../clients/typescript/public-v1.generated';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { parseQoSRate, qosMessage, qosRateLimit } from './qos';

  import { label, type Locale } from './preferences';

  let { status, model, desktop, locale }: { status: QoSCreateStatus | undefined; model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const candidate = $derived(model.workspace.value?.candidate);
  const authorized = $derived(has(model.session, 'inventory.read') && has(model.session, 'configuration.read') &&
    has(model.session, 'workspace.write') && has(model.session, 'ovs.qos.write') && status?.reason !== 'CAPABILITY_DENIED');
  const available = $derived(model.resource.status === 'ready' && status?.available === true &&
    !!status.revision && !!status.instance_generation && status.aliases.length > 0);
  const canStage = $derived(desktop && authorized && available && model.sessionReady && !model.busy && !model.pending &&
    !!candidate && !candidate.intents.length && !candidate.consumed_by && candidate.state !== 'reconciliation-required');

  type QueueDraft = { key: number; number: string; min: string; max: string };
  const maxQueueNumber = 61439;
  const maxQueues = 32;
  let nextKey = 0;
  let reviewed = $state<string | null>(null);
  let profile = $state('');
  let maximum = $state('');
  let queues = $state<QueueDraft[]>([]);
  let error = $state<'number' | 'default-queue' | 'rates' | ''>('');
  const messages = $derived({
    number: t('Enter a different Queue number from 0 to 61439 for each Queue.', '请为每个队列分别输入 0 到 61439 的唯一编号。'),
    'default-queue': t('Include Queue 0 when configuring 32 Queues, or configure at most 31 Queues.', '配置 32 个队列时必须包含队列 0，否则最多配置 31 个队列。'),
    rates: t('Use a QoS maximum of at least 12000 bit/s. Rates must be positive multiples of 8. Each Queue minimum must be at most its maximum, within the QoS maximum.', 'QoS 最大速率至少为 12000 bit/s。速率须为 8 的正整数倍。各队列的最小速率不得超过其最大速率，且均不得超过 QoS 最大速率。'),
  });
  let openButton = $state<HTMLButtonElement>();
  let profileSelect = $state<HTMLSelectElement>();
  let addButton = $state<HTMLButtonElement>();
  const changed = $derived(reviewed !== null && (!available || status?.revision !== reviewed));

  function newQueue(): QueueDraft {
    return { key: nextKey++, number: '', min: '', max: '' };
  }

  async function open() {
    if (!canStage || !status?.revision) return;
    reviewed = status.revision;
    profile = '';
    maximum = '';
    queues = [newQueue()];
    error = '';
    await tick();
    profileSelect?.focus();
  }

  async function cancel() {
    reviewed = null;
    await tick();
    openButton?.focus();
  }

  async function addQueue() {
    if (queues.length >= maxQueues) return;
    const queue = newQueue();
    queues = [...queues, queue];
    error = '';
    await tick();
    document.getElementById(`qos-create-queue-${queue.key}`)?.focus();
  }

  async function removeQueue(key: number) {
    if (queues.length <= 1) return;
    queues = queues.filter(queue => queue.key !== key);
    error = '';
    await tick();
    addButton?.focus();
  }

  async function stage(event: SubmitEvent) {
    event.preventDefault();
    if (!canStage || !reviewed || changed || !status?.instance_generation || !status.aliases.includes(profile)) return;
    const max_rate_bps = parseQoSRate(maximum);
    const queueRates = queues.map(q => ({
      queue_id: /^(0|[1-9][0-9]*)$/.test(q.number) ? Number(q.number) : -1,
      min_rate_bps: parseQoSRate(q.min),
      max_rate_bps: parseQoSRate(q.max),
    }));
    if (queueRates.some(q => q.queue_id < 0 || q.queue_id > maxQueueNumber) ||
      new Set(queueRates.map(q => q.queue_id)).size !== queueRates.length) {
      error = 'number';
      return;
    }
    if (queueRates.length === maxQueues && !queueRates.some(queue => queue.queue_id === 0)) {
      error = 'default-queue';
      return;
    }
    if (max_rate_bps < 12000 || queueRates.some(q => !q.min_rate_bps || q.min_rate_bps > q.max_rate_bps || q.max_rate_bps > max_rate_bps)) {
      error = 'rates';
      return;
    }
    error = '';
    const intent: QoSCreateIntent = {
      intent_id: crypto.randomUUID(), operation: 'qos.create', instance_generation: status.instance_generation, name: profile, type: 'linux-hfsc',
      max_rate_bps, queues: queueRates,
    };
    await controller.stageNativeIntent(intent);
  }
</script>

{#if authorized && desktop && (available || reviewed)}
  <section class="panel" aria-label={t('QoS creation', '创建 QoS')}>
    <h2>{t('Create an HFSC QoS profile', '创建 HFSC QoS 配置')}</h2>
    {#if reviewed}
      <form class="form-panel" onsubmit={stage} oninput={() => error = ''}>
        <p>{t('Save an unbound Linux HFSC profile with dedicated Queues. Egress shaping begins after a separate Port binding.', '保存带专用队列的未绑定 Linux HFSC 配置。绑定端口后才会启用出口整形。')}</p>
        {#if changed}
          <p class="notice warning" role="status">{t('The available profile names changed or could not be rechecked. Reopen the form to review the latest options.', '可用名称已变化或无法复核。请重新打开表单并审阅最新选项。')}</p>
        {/if}
        <fieldset disabled={!canStage || changed}>
          <label for="qos-create-name">{t('Profile name', '配置名称')}</label>
          <select id="qos-create-name" required bind:this={profileSelect} bind:value={profile}>
            <option value="">{t('Select an authorized name', '请选择已授权的名称')}</option>
            {#each status?.aliases ?? [] as alias (alias)}<option value={alias}>{alias}</option>{/each}
          </select>
          <label>{t('QoS maximum rate (bit/s)', 'QoS 最大速率（bit/s）')} <input inputmode="numeric" maxlength="10" bind:value={maximum} required /></label>
          <p>{t(`Enter rates in multiples of 8, up to ${qosRateLimit.toLocaleString(locale)} bit/s. The profile maximum must be at least 12,000 bit/s.`, `速率必须为 8 的倍数，最高 ${qosRateLimit.toLocaleString(locale)} bit/s。配置的最大速率至少为 12,000 bit/s。`)}</p>
          {#each queues as queue, i (queue.key)}
            <fieldset>
              <legend>{t(`Queue ${i + 1}`, `队列 ${i + 1}`)}</legend>
              <label for={`qos-create-queue-${queue.key}`}>{t('Queue number', '队列编号')}</label>
              <input id={`qos-create-queue-${queue.key}`} inputmode="numeric" maxlength="5" bind:value={queue.number} required />
              <label>{t('Minimum rate (bit/s)', '最小速率（bit/s）')} <input inputmode="numeric" maxlength="10" bind:value={queue.min} required /></label>
              <label>{t('Maximum rate (bit/s)', '最大速率（bit/s）')} <input inputmode="numeric" maxlength="10" bind:value={queue.max} required /></label>
              {#if queues.length > 1}<button type="button" onclick={() => removeQueue(queue.key)}>{t(`Remove Queue ${i + 1}`, `移除队列 ${i + 1}`)}</button>{/if}
            </fieldset>
          {/each}
          <div class="actions">
            <button type="button" bind:this={addButton} onclick={addQueue} disabled={queues.length >= maxQueues}>{t('Add Queue', '添加队列')}</button>
            <button type="submit" class="primary">{t('Stage QoS creation', '暂存 QoS 创建')}</button>
          </div>
        </fieldset>
        <button type="button" onclick={cancel}>{t('Cancel', '取消')}</button>
        {#if error}<p class="notice warning" role="alert">{messages[error]}</p>{/if}
      </form>
    {:else}
      <button bind:this={openButton} onclick={open} disabled={!canStage}>{t('Create QoS profile', '创建 QoS 配置')}</button>
      {#if candidate?.intents.length}<p>{t('Review the current Candidate before preparing a new profile.', '准备新配置前，请先审阅当前候选配置。')}</p>{/if}
    {/if}
  </section>
{:else if authorized && available && !desktop}
  <p class="notice">{t('Use a desktop to stage QoS creation.', '请使用桌面端暂存 QoS 创建。')}</p>
{:else if authorized && status && !status.available}
  <p class="notice" role="status">{qosMessage(status.reason, t('QoS creation is unavailable for this observation.', '当前观测下无法创建 QoS。'), locale)}</p>
{/if}
