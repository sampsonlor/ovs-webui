<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { CapturePart } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { controller, errorText, refPath, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import { has } from './policy';
  import { saveVerifiedArtifact } from './artifact-download';
  import { terminalDiagnosticJob } from './diagnostics';
  import {
    canCancelCapture, capturePath, capturePermission, captureProfiles, captureResultID,
    captureRoute, readVerifiedCapture,
  } from './packet-capture';

  let { id, model, expert, job, locale }: {
    id: string; model: Model; expert: boolean; job?: Record<string, unknown>; locale: Locale;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const numbers = $derived(new Intl.NumberFormat(locale));
  let expired = $state(false);
  let downloading = $state(false);
  let feedback = $state<{ state: 'downloaded' } | { state: 'stopped'; error: string } | null>(null);
  let mounted = true;
  onDestroy(() => (mounted = false));
  const permitted = $derived(model.sessionReady && capturePermission(model.session) && has(model.session, 'artifacts.read'));
  const artifact = $derived(permitted && model.captureArtifact.status === 'ready' && model.captureArtifact.value?.id === id ? model.captureArtifact.value : null);
  const expiry = $derived(artifact ? Date.parse(artifact.expires_at) : 0);

  $effect(() => {
    const remaining = expiry - Date.now();
    expired = !Number.isFinite(remaining) || remaining <= 0;
    if (!expired) {
      const timer = setTimeout(() => (expired = true), Math.min(remaining, 2_147_483_647));
      return () => clearTimeout(timer);
    }
  });

  async function download() {
    const started = artifact;
    const session = model.session;
    const jobID = id;
    if (!started || !session || expired || downloading || !permitted) return;
    const active = () => {
      const current = controller.state;
      const currentArtifact = current.captureArtifact.status === 'ready' ? current.captureArtifact.value : null;
      const relatedRoute = current.path === `/operations/jobs/${jobID}` ||
        (current.path === captureRoute && captureResultID(current.query) === jobID);
      return mounted && relatedRoute && current.sessionReady && current.session?.principal_id === session.principal_id &&
        current.session.csrf_token === session.csrf_token && current.session.request_epochs.management === session.request_epochs.management &&
        capturePermission(current.session) && has(current.session, 'artifacts.read') && currentArtifact?.id === jobID &&
        currentArtifact.sha256 === started.sha256 && currentArtifact.expires_at === started.expires_at;
    };
    downloading = true;
    feedback = null;
    try {
      const bytes = await readVerifiedCapture(jobID, started, (part) =>
        controller.api.read<CapturePart>(`${capturePath}/${jobID}/parts?part=${part}`), active);
      if (!active() || Date.now() >= Date.parse(started.expires_at)) return;
      saveVerifiedArtifact(bytes, `ovs-webui-capture-${jobID}.pcap`, 'application/vnd.tcpdump.pcap');
      feedback = { state: 'downloaded' };
    } catch (error) {
      if (active()) feedback = { state: 'stopped', error: errorText(error) };
      void controller.refresh();
    } finally {
      downloading = false;
    }
  }
</script>

{#snippet timestamp(value: string)}
  {@const display = formatTime(locale, value)}
  {#if display}<time datetime={value}>{display}</time>{:else}{t('Unknown', '未知')}{/if}
{/snippet}

<section class="panel" aria-labelledby="capture-result-heading">
  <h2 id="capture-result-heading">{t('Packet Capture result', '抓包结果')}</h2>
  {#if job && !terminalDiagnosticJob(job.state)}
    <p role="status"><Status value={String(job.state)} /> {t('The Job has not published a capture file yet.', '作业尚未发布抓包文件。')}</p>
    {#if model.sessionReady && canCancelCapture(job, model.session)}
      <button disabled={model.busy || !!model.pending} onclick={() => controller.cancelCapture(id)}>{t('Cancel capture', '取消抓包')}</button>
    {/if}
  {:else if !permitted}
    <p class="notice warning" role="status">{t('Current permissions do not allow capture downloads.', '当前权限不允许下载抓包文件。')}</p>
  {:else if artifact}
    {@const target = has(model.session, 'inventory.read') ? refPath(artifact.target_ref) : null}
    {@const profile = captureProfiles.find(({ id }) => id === artifact.profile)}
    {@const byteSize = numbers.format(artifact.bytes)}
    <dl>
      <dt>{t('Capture result', '抓包结果')}</dt><dd><Status value={artifact.state} /></dd>
      <dt>{t('Interface', '接口')}</dt><dd>{#if target}<Link href={target}>{t('Review Interface', '查看接口')}</Link>{:else}{t('Approved capture target', '已批准的抓包目标')}{/if}{#if expert}<small class="mono">{artifact.target_ref.id}</small>{/if}</dd>
      <dt>{t('Profile', '抓包配置')}</dt><dd>{profile ? t(profile.label, profile.chinese) : artifact.profile}</dd>
      <dt>{t('Captured packets', '已抓取数据包数')}</dt><dd>{numbers.format(artifact.packets)}</dd>
      <dt>{t('File size', '文件大小')}</dt><dd>{t(`${byteSize} bytes`, `${byteSize} 字节`)}</dd>
      <dt>{t('Started', '开始时间')}</dt><dd>{@render timestamp(artifact.started_at)}</dd>
      <dt>{t('Ended', '结束时间')}</dt><dd>{@render timestamp(artifact.ended_at)}</dd>
      <dt>{t('Expires', '过期时间')}</dt><dd>{@render timestamp(artifact.expires_at)}</dd>
      {#if expert}
        <dt>SHA-256</dt><dd class="mono">{artifact.sha256}</dd>
        {#if artifact.reason_code}<dt>{t('Reason code', '原因代码')}</dt><dd class="mono">{artifact.reason_code}</dd>{/if}
      {/if}
    </dl>
    {#if artifact.state === 'no-data'}<p>{t('No matching packets were observed.', '未观测到匹配的数据包。')}</p>{/if}
    {#if artifact.state === 'truncated'}<p>{t('The capture reached its packet or byte limit.', '抓包已达到数据包数或字节数上限。')}</p>{/if}
    {#if artifact.state === 'partial'}<p>{t('The capture ended before all requested observation time elapsed.', '抓包在所请求的观测时限结束前停止。')}</p>{/if}
    {#if expired}<p class="notice warning" role="status">{t('This capture file has expired.', '此抓包文件已过期。')}</p>{/if}
    <button class="primary" disabled={expired || downloading} onclick={download}>{downloading
      ? t('Verifying capture…', '正在校验抓包文件…') : t('Download verified PCAP', '下载已校验的 PCAP')}</button>
    {#if feedback}
      <p role="status">{feedback.state === 'downloaded'
        ? t('Capture verified. Download requested.', '抓包文件已校验，已请求下载。')
        : t(`Download stopped. ${feedback.error}`, `下载已停止。${feedback.error}`)}</p>
    {/if}
  {:else if job?.state === 'cancelled'}
    <p role="status">{t('The capture was cancelled. No capture file is available.', '抓包已取消，没有可用的抓包文件。')}</p>
  {:else if model.captureArtifact.error === 'CAPTURE_ARTIFACT_UNAVAILABLE' || model.captureArtifact.error === 'CAPTURE_INTERFACE_NOT_AUTHORIZED'}
    <p class="notice warning" role="status">{t('The capture file is unavailable or expired.', '抓包文件不可用或已过期。')}{job
      ? '' : t(' The Job may still be running.', '作业可能仍在运行。')}</p>
  {:else}<LoadNotice load={model.captureArtifact} {locale} />{/if}
  <p><Link href={captureRoute}>{t('Back to Packet Capture', '返回抓包')}</Link></p>
</section>
