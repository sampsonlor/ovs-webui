<script lang="ts">
  import { untrack } from 'svelte';
  import type { Model } from './model';
  import { controller } from './model';
  import type { Port, VlanInput } from '../../clients/typescript/public-v1.generated';
  import { editReason, standardModes, vlanModes, vlanNumbers, vlanText } from './policy';
  import Link from './Link.svelte';
  import { label, type Locale } from './preferences';

  let { port, model, desktop, locale }: { port: Port; model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const original = untrack(() => port);
  let mode = $state(original.vlan.native?.vlan_mode ?? '');
  let tag = $state(String(original.vlan.native?.tag ?? ''));
  let trunks = $state(original.vlan.native?.trunks.join(', ') ?? '');
  let cvlans = $state(original.vlan.native?.cvlans.join(', ') ?? '');
  let error = $state('');
  const reason = $derived(editReason(port, model.session, desktop, locale));
  const changed = $derived(original.config_revision !== port.config_revision);
  const unavailable = $derived(
    reason ||
      (changed
        ? t('Live configuration changed while this form was open. Return to the Port and review the new value.', '表单打开期间，当前配置已变化。请返回端口详情并审阅新值。')
        : ''),
  );
  async function save(event: SubmitEvent) {
    event.preventDefault();
    error = '';
    if (unavailable || model.busy || model.pending || !model.sessionReady) return;
    try {
      if (!vlanModes.some((m) => m === mode) || (mode === 'dot1q-tunnel' && port.qinq_editable !== true))
        throw new Error(t('Select a supported VLAN mode.', '请选择受支持的 VLAN 模式。'));
      const ids = mode === 'access' || mode === 'dot1q-tunnel' ? [] : vlanNumbers(trunks, locale);
      const tagNumber = mode === 'trunk' ? null : vlanNumbers(tag, locale);
      if (tagNumber !== null && tagNumber.length !== 1)
        throw new Error(t('Enter one VLAN tag from 1 to 4094.', '请输入一个 VLAN 标签，范围为 1–4094。'));
      const value = {
        vlan_mode: mode,
        tag: tagNumber?.[0] ?? null,
        trunks: ids,
        cvlans: mode === 'dot1q-tunnel' ? vlanNumbers(cvlans, locale) : [],
      } as VlanInput;
      await controller.stage(port, value);
    } catch (e) {
      error = e instanceof Error ? e.message : t('Unable to stage VLAN intent.', '无法暂存 VLAN 变更。');
    }
  }
</script>

<div class="breadcrumbs">
  <Link href="/ports">{t('Ports', '端口')}</Link><span>›</span><Link
    href={`/ports/${port.management_id}`}>{port.name}</Link
  ><span>› VLAN</span>
</div>
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Switching / Port / VLAN intent', '交换配置 / 端口 / VLAN 变更')}</p>
    <h1>{t('Edit VLAN', '编辑 VLAN')}</h1>
    <p>
      {t('Prepare a change for ' + port.name + '. Live configuration changes only after validation and Safe Apply.', '为端口 ' + port.name + ' 准备变更。通过校验并执行安全应用后，当前配置才会变化。')}
    </p>
  </div>
</header>
<div class="notice">
  <strong>{t('Current native value', '当前原生值')}</strong>
  <p>{vlanText(port.vlan.native, locale)}</p>
</div>
{#if unavailable}<div class="notice warning" role="status">{unavailable}</div>{/if}
<form class="panel form-panel" onsubmit={save}>
  <fieldset
    disabled={!!unavailable || model.busy || !!model.pending || !model.sessionReady}
  >
    <legend>{t('VLAN configuration', 'VLAN 配置')}</legend>
    <label
      >{t('VLAN mode', 'VLAN 模式')}<select bind:value={mode}>
        {#if !vlanModes.some((m) => m === mode)}<option value={mode}
            >{mode || t('Native default (preserved)', '保留原生默认值')}</option
          >{/if}
        {#each standardModes as option}<option
            value={option}
            disabled={!Array.isArray(port.vlan_modes) ||
              !port.vlan_modes.includes(option)}>{option}</option
          >{/each}
        <optgroup label={t('Advanced', '高级')}><option value="dot1q-tunnel" disabled={port.qinq_editable !== true}>dot1q-tunnel (QinQ)</option></optgroup>
      </select></label
    >
    {#if mode !== 'trunk'}<label
        >{mode === 'dot1q-tunnel' ? t('Service VLAN tag', '服务 VLAN 标签') : t('VLAN tag', 'VLAN 标签')}<input
          inputmode="numeric"
          required
          bind:value={tag}
          placeholder="1–4094"
        /></label
      >{/if}
    {#if mode !== 'access' && mode !== 'dot1q-tunnel'}<label
        >{t('Trunk VLANs', 'Trunk VLAN 清单')}<input
          bind:value={trunks}
          placeholder="10, 20, 30"
          aria-describedby="trunks-help"
        /></label
      >
      <p id="trunks-help">
        {t('An empty list permits all VLANs. This native OVS meaning is retained in the Diff.', '清单留空时允许全部 VLAN。差异视图会保留这一原生含义。')}
      </p>{/if}
    {#if mode === 'dot1q-tunnel'}
      <label>{t('Customer VLANs', '客户 VLAN 清单')}<input bind:value={cvlans} placeholder="10, 20, 30" aria-describedby="cvlans-help" /></label>
      <p id="cvlans-help">{t('An empty list permits all customer VLANs. The service VLAN is the outer tag. Customer VLANs are the inner tags.', '清单留空时允许全部客户 VLAN。服务 VLAN 是外层标签，客户 VLAN 是内层标签。')}</p>
      <p>{t('Service TPID:', '服务 TPID：')} {port.qinq_ethertype ?? t('802.1ad (native default)', '802.1ad（原生默认值）')}. {t('This setting is preserved. Review the peer configuration and management path before applying.', '会保留此设置。应用前请审阅对端配置与管理路径。')}</p>
    {:else if original.vlan.native?.vlan_mode === 'dot1q-tunnel'}
      <p class="notice warning">{t('Leaving QinQ clears the customer VLAN list. The Diff shows the original list and rollback restores it.', '退出 QinQ 时会清空客户 VLAN 清单。差异视图显示原清单，回滚会恢复该清单。')}</p>
    {/if}
    {#if port.qinq_editable !== true}<p>{t('QinQ requires a supported native schema, a known TPID, verified two-tag parsing and an eligible locally managed single-interface system Port.', 'QinQ 需要受支持的原生架构、已知 TPID、经验证的双标签解析，以及符合条件的本地托管单接口系统端口。')}</p>{/if}
    <div class="actions">
      <button type="submit" class="primary">{t('Stage in Candidate', '暂存到候选配置')}</button><Link
        href={`/ports/${port.management_id}`}>{t('Cancel', '取消')}</Link
      >
    </div>
  </fieldset>
  {#if error}<p class="notice warning" role="alert">{error}</p>{/if}
</form>
