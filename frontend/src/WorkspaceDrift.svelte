<script lang="ts">
  import Diff from './Diff.svelte';
  import Link from './Link.svelte';
  import AccessVLANProfiles from './AccessVLANProfiles.svelte';
  import type { Model } from './model';
  import { label, type Locale } from './preferences';
  import { workspaceDrift, type WorkspaceDrift } from './workspace-drift';

  let { model, expert, tick, locale, desktop }: {
    model: Model; expert: boolean; tick: number; locale: Locale; desktop: boolean;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const evidence = $derived(workspaceDrift(model.workspace, model.session, model.sessionReady, tick));
  const review = $derived('review' in evidence ? evidence.review : null);
  const summaries: Record<WorkspaceDrift['state'], [string, string]> = {
    loading: ['Loading Candidate evidence…', '正在读取候选配置证据…'],
    withheld: ['Candidate evidence is withheld for this session.', '当前会话无权查看候选配置证据。'],
    unavailable: ['Candidate evidence is unavailable.', '候选配置证据暂不可用。'],
    empty: ['No staged changes to compare.', '没有已暂存的变更可供比较。'],

    stale: ['Candidate evidence is stale. Wait for a fresh workspace read.', '候选配置证据已过期，请等待工作区重新读取。'],
    truncated: ['The comparison exceeded the review limit. The conflict status is incomplete.', '比较超出审查上限，冲突状态不完整。'],
    unknown: ['The workspace did not supply a complete comparison.', '工作区未提供完整的比较证据。'],
    clear: ['No conflicts in this Candidate snapshot.', '此候选配置快照未发现冲突。'],
    conflict: ['Configuration conflicts were detected.', '已发现配置冲突。'],
    'reconciliation-required': ['Candidate reconciliation required.', '候选配置需要重新核对。'],
  };
</script>

<h1>{t('Drift & Conflicts', '漂移与冲突')}</h1>
<p>{t('Compare your staged Candidate with the current switch configuration using the workspace snapshot.',
  '根据工作区快照，将已暂存的候选配置与当前交换机配置进行比较。')}</p>

<section class="panel" aria-labelledby="candidate-conflicts-heading">
  <h2 id="candidate-conflicts-heading">{t('Candidate conflicts', '候选配置冲突')}</h2>
  <p class="notice" role="status">{t(...summaries[evidence.state])}</p>
  {#if review}
    <dl class="kv evidence">
      <dt>{t('Conflict snapshot', '冲突快照')}</dt><dd><code>{review.snapshot}</code></dd>
      {#if expert}
        <dt>{t('Candidate ID', '候选配置 ID')}</dt><dd><code>{review.id}</code></dd>
        <dt>{t('Candidate revision', '候选配置修订版本')}</dt><dd><code>{review.revision}</code></dd>
        <dt>{t('Current OVS generation', '当前 OVS 实例代次')}</dt><dd><code>{review.generation}</code></dd>
        <dt>{t('Current configuration revision', '当前配置修订版本')}</dt><dd><code>{review.currentRevision}</code></dd>
      {/if}
    </dl>
    {#if review.checks.length > 0}
      <h3>{t('Comparison checks', '比较检查项')}</h3>
      <ul aria-label={t('Comparison checks', '比较检查项')}>
        {#each review.checks as check}
          <li><code>{check.code}</code></li>
        {/each}
      </ul>
    {/if}
    {#if review.fields.length > 0}
      <p>{t('Only an explicit absence value confirms that an object is missing.',
        '只有明确的不存在状态才能证实对象缺失。')}</p>
      <Diff fields={review.fields} {expert} {locale} />
    {:else if evidence.state !== 'clear'}
      <p>{t('No field-level conflict evidence is available for this comparison.', '此次比较未提供字段级冲突证据。')}</p>
    {/if}
    <p><Link href="/changes/workspace/diff">{t('Open configuration diff', '打开配置差异')}</Link></p>
  {/if}
</section>

<AccessVLANProfiles {model} {expert} {desktop} {locale} />

<section class="panel" aria-labelledby="profile-drift-heading">
  <h2 id="profile-drift-heading">{t('Profile drift', '配置模板漂移')}</h2>
  <p>{t('Independent Profile drift evidence is unavailable on this service.', '当前服务未提供独立的配置模板漂移证据。')}</p>
</section>

<style>
  .evidence dd,
  li {
    overflow-wrap: anywhere;
  }
  .panel + .panel {
    margin-top: 1rem;
  }
</style>
