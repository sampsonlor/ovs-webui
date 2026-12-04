<script lang="ts">
  import type { HealthChange, ResourceRef } from '../../clients/typescript/public-v1.generated';
  import type { Model } from './model';
  import { navigate, refPath } from './model';
  import AuditPageDownload from './AuditPageDownload.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  let { model, expert, desktop, locale, tick }: {
    model: Model; expert: boolean; desktop: boolean; locale: Locale; tick: number;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const resourceNames: Record<string, string> = {
    candidate: '候选变更', validation: '校验', transaction: '事务', job: '作业',
    event: '事件', audit: '审计', port: '端口', bridge: '网桥', interface: '接口',
    mirror: '镜像会话', qos: 'QoS', statistic: '统计记录', neighbor: '邻居',
    lldp_neighbor: 'LLDP 邻居', fdb_entry: '转发表记录', endpoint: '终端', capability: '能力',
  };
  const collection = $derived(model.path.split('/')[2] === 'audit' ? 'audit' : 'events');
  const englishTitle = $derived(collection === 'audit' ? 'Audit' : 'Events');
  const chineseTitle = $derived(collection === 'audit' ? '审计' : '事件');
  const base = $derived(`/operations/${collection}`);
  const detail = $derived(model.path !== base);
  const query = $derived(new URLSearchParams(model.query));
  const objectID = $derived(query.get('object_id'));
  const resource = $derived(model.resource.value);
  const healthChange = $derived(resource?.operation === 'health.transition' ? resource.health_change as HealthChange | undefined : undefined);
  const records = $derived(Array.isArray(resource?.items) ? resource.items as Record<string, unknown>[] : []);
  const refs = $derived.by(() => {
    const values = Array.isArray(resource?.object_refs) ? resource.object_refs : [];
    return values.filter((ref, index) => ref && typeof ref.kind === 'string' && typeof ref.id === 'string' && refPath(ref) && values.findIndex((other) => other?.kind === ref.kind && other?.id === ref.id) === index) as ResourceRef[];
  });
  function listURL(cursor?: string, limit?: string) {
    const next = new URLSearchParams(model.query);
    next.delete('cursor');
    if (cursor) next.set('cursor', cursor);
    if (limit) next.set('limit', limit);
    return base + (next.size ? `?${next}` : '');
  }
  function recordURL(record: Record<string, unknown>) {
    const path = refPath({kind: collection === 'audit' ? 'audit' : 'event', id: String(record.id ?? '')});
    return path ? path + model.query : null;
  }
  function text(value: unknown) {
    return value === null || value === undefined ? t('Unknown', '未知') : String(value);
  }
</script>

