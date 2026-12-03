<script lang="ts">
  import type { CheckpointEvidence } from './checkpoints';
  import {
    checkpointDestinationQuery, checkpointDestinationURL, checkpointPortTarget, checkpointRestoreReview,
  } from './checkpoint-restore';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { controller, navigate, type Model } from './model';
  import { label, type Locale } from './preferences';
  import { currentVlanTransferInventory } from './vlan-transfer';

  let { model, source, desktop, locale }: { model: Model; source: CheckpointEvidence; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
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
  <h2 id="checkpoint-restore-heading">{t('Restore to Candidate', '恢复到候选配置')}</h2>
  <p>{t('Stage the saved access VLAN settings for review in Candidate. Diff, Validation and Safe Apply are separate steps.', '将已保存的接入 VLAN 设置暂存到候选配置中，随后审阅差异、验证并安全应用。')}</p>
  {#if !desktop}
    <p>{t('Use a desktop to stage a checkpoint restore.', '请使用桌面端暂存检查点恢复。')}</p>
  {:else if location.invalidTarget}
    <p class="notice" role="status">{t('The destination selection is unavailable.', '所选目标不可用。')}</p>
    <Link href={baseURL}>{t('Choose a destination Port', '选择目标端口')}</Link>
  {:else if !location.target}
    <form class="actions" onsubmit={search}>
      <label for="checkpoint-port-filter">{t('Find a destination Port', '查找目标端口')}</label>
      <input id="checkpoint-port-filter" type="search" bind:value={filter} maxlength="128" />
      <button type="submit">{t('Search Ports', '搜索端口')}</button>
    </form>
    <LoadNotice load={model.checkpointRestorePorts} {locale} />
    {#if model.checkpointRestorePorts.error === 'CURSOR_EXPIRED'}
      <Link href={baseURL}>{t('Return to the first page', '返回第一页')}</Link>
    {/if}
    {#if model.checkpointRestorePorts.status === 'ready'}
      {#if !inventory || inventory.instance_generation !== source.generation}
        <p class="notice" role="status">{t('Current destination inventory is unavailable for this checkpoint.', '此检查点无法使用当前目标清单。')}</p>
      {:else}
        {#if targets.length}
          <ul>
            {#each targets as target (target.id)}
              <li><Link href={checkpointDestinationURL(source.id, location.filter, '', target.id)}>{t(`Review ${target.name}`, `审阅 ${target.name}`)}</Link></li>
            {/each}
          </ul>
        {:else}
          <p>{t('No managed standalone Ports are available on this page.', '本页没有可用的纳管独立端口。')}</p>
        {/if}
        <div class="actions">
          {#if location.cursor}<Link href={baseURL}>{t('First page', '第一页')}</Link>{/if}
          {#if inventory.next_cursor}<Link href={checkpointDestinationURL(source.id, location.filter, inventory.next_cursor)}>{t('Next page', '下一页')}</Link>{/if}
        </div>
      {/if}
    {/if}
  {:else}
    <Link href={baseURL}>{t('Choose another destination', '重新选择目标')}</Link>
    {#if model.checkpointRestoreTarget.status === 'unavailable'}
      <p class="notice" role="status">{t('The destination Port and member could not be verified.', '无法验证目标端口及其成员接口。')}</p>
    {:else}
      <LoadNotice load={model.checkpointRestoreTarget} {locale} />
    {/if}
    {#if review}
      <dl class="identities">
        <dt>{t('Source checkpoint', '源检查点')}</dt><dd><code>{source.id}</code></dd>
        <dt>{t('Source checkpoint SHA-256', '源检查点 SHA-256')}</dt><dd><code>{source.digest}</code></dd>
        <dt>{t('Source Port', '源端口')}</dt><dd><code>{source.portID}</code></dd>
        <dt>{t('Destination Port', '目标端口')}</dt><dd>{review.target.portName} · <code>{review.target.portID}</code></dd>
        <dt>{t('Destination member Interface', '目标成员接口')}</dt><dd>{review.target.memberName} · <code>{review.target.memberID}</code></dd>
        <dt>{t('Candidate revision', '候选配置修订版本')}</dt><dd><code>{review.candidate.revision}</code></dd>
      </dl>
      <form class="actions" onsubmit={stage}>
        <label><input type="checkbox" checked={reviewed === reviewKey} disabled={blocked}
          onchange={(event) => reviewed = event.currentTarget.checked ? reviewKey : ''} />
          {t('I reviewed this checkpoint, destination Port and member Interface.', '我已审阅此检查点、目标端口及其成员接口。')}</label>
        <button type="submit" disabled={blocked || !reviewKey || reviewed !== reviewKey}>{t('Stage checkpoint restore', '暂存检查点恢复')}</button>
      </form>
    {:else if model.checkpointRestoreTarget.status === 'ready'}
      {#if model.checkpointRestoreTarget.value?.scope !== source.scope}
        <p class="notice" role="status">{t('Choose a destination of the same Port type as the source checkpoint.', '请选择与源检查点端口类型相同的目标。')}</p>
      {:else}
        <p class="notice" role="status">{t('A current editable Candidate is required.', '需要当前可编辑的候选配置。')} <Link href="/changes/candidate">{t('Review Candidate', '审阅候选配置')}</Link></p>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .identities dd { overflow-wrap: anywhere; }
</style>
