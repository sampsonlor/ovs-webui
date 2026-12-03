<script lang="ts">
  import { controller, type Model } from './model';
  import { canReadProfileApplications, confirmedProfileFilterFor } from './profile-application-evidence';
  import { label, type Locale } from './preferences';

  let { model, locale }: { model: Model; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const applied = $derived(confirmedProfileFilterFor(model.session, model.confirmedProfileFilter));
  const profiles = $derived(model.accessVLANProfiles.value?.items ?? []);
  const chosen = $derived(profiles.find(p => p.id === applied?.id && p.revision === applied.revision));
  let selected = $state('');
  const recipe = $derived(profiles.find(p => selected === p.id + '/' + p.revision));

  function apply(event: SubmitEvent) {
    event.preventDefault();
    if (recipe) void controller.setConfirmedProfileFilter(recipe);
  }

  function clear() {
    selected = '';
    void controller.setConfirmedProfileFilter(null);
  }
</script>

{#if model.sessionReady && canReadProfileApplications(model.session)}
  <details open={Boolean(applied)} ontoggle={(event) => {
    if (event.currentTarget.open) void controller.reviewConfirmedProfileFilters();
  }}>
    <summary>{t('Filter by confirmed profile revision', '按已确认的模板修订筛选端口')}</summary>
    {#if model.accessVLANProfiles.status === 'loading'}
      <p role="status">{t('Loading your profiles…', '正在读取你的模板…')}</p>
    {:else if model.accessVLANProfiles.status === 'ready' && !profiles.length}
      <p>{t('No saved profiles are available.', '暂无可用的已保存模板。')}</p>
    {:else if model.accessVLANProfiles.status === 'ready'}
      <form class="actions" onsubmit={apply}>
        <label for="confirmed-profile-filter">
          {t('Profile revision', '模板修订版本')}
          <select id="confirmed-profile-filter" bind:value={selected}>
            <option value="">{t('Choose a current revision', '选择一个当前修订版本')}</option>
            {#each profiles as p (p.id)}
              <option value={p.id + '/' + p.revision}>{p.name} · {t('Version', '版本')} {p.version}</option>
            {/each}
          </select>
        </label>
        <button disabled={!recipe || recipe.revision === applied?.revision && recipe.id === applied.id}>{t('Filter by revision', '按修订版本筛选')}</button>
      </form>
    {:else if model.profileFilterReview}
      <p role="status">{t('Your profiles are unavailable.', '暂时无法读取你的模板。')}</p>
    {/if}
    {#if applied}
      <p role="status">{t('Showing current Ports from your retained confirmations for', '按你的保留确认记录筛选当前端口')}
        <strong>{chosen ? chosen.name + ' · ' + t('Version', '版本') + ' ' + chosen.version : t('the original revision', '原修订版本')}</strong>
      </p>
      <button type="button" onclick={clear}>{t('Clear profile filter', '清除模板筛选')}</button>
      {#if model.ports.error === 'CURSOR_EXPIRED'}
        <button type="button" onclick={() => { void controller.page(); }}>{t('Restart filtered list', '从筛选结果第一页开始')}</button>
      {:else if model.ports.status === 'ready' && model.ports.value?.items.length === 0}
        <p>{t('No current Ports match your retained confirmations for this revision.', '当前没有端口匹配此修订版本的确认记录。')}</p>
      {/if}
    {/if}
  </details>
{/if}
