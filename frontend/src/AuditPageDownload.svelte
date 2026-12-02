<script lang="ts">
  import { saveVerifiedArtifact } from './artifact-download';
  import { auditPageReview } from './audit-page-download';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';

  let { model, locale, tick, desktop }: { model: Model; locale: Locale; tick: number; desktop: boolean } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const page = $derived(desktop ? auditPageReview(model.resource, model.session, model.sessionReady, model.path, model.query, tick) : null);
  let reviewed = $state<string | null>(null);
  $effect(() => { if (reviewed && reviewed !== page?.reviewKey) reviewed = null; });

  function download() {
    const active = controller.state;
    const latest = desktop && auditPageReview(active.resource, active.session, active.sessionReady, active.path, active.query, performance.now());
    if (!latest || latest.reviewKey !== reviewed) return;
    const bytes = new TextEncoder().encode(JSON.stringify(latest.document, null, 2) + '\n');
    if (bytes.byteLength > 64 * 1024) return;
    saveVerifiedArtifact(bytes, `ovs-webui-audit-page-${latest.document.snapshot_id}.json`, 'application/json');
    reviewed = null;
  }
</script>

{#if page}
  {@const { scope, has_next_page, records, retention } = page.document}
  {@const reviewKey = page.reviewKey}
  <section class="panel" aria-labelledby="audit-download-heading">
    <h2 id="audit-download-heading">{t('Download current Audit page', '下载当前审计页')}</h2>
    <p>{t('The JSON file contains only the records on this authorized page and its retention scope.',
      'JSON 仅包含当前授权页内的记录及其保留范围。')}</p>
    <dl class="export-scope">
      <dt>{t('Page position', '分页位置')}</dt>
      <dd>{scope.position === 'first-page' ? t('First retained page', '保留记录首页') : t('Continuation page', '后续分页')}</dd>
      <dt>{t('Records on this page', '本页记录')}</dt><dd>{new Intl.NumberFormat(locale).format(records.length)}</dd>
      <dt>{t('Retention window', '保留窗口')}</dt>
      <dd>{t(`${retention.days} days`, `${retention.days} 天`)}</dd>
      {#if scope.object_id}<dt>{t('Object filter', '对象筛选')}</dt><dd><code>{scope.object_id}</code></dd>{/if}
      {#if scope.job_id}<dt>{t('Job filter', '作业筛选')}</dt><dd><code>{scope.job_id}</code></dd>{/if}
      {#if scope.correlation_id}<dt>{t('Correlation filter', '关联筛选')}</dt><dd><code>{scope.correlation_id}</code></dd>{/if}
      {#if scope.origin}<dt>{t('Origin filter', '来源筛选')}</dt><dd>{scope.origin}</dd>{/if}
      {#if scope.operation_filter_applied}<dt>{t('Operation filter', '操作筛选')}</dt><dd>{t('Applied', '已应用')}</dd>{/if}
    </dl>
    <p>{has_next_page
      ? t('More authorized retained records are available on another page.', '后续分页还有其他已授权的保留记录。')
      : t('This page is the last page in its retained snapshot.', '这是当前保留快照的最后一页。')}</p>
    <div class="actions">
      <label>
        <input type="checkbox" checked={reviewed === reviewKey}
          onchange={(event) => (reviewed = event.currentTarget.checked ? reviewKey : null)} />
        {t('I have reviewed this page and its filters.', '我已核对本页及其筛选范围。')}
      </label>
      <button type="button" disabled={reviewed !== reviewKey} onclick={download}>{t('Download current page JSON', '下载当前页 JSON')}</button>
    </div>
  </section>
{/if}

<style>
  .export-scope dd { overflow-wrap: anywhere; }
</style>
