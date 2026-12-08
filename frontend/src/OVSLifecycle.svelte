<script lang="ts">
  import type { OVSLifecycleEvidence, OVSLifecycleRollbackAxis } from '../../clients/typescript/public-v1.generated';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import type { Load } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import {
    lifecycleCheckLabels,
    lifecyclePreflightLabels,
    lifecyclePackagePlanReason,
    lifecycleProofLabel,
    lifecycleReason,
    ovsLifecycleView,
  } from './ovs-lifecycle';

  let { load, expert, locale, refresh }: {
    load: Load<OVSLifecycleEvidence>;
    expert: boolean;
    locale: Locale;
    refresh: () => void;
  } = $props();

  const t = (en: string, zh: string) => label(locale, en, zh);
  const evidence = $derived(load.status === 'ready' && load.value ? ovsLifecycleView(load.value, locale) : null);
  const review = $derived(load.status === 'ready' ? load.value?.preflight : undefined);
  const bindingReason = $derived(lifecycleReason(evidence?.binding.reason, locale));
  const reviewReason = $derived(lifecycleReason(review?.reason, locale));
  const unknown = $derived(t('Unknown', '未知'));
  const gradeLabels: Record<OVSLifecycleRollbackAxis['effective'], readonly [string, string]> = {
    supported: ['supported', '支持'], partial: ['partial', '部分支持'],
    unsupported: ['unsupported', '不支持'], unknown: ['unknown', '未知'],
  };
  const grade = (state: OVSLifecycleRollbackAxis['effective']) =>
    Object.hasOwn(gradeLabels, state) ? t(...gradeLabels[state]) : unknown;
  type Daemon = ReturnType<typeof ovsLifecycleView>['database'];
</script>

