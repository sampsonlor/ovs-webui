<script lang="ts">
  import type { QoSDetachIntent, Resource } from '../../clients/typescript/public-v1.generated';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { qosMessage } from './qos';

  import { label, type Locale } from './preferences';

  let { item, model, desktop, locale }: { item: Resource | null; model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const status = $derived(item?.qos_detach);
  const candidate = $derived(model.workspace.value?.candidate);
  const authorized = $derived(has(model.session, 'configuration.read') && has(model.session, 'inventory.read') &&
    has(model.session, 'ovs.qos.write') && has(model.session, 'workspace.write') && status?.reason !== 'CAPABILITY_DENIED');
  const available = $derived(desktop && authorized && status?.available && status.revision && status.port &&
    candidate && !candidate.intents.length && !candidate.consumed_by && model.sessionReady && !model.busy && !model.pending);
  let reviewed = $state<string | null>(null);

  async function stage() {
    if (!available || !status?.port || reviewed !== status.revision || !item ||
      typeof item.ovs_uuid !== 'string' || typeof item.instance_generation !== 'string') return;
    const intent: QoSDetachIntent = {
      intent_id: crypto.randomUUID(),
      operation: 'qos.detach',
      object: status.port,
      qos: { table: 'QoS', management_id: item.id, ovs_uuid: item.ovs_uuid, instance_generation: item.instance_generation },
    };
    await controller.stageNativeIntent(intent);
  }
</script>

{#if authorized && desktop && (status?.available || reviewed)}
  <section class="panel" aria-label={t('QoS detachment', '解绑 QoS')}>
    <h3>{t('Detach QoS', '解绑 QoS')}</h3>
    {#if reviewed}
      <p>{t('Detaching removes egress shaping and DSCP marking from this QoS on the Port. The QoS and Queue objects remain in inventory.', '解绑会移除此 QoS 在端口上的出口整形和 DSCP 标记。QoS 和队列对象仍保留在清单中。')}</p>
      {#if reviewed !== status?.revision}
        <p class="notice warning" role="status">{t('Current binding evidence differs from this review. Review the current Port before staging.', '当前绑定证据与审阅时不同。暂存前请重新审阅当前端口。')}</p>
      {/if}
      <div class="actions">
        <button class="primary" onclick={stage} disabled={!available || reviewed !== status?.revision}>{t('Stage QoS detachment', '暂存 QoS 解绑')}</button>
        <button onclick={() => reviewed = null}>{t('Cancel', '取消')}</button>
      </div>
    {:else}
      <button onclick={() => reviewed = status?.revision ?? null} disabled={!available}>{t('Review QoS detachment', '审阅 QoS 解绑')}</button>
      {#if candidate?.intents.length}<p>{t('Review the current Candidate before staging a detachment.', '请先审阅当前候选配置，再暂存解绑。')}</p>{/if}
    {/if}
  </section>
{:else if status?.available && !desktop}
  <p class="notice">{t('Use a desktop to stage QoS detachment.', '请使用桌面端暂存 QoS 解绑。')}</p>
{:else if authorized && status && status.reason !== 'QOS_PORT_UNBOUND'}
  <p class="notice" role="status">
    {status.reason === 'EXCLUSIVE_QOS_AUTHORITY_REQUIRED'
      ? t('Detachment requires a separate administrator grant for this Port and QoS.', '解绑需要管理员单独授权该端口与 QoS。')
      : qosMessage(status.reason, status.reason, locale)}
  </p>
{/if}
