<script lang="ts">
  import type { QoSIntent, QoSObservation, Resource } from '../../clients/typescript/public-v1.generated';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { parseQoSRate, qosMessage, qosRateLimit } from './qos';

  import { label, type Locale } from './preferences';

  let { item, model, desktop, locale }: { item: (Resource & { native_qos: QoSObservation }) | null; model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const change = $derived(item?.qos_rate_edit);
  const candidate = $derived(model.workspace.value?.candidate);
  const existing = $derived(candidate?.intents.find(intent =>
    intent.operation === 'qos.configure' && intent.object.management_id === change?.port?.management_id));
  const authorized = $derived(has(model.session, 'configuration.read') && has(model.session, 'inventory.read') &&
    has(model.session, 'ovs.qos.write') && has(model.session, 'workspace.write') && change?.reason !== 'CAPABILITY_DENIED');
  const available = $derived(desktop && authorized && !!change?.available && !!candidate && (!candidate.intents.length || !!existing) &&
    !candidate.consumed_by && candidate.state !== 'reconciliation-required');
  let opened = $state(false);
  let revision = $state<string | null>(null);
  let discipline = $state('');
  let maximum = $state('');
  let queues = $state<{ id: number; min: string; max: string }[]>([]);
  let invalid = $state(false);

  function edit() {
    if (!item || !available) return;
    const rates = existing?.qos_change?.after;
    discipline = item.native_qos.discipline ?? '';
    maximum = rates ? String(rates.max_rate_bps) : item.native_qos.max_rate.bps ?? '';
    queues = rates ? rates.queues.map(q => ({ id: q.queue_id, min: String(q.min_rate_bps), max: String(q.max_rate_bps) })) :
      (item.native_qos.queues ?? []).map(q => ({ id: q.queue_id, min: q.min_rate.bps ?? '', max: q.max_rate.bps ?? '' }));
    revision = change?.revision ?? null;
    invalid = false;
    opened = true;
  }
  async function submit(event: SubmitEvent) {
    event.preventDefault();
    const port = change?.port;
    const type = item?.native_qos.discipline;
    if (!available || !port || revision !== change?.revision || model.busy || model.pending ||
      !model.sessionReady || type !== 'linux-htb' && type !== 'linux-hfsc') return;
    const max_rate_bps = parseQoSRate(maximum);
    const queueRates = queues.map(q => ({ queue_id: q.id, min_rate_bps: parseQoSRate(q.min), max_rate_bps: parseQoSRate(q.max) }));
    if (!max_rate_bps || queueRates.some(q => !q.min_rate_bps || q.min_rate_bps > q.max_rate_bps || q.max_rate_bps > max_rate_bps)) {
      invalid = true;
      return;
    }
    invalid = false;
    const intent: QoSIntent = {
      intent_id: existing?.intent_id ?? crypto.randomUUID(), operation: 'qos.configure',
      object: port, type, max_rate_bps, queues: queueRates,
    };
    await controller.stageNativeIntent(intent);
  }
</script>

{#if change?.available && !desktop}
  <p class="notice">{t('Use a desktop to stage QoS rate changes.', '请使用桌面端暂存 QoS 速率变更。')}</p>
{:else if desktop && authorized && (opened || change?.available)}
<section class="panel" aria-label={t('QoS rate change', 'QoS 速率变更')}>
  <h3>{t('QoS rate change', 'QoS 速率变更')}</h3>
  {#if !opened}
    <button onclick={edit} disabled={!available || model.busy || !!model.pending}>{t('Edit QoS rates', '编辑 QoS 速率')}</button>
    {#if !available}<p>{t('Review the current Candidate before staging a QoS change.', '请先审阅当前候选配置，再暂存 QoS 变更。')}</p>{/if}
  {:else}
    <form class="form-panel" onsubmit={submit} oninput={() => invalid = false}>
      <p>{t(`Enter rates in bit/s as multiples of 8, up to ${qosRateLimit.toLocaleString(locale)}. Review the change in Candidate before Safe Apply.`, `速率单位为 bit/s，必须为 8 的倍数，最高 ${qosRateLimit.toLocaleString(locale)}。安全应用前请在候选配置中审阅变更。`)}</p>
      {#if !change?.available}
        <p class="notice warning" role="status">{change ? qosMessage(change.reason, change.reason, locale) : t('Wait for a fresh QoS observation before staging.', '请等待最新 QoS 观测后再暂存。')}</p>
      {:else if change.revision !== revision}
        <p class="notice warning" role="status">{t('The QoS configuration changed. Reopen the editor to review the current rates.', 'QoS 配置已变化。请重新打开编辑器并审阅当前速率。')}</p>
      {/if}
      <fieldset disabled={!available || change?.revision !== revision || model.busy || !!model.pending || !model.sessionReady}>
        <legend>{t(`${discipline} rates`, `${discipline} 速率`)}</legend>
        <label>{t('QoS maximum rate (bit/s)', 'QoS 最大速率（bit/s）')} <input inputmode="numeric" maxlength="10" bind:value={maximum} required /></label>
        {#each queues as queue (queue.id)}
          <fieldset>
            <legend>{t(`Queue ${queue.id}`, `队列 ${queue.id}`)}</legend>
            <label>{t(`Queue ${queue.id} minimum rate (bit/s)`, `队列 ${queue.id} 最小速率（bit/s）`)} <input inputmode="numeric" maxlength="10" bind:value={queue.min} required /></label>
            <label>{t(`Queue ${queue.id} maximum rate (bit/s)`, `队列 ${queue.id} 最大速率（bit/s）`)} <input inputmode="numeric" maxlength="10" bind:value={queue.max} required /></label>
          </fieldset>
        {/each}
        <button type="submit" class="primary">{t('Stage in Candidate', '暂存到候选配置')}</button>
      </fieldset>
      <button type="button" onclick={() => opened = false}>{t('Close editor', '关闭编辑器')}</button>
      {#if invalid}<p class="notice warning" role="alert">{t('Enter positive multiples of 8. Each Queue minimum must be at most its maximum, within the QoS maximum.', '请输入 8 的正整数倍。各队列的最小速率不得超过其最大速率，且均不得超过 QoS 最大速率。')}</p>{/if}
    </form>
  {/if}
</section>
{:else if change && !change.available && change.reason !== 'CAPABILITY_DENIED'}
  <p class="notice" role="status">{qosMessage(change.reason, change.reason, locale)}</p>
{/if}