{#snippet observed(value: string | undefined)}
  {#if value}<time datetime={value}>{formatTime(locale, value) ?? value}</time>{:else}{unknown}{/if}
{/snippet}

{#snippet daemon(name: string, item: Daemon)}
  {@const explanation = lifecycleReason(item.reason, locale)}
  <h3>{name}</h3>
  <dl>
    <dt>{t('Running process identity', '运行进程身份')}</dt><dd><Status value={item.identity} text={lifecycleProofLabel(item.identity, locale)} /></dd>
    <dt>{t('Running version', '运行版本')}</dt>
    <dd>{#if item.version}{item.version}{:else}<Status value={item.versionState} text={lifecycleProofLabel(item.versionState, locale)} />{/if}</dd>
    {#if expert}
      <dt>{t('Observed at', '观测时间')}</dt><dd>{@render observed(item.observedAt)}</dd>
      {#if item.reason}<dt>{t('Evidence reason', '证据原因')}</dt><dd><code>{item.reason}</code></dd>{/if}
    {/if}
  </dl>
  {#if explanation}<p>{explanation}</p>{/if}
{/snippet}

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Administration', '管理')}</p>
    <h1>{t('OVS Lifecycle', 'OVS 生命周期')}</h1>
  </div>
  {#if load.status !== 'denied'}<button onclick={refresh}>{t('Refresh lifecycle evidence', '刷新生命周期证据')}</button>{/if}
</header>

<LoadNotice {load} {locale} />

{#if evidence}
  <section class="panel" aria-labelledby="ovs-lifecycle-processes">
    <h2 id="ovs-lifecycle-processes">{t('Running OVS services', '运行中的 OVS 服务')}</h2>
    {@render daemon(t('OVS database server', 'OVS 数据库服务'), evidence.database)}
    {@render daemon(t('OVS switch daemon', 'OVS 交换守护进程'), evidence.switchDaemon)}
  </section>

  <section class="panel" aria-labelledby="ovs-lifecycle-binding">
    <h2 id="ovs-lifecycle-binding">{t('OVSDB binding', 'OVSDB 绑定')}</h2>
    <p><Status value={evidence.binding.state} text={lifecycleProofLabel(evidence.binding.state, locale)} /></p>
    {#if bindingReason}<p>{bindingReason}</p>{/if}
    {#if expert}
      <dl>
        <dt>{t('Instance generation', '实例代次')}</dt><dd><code>{evidence.binding.generation ?? unknown}</code></dd>
        <dt>{t('Schema SHA-256', 'Schema SHA-256')}</dt><dd><code>{evidence.binding.schema ?? unknown}</code></dd>
        <dt>{t('Observed at', '观测时间')}</dt><dd>{@render observed(evidence.binding.observedAt)}</dd>
        {#if evidence.binding.reason}<dt>{t('Evidence reason', '证据原因')}</dt><dd><code>{evidence.binding.reason}</code></dd>{/if}
      </dl>
    {/if}
  </section>

  <section class="panel" aria-labelledby="ovs-lifecycle-installed">
    <h2 id="ovs-lifecycle-installed">{t('Installed package evidence', '已安装软件包证据')}</h2>
    <p><Status value={evidence.installed.state} text={lifecycleProofLabel(evidence.installed.state, locale)} /></p>
    {#if evidence.installed.build || expert}
      <dl>
        {#if evidence.installed.build}
          {@const build = evidence.installed.build}
          <dt>{t('OVS version', 'OVS 版本')}</dt><dd>{build.version}</dd>
          <dt>{t('Package release', '软件包发行版本')}</dt><dd>{build.packageRelease}</dd>
          <dt>{t('Package source', '软件包来源')}</dt><dd>{build.source}</dd>
          {#if expert}
            <dt>{t('Distribution', '发行版')}</dt><dd>{build.distribution} {build.release}</dd>
            <dt>{t('Architecture', '处理器架构')}</dt><dd>{build.architecture}</dd>
          {/if}
        {/if}
        {#if expert}<dt>{t('Observed at', '观测时间')}</dt><dd>{@render observed(evidence.installed.observedAt)}</dd>{/if}
      </dl>
    {/if}
  </section>

  <section class="panel" aria-labelledby="ovs-lifecycle-admission">
    <h2 id="ovs-lifecycle-admission">{t('Upgrade admission', '升级准入')}</h2>
    {#if review}
      {@const state = Object.hasOwn(lifecyclePreflightLabels, review.state) ? lifecyclePreflightLabels[review.state] : undefined}
      <h3>{t('Reviewed transition preflight', '已审阅版本转换的预检')}</h3>
      <p><Status value={review.state} text={state ? t(...state) : unknown} /></p>
      {#if reviewReason}<p>{reviewReason}</p>{/if}
      {#if review.target_version}
        <dl>
          <dt>{t('Reviewed source version', '已审阅的起始版本')}</dt><dd>{review.source_version ?? unknown}</dd>
          <dt>{t('Reviewed target version', '已审阅的目标版本')}</dt><dd>{review.target_version}</dd>
          <dt>{t('Target package release', '目标软件包发行版本')}</dt><dd>{review.target_package_release ?? unknown}</dd>
          {#if review.rollback}<dt>{t('Effective rollback grade', '实际回滚等级')}</dt><dd><Status value={review.rollback.effective} text={grade(review.rollback.effective)} /></dd>{/if}
          {#if expert}
            <dt>{t('Expected instance generation', '预期实例代次')}</dt><dd><code>{review.expected_generation_id ?? unknown}</code></dd>
            <dt>{t('Observed at', '观测时间')}</dt><dd>{@render observed(review.observed_at)}</dd>
            <dt>{t('Evidence reason', '证据原因')}</dt><dd><code>{review.reason}</code></dd>
          {/if}
        </dl>
      {/if}
      {#if review.reviewed_package_plan}
        <h3>{t('Reviewed package resolver plan', '已审阅的软件包解析计划')}</h3>
        <p><Status value={review.reviewed_package_plan.state} text={lifecycleProofLabel(review.reviewed_package_plan.state, locale)} /></p>
        <p>{lifecyclePackagePlanReason(review.reviewed_package_plan.reason, locale)}</p>
      {/if}
      {#if review.checks?.length}
        <h3>{t('Preflight checks', '预检项目')}</h3>
        <dl>
          {#each review.checks as check (check.key)}
            {@const name = Object.hasOwn(lifecycleCheckLabels, check.key) ? lifecycleCheckLabels[check.key] : undefined}
            <dt>{name ? t(...name) : check.key}</dt><dd><Status value={check.state} text={lifecycleProofLabel(check.state, locale)} /></dd>
          {/each}
        </dl>
      {/if}
      {#if expert && review.rollback}
        <h3 id="ovs-lifecycle-rollback">{t('Rollback evidence', '回滚证据')}</h3>
        <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard focus permits horizontal table scrolling.) -->
        <div class="table-scroll" role="region" aria-labelledby="ovs-lifecycle-rollback" tabindex="0">
          <table>
            <thead><tr><th scope="col">{t('Recovery area', '恢复范围')}</th><th scope="col">{t('Declared grade', '声明等级')}</th><th scope="col">{t('Effective grade', '实际等级')}</th><th scope="col">{t('Evidence', '证据')}</th></tr></thead>
            <tbody>
              {#each [
                { id: 'packages', copy: t('Packages', '软件包'), axis: review.rollback.packages },
                { id: 'native', copy: t('Native configuration', '原生配置'), axis: review.rollback.native_configuration },
                { id: 'path', copy: t('Management path', '管理路径'), axis: review.rollback.management_path },
              ] as { id, copy, axis } (id)}
                <tr><th scope="row">{copy}</th><td>{grade(axis.declared)}</td><td>{grade(axis.effective)}</td><td>{lifecycleProofLabel(axis.evidence, locale)}</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    {/if}
    <p><Status value="unavailable" text={t('unavailable', '不可用')} /> {t('Upgrade execution requires an admitted provider and verified recovery evidence.', '执行升级需要通过提供程序准入并验证恢复证据。')}</p>
  </section>
{/if}
