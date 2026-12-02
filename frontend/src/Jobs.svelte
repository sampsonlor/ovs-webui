<script lang="ts">
  import Link from './Link.svelte';
  import Status from './Status.svelte';
  import { navigate, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import { canReadJobs, jobListEvidence, jobListLocation, jobListURL, jobsRoute, validJobFilter, type JobListEvidence } from './jobs-page';

  let { model, locale, tick }: { model: Model; locale: Locale; tick: number } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const routeQuery = $derived(model.query);
  const location = $derived(jobListLocation(routeQuery));
  const allowed = $derived(model.sessionReady && canReadJobs(model.session));
  const evidence = $derived(jobListEvidence(model.resource, model.session, model.sessionReady, location, tick));
  let filter = $state('');
  let limit = $state('100');
  let invalidFilter = $state(false);
  $effect(() => {
    filter = location?.filter ?? '';
    limit = String(location?.limit ?? 100);
    invalidFilter = false;
  });

  const statuses: Record<Exclude<JobListEvidence['state'], 'ready'>, [string, string]> = {
    loading: ['Loading Jobs…', '正在读取作业…'],
    denied: ['Current permissions do not allow these Job records.', '当前权限无权查看作业记录。'],
    invalid: ['This Jobs link has invalid or duplicate page parameters.', '作业链接含无效或重复的分页参数。'],
    expired: ['This Jobs snapshot expired or its authority or records changed. Return to the first page with the same filters.', '作业快照已过期，或授权与记录已变更。请保留原筛选返回首页。'],
    stale: ['The last Jobs page is stale. Read a fresh page before continuing.', '上次作业分页的证据已过期，请重新读取后继续。'],
    unavailable: ['Current Job evidence is unavailable.', '当前作业证据暂不可用。'],
  };

  function applyFilters(event: SubmitEvent) {
    event.preventDefault();
    if (!allowed || !location) return;
    invalidFilter = !validJobFilter(filter);
    if (!invalidFilter) navigate(jobListURL({
      ...location, filter: filter || null, limit: Number(limit),
    }, null));
  }
</script>

<header class="page-heading">
  <div><h1>{t('Jobs', '作业')}</h1>
    <p>{t('Review your authorized retained Jobs and open the original Job for its current result.', '查看当前授权范围内保留的作业，打开原作业核对最新结果。')}</p></div>
</header>

{#if allowed && location}
  <section class="panel" aria-labelledby="job-scope-heading">
    <h2 id="job-scope-heading">{t('Job scope', '作业范围')}</h2>
    <form class="actions" onsubmit={applyFilters}>
      <label for="job-filter">{t('Operation filter', '按操作筛选')}
        <input id="job-filter" type="search" bind:value={filter} maxlength="1024" />
      </label>
      <label for="job-limit">{t('Jobs per page', '每页作业数')}
        <select id="job-limit" bind:value={limit}>
          {#if location.limit && ![25, 50, 100].includes(location.limit)}<option value={String(location.limit)}>{location.limit}</option>{/if}
          <option value="25">25</option><option value="50">50</option><option value="100">100</option>
        </select>
      </label>
      <button type="submit">{t('Apply filters', '应用筛选')}</button>
    </form>
    {#if invalidFilter}<p class="notice" role="alert">{t('The operation filter exceeds 1,024 bytes.', '操作筛选内容超过 1,024 字节。')}</p>{/if}
    {#if location.object_id || location.job_id || location.correlation_id || location.origin}
      <dl class="job-scope">
        {#if location.object_id}<dt>{t('Object identity', '对象标识')}</dt><dd><code>{location.object_id}</code></dd>{/if}
        {#if location.job_id}<dt>{t('Job identity', '作业标识')}</dt><dd><code>{location.job_id}</code></dd>{/if}
        {#if location.correlation_id}<dt>{t('Correlation', '关联标识')}</dt><dd><code>{location.correlation_id}</code></dd>{/if}
        {#if location.origin}<dt>{t('Origin', '来源')}</dt><dd>{location.origin}</dd>{/if}
      </dl>
    {/if}
  </section>
{/if}

<section class="panel" aria-labelledby="job-results-heading">
  <h2 id="job-results-heading">{t('Retained Job records', '保留的作业记录')}</h2>
  {#if evidence.state !== 'ready'}
    <p class="notice" role="status">{t(...statuses[evidence.state])}</p>
    {#if allowed && location && (evidence.state === 'expired' || evidence.state === 'stale' || evidence.state === 'unavailable')}
      <Link href={jobListURL(location, null)}>{location.cursor ? t('First page', '首页') : t('Refresh this scope', '刷新当前范围')}</Link>
    {/if}
  {:else if location}
    {@const page = evidence.page}
    {#if page.rows.length}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the Jobs table.) -->
      <div class="table-scroll" role="region" aria-label={t('Jobs table', '作业表格')} tabindex="0">
        <table>
          <thead><tr><th scope="col">{t('Operation', '操作')}</th><th scope="col">{t('Job state', '作业状态')}</th><th scope="col">{t('Updated at', '更新时间')}</th></tr></thead>
          <tbody>{#each page.rows as row (row.id)}
            <tr>
              <th scope="row"><Link href={`${jobsRoute}/${row.id}`}>{row.operation}</Link></th>
              <td><Status value={row.state} />{#if row.reason}<small>{row.reason}</small>{/if}</td>
              <td><time datetime={row.updatedAt}>{formatTime(locale, row.updatedAt) ?? t('Unknown', '未知')}</time></td>
            </tr>
          {/each}</tbody>
        </table>
      </div>
    {:else}
      <p role="status">{t('No authorized retained Jobs on this page.', '本页没有可查看的保留作业。')}</p>
    {/if}
    <nav class="actions" aria-label={t('Job pages', '作业分页')}>
      {#if location.cursor}<Link href={jobListURL(location, null)}>{t('First page', '首页')}</Link>{/if}
      {#if page.next}<Link href={jobListURL(location, page.next)}>{t('Next page', '下一页')}</Link>{/if}
      <span>{page.truncated
        ? t('More authorized retained Jobs are available in this snapshot.', '当前快照还有其他可查看的保留作业。')
        : t('End of this retained snapshot.', '已到当前保留快照末尾。')}</span>
    </nav>
  {/if}
</section>

<style>
  .job-scope dd { overflow-wrap: anywhere; }
</style>
