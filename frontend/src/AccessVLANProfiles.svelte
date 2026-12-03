<script lang="ts">
  import { tick } from 'svelte';
  import type { AccessVLANProfile } from '../../clients/typescript/public-v1.generated';
  import { canReadAccessVLANProfiles, validAccessVLANProfile } from './access-vlan-profile';
  import { controller, currentAccessVLANProfiles, type Model } from './model';
  import { has } from './policy';
  import { label, type Locale } from './preferences';

  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const list = $derived(currentAccessVLANProfiles(model));
  const secure = typeof window !== 'undefined' && window.isSecureContext && window.location.protocol === 'https:';
  const writable = $derived(secure && desktop && model.sessionReady && has(model.session, 'workspace.write'));
  const sessionKey = $derived(model.sessionReady && canReadAccessVLANProfiles(model.session) && model.session
    ? JSON.stringify([model.session.principal_id, model.session.csrf_token, model.session.request_epochs.workspace])
    : null);
  const pending = $derived(model.busy || !!model.pending);
  let editing = $state<AccessVLANProfile | null | undefined>(undefined);
  let editingKey = $state<string | null>(null);
  let name = $state('');
  let tag = $state('');
  let heading = $state<HTMLHeadingElement>();
  let firstInput = $state<HTMLInputElement>();
  const proposed = $derived({ name, vlan_tag: /^[1-9][0-9]{0,3}$/.test(tag) ? Number(tag) : 0 });
  const current = $derived(editing ? list?.items.find((item) => item.id === editing?.id) : null);
  const clean = $derived(editing !== undefined && editingKey === sessionKey && (editing
    ? current?.revision === editing.revision && current.version < 16
    : !!list && list.items.length < 32));
  const changed = $derived(!editing || editing.name !== name || editing.vlan_tag !== proposed.vlan_tag);

  $effect(() => {
    if (editing !== undefined && (sessionKey !== editingKey || !has(model.session, 'workspace.write'))) clear();
  });

  async function begin(target: AccessVLANProfile | null) {
    if (!sessionKey || !writable || pending || !list || (target ? target.version >= 16 : list.items.length >= 32)) return;
    editingKey = sessionKey;
    editing = target;
    name = target?.name ?? '';
    tag = target ? String(target.vlan_tag) : '';
    await tick();
    firstInput?.focus();
  }

  function clear() {
    editing = undefined;
    editingKey = null;
    name = '';
    tag = '';
  }

  async function close() {
    clear();
    await tick();
    heading?.focus();
  }

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (editing === undefined || !writable || pending || !clean || !changed || !validAccessVLANProfile(proposed)) return;
    if (await controller.saveAccessVLANProfile(editing, proposed, desktop)) await close();
  }
</script>

