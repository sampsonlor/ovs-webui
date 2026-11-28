<script lang="ts">
  import type { OVSLifecycleEvidence } from '../../clients/typescript/public-v1.generated';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import type { Load } from './model';
  import {
    lifecycleCheckLabels,
    lifecyclePreflightLabels,
    lifecycleProofLabel,
    lifecycleReason,
    ovsLifecycleView,
  } from './ovs-lifecycle';

  let { load, expert, refresh }: {
    load: Load<OVSLifecycleEvidence>;
    expert: boolean;
    refresh: () => void;
  } = $props();

  const evidence = $derived(load.status === 'ready' && load.value ? ovsLifecycleView(load.value) : null);
  const review = $derived(load.status === 'ready' ? load.value?.preflight : undefined);
  const bindingReason = $derived(lifecycleReason(evidence?.binding.reason));
  type Daemon = ReturnType<typeof ovsLifecycleView>['database'];
</script>

{#snippet observed(value: string | undefined)}
  {#if value}<time datetime={value}>{value}</time>{:else}Unknown{/if}
{/snippet}

{#snippet daemon(name: string, item: Daemon)}
  {@const explanation = lifecycleReason(item.reason)}
  <h3>{name}</h3>
  <dl>
    <dt>Running process identity</dt><dd><Status value={lifecycleProofLabel(item.identity)} /></dd>
    <dt>Running version</dt>
    <dd>{#if item.version}{item.version}{:else}<Status value={lifecycleProofLabel(item.versionState)} />{/if}</dd>
    {#if expert}
      <dt>Observed at</dt><dd>{@render observed(item.observedAt)}</dd>
      {#if item.reason}<dt>Evidence reason</dt><dd><code>{item.reason}</code></dd>{/if}
    {/if}
  </dl>
  {#if explanation}<p>{explanation}</p>{/if}
{/snippet}

<header class="page-heading">
  <div>
    <p class="eyebrow">Administration</p>
    <h1>OVS Lifecycle</h1>
  </div>
  {#if load.status !== 'denied'}<button onclick={refresh}>Refresh lifecycle evidence</button>{/if}
</header>

<LoadNotice {load} />

{#if evidence}
  <section class="panel" aria-labelledby="ovs-lifecycle-processes">
    <h2 id="ovs-lifecycle-processes">Running OVS services</h2>
    {@render daemon('OVS database server', evidence.database)}
    {@render daemon('OVS switch daemon', evidence.switchDaemon)}
  </section>

  <section class="panel" aria-labelledby="ovs-lifecycle-binding">
    <h2 id="ovs-lifecycle-binding">OVSDB binding</h2>
    <p><Status value={lifecycleProofLabel(evidence.binding.state)} /></p>
    {#if bindingReason}<p>{bindingReason}</p>{/if}
    {#if expert}
      <dl>
        <dt>Instance generation</dt><dd><code>{evidence.binding.generation ?? 'Unknown'}</code></dd>
        <dt>Schema SHA-256</dt><dd><code>{evidence.binding.schema ?? 'Unknown'}</code></dd>
        <dt>Observed at</dt><dd>{@render observed(evidence.binding.observedAt)}</dd>
        {#if evidence.binding.reason}<dt>Evidence reason</dt><dd><code>{evidence.binding.reason}</code></dd>{/if}
      </dl>
    {/if}
  </section>

  <section class="panel" aria-labelledby="ovs-lifecycle-installed">
    <h2 id="ovs-lifecycle-installed">Installed package evidence</h2>
    <p><Status value={lifecycleProofLabel(evidence.installed.state)} /></p>
    {#if evidence.installed.build || expert}
      <dl>
        {#if evidence.installed.build}
          {@const build = evidence.installed.build}
          <dt>OVS version</dt><dd>{build.version}</dd>
          <dt>Package release</dt><dd>{build.packageRelease}</dd>
          <dt>Package source</dt><dd>{build.source}</dd>
          {#if expert}
            <dt>Distribution</dt><dd>{build.distribution} {build.release}</dd>
            <dt>Architecture</dt><dd>{build.architecture}</dd>
          {/if}
        {/if}
        {#if expert}<dt>Observed at</dt><dd>{@render observed(evidence.installed.observedAt)}</dd>{/if}
      </dl>
    {/if}
  </section>

  <section class="panel" aria-labelledby="ovs-lifecycle-admission">
    <h2 id="ovs-lifecycle-admission">Upgrade admission</h2>
    {#if review}
      <h3>Reviewed transition preflight</h3>
      <p><Status value={lifecyclePreflightLabels[review.state] ?? 'Unknown'} /></p>
      {#if lifecycleReason(review.reason)}<p>{lifecycleReason(review.reason)}</p>{/if}
      {#if review.target_version}
        <dl>
          <dt>Reviewed source version</dt><dd>{review.source_version ?? 'Unknown'}</dd>
          <dt>Reviewed target version</dt><dd>{review.target_version}</dd>
          <dt>Target package release</dt><dd>{review.target_package_release ?? 'Unknown'}</dd>
          {#if review.rollback}<dt>Effective rollback grade</dt><dd><Status value={review.rollback.effective} /></dd>{/if}
          {#if expert}
            <dt>Expected instance generation</dt><dd><code>{review.expected_generation_id ?? 'Unknown'}</code></dd>
            <dt>Observed at</dt><dd>{@render observed(review.observed_at)}</dd>
            <dt>Evidence reason</dt><dd><code>{review.reason}</code></dd>
          {/if}
        </dl>
      {/if}
      {#if review.checks?.length}
        <h3>Preflight checks</h3>
        <dl>
          {#each review.checks as check (check.key)}
            <dt>{lifecycleCheckLabels[check.key]}</dt><dd><Status value={lifecycleProofLabel(check.state)} /></dd>
          {/each}
        </dl>
      {/if}
      {#if expert && review.rollback}
        <h3>Rollback evidence</h3>
        <table>
          <thead><tr><th scope="col">Recovery area</th><th scope="col">Declared grade</th><th scope="col">Effective grade</th><th scope="col">Evidence</th></tr></thead>
          <tbody>
            {#each [
              { label: 'Packages', axis: review.rollback.packages },
              { label: 'Native configuration', axis: review.rollback.native_configuration },
              { label: 'Management path', axis: review.rollback.management_path },
            ] as { label, axis } (label)}
              <tr><th scope="row">{label}</th><td>{axis.declared}</td><td>{axis.effective}</td><td>{lifecycleProofLabel(axis.evidence)}</td></tr>
            {/each}
          </tbody>
        </table>
      {/if}
    {/if}
    <p><Status value="unavailable" /> Upgrade execution requires an admitted provider and verified recovery evidence.</p>
  </section>
{/if}
