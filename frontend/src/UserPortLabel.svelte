<script lang="ts">
  import { tick } from 'svelte';
  import { controller, currentUserPortLabel, type Model } from './model';
  import { has } from './policy';
  import { canReadUserPortLabel, validUserPortLabel } from './port-label';
  import { label, type Locale } from './preferences';

  let { model, desktop, locale }: { model: Model; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const current = $derived(currentUserPortLabel(model));
  const canEdit = $derived(desktop && has(model.session, 'workspace.write'));
  let draft = $state<string | null>(null);
  let reviewedRevision = $state('');
  let input = $state<HTMLInputElement>();
  let opener = $state<HTMLButtonElement>();

  async function open() {
    if (!current || !canEdit) return;
    draft = current.label;
    reviewedRevision = current.revision;
    await tick();
    input?.focus();
  }

  async function close() {
    draft = null;
    await tick();
    opener?.focus();
  }

  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (!current || reviewedRevision !== current.revision || !validUserPortLabel(draft) || draft === current.label ||
        !canEdit || model.busy || model.pending) return;
    const submitted = draft;
    await controller.setUserPortLabel(current, submitted, desktop);
    if (draft === submitted && currentUserPortLabel(controller.state)?.label === submitted) await close();
  }
</script>

{#if model.sessionReady && canReadUserPortLabel(model.session)}
  <section class="panel" aria-labelledby="user-port-label-title">
    <h2 id="user-port-label-title">{t('My label', '我的标签')}</h2>
    {#if model.portLabel.status === 'loading'}
      <p role="status">{t('Loading your Port label…', '正在读取你的端口标签…')}</p>
    {:else if !current}
      <p role="status">{model.portLabel.status === 'denied'
        ? t('Your Port label is not accessible.', '当前无权查看此端口标签。')
        : t('Your Port label is unavailable.', '暂时无法读取此端口标签。')}</p>
    {:else}
      <p>{current.label || t('No label assigned.', '尚未设置标签。')}</p>
      {#if canEdit && draft === null}
        <button type="button" bind:this={opener} onclick={open} disabled={model.busy || !!model.pending}>
          {t('Edit my label', '编辑我的标签')}
        </button>
      {:else if canEdit}
        <form onsubmit={submit}>
          <label for="user-port-label-text">{t('Label', '标签')}</label>
          <input id="user-port-label-text" type="text" maxlength="96" bind:this={input}
            value={draft ?? ''} oninput={(event) => { draft = event.currentTarget.value; }}
            aria-describedby="user-port-label-rules" />
          <p id="user-port-label-rules">{t('Enter up to 48 characters, or leave blank to clear your label.',
            '最多输入 48 个字符，留空可清除标签。')}</p>
          {#if reviewedRevision !== current.revision}
            <p role="status">{t('The reviewed label changed. Reopen the editor to review the latest version.',
              '已审阅的标签发生变化。请重新打开编辑器查看最新版本。')}</p>
          {/if}
          <div class="actions">
            <button type="submit" class="primary" disabled={model.busy || !!model.pending ||
              reviewedRevision !== current.revision || !validUserPortLabel(draft) || draft === current.label}>
              {t('Save my label', '保存我的标签')}
            </button>
            <button type="button" onclick={close}>{t('Cancel', '取消')}</button>
          </div>
        </form>
      {/if}
    {/if}
  </section>
{/if}
