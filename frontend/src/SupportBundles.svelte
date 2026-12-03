<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { SupportBundlePart, SupportBundleSection } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { controller, errorText, type Model } from './model';
  import { has } from './policy';
  import { saveVerifiedArtifact } from './artifact-download';
  import { formatTime, label, type Locale } from './preferences';
  import {
    authorizedSupportScopes, readVerifiedBundle, supportBundleExpiry, supportBundleID,
    supportBundlePath, supportBundleRoute, supportScopes, type SupportKind,
  } from './support-bundles';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let selected = $state<SupportKind[]>([]);
  let expired = $state(false);
  let downloading = $state(false);
  let downloadResult = $state<{ state: 'verified' } | { state: 'stopped'; error: string } | null>(null);
  let mounted = true;
  onDestroy(() => (mounted = false));
  const id = $derived(supportBundleID(model.query));
  const mayCreate = $derived(model.sessionReady && has(model.session, 'support_bundle.create'));
  const mayDownload = $derived(mayCreate && has(model.session, 'artifacts.read'));
  const metadata = $derived(model.supportBundle.status === 'ready' && mayDownload ? model.supportBundle.value : null);
  const expiry = $derived(metadata ? supportBundleExpiry(metadata) : 0);
  const validSelection = $derived(authorizedSupportScopes(selected, model.session));
  const sectionLabels: Record<SupportBundleSection['state'], readonly [string, string]> = {
    included: ['Included', '已纳入'], partial: ['Partial', '部分可用'], truncated: ['Truncated', '已截断'],
    'no-data': ['No data', '无数据'], unavailable: ['Unavailable', '不可用'],
  };

  $effect(() => {
    const remaining = expiry - Date.now();
    expired = !Number.isFinite(remaining) || remaining <= 0;
    if (!expired) {
      const timer = setTimeout(() => (expired = true), Math.min(remaining, 2_147_483_647));
      return () => clearTimeout(timer);
    }
  });
  $effect(() => {
    const allowed = selected.filter((kind) => authorizedSupportScopes([kind], model.session));
    if (allowed.length !== selected.length) selected = allowed;
  });

  function create(event: SubmitEvent) {
    event.preventDefault();
    if (mayCreate && validSelection) void controller.createSupportBundle(selected);
  }

  async function download() {
    const started = metadata;
    const session = model.session;
    const job = id;
    if (!started || !session || !job || expired || downloading || !mayDownload) return;
    const active = () => {
      const current = controller.state;
      const available = current.supportBundle.status === 'ready' ? current.supportBundle.value : null;
      return mounted && current.sessionReady && current.path === supportBundleRoute && supportBundleID(current.query) === job &&
        current.session?.principal_id === session.principal_id && current.session.csrf_token === session.csrf_token &&
        current.session.request_epochs.management === session.request_epochs.management && has(current.session, 'support_bundle.create') &&
        has(current.session, 'artifacts.read') && available?.id === job && available.sha256 === started.sha256 &&
        available.manifest.expires_at === started.manifest.expires_at &&
        authorizedSupportScopes(started.manifest.sections.map((section) => section.kind), current.session);
    };
    downloading = true;
    downloadResult = null;
    try {
      const bytes = await readVerifiedBundle(job, started, (part) =>
        controller.api.read<SupportBundlePart>(`${supportBundlePath}/${job}/parts?part=${part}`), active);
      if (!active() || Date.now() >= supportBundleExpiry(started)) return;
      saveVerifiedArtifact(bytes, `ovs-webui-support-${job}.zip`, 'application/zip');
      downloadResult = { state: 'verified' };
    } catch (error) {
      if (active()) downloadResult = { state: 'stopped', error: errorText(error) };
      void controller.refresh();
    } finally {
      downloading = false;
    }
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Operations', '运维')}</p>
    <h1>{t('Support Bundle', '支持包')}</h1>
    <p>{id
      ? t('Review the selected sections and download the expiring archive.', '审阅所选内容并在到期前下载归档。')
      : t('Choose the observations to include in a redacted support archive.', '选择要纳入脱敏支持包的观测数据。')}</p>
  </div>
  {#if id && mayDownload}<button onclick={() => controller.refresh()}>{t('Refresh manifest', '刷新清单')}</button>{/if}
</header>

{#if !mayCreate}
  <p class="notice warning" role="status">{t('Current permissions or connection do not allow access to Support Bundles.', '当前权限或连接状态不允许访问支持包。')}</p>
{:else if !id}
  <section class="panel" aria-labelledby="support-scope-heading">
    <h2 id="support-scope-heading">{t('Bundle scope', '支持包范围')}</h2>
    <p>{t('Redaction is always on. The archive excludes credentials, raw configuration, packet data, and unrestricted logs.', '归档始终进行脱敏，排除凭据、原始配置、报文数据和未筛选的日志。')}</p>
    <form onsubmit={create}>
      <fieldset>
        <legend>{t('Include observations', '观测数据')}</legend>
        {#each supportScopes as scope (scope.kind)}
          {@const allowed = has(model.session, scope.permission)}
          <div>
            <label><input type="checkbox" bind:group={selected} value={scope.kind} disabled={!allowed} /> {t(scope.label, scope.labelZh)}</label>
            <small>{allowed ? t(scope.detail, scope.detailZh) : t('Permission required', '需要权限')}</small>
          </div>
        {/each}
      </fieldset>
      <button class="primary" disabled={!validSelection || model.busy || !!model.pending}>{t('Create Support Bundle', '创建支持包')}</button>
    </form>
  </section>
{:else}
  <nav class="actions" aria-label={t('Support evidence', '支持包证据')}>
    <Link href={supportBundleRoute}>{t('New Support Bundle', '新建支持包')}</Link>
    {#if has(model.session, 'jobs.read')}<Link href={`/operations/jobs/${id}`}>{t('Review Job', '审阅作业')}</Link>{/if}
  </nav>
  {#if !mayDownload}
    <p class="notice warning" role="status">{t('Artifact read permission is required to download this bundle.', '下载此支持包需要归档读取权限。')}</p>
  {:else if metadata}
    <section class="panel" aria-labelledby="support-manifest-heading">
      <h2 id="support-manifest-heading">{t('Bundle manifest', '支持包清单')}</h2>
      <dl>
        <dt>{t('Created', '创建时间')}</dt><dd><time datetime={metadata.manifest.created_at}>{formatTime(locale, metadata.manifest.created_at) ?? metadata.manifest.created_at}</time></dd>
        <dt>{t('Expires', '到期时间')}</dt><dd><time datetime={metadata.manifest.expires_at}>{formatTime(locale, metadata.manifest.expires_at) ?? metadata.manifest.expires_at}</time></dd>
        <dt>{t('Archive size', '归档大小')}</dt><dd>{metadata.bytes.toLocaleString(locale)} {t('bytes', '字节')}</dd>
        {#if expert}<dt>SHA-256</dt><dd class="mono">{metadata.sha256}</dd>{/if}
      </dl>
      <ul>
        {#each metadata.manifest.sections as section (section.kind)}
          {@const scope = supportScopes.find((item) => item.kind === section.kind)}
          {@const state = Object.hasOwn(sectionLabels, section.state) ? sectionLabels[section.state] : undefined}
          <li>{scope ? t(scope.label, scope.labelZh) : section.kind} <Status value={section.state} text={state ? t(...state) : section.state} />{#if expert && section.reason}<small>{section.reason}</small>{/if}</li>
        {/each}
      </ul>
      {#if expert}
        <details>
          <summary>{t('Redaction policy', '脱敏策略')}</summary>
          <p>{metadata.manifest.redaction.policy}</p>
          <ul>{#each metadata.manifest.redaction.omitted as omitted}<li>{omitted}</li>{/each}</ul>
        </details>
      {/if}
      {#if expired}<p class="notice warning" role="status">{t('This archive has expired.', '此归档已过期。')}</p>{/if}
      <button class="primary" disabled={expired || downloading} onclick={download}>{downloading ? t('Verifying archive…', '正在验证归档…') : t('Download verified ZIP', '下载已验证的 ZIP')}</button>
      {#if downloadResult}
        <p role="status">{downloadResult.state === 'verified'
          ? t('Archive verified. Download requested.', '归档已验证，已请求下载。')
          : `${t('Download stopped.', '下载已停止。')} ${downloadResult.error}`}</p>
      {/if}
    </section>
  {:else if model.supportBundle.error === 'SUPPORT_BUNDLE_UNAVAILABLE'}
    <p class="notice warning" role="status">{t('The archive is unavailable or expired.', '归档不可用或已过期。')}</p>
  {:else}<LoadNotice load={model.supportBundle} {locale} />{/if}
{/if}
