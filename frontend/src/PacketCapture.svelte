<script lang="ts">
  import CaptureResult from './CaptureResult.svelte';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';
  import { has } from './policy';
  import {
    captureElevationExpiry, captureInputsValid, captureMaxBytes, captureMaxPackets, captureMinBytes,
    capturePermission, captureProfiles, captureResultID, type CaptureProfile,
  } from './packet-capture';

  let { model, desktop, expert, locale }: { model: Model; desktop: boolean; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let interfaceID = $state('');
  let profile = $state<CaptureProfile>('arp-ethernet-headers');
  let duration = $state(30);
  let bytes = $state(128 * 1024);
  let reviewed = $state(false);
  let elevated = $state(false);
  let password = $state('');
  const resultID = $derived(captureResultID(model.query));
  const permission = $derived(model.sessionReady && capturePermission(model.session));
  const policy = $derived(permission && model.captureTargets.status === 'ready' ? model.captureTargets.value : null);
  const selected = $derived(policy?.policy_state === 'enabled' ? policy.targets.find((target) => target.id === interfaceID) : undefined);
  const valid = $derived(!!selected && captureInputsValid(interfaceID, duration, bytes, profile));
  const blocked = $derived(!model.sessionReady || model.busy || !!model.pending);

  $effect(() => {
    const remaining = captureElevationExpiry(model.session) - Date.now();
    elevated = Number.isFinite(remaining) && remaining > 0;
    if (elevated) {
      const timer = setTimeout(() => { elevated = false; reviewed = false; }, Math.min(remaining, 2_147_483_647));
      return () => clearTimeout(timer);
    }
  });

  async function authorize(event: SubmitEvent) {
    event.preventDefault();
    if (!permission || blocked || !desktop || !valid) return;
    const secret = password;
    password = '';
    await controller.elevate(secret);
  }

  function start(event: SubmitEvent) {
    event.preventDefault();
    if (permission && valid && elevated && reviewed && !blocked) {
      void controller.startCapture(interfaceID, duration, bytes, profile, reviewed, desktop);
      reviewed = false;
    }
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Operations', '运维')}</p>
    <h1>{t('Packet Capture', '抓包')}</h1>
    {#if !resultID}<p>{t('Observe fixed Ethernet headers on one approved Interface.', '在一个已批准的接口上观测固定长度的以太网帧头。')}</p>{/if}
  </div>
  {#if permission}<button onclick={() => controller.refresh()}>{resultID
    ? t('Refresh result', '刷新结果') : t('Refresh approved Interfaces', '刷新已批准接口')}</button>{/if}
</header>

{#if !permission}
  <p class="notice warning" role="status">{t('Current permissions or connection do not allow Packet Capture.', '当前权限或连接状态不允许抓包。')}</p>
{:else if resultID}
  <CaptureResult id={resultID} {model} {expert} {locale} />
{:else if !desktop}
  <p>{t('Use a desktop to review and start a new Packet Capture.', '请使用桌面设备审阅并启动新的抓包作业。')}</p>
{:else}
  <LoadNotice load={model.captureTargets} {locale} />
  {#if policy?.policy_state === 'disabled'}
    <p class="notice warning" role="status">{t('Packet Capture is disabled by management policy.', '管理策略已禁用抓包。')}</p>
  {:else if policy?.policy_state === 'unavailable'}
    <p class="notice warning" role="status">{t('Current capture authority is unavailable.', '当前无法核实抓包授权。')}</p>
  {:else if policy && !policy.targets.length}
    <p class="notice warning" role="status">{t('No currently approved Interfaces are available.', '当前没有可用的已批准接口。')}</p>
  {:else if policy?.policy_state === 'enabled'}
    <section class="panel" aria-labelledby="capture-start-heading">
      <h2 id="capture-start-heading">{t('Capture scope', '抓包范围')}</h2>
      <p>{t(
        `Only the 14-byte Ethernet header is retained from each matching frame. Each Job is limited to ${captureMaxPackets.toLocaleString()} packets.`,
        `每个匹配帧仅保留 14 字节以太网帧头，每个作业最多抓取 ${captureMaxPackets.toLocaleString('zh-CN')} 个数据包。`,
      )}</p>
      <form onsubmit={start}>
        <label for="capture-target">{t('Approved Interface', '已批准接口')}</label>
        <select id="capture-target" bind:value={interfaceID} onchange={() => (reviewed = false)} required>
          <option value="">{t('Select an Interface', '选择接口')}</option>
          {#each policy.targets as target (target.id)}<option value={target.id}>{target.name}</option>{/each}
        </select>
        {#if expert && selected}<p class="mono">{selected.id}</p>{/if}
        <label for="capture-profile">{t('Capture profile', '抓包配置')}</label>
        <select id="capture-profile" bind:value={profile} onchange={() => (reviewed = false)}>
          {#each captureProfiles as option}<option value={option.id}>{t(option.label, option.chinese)}</option>{/each}
        </select>
        <label for="capture-duration">{t('Duration in seconds', '时长（秒）')}</label>
        <input id="capture-duration" type="number" min="1" max="300" step="1" required bind:value={duration} oninput={() => (reviewed = false)} />
        <label for="capture-bytes">{t('Maximum bytes', '最大字节数')}</label>
        <input id="capture-bytes" type="number" min={captureMinBytes} max={captureMaxBytes} step="1" required bind:value={bytes} oninput={() => (reviewed = false)} />
        <label><input type="checkbox" bind:checked={reviewed} /> {t(
          'I reviewed the selected Interface, profile and limits and accept the capture load.',
          '我已审阅所选接口、抓包配置及限制，并接受抓包带来的负载。',
        )}</label>
        <button class="primary" disabled={blocked || !valid || !elevated || !reviewed}>{t('Start Packet Capture', '启动抓包')}</button>
      </form>
      {#if valid && !elevated}
        <form onsubmit={authorize}>
          <label for="capture-password">{t('Confirm your password', '确认密码')}</label>
          <input id="capture-password" type="password" autocomplete="current-password" required bind:value={password} />
          <button disabled={blocked}>{t('Reauthenticate', '重新验证身份')}</button>
        </form>
      {/if}
    </section>
  {/if}
{/if}
{#if permission && has(model.session, 'jobs.read')}
  <p><Link href={resultID ? `/operations/jobs/${resultID}` : '/operations/jobs'}>{resultID
    ? t('Review Job', '查看此作业') : t('Review Jobs', '查看作业')}</Link></p>
{/if}
