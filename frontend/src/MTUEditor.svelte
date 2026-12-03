<script lang="ts">
  import { untrack } from 'svelte';
  import type { Interface } from '../../clients/typescript/public-v1.generated';
  import type { Model } from './model';
  import { controller } from './model';
  import { mtuEditReason, mtuNumber } from './policy';
  import { observation } from './interface-observation';
  import { label, type Locale } from './preferences';
  import Link from './Link.svelte';
  let { item, model, desktop, locale }: { item: Interface; model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const original = untrack(() => item);
  let requested = $state(String(mtuNumber(original.fields?.mtu_request?.value) ?? ''));
  let mode = $state('explicit');
  let error = $state<'automatic' | 'range' | null>(null);
  const errorMessage = $derived(error === 'automatic'
    ? item.mtu_default_reason || t('Automatic MTU is unavailable for the current request.', '当前请求无法使用自动 MTU。')
    : error === 'range' ? t('Enter one MTU request from 576 to 65535 bytes.', '请输入 576 到 65535 字节的 MTU 请求值。') : '');
  const unavailable = $derived(mtuEditReason(item, model.session, desktop, locale) ||
    (item.management_id !== original.management_id || item.ovs_uuid !== original.ovs_uuid || item.instance_generation !== original.instance_generation || item.config_revision !== original.config_revision || item.port_ref.id !== original.port_ref.id || item.bridge_ref?.id !== original.bridge_ref?.id
      ? t('Live configuration or attachment changed. Return to the Interface and review the current value.', '实时配置或关联已变更，请返回接口详情审阅当前值。') : ''));
  const unit = $derived(t('bytes', '字节'));
  const requestedValue = $derived(observation(item, 'mtu_request', locale));
  async function save(event: SubmitEvent) {
    event.preventDefault();
    error = null;
    if (unavailable || model.busy || model.pending || !model.sessionReady) return;
    if (mode === 'automatic') {
      if (item.mtu_clearable !== true || !item.allowed_operations?.includes('interface.mtu.clear')) {
        error = 'automatic';
        return;
      }
      await controller.stageMTU(item, null);
      return;
    }
    if (!/^[0-9]+$/.test(requested) || !Number.isSafeInteger(Number(requested)) || Number(requested) < 576 || Number(requested) > 65535) {
      error = 'range';
      return;
    }
    await controller.stageMTU(item, Number(requested));
  }
</script>

<div class="breadcrumbs"><Link href="/interfaces">{t('Interfaces', '接口')}</Link><span>›</span><Link href={`/interfaces/${item.management_id}`}>{item.name}</Link><span>› MTU</span></div>
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Switching / Interface / MTU intent', '交换配置 / 接口 / MTU 变更意图')}</p>
    <h1>{t('Edit MTU request', '编辑 MTU 请求')}</h1>
    <p>{t(`Prepare a change for ${item.name}. Review its Diff, then use Safe Apply.`, `为 ${item.name} 准备变更。请先审阅差异，再安全应用。`)}</p>
  </div>
</header>
<div class="notice">
  <strong>{t('Current native value', '当前原生值')}</strong>
  <p>{t('Requested:', '请求值：')} {mtuNumber(item.fields?.mtu_request?.value) === null ? requestedValue : `${requestedValue} ${unit}`} ·
    {t('observed', '观测值')} {observation(item, 'mtu', locale)} {unit}.</p>
  <p>{t('The requested value is configuration; the observed value proves what the device has applied.', '请求值记录配置，观测值反映设备实际应用的 MTU。')}</p>
</div>
{#if unavailable}<p class="notice warning" role="status">{unavailable}</p>{/if}
<form class="panel form-panel" onsubmit={save}>
  <fieldset disabled={!!unavailable || model.busy || !!model.pending || !model.sessionReady}>
    <legend>{t('Internal Interface MTU', '内部接口 MTU')}</legend>
    <label for="mtu-mode">{t('MTU mode', 'MTU 模式')}</label>
    <select id="mtu-mode" bind:value={mode}>
      <option value="explicit">{t('Explicit request', '显式请求')}</option>
      <option value="automatic" disabled={item.mtu_clearable !== true}>{t('Automatic (OVS)', '自动（OVS）')}</option>
    </select>
    {#if mode === 'explicit'}
      <label for="mtu-request">{t('MTU request (bytes)', 'MTU 请求值（字节）')}</label><input id="mtu-request" inputmode="numeric" required bind:value={requested} aria-describedby="mtu-help" />
      <p id="mtu-help">{t('576–65535 bytes. Device support is confirmed by the server after execution.', '范围为 576–65535 字节，服务端在执行后核对设备是否支持。')}</p>
    {:else}
      <p class="notice" role="status">{t(`Clear the request to let OVS choose MTU. Expected ${item.mtu_default} bytes with the captured Bridge devices; this is not a fixed default.`, `清空请求后由 OVS 选择 MTU。依据已捕获的网桥设备，预计为 ${item.mtu_default} 字节。实际值取决于设备。`)}</p>
    {/if}
    {#if item.mtu_default !== undefined}
      <p>{t(`Automatic MTU with the current Bridge devices: ${item.mtu_default} bytes. Dependency changes require a new review.`, `当前网桥设备的自动 MTU 为 ${item.mtu_default} 字节。依赖变化后需重新审阅。`)}</p>
    {:else}
      <p class="notice warning">{item.mtu_default_reason || t('Automatic MTU dependencies are unavailable.', '自动 MTU 依赖不可用。')}</p>
    {/if}
    <p>{t('Changing MTU can disrupt traffic. Review the peer and management path. Rollback restores the captured explicit or empty request and proves the actual MTU again.', '更改 MTU 可能中断流量，请核对对端和管理路径。回滚恢复审阅时记录的显式请求或空请求，并再次核对实际 MTU。')}</p>
    <div class="actions"><button type="submit" class="primary">{t('Stage in Candidate', '暂存到候选配置')}</button><Link href={`/interfaces/${item.management_id}`}>{t('Cancel', '取消')}</Link></div>
  </fieldset>
  {#if errorMessage}<p class="notice warning" role="alert">{errorMessage}</p>{/if}
</form>