<section class="panel" aria-labelledby="access-vlan-profiles">
  <h2 id="access-vlan-profiles" bind:this={heading} tabindex="-1">{t('Access VLAN profiles', '接入 VLAN 模板')}</h2>
  <p>{t('Choose a profile on an eligible Port to draft its access VLAN tag. Profile association and drift evidence are pending.',
    '在符合条件的端口上选择模板，即可暂存接入 VLAN 标签的草稿。模板关联和漂移证据待接入。')}</p>
  {#if !model.sessionReady || model.accessVLANProfiles.status === 'loading'}
    <p role="status">{t('Loading profiles…', '正在读取模板…')}</p>
  {:else if !canReadAccessVLANProfiles(model.session) || model.accessVLANProfiles.status === 'denied'}
    <p role="status">{t('The current session cannot view access VLAN profiles.', '当前会话无权查看接入 VLAN 模板。')}</p>
  {:else if !list}
    <p role="status">{t('Profiles are unavailable.', '暂时无法读取模板。')}</p>
    {#if expert && model.accessVLANProfiles.error}<code>{model.accessVLANProfiles.error}</code>{/if}
  {:else}
    {#if list.items.length}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keep the wide table scrollable using the keyboard.) -->
      <div class="table-scroll" tabindex="0" role="region" aria-label={t('Saved profiles', '已保存的模板')}>
        <table class:compact={!expert && !writable}>
          <thead><tr><th scope="col">{t('Name', '名称')}</th><th scope="col">{t('VLAN', 'VLAN')}</th>
            <th scope="col">{t('Version', '版本')}</th>
            {#if expert}<th scope="col">{t('Revision', '修订标识')}</th>{/if}
            {#if writable}<th scope="col">{t('Actions', '操作')}</th>{/if}
          </tr></thead>
          <tbody>
            {#each list.items as profile (profile.id)}
              <tr>
                <th scope="row">{profile.name}</th><td>{profile.vlan_tag}</td><td>{profile.version}</td>
                {#if expert}<td><code>{profile.revision}</code><br /><code>{profile.managed_field}</code></td>{/if}
                {#if writable}
                  <td>{#if profile.version === 16}{t('Version limit reached', '已达到版本上限')}
                    {:else}<button type="button" onclick={() => begin(profile)} disabled={pending || editing !== undefined}>
                      {t('Revise', '修订')}
                    </button>{/if}
                  </td>
                {/if}
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else}<p>{t('No profiles saved.', '尚未保存模板。')}</p>{/if}
    {#if writable && editing === undefined}
      {#if list.items.length === 32}
        <p>{t('Profile limit reached.', '已达到模板数量上限。')}</p>
      {:else}<button type="button" onclick={() => begin(null)} disabled={pending}>{t('Create profile', '创建模板')}</button>{/if}
    {/if}
  {/if}
  {#if writable && list && editing !== undefined}
    <form onsubmit={save} aria-label={editing ? t('Revise profile', '修订模板') : t('Create profile', '创建模板')}>
      {#if editing}<p>{t('Currently reviewing', '正在审阅')} <strong>{editing.name}</strong> ·
        {t('Version', '版本')} {editing.version} · VLAN {editing.vlan_tag}</p>{/if}
      <div class="columns">
        <div><label for="profile-name">{t('Name', '名称')}</label>
          <input id="profile-name" maxlength="128" bind:value={name} bind:this={firstInput}
            aria-describedby="profile-name-requirements" required />
          <small id="profile-name-requirements">{t('Use 1 to 64 characters and remove surrounding spaces.', '输入 1 至 64 个字符，去掉首尾空白。')}</small></div>
        <div><label for="profile-vlan">{t('VLAN tag', 'VLAN 标签')}</label>
          <input id="profile-vlan" inputmode="numeric" maxlength="4" bind:value={tag}
            aria-describedby="profile-vlan-requirements" required />
          <small id="profile-vlan-requirements">{t('Enter a VLAN ID from 1 to 4094.', '输入 1 至 4094 的 VLAN ID。')}</small></div>
      </div>
      {#if !clean}
        <p role="status">{t('The reviewed profile or capacity changed. Reopen the editor after reviewing the current list.',
          '审阅的模板或容量已变化。请核对当前列表后重新打开编辑器。')}</p>
      {/if}
      <div class="actions">
        <button type="submit" class="primary" disabled={pending || !clean || !changed || !validAccessVLANProfile(proposed)}>
          {editing ? t('Save new version', '保存新版本') : t('Save profile', '保存模板')}
        </button>
        <button type="button" onclick={close} disabled={model.busy}>{t('Cancel', '取消')}</button>
      </div>
    </form>
  {/if}
</section>

<style>
  input { width: 100%; }
  form { margin-block-start: 1rem; }
  th[scope="row"], code { overflow-wrap: anywhere; }
  @media (max-width: 600px) {
    .table-scroll table.compact { min-width: 0; table-layout: fixed; }
    .compact th:nth-child(2), .compact th:nth-child(3) { width: 4.5rem; }
  }
</style>
