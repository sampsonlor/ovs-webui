<script lang="ts">
  import type { Resource, ResourcePage } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import {
    capabilitiesRoute,
    capabilityName,
    capabilityPath,
    componentName,
    healthRoute,
    observationLabel,
    observationReason,
    observationStatus,
  } from './management-observation';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const detail = $derived(model.path !== capabilitiesRoute);
  const item = $derived(
    detail && model.resource.status === 'ready'
      ? (model.resource.value as Resource | null)
      : null,
  );
  const page = $derived(
    !detail && model.resource.status === 'ready'
      ? (model.resource.value as ResourcePage | null)
      : null,
  );
  const capability = $derived(item?.capability_evidence);
  const entries = $derived(page?.items.filter((entry) => entry.capability_evidence) ?? []);
  const hasCursor = $derived(new URLSearchParams(model.query).has('cursor'));

  function registryPath(cursor: string | null) {
    const params = new URLSearchParams(model.query);
    if (cursor) params.set('cursor', cursor);
    else params.delete('cursor');
    const query = params.toString();
    return query ? capabilitiesRoute + '?' + query : capabilitiesRoute;
  }
</script>

{#snippet status(value: string)}
  <Status {value} text={expert ? undefined : observationStatus(value, locale)} />
{/snippet}

{#if detail}
  <nav class="breadcrumbs" aria-label={t('Capability navigation', '能力导航')}>
    <Link href={capabilitiesRoute + model.query}>{t('Capabilities', '能力')}</Link>
  </nav>
{/if}
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Administration', '系统管理')}</p>
    <h1>{capability
      ? capabilityName(capability.key, capability.label, locale)
      : detail ? t('Capability details', '能力详情') : t('Capabilities', '能力')}</h1>
    <p>{t('Review readiness, current grants, and recovery requirements.', '查看就绪情况、当前授权和恢复要求。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh capabilities', '刷新能力')}</button>
</header>
<LoadNotice load={model.resource} {locale} />
{#if !detail && model.resource.error === 'CURSOR_EXPIRED'}
  <Link href={registryPath(null)}>{t('First capability page', '能力列表首页')}</Link>
{/if}

{#if detail && item && capability}
  <section class="panel" aria-labelledby="capability-readiness">
    <h2 id="capability-readiness">{t('Readiness', '就绪情况')}</h2>
    <dl>
      <dt>{t('Availability', '可用性')}</dt><dd>{@render status(capability.availability)}</dd>
      {#if capability.reason}
        <dt>{t('Reason', '原因')}</dt><dd>{observationReason(capability.reason, locale)}</dd>
      {/if}
      <dt>{t('Current grant', '当前授权')}</dt><dd>{@render status(capability.grant_state)}</dd>
      <dt>{t('Authority', '证据依据')}</dt><dd>{observationLabel(capability.authority, locale)}</dd>
      <dt>{t('Recovery', '恢复')}</dt><dd>{@render status(capability.recovery)}</dd>
    </dl>
    {#if capability.prerequisites.length}
      <h3>{t('Prerequisites', '先决条件')}</h3>
      <ul>
        {#each capability.prerequisites as prerequisite}
          <li>{componentName(prerequisite, locale)}</li>
        {/each}
      </ul>
    {/if}
  </section>

  {#if expert}
    {@const observedAt = formatTime(locale, item.source.observed_at)}
    <section class="panel" aria-labelledby="capability-evidence">
      <h2 id="capability-evidence">{t('Capability evidence', '能力证据')}</h2>
      <dl>
        <dt>{t('Capability key', '能力键')}</dt><dd class="mono">{capability.key}</dd>
        <dt>{t('Provider', '提供方')}</dt><dd>{item.source.provider_id}</dd>
        <dt>{t('Source authority', '来源依据')}</dt><dd>{item.source.authority}</dd>
        <dt>{t('Freshness', '时效')}</dt><dd><Status value={item.source.freshness} /></dd>
        <dt>{t('Confidence', '置信度')}</dt><dd>{item.source.confidence}</dd>
        <dt>{t('Observed', '观测时间')}</dt>
        <dd>
          {#if observedAt && item.source.observed_at}
            <time datetime={item.source.observed_at}>{observedAt}</time>
          {:else}{t('Not sampled', '尚未采样')}{/if}
        </dd>
        {#if capability.reason}
          <dt>{t('Reason code', '原因代码')}</dt><dd class="mono">{capability.reason}</dd>
        {/if}
      </dl>
      {#if capability.required_capabilities.length}
        <h3>{t('Required permissions', '所需权限')}</h3>
        <ul>
          {#each capability.required_capabilities as permission}
            <li class="mono">{permission}</li>
          {/each}
        </ul>
      {/if}
    </section>
  {/if}
{:else if detail && item}
  <p class="notice">{t('Current capability evidence is unavailable.', '当前能力证据不可用。')}</p>
{:else if !detail && page}
  <section class="panel">
    <h2 id="capability-list-heading">{t('Capability registry', '能力注册表')}</h2>
    {#if !entries.length}
      <p>{t('No capability evidence is available.', '暂无可用的能力证据。')}</p>
    {:else}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll the registry.) -->
      <div class="table-scroll" role="region" aria-labelledby="capability-list-heading" tabindex="0">
        <table>
          <thead><tr>
            <th scope="col">{t('Capability', '能力')}</th>
            <th scope="col">{t('Availability', '可用性')}</th>
            <th scope="col">{t('Current grant', '当前授权')}</th>
            <th scope="col">{t('Recovery', '恢复')}</th>
          </tr></thead>
          <tbody>
            {#each entries as entry (entry.id)}
              {@const declared = entry.capability_evidence}
              {@const href = capabilityPath(entry.id)}
              {#if declared}
                {@const name = capabilityName(declared.key, declared.label, locale)}
                <tr>
                  <th scope="row">
                    {#if href}<Link href={href + model.query}>{name}</Link>{:else}{name}{/if}
                    {#if expert}<small>{declared.key}</small>{/if}
                  </th>
                  <td>
                    {@render status(declared.availability)}
                    {#if declared.reason}<small>{observationReason(declared.reason, locale)}</small>{/if}
                  </td>
                  <td>{@render status(declared.grant_state)}</td>
                  <td>{@render status(declared.recovery)}</td>
                </tr>
              {/if}
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
    {#if hasCursor || page.next_cursor}
      <nav class="actions registry-pages" aria-label={t('Capability pages', '能力分页')}>
        {#if hasCursor}<Link href={registryPath(null)}>{t('First capability page', '能力列表首页')}</Link>{/if}
        {#if page.next_cursor}<Link href={registryPath(page.next_cursor)}>{t('Next capability page', '能力列表下一页')}</Link>{/if}
      </nav>
    {/if}
    {#if page.truncated}<p class="notice warning">{t('The registry returned partial results.', '注册表仅返回了部分结果。')}</p>{/if}
  </section>
{/if}

{#if model.sessionReady && has(model.session, 'state.read')}
  <div class="actions">
    <Link href={healthRoute}>{t('Review System Health', '查看系统健康')}</Link>
    {#if detail && capability && capability.recovery !== 'not-required' && has(model.session, 'configuration.read')}
      <Link href="/changes/transactions">{t('Review transactions', '查看事务')}</Link>
    {/if}
  </div>
{/if}

<style>
  .registry-pages {
    margin-top: 0.75rem;
  }
</style>
