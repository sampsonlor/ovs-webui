<script lang="ts">
  import { untrack } from 'svelte';
  import type { Interface } from '../../clients/typescript/public-v1.generated';
  import type { Model } from './model';
  import { controller } from './model';
  import { policingEditReason, policingNumber } from './policy';
  import { label, type Locale } from './preferences';
  import Link from './Link.svelte';
  let { item, model, desktop, locale }: { item: Interface; model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const original = untrack(() => item);
  const byteRate = policingNumber(original.fields?.ingress_policing_rate?.value) ?? 0;
  const packetRate = policingNumber(original.fields?.ingress_policing_kpkts_rate?.value) ?? 0;
  let mode = $state<'disabled' | 'bandwidth' | 'packets'>(byteRate ? 'bandwidth' : packetRate ? 'packets' : 'disabled');
  let requested = $state(String(byteRate || packetRate || ''));
  let error = $state<'bandwidth' | 'packets' | null>(null);
  const errorMessage = $derived(error === 'bandwidth' ? t('Enter 1–1000000 kbit/s.', '请输入 1–1000000 kbit/s。')
    : error === 'packets' ? t('Enter 1–1000 kpps.', '请输入 1–1000 kpps。') : '');
  const unavailable = $derived(policingEditReason(item, model.session, desktop, locale) ||
    (item.management_id !== original.management_id || item.ovs_uuid !== original.ovs_uuid || item.instance_generation !== original.instance_generation || item.config_revision !== original.config_revision || item.port_ref.id !== original.port_ref.id || item.bridge_ref?.id !== original.bridge_ref?.id
      ? t('Live configuration or attachment changed. Return to the Interface and review the current values.', '实时配置或关联已变更，请返回接口详情审阅当前值。') : ''));
  async function save(event:SubmitEvent) {
    event.preventDefault();
    error = null;
    if (unavailable || model.busy || model.pending || !model.sessionReady) return;
    const rate = mode === 'disabled' ? 0 : Number(requested);
    if (mode !== 'disabled' && (!/^[1-9][0-9]*$/.test(requested) || !Number.isSafeInteger(rate) || rate < 1 || rate > (mode === 'bandwidth' ? 1000000 : 1000))) {
      error = mode;
      return;
    }
    await controller.stagePolicing(item, {mode, rate});
  }
</script>

<div class="breadcrumbs">
  <Link href="/interfaces">{t('Interfaces', '接口')}</Link><span>›</span>
  <Link href={`/interfaces/${item.management_id}`}>{item.name}</Link><span>› {t('Ingress policing', '入站限速')}</span>
</div>
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Switching / Interface / Policing intent', '交换配置 / 接口 / 限速变更意图')}</p>
    <h1>{t('Edit ingress policing', '编辑入站限速')}</h1>
    <p>{t(`Prepare a change for ${item.name}. Review its Diff, then use Safe Apply.`, `为 ${item.name} 准备变更。请先审阅差异，再安全应用。`)}</p>
  </div>
</header>
<div class="notice">
  <strong>{t('Current native configuration', '当前原生配置')}</strong>
  <p>{t('Bandwidth:', '带宽：')} {policingNumber(item.fields?.ingress_policing_rate?.value) ?? t('Unknown', '未知')} kbit/s ·
    {t('packets:', '包速率：')} {policingNumber(item.fields?.ingress_policing_kpkts_rate?.value) ?? t('Unknown', '未知')} kpps.</p>
  <p>{t('Configuration and installed Linux rules are separate observations. Neither measures actual traffic limiting.', '配置和已安装的 Linux 规则由各自的观测提供，实际限速效果需要单独测量。')}</p>
</div>
{#if unavailable}<p class="notice warning" role="status">{unavailable}</p>{/if}
<form class="panel form-panel" onsubmit={save}>
  <fieldset disabled={!!unavailable || model.busy || !!model.pending || !model.sessionReady}>
    <legend>{t('Internal Interface ingress policing', '内部接口入站限速')}</legend>
    <label for="policing-mode">{t('Policing mode', '限速模式')}</label>
    <select id="policing-mode" bind:value={mode}>
      <option value="disabled">{t('Disabled', '已停用')}</option>
      <option value="bandwidth">{t('Bandwidth', '带宽')}</option>
      <option value="packets">{t('Packet rate', '包速率')}</option>
    </select>
    {#if mode !== 'disabled'}
      <label for="policing-rate">{mode === 'bandwidth' ? t('Rate (kbit/s)', '速率（kbit/s）') : t('Rate (kpps)', '速率（kpps）')}</label>
      <input id="policing-rate" inputmode="numeric" required bind:value={requested} aria-describedby="policing-help" />
      <p id="policing-help">{mode === 'bandwidth' ? t('1–1000000 kbit/s. 1 kbit/s = 1000 bits per second.', '范围为 1–1000000 kbit/s。1 kbit/s 等于每秒 1000 比特。')
        : t('1–1000 kpps. 1 kpps = 1000 packets per second.', '范围为 1–1000 kpps。1 kpps 等于每秒 1000 个包。')}
        {t('The other rate is set to zero.', '另一种速率设为 0。')}
      </p>
    {:else}
      <p class="notice" role="status">{t('Both rates will be zero. The server must prove that no ingress qdisc remains before confirmation.', '两种速率均设为 0。确认前，服务端须核对入站 qdisc 已清除。')}</p>
    {/if}
    <p>{t('Both native bursts remain zero, preserving OVS-selected defaults. Custom bursts require a separate review.', '两种原生突发量均保留为 0，沿用 OVS 选择的默认值。自定义突发量需要另行审阅。')}</p>
    <p class="notice warning">{t('This Interface is explicitly assigned to exclusive ingress management. Changing policing can disrupt traffic and the management path. The server checks supported software rules before dispatch, confirmation and rollback.', '此接口已明确授予入站限速独占管理权。更改限速可能中断流量和管理路径。服务端在发出、确认及回滚各阶段核对受支持的软件规则。')}</p>
    <div class="actions"><button type="submit" class="primary">{t('Stage in Candidate', '暂存到候选配置')}</button><Link href={`/interfaces/${item.management_id}`}>{t('Cancel', '取消')}</Link></div>
  </fieldset>
  {#if errorMessage}<p class="notice warning" role="alert">{errorMessage}</p>{/if}
</form>
