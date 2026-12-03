<script lang="ts">
  import { tick } from 'svelte';
  import type { QoSAttachIntent, QoSObservation, Resource } from '../../clients/typescript/public-v1.generated';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { qosMessage } from './qos';

  import { label, type Locale } from './preferences';

  let { item, model, desktop, locale }: { item: (Resource & { native_qos: QoSObservation }) | null; model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const status = $derived(item?.qos_attach);
  const candidate = $derived(model.workspace.value?.candidate);
  const authorized = $derived(has(model.session, 'configuration.read') && has(model.session, 'inventory.read') &&
    has(model.session, 'ovs.qos.write') && has(model.session, 'workspace.write') && status?.reason !== 'CAPABILITY_DENIED');
  const available = $derived(desktop && authorized && !!status?.available && !!status.revision && !!status.ports.length &&
    !!candidate && !candidate.intents.length && !candidate.consumed_by && candidate.state !== 'reconciliation-required' &&
    model.sessionReady && !model.busy && !model.pending);
  let reviewed = $state<string | null>(null);
  let portId = $state('');
  let targetSelect = $state<HTMLSelectElement>();
  let reviewButton = $state<HTMLButtonElement>();
  const target = $derived(status?.ports.find(({ port }) => port.management_id === portId));
  const changed = $derived(reviewed !== null && (reviewed !== status?.revision || !status.available));

  async function review() {
    if (!available || !status?.revision) return;
    portId = '';
    reviewed = status.revision;
    await tick();
    targetSelect?.focus();
  }

  async function cancel() {
    reviewed = null;
    await tick();
    reviewButton?.focus();
  }

  async function stage(event: SubmitEvent) {
    event.preventDefault();
    if (!available || !reviewed || changed || !target || !item ||
      typeof item.ovs_uuid !== 'string' || typeof item.instance_generation !== 'string') return;
    const intent: QoSAttachIntent = {
      intent_id: crypto.randomUUID(),
      operation: 'qos.attach',
      object: target.port,
      qos: { table: 'QoS', management_id: item.id, ovs_uuid: item.ovs_uuid, instance_generation: item.instance_generation },
    };
    await controller.stageNativeIntent(intent);
  }
</script>

{#if authorized && desktop && (status?.available || reviewed)}
  <section class="panel" aria-label={t('QoS attachment', '绑定 QoS')}>
    <h3>{t('Attach QoS', '绑定 QoS')}</h3>
    {#if reviewed}
      <form class="form-panel" onsubmit={stage}>
        <p>{t('Attaching applies this QoS\'s egress shaping, Queue rates and any configured DSCP marking to the selected Port. Review the management path before Safe Apply.', '绑定会将此 QoS 的出口整形、队列速率及已配置的 DSCP 标记应用到所选端口。安全应用前请审阅管理路径。')}</p>
        {#if changed}
          <p class="notice warning" role="status">{t('The Port or QoS configuration changed. Reopen the review to select a current target.', '端口或 QoS 配置已发生变化。请重新审阅后选择当前目标。')}</p>
        {/if}
        <label for="qos-attach-port">{t('Target Port', '目标端口')}</label>
        <select id="qos-attach-port" bind:this={targetSelect} bind:value={portId} required disabled={!available || changed}>
          <option value="">{t('Select a Port', '请选择端口')}</option>
          {#each status?.ports ?? [] as { port, name } (port.management_id)}
            <option value={port.management_id}>{name}</option>
          {/each}
        </select>
        <div class="actions">
          <button type="submit" class="primary" disabled={!available || changed || !target}>{t('Stage QoS attachment', '暂存 QoS 绑定')}</button>
          <button type="button" onclick={cancel}>{t('Cancel', '取消')}</button>
        </div>
      </form>
    {:else}
      <button bind:this={reviewButton} onclick={review} disabled={!available}>{t('Review QoS attachment', '审阅 QoS 绑定')}</button>
      {#if candidate?.intents.length}<p>{t('Review the current Candidate before staging an attachment.', '请先审阅当前候选配置，再暂存绑定。')}</p>{/if}
    {/if}
  </section>
{:else if authorized && status?.available && !desktop}
  <p class="notice">{t('Use a desktop to stage QoS attachment.', '请使用桌面端暂存 QoS 绑定。')}</p>
{:else if authorized && status && item?.native_qos.binding_state === 'unbound'}
  <p class="notice" role="status">
    {status.reason === 'EXCLUSIVE_QOS_AUTHORITY_REQUIRED'
      ? t('Attachment requires a separate administrator grant for a target Port and this QoS.', '绑定需要管理员单独授权目标端口与此 QoS。')
      : qosMessage(status.reason, t('QoS attachment is unavailable for this configuration.', '当前配置无法绑定 QoS。'), locale)}
  </p>
{/if}
