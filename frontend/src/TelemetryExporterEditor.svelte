<script lang="ts">
  import { tick } from 'svelte';
  import type {
    TelemetryBridgeBinding,
    TelemetryExporterClearIntent,
    TelemetryExporterSetIntent,
    TelemetryExporterWriteStatus,
  } from '../../clients/typescript/public-v1.generated';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';
  import {
    collectorTargetKey,
    telemetryLabels,
    telemetryMessage,
    telemetrySettingLabel,
    type telemetrySettingLabels,
    telemetrySettings,
    type TelemetryProtocol,
  } from './telemetry';

  type Setting = keyof typeof telemetrySettingLabels;
  type Draft = { mode: 'configure' | 'disable'; revision: string };
  type DraftError = { code: 'target-format' | 'duplicate-targets' | 'unchanged' } |
    { code: 'invalid-setting'; key: Setting; min: number; max: number };
  type Review = { targets: string[]; settings: Partial<Record<Setting, number | null>> };

  let {
    protocol,
    object,
    status,
    model,
    locale,
  }: { protocol: TelemetryProtocol; object: TelemetryBridgeBinding; status: TelemetryExporterWriteStatus; model: Model; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const name = $derived(telemetryLabels[protocol]);

  const candidate = $derived(model.workspace.value?.candidate);
  const available = $derived(status.available && !!status.revision && model.resource.status === 'ready' &&
    model.sessionReady && !model.busy && !model.pending && !!candidate && !candidate.intents.length &&
    !candidate.consumed_by && candidate.state !== 'reconciliation-required');

  let draft = $state<Draft | null>(null);
  let review = $state<Review | null>(null);
  let targets = $state('');
  let values = $state<Partial<Record<Setting, string>>>({});
  let error = $state<DraftError | null>(null);
  let configureButton = $state<HTMLButtonElement>();
  let disableButton = $state<HTMLButtonElement>();
  let targetsField = $state<HTMLTextAreaElement>();
  let stageButton = $state<HTMLButtonElement>();
  const changed = $derived(!!draft && (!status.available || status.revision !== draft.revision));

  function errorText(draftError: DraftError): string {
    switch (draftError.code) {
      case 'target-format': return t('Enter 1 to 16 numeric unicast IP addresses with UDP ports, one per line.', '请输入 1 到 16 个单播 IP 地址及其 UDP 端口，每行一个。');
      case 'duplicate-targets': return t('Each collector target must be unique.', '采集器目标不能重复。');
      case 'unchanged': return t('Change a collector target or setting to continue.', '请修改一个采集器目标或设置后继续。');
      case 'invalid-setting':
        return t(
          `${telemetrySettingLabel(draftError.key, locale)} must be a whole number from ${draftError.min} to ${draftError.max}.`,
          `${telemetrySettingLabel(draftError.key, locale)}必须是 ${draftError.min} 到 ${draftError.max} 之间的整数。`,
        );
    }
  }

  async function open(mode: Draft['mode']) {
    if (!available || !status.revision || (mode === 'disable' && !status.configured)) return;
    targets = status.targets?.join('\n') ?? '';
    values = Object.fromEntries(telemetrySettings[protocol].map(({ key }) => [key, String(status.settings[key] ?? '')]));
    review = null;
    error = null;
    draft = { mode, revision: status.revision };
    await tick();
    if (mode === 'configure') targetsField?.focus();
    else stageButton?.focus();
  }

  async function cancel() {
    const mode = draft?.mode;
    draft = null;
    review = null;
    await tick();
    if (mode === 'disable') disableButton?.focus();
    else configureButton?.focus();
  }

  async function prepare(event: SubmitEvent) {
    event.preventDefault();
    if (!available || changed || draft?.mode !== 'configure') return;
    error = null;
    const lines = targets.split('\n').map(target => target.trim()).filter(Boolean);
    const normalized = lines.map(collectorTargetKey);
    if (lines.length < 1 || lines.length > 16 || normalized.includes(null)) {
      error = { code: 'target-format' };
      targetsField?.focus();
      return;
    }
    if (new Set(normalized).size !== normalized.length) {
      error = { code: 'duplicate-targets' };
      targetsField?.focus();
      return;
    }
    const settings: Review['settings'] = {};
    for (const { key, min, max, optional } of telemetrySettings[protocol]) {
      const next = values[key]?.trim() ?? '';
      const previous = status.settings[key] ?? null;
      if (next === '') {
        if (previous !== null && optional) settings[key] = null;
        continue;
      }
      const value = Number(next);
      if (value === previous) continue;
      if (!/^-?\d+$/.test(next) || !Number.isInteger(value) || value < min || value > max) {
        error = { code: 'invalid-setting', key, min, max };
        return;
      }
      settings[key] = value;
    }
    const original = new Set((status.targets ?? []).map(collectorTargetKey));
    if (status.configured && !Object.keys(settings).length && original.size === normalized.length &&
      normalized.every(target => original.has(target))) {
      error = { code: 'unchanged' };
      return;
    }
    review = { targets: lines, settings };
    await tick();
    stageButton?.focus();
  }

  async function edit() {
    review = null;
    await tick();
    targetsField?.focus();
  }

  function setIntent(planned: Review): TelemetryExporterSetIntent {
    const base = { intent_id: crypto.randomUUID(), operation: 'telemetry.exporter.set' as const, object, targets: planned.targets };
    const { sampling, polling, active_timeout, obs_domain_id, obs_point_id } = planned.settings;
    switch (protocol) {
      case 'sflow':
        return { ...base, protocol, settings: { sampling, polling } };
      case 'netflow':
        return { ...base, protocol, settings: { active_timeout: active_timeout ?? undefined } };
      case 'ipfix':
        return { ...base, protocol, settings: { sampling, obs_domain_id, obs_point_id } };
    }
  }

  async function stage(event: SubmitEvent) {
    event.preventDefault();
    if (!available || changed || !draft) return;
    if (draft.mode === 'disable' && status.configured) {
      const intent: TelemetryExporterClearIntent = {
        intent_id: crypto.randomUUID(), operation: 'telemetry.exporter.clear', object, protocol,
      };
      await controller.stageNativeIntent(intent);
    } else if (draft.mode === 'configure' && review) {
      await controller.stageNativeIntent(setIntent(review));
    }
  }
</script>

{#if draft}
  {#if changed}
    <p class="notice warning" role="status">{t('The exporter configuration or authority changed. Reopen the editor to review the current configuration.', '导出器配置或权限已变更，请重新打开编辑器查看当前配置。')}</p>
    <button onclick={cancel}>{t('Cancel', '取消')}</button>
  {:else if draft.mode === 'disable'}
    <form class="form-panel" onsubmit={stage}>
      <p>{t(`Disabling ${name} stops this Bridge from sending to its current collector destinations. Safe Apply can restore the exporter configuration.`, `禁用 ${name} 后，此网桥将停止向当前采集器目标发送数据。安全应用可恢复导出器配置。`)}</p>
      <div class="actions">
        <button class="primary" type="submit" bind:this={stageButton} disabled={!available}>{t(`Stage ${name} disablement`, `暂存禁用 ${name}`)}</button>
        <button type="button" onclick={cancel}>{t('Cancel', '取消')}</button>
      </div>
    </form>
  {:else if review}
    <form class="form-panel" onsubmit={stage}>
      <h4>{t(`Review ${name} configuration`, `审阅 ${name} 配置`)}</h4>
      <p>{t('Flow records or samples go to these UDP destinations. Export traffic and switch load may change.', '流记录或采样数据会发送到这些 UDP 目标。导出流量和交换机负载可能发生变化。')}</p>
      <ul class="review-targets">
        {#each review.targets as target (target)}<li class="mono">{target}</li>{/each}
      </ul>
      {#if Object.keys(review.settings).length}
        <dl>
          {#each telemetrySettings[protocol] as { key } (key)}
            {#if key in review.settings}
              <dt>{telemetrySettingLabel(key, locale)}</dt>
              <dd>{review.settings[key] ?? t('Unset native value', '清除原生值')}</dd>
            {/if}
          {/each}
        </dl>
      {/if}
      <div class="actions">
        <button class="primary" type="submit" bind:this={stageButton} disabled={!available}>{t(`Stage ${name} configuration`, `暂存 ${name} 配置`)}</button>
        <button type="button" onclick={edit}>{t('Back to edit', '返回编辑')}</button>
        <button type="button" onclick={cancel}>{t('Cancel', '取消')}</button>
      </div>
    </form>
  {:else}
    <form class="form-panel" onsubmit={prepare}>
      <label for={`${protocol}-collector-targets`}>{t('Collector targets', '采集器目标')}</label>
      <textarea
        id={`${protocol}-collector-targets`}
        aria-describedby={`${protocol}-collector-hint`}
        bind:this={targetsField}
        bind:value={targets}
        maxlength="4096"
        rows="3"
        spellcheck="false"
      ></textarea>
      <p id={`${protocol}-collector-hint`} class="muted">{t('One IPv4:port or [IPv6]:port per line.', '每行输入一个 IPv4:端口 或 [IPv6]:端口。')}</p>
      {#each telemetrySettings[protocol] as { key, optional } (key)}
        <label for={`${protocol}-${key}`}>{telemetrySettingLabel(key, locale)}</label>
        <input id={`${protocol}-${key}`} inputmode="numeric" maxlength="16" bind:value={values[key]} />
        <p class="muted">{optional ? t('Clear to unset the native value.', '清空后会取消设置该原生值。') : t('Leave blank to keep the native value.', '留空可保留原生值。')}</p>
      {/each}
      {#if error}<p class="notice warning" role="alert">{errorText(error)}</p>{/if}
      <div class="actions">
        <button class="primary" type="submit" disabled={!available}>{t('Review changes', '审阅变更')}</button>
        <button type="button" onclick={cancel}>{t('Cancel', '取消')}</button>
      </div>
    </form>
  {/if}
{:else if status.available}
  <div class="actions editor-actions">
    <button bind:this={configureButton} onclick={() => open('configure')} disabled={!available}>{t(`Configure ${name}`, `配置 ${name}`)}</button>
    {#if status.configured}
      <button bind:this={disableButton} onclick={() => open('disable')} disabled={!available}>{t(`Disable ${name}`, `禁用 ${name}`)}</button>
    {/if}
  </div>
{:else}
  <p class="muted" title={status.reason}>{telemetryMessage(status.reason, t('Protected exporter configuration is unavailable.', '当前无法执行受保护的导出器配置变更。'), locale)}</p>
{/if}

<style>
  .form-panel, .editor-actions { margin-top: .8rem; }
  .form-panel { padding-top: .65rem; }
  .form-panel h4 { margin: 0; }
  .form-panel label { display: block; }
  .form-panel input, .form-panel textarea { max-width: 100%; width: 100%; }
  .form-panel textarea, .review-targets { overflow-wrap: anywhere; }
  .form-panel .muted { margin-top: .25rem; }
  .review-targets { padding-inline-start: 1.25rem; }
</style>
