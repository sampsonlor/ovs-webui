<script lang="ts">
  import { controller, type Model } from './model';
  import { canReadUserPortLabel, validUserPortLabel } from './port-label';
  import { label, type Locale } from './preferences';

  let { model, locale }: { model: Model; locale: Locale } = $props();
  let draft = $state('');
  const t = (en: string, zh: string) => label(locale, en, zh);
  const applied = $derived(model.portLabelFilter);

  function apply(event: SubmitEvent) {
    event.preventDefault();
    if (!draft || !validUserPortLabel(draft)) return;
    void controller.setPortLabelFilter(draft);
  }

  function clear() {
    draft = '';
    void controller.setPortLabelFilter('');
  }
</script>

{#if model.sessionReady && canReadUserPortLabel(model.session)}
  <section aria-label={t('Filter Ports by my label', '按我的标签筛选端口')}>
    <form class="actions" onsubmit={apply}>
      <label class="search" for="port-label-filter">
        {t('Exact label', '精确标签')}
        <input id="port-label-filter" type="search" maxlength="96" bind:value={draft} />
      </label>
      <button type="submit" disabled={!draft || !validUserPortLabel(draft) || draft === applied}>
        {t('Filter by my label', '按我的标签筛选')}
      </button>
      {#if applied}
        <button type="button" onclick={clear}>{t('Clear label filter', '清除标签筛选')}</button>
      {/if}
    </form>
    {#if applied}
      <p role="status">{t('Current label filter', '当前标签筛选')} <strong>{applied}</strong></p>
      {#if model.ports.error === 'CURSOR_EXPIRED' || model.ports.error === 'PORT_LABEL_SCOPE_CHANGED'}
        <button type="button" onclick={() => { void controller.page(); }}>
          {t('Restart filtered list', '从筛选结果第一页开始')}
        </button>
      {:else if model.ports.status === 'ready' && model.ports.value?.items.length === 0}
        <p>{t('No current Ports match your label.', '当前没有端口匹配你的标签。')}</p>
      {/if}
    {/if}
  </section>
{/if}
