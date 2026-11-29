<script lang="ts">
  import type { CheckpointEvidence } from './checkpoints';
  import {
    checkpointDestinationQuery, checkpointDestinationURL, checkpointPortTarget, checkpointRestoreReview,
  } from './checkpoint-restore';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { controller, navigate, type Model } from './model';
  import { currentVlanTransferInventory } from './vlan-transfer';

  let { model, source, desktop }: { model: Model; source: CheckpointEvidence; desktop: boolean } = $props();
  const location = $derived(checkpointDestinationQuery(model.query));
  const appliedFilter = $derived(location.filter);
  const inventory = $derived(model.checkpointRestorePorts.status === 'ready'
    ? currentVlanTransferInventory(model.checkpointRestorePorts.value) : null);
  const targets = $derived(inventory?.instance_generation === source.generation
    ? inventory.items.flatMap((item) => {
        const binding = checkpointPortTarget(item, source.generation, model.session);
        return binding ? [binding] : [];
      }) : []);
  const review = $derived(checkpointRestoreReview(model));
  let filter = $state('');
  let reviewed = $state('');
  $effect(() => { filter = appliedFilter; });
  const reviewKey = $derived(desktop ? review?.key ?? '' : '');
  $effect(() => {
    if (reviewed && reviewed !== reviewKey) reviewed = '';
  });
  const blocked = $derived(model.busy || !!model.pending);
  const baseURL = $derived(checkpointDestinationURL(source.id, location.filter));

  function search(event: SubmitEvent) {
    event.preventDefault();
    navigate(checkpointDestinationURL(source.id, filter.trim()));
  }

  function stage(event: SubmitEvent) {
    event.preventDefault();
    if (!reviewKey || reviewed !== reviewKey || blocked) return;
    reviewed = '';
    void controller.restoreCheckpoint(reviewKey);
  }
</script>

<section class="panel" aria-labelledby="checkpoint-restore-heading">
  <h2 id="checkpoint-restore-heading">Restore to Candidate</h2>
  <p>Stage the saved access VLAN settings for review in Candidate. Diff, Validation and Safe Apply are separate steps.</p>
  {#if !desktop}
    <p>Use a desktop to stage a checkpoint restore.</p>
  {:else if location.invalidTarget}
    <p class="notice" role="status">The destination selection is unavailable.</p>
    <Link href={baseURL}>Choose a destination Port</Link>
  {:else if !location.target}
    <form class="actions" onsubmit={search}>
      <label for="checkpoint-port-filter">Find a destination Port</label>
      <input id="checkpoint-port-filter" type="search" bind:value={filter} maxlength="128" />
      <button type="submit">Search Ports</button>
    </form>
    <LoadNotice load={model.checkpointRestorePorts} />
    {#if model.checkpointRestorePorts.error === 'CURSOR_EXPIRED'}
      <Link href={baseURL}>Return to the first page</Link>
    {/if}
    {#if model.checkpointRestorePorts.status === 'ready'}
      {#if !inventory || inventory.instance_generation !== source.generation}
        <p class="notice" role="status">Current destination inventory is unavailable for this checkpoint.</p>
      {:else}
        {#if targets.length}
          <ul>
            {#each targets as target (target.id)}
              <li><Link href={checkpointDestinationURL(source.id, location.filter, '', target.id)}>Review {target.name}</Link></li>
            {/each}
          </ul>
        {:else}
          <p>No managed standalone Ports are available on this page.</p>
        {/if}
        <div class="actions">
          {#if location.cursor}<Link href={baseURL}>First page</Link>{/if}
          {#if inventory.next_cursor}<Link href={checkpointDestinationURL(source.id, location.filter, inventory.next_cursor)}>Next page</Link>{/if}
        </div>
      {/if}
    {/if}
  {:else}
    <Link href={baseURL}>Choose another destination</Link>
    {#if model.checkpointRestoreTarget.status === 'unavailable'}
      <p class="notice" role="status">The destination Port and member could not be verified.</p>
    {:else}
      <LoadNotice load={model.checkpointRestoreTarget} />
    {/if}
    {#if review}
      <dl class="identities">
        <dt>Source checkpoint</dt><dd><code>{source.id}</code></dd>
        <dt>Source checkpoint SHA-256</dt><dd><code>{source.digest}</code></dd>
        <dt>Source Port</dt><dd><code>{source.portID}</code></dd>
        <dt>Destination Port</dt><dd>{review.target.portName} · <code>{review.target.portID}</code></dd>
        <dt>Destination member Interface</dt><dd>{review.target.memberName} · <code>{review.target.memberID}</code></dd>
        <dt>Candidate revision</dt><dd><code>{review.candidate.revision}</code></dd>
      </dl>
      <form class="actions" onsubmit={stage}>
        <label><input type="checkbox" checked={reviewed === reviewKey} disabled={blocked}
          onchange={(event) => reviewed = event.currentTarget.checked ? reviewKey : ''} />
          I reviewed this checkpoint, destination Port and member Interface.</label>
        <button type="submit" disabled={blocked || !reviewKey || reviewed !== reviewKey}>Stage checkpoint restore</button>
      </form>
    {:else if model.checkpointRestoreTarget.status === 'ready'}
      {#if model.checkpointRestoreTarget.value?.scope !== source.scope}
        <p class="notice" role="status">Choose a destination of the same Port type as the source checkpoint.</p>
      {:else}
        <p class="notice" role="status">A current editable Candidate is required. <Link href="/changes/candidate">Review Candidate</Link></p>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .identities dd { overflow-wrap: anywhere; }
</style>
