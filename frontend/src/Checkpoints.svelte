<script lang="ts">
  import Link from './Link.svelte';
  import CheckpointRestore from './CheckpointRestore.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { canReadCheckpoints, checkpointLocation, checkpointsRoute } from './checkpoints';
  import { canRestoreCheckpoint } from './checkpoint-restore';
  import { controller, refPath, type Model } from './model';

  let { model, expert, desktop }: { model: Model; expert: boolean; desktop: boolean } = $props();
  const detail = $derived(checkpointLocation(model.path)?.id ?? null);
  const authorized = $derived(model.sessionReady && canReadCheckpoints(model.session));
  const evidence = $derived(authorized && model.checkpoint.status === 'ready'
    ? model.checkpoint.value : null);
  const port = $derived(evidence && refPath({ kind: 'port', id: evidence.portID }));
  const member = $derived(evidence && refPath({ kind: 'interface', id: evidence.interfaceID }));
  const transaction = $derived(evidence && refPath({ kind: 'transaction', id: evidence.id }));
</script>

{#if detail}
  <nav class="breadcrumbs" aria-label="Checkpoint navigation">
    <Link href={checkpointsRoute}>Checkpoints</Link>
  </nav>
{/if}
<header class="page-heading">
  <div>
    <p class="eyebrow">Shared Change Control</p>
    <h1>{detail ? 'Checkpoint details' : 'Checkpoints'}</h1>
    <p>Review the last confirmed switch configuration checkpoint for your managed access Port VLAN.</p>
  </div>
  {#if authorized}<button onclick={() => controller.refresh()}>Refresh checkpoints</button>{/if}
</header>

{#if !model.sessionReady}
  <p class="notice" role="status">Checkpoint evidence is unavailable.</p>
{:else if !authorized}
  <p class="notice" role="status">Your current permissions do not allow checkpoint access.</p>
{:else if detail && model.checkpoint.status === 'unavailable' && model.checkpoint.error === 'NOT_FOUND'}
  <p class="notice" role="status">This checkpoint is unavailable for the current scope.</p>
{:else if model.checkpoint.status === 'unavailable'}
  <p class="notice" role="status">Checkpoint evidence is unavailable. Refresh to check again.</p>
{:else if model.checkpoint.status !== 'ready'}
  <LoadNotice load={model.checkpoint} />
{:else if evidence}
  <section class="panel" aria-labelledby="checkpoint-current">
    <h2 id="checkpoint-current">Last confirmed checkpoint</h2>
    <dl>
      <dt>Status</dt><dd><Status value="confirmed" /></dd>
      <dt>Scope</dt><dd>{evidence.scope === 'standalone-system' ? 'Standalone system Port' : 'Standalone internal Port'} · access VLAN</dd>
      <dt>Confirmed at</dt><dd><time datetime={evidence.confirmedAt}>{evidence.confirmedAt}</time></dd>
      {#if port}<dt>Port</dt><dd><Link href={port}>Review Port</Link></dd>{/if}
      {#if member}<dt>Member Interface</dt><dd><Link href={member}>Review Interface</Link></dd>{/if}
      {#if transaction}<dt>Source transaction</dt><dd><Link href={transaction}>Review confirmed transaction</Link></dd>{/if}
    </dl>
    {#if !detail}<Link href={`${checkpointsRoute}/${evidence.id}`}>View checkpoint details</Link>{/if}
  </section>
  {#if detail && canRestoreCheckpoint(model.session)}
    {#key model.path + model.query}
      <CheckpointRestore {model} source={evidence} {desktop} />
    {/key}
  {/if}
  {#if expert}
    <section class="panel" aria-labelledby="checkpoint-evidence">
      <h2 id="checkpoint-evidence">Checkpoint evidence</h2>
      <dl>
        <dt>Provider</dt><dd><code>mgrd</code></dd>
        <dt>Authority</dt><dd>Durable evidence</dd>
        <dt>Checkpoint ID</dt><dd><code>{evidence.id}</code></dd>
        <dt>Transaction sequence</dt><dd><code>{evidence.sequence}</code></dd>
        <dt>OVSDB instance generation</dt><dd><code>{evidence.generation}</code></dd>
        <dt>Port management ID</dt><dd><code>{evidence.portID}</code></dd>
        <dt>Interface management ID</dt><dd><code>{evidence.interfaceID}</code></dd>
        <dt>Scoped checkpoint SHA-256</dt><dd style:overflow-wrap="anywhere"><code>{evidence.digest}</code></dd>
      </dl>
    </section>
  {/if}
{:else}
  <p class="notice" role="status">No verified checkpoint is available for the current scope.</p>
{/if}