{#snippet timestamp(value: unknown)}
  {@const display = typeof value === 'string' ? formatTime(locale, value) : null}
  {#if typeof value === 'string' && display}
    <time datetime={value}>{display}</time>
  {:else}
    {t('Unknown', '未知')}
  {/if}
{/snippet}

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Operations / Shared evidence', '运维 / 共享证据')}</p>
    <h1>{detail
      ? collection === 'audit' ? t('Audit record', '审计记录') : t('Event record', '事件记录')
      : t(englishTitle, chineseTitle)}</h1>
    <p>{t('Durable records shared by object details and Change Control.', '对象详情和变更控制共享的持久化记录。')}</p>
  </div>
  <button type="button" onclick={() => navigate(listURL())}>{t('Refresh retained records', '刷新保留记录')}</button>
</header>
{#if objectID}
  <section class="panel" aria-label={t('Evidence object scope', '证据对象范围')}>
    <h2>{t('Object scope', '对象范围')}</h2>
    <p class="mono">{objectID}</p>
    <p>{t('Exact management identity. A same-name replacement has separate records.', '记录按管理标识精确关联。同名替换对象有独立记录。')}</p>
    <Link href={base}>{t(`Show all authorized ${englishTitle}`, `查看全部已授权的${chineseTitle}记录`)}</Link>
  </section>
{/if}
{#if detail}
  <p><Link href={base + model.query}
    >{objectID
      ? t(`Back to object-scoped ${englishTitle}`, `返回此对象的${chineseTitle}记录`)
      : t(`Back to ${englishTitle}`, `返回${chineseTitle}列表`)}</Link
  ></p>
{/if}
<LoadNotice load={model.resource} {locale} />
{#if model.resource.error === 'CURSOR_EXPIRED'}
  <p class="notice warning">{t(
    'This page snapshot expired or its permissions or retention changed. Refresh retained records to restart within the same object scope.',
    '分页快照已过期，或权限、保留范围已变更。请刷新保留记录，从同一对象范围的首页重新读取。',
  )}</p>
{/if}
{#if resource}
  {#if Array.isArray(resource.items)}
    {#if collection === 'audit' && !detail}
      <AuditPageDownload {model} {desktop} {locale} {tick} />
    {/if}
    <p class="notice">{t(
      'Only authorized retained records are shown. Older MTU records may lack Interface associations. An empty result does not prove that no change occurred.',
      '仅显示已授权的保留记录。较早的 MTU 记录可能缺少接口关联。结果为空时，仍可能发生过变更。',
    )}</p>
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Shared evidence tables must be keyboard scrollable.) -->
    <div class="table-scroll" tabindex="0" role="region" aria-label={t('Shared evidence records', '共享证据记录')}>
      <table>
        <thead><tr>
          <th scope="col">{t('Operation', '操作')}</th>
          <th scope="col">{t('Result / reason', '结果 / 原因')}</th>
          <th scope="col">{t('Origin / time', '来源 / 时间')}</th>
          {#if expert}<th scope="col">{t('Correlation', '关联标识')}</th>{/if}
        </tr></thead>
        <tbody>
          {#each records as record}
            {@const href = recordURL(record)}
            <tr>
              <th scope="row">{#if href}<Link {href}>{text(record.operation)}</Link>{:else}{text(record.operation)}{/if}</th>
              <td><Status value={text(record.result)} /><small>{text(record.reason_code)}</small></td>
              <td>{text(record.origin)}<small>{@render timestamp(record.occurred_at)}</small></td>
              {#if expert}<td class="mono">{text(record.correlation_id)}</td>{/if}
            </tr>
          {:else}
            <tr><td colspan={expert ? 4 : 3}>{t('No authorized retained records in this scope.', '此范围内暂无可查看的保留记录。')}</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
    <nav class="actions" aria-label={t('Evidence pages', '证据分页')}>
      <div>
        <label for="evidence-limit">{t('Records per page', '每页记录数')}</label>
        <select id="evidence-limit" value={query.get('limit') ?? '100'} onchange={(event) => navigate(listURL(undefined, event.currentTarget.value))}>
          <option value="2">2</option><option value="25">25</option><option value="100">100</option>
        </select>
      </div>
      <button type="button" onclick={() => navigate(listURL())}>{t('First page', '首页')}</button>
      <button type="button" disabled={typeof resource.next_cursor !== 'string'}
        onclick={() => navigate(listURL(String(resource.next_cursor)))}>{t('Next page', '下一页')}</button>
      <span>{resource.next_cursor
        ? t('More retained records in this snapshot.', '当前快照还有其他保留记录。')
        : t('End of this retained snapshot.', '已到当前保留快照末尾。')}</span>
    </nav>
    {#if expert}<details>
      <summary>{t('Coverage and retention', '覆盖与保留范围')}</summary>
      <pre>{JSON.stringify({coverage: resource.coverage, retention: resource.retention, snapshot_id: resource.snapshot_id}, null, 2)}</pre>
    </details>{/if}
  {:else if objectID && !(Array.isArray(resource.object_refs) && resource.object_refs.some((ref) => ref?.id === objectID))}
    <p class="notice warning">{t(
      'This record does not contain the selected object identity. Return to the scoped list to review its retained records.',
      '这条记录不包含所选对象的标识。请返回此对象的列表查看保留记录。',
    )}</p>
  {:else}
    {#if healthChange}
      <section class="panel" aria-label={t('Health transition details', '健康状态变更详情')}>
        <h2>{t('Health transition', '健康状态变更')}</h2>
        <dl>
          <dt>{t('Component', '组件')}</dt><dd>{healthChange.component}</dd>
          <dt>{t('Previous state', '先前状态')}</dt><dd><Status value={healthChange.previous} /></dd>
          <dt>{t('Current state', '当前状态')}</dt><dd><Status value={healthChange.current} /></dd>
          <dt>{t('Observed changes', '观测到的变更次数')}</dt><dd>{healthChange.transitions}</dd>
        </dl>
      </section>
    {/if}
    <section class="panel">
      <h2>{text(resource.operation)}</h2>
      <dl>
        <dt>{t('Result', '结果')}</dt><dd><Status value={text(resource.result)} /></dd>
        <dt>{t('Reason', '原因')}</dt><dd>{text(resource.reason_code)}</dd>
        <dt>{t('Origin', '来源')}</dt><dd>{text(resource.origin)}</dd>
        <dt>{t('Actor attribution', '操作者归属')}</dt><dd>{text(resource.actor_state)}</dd>
        <dt>{t('Recorded at', '记录时间')}</dt><dd>{@render timestamp(resource.occurred_at)}</dd>
        <dt>{t('Correlation', '关联标识')}</dt><dd class="mono">{text(resource.correlation_id)}</dd>
      </dl>
      <h3>{t('Linked resources', '关联资源')}</h3>
      {#each refs as ref}
        {@const chineseName = Object.hasOwn(resourceNames, ref.kind) ? resourceNames[ref.kind] : ref.kind}
        <p><Link href={refPath(ref)!}
          >{t(`Open ${ref.kind}`, `打开${chineseName}`)} · {ref.id.slice(0, 8)}</Link
        ></p>
      {:else}
        <p>{t('No linked identity was recorded.', '未记录关联对象标识。')}</p>
      {/each}
      <p class="muted">{t(
        'A lifecycle record preserves its own result. Follow the transaction for current commit, Applied, confirmation and recovery state.',
        '生命周期记录保留当时的结果。请打开关联事务查看当前的提交、应用、确认和恢复状态。',
      )}</p>
      {#if expert}<details>
        <summary>{t('Authorized evidence record', '已授权的证据记录')}</summary>
        <pre>{JSON.stringify(resource, null, 2)}</pre>
      </details>{/if}
    </section>
  {/if}
{/if}
