<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { Role } from '../../clients/typescript/public-v1.generated';
  import { APIError } from './api';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';
  import {
    canOperateRoles, canReviewRole, checkedRole, roleAuthority, roleCapabilityChange, roleCapabilityOptions,
    roleChangePath, roleCommandPath, roleMutation, roleResultID,
  } from './role-actions';
  import { tokenElevationRemaining } from './token-actions';

  let { model, locale, roles }: {
    model: Model;
    locale: Locale;
    roles: readonly Role[];
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let mounted = true;
  let width = $state(window.innerWidth);
  let elevated = $state(false);
  let busy = $state(false);
  let mode = $state<'create' | 'edit'>('create');
  let selected = $state('');
  let reviewed = $state<Role | null>(null);
  let name = $state('');
  let scopes = $state<string[]>([]);
  let scopeFilter = $state('');
  let confirmed = $state(false);
  let password = $state('');
  let passwordInput: HTMLInputElement | undefined = $state();
  let outcome = $state('');
  let failure = $state('');

  const desktop = $derived(width >= 1100);
  const permitted = $derived(model.sessionReady && canOperateRoles(model.session));
  const outstanding = $derived(model.pending?.request_domain === 'management' && roleCommandPath(model.pending.path));
  const blocked = $derived(!permitted || !desktop || !elevated || busy || model.busy || !!model.pending);
  const options = $derived(roles.filter((role) => canReviewRole(model.session, role)));
  const availableScopes = $derived(roleCapabilityOptions(model.session).filter((scope) => scope.includes(scopeFilter.trim().toLowerCase())));
  const draft = $derived({ name, capabilities: [...scopes] });
  const plan = $derived(mode === 'edit' && !reviewed ? null : roleMutation(model.session, draft, reviewed ?? undefined));
  const changes = $derived(reviewed && roleCapabilityChange(reviewed, draft));

  function clearPassword() {
    password = '';
    if (passwordInput) passwordInput.value = '';
  }
  function clearDraft() {
    reviewed = null;
    name = '';
    scopes = [];
    scopeFilter = '';
    confirmed = false;
  }
  function changeScope(scope: string, selected: boolean) {
    scopes = selected ? [...new Set([...scopes, scope])] : scopes.filter((value) => value !== scope);
    confirmed = false;
  }
  onDestroy(() => { mounted = false; clearPassword(); });
  $effect(() => {
    const remaining = tokenElevationRemaining(model.session);
    elevated = remaining > 0;
    if (remaining <= 0) return;
    const timer = window.setTimeout(() => { elevated = false; }, remaining);
    return () => window.clearTimeout(timer);
  });
  $effect(() => {
    if (!permitted || !desktop) { clearPassword(); clearDraft(); selected = ''; }
  });

  function currentReview(requireDesktop = true) {
    const { path, query, session } = controller.state;
    const authority = roleAuthority(session);
    return () => {
      const current = controller.state;
      return !!authority && mounted && (!requireDesktop || window.innerWidth >= 1100) &&
        document.visibilityState === 'visible' && current.sessionReady &&
        current.path === path && current.query === query && roleAuthority(current.session) === authority;
    };
  }
  function report(error: unknown) {
    const code = error instanceof APIError ? error.problem.code : error instanceof Error ? error.message : '';
    if (code === 'PRECONDITION_FAILED' || code === 'ROLE_REVIEW_CHANGED' || code === 'NOT_FOUND') {
      clearDraft();
      failure = t('The role or your authorization changed. Review the current record before submitting.', '角色或当前授权已变更，请重新审阅记录后提交。');
    } else if (code === 'ROLE_NAME_EXISTS') {
      failure = t('A role already uses this name.', '已有角色使用此名称。');
    } else if (code === 'LAST_LOCAL_ADMINISTRATOR') {
      failure = t('Keep an enabled local administrator with the required grants.', '请保留具备必要权限的已启用本地管理员。');
    } else if (code === 'CAPABILITY_CEILING_EXCEEDED') {
      clearDraft();
      failure = t('Review your current grants and the capabilities of this role.', '请核对当前授权及此角色的权限。');
    } else {
      failure = typeof code === 'string' && /^[A-Z0-9_]{1,100}$/.test(code) ? code : 'ROLE_OUTCOME_REVIEW_REQUIRED';
    }
  }
  async function authenticate(event: SubmitEvent) {
    event.preventDefault();
    if (!password || busy || model.busy || model.pending || !currentReview()()) return;
    const value = password;
    clearPassword();
    await controller.elevate(value);
  }
  async function reviewRole() {
    const path = roleChangePath(selected);
    const active = currentReview();
    if (!path || blocked || !active()) return;
    const id = selected;
    clearDraft();
    busy = true;
    outcome = '';
    failure = '';
    try {
      const role = checkedRole(await controller.api.read(path), id);
      if (!active() || selected !== id || mode !== 'edit') return;
      if (!role || !canReviewRole(controller.state.session, role)) throw new Error('ROLE_REVIEW_CHANGED');
      reviewed = role;
      name = role.name;
      scopes = [...role.capabilities];
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
    }
  }
  async function submit(event: SubmitEvent) {
    event.preventDefault();
    if (blocked || !plan || (mode === 'edit' && (!reviewed || !confirmed))) return;
    const active = currentReview();
    const current = reviewed;
    const input = plan.body;
    const path = plan.path;
    const approved = () => active() && elevated &&
      (!current || (confirmed && reviewed?.id === current.id && reviewed.revision === current.revision));
    if (!approved()) return;
    busy = true;
    outcome = '';
    failure = '';
    try {
      const result = current ? await controller.api.changeManagedRole(current, input, approved)
        : await controller.api.createManagedRole(input, approved);
      if (!active()) return;
      if (!roleResultID(path, result.resource_ref)) throw new Error('ROLE_OUTCOME_REVIEW_REQUIRED');
      clearDraft();
      selected = '';
      outcome = t('Role request acknowledged. Current records refreshed.', '角色请求已确认，正在更新当前记录。');
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      if (mounted) await controller.refresh();
    }
  }
  async function recover() {
    const pending = model.pending;
    if (!pending || !outstanding || busy || model.busy || !permitted) return;
    const active = currentReview(false);
    if (!active()) return;
    busy = true;
    outcome = '';
    failure = '';
    try {
      const receipt = await controller.api.recoverManagedRole(pending, active);
      if (!active()) return;
      if (!['accepted', 'completed'].includes(receipt.state) || !roleResultID(pending.path, receipt.resource_ref))
        throw new Error('ROLE_OUTCOME_REVIEW_REQUIRED');
      clearDraft();
      selected = '';
      outcome = t('Recovered the original role request receipt.', '已恢复原角色请求回执。');
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      if (mounted) await controller.refresh();
    }
  }
</script>

<svelte:window bind:innerWidth={width} onpagehide={clearPassword} />
<svelte:document onvisibilitychange={() => { if (document.visibilityState !== 'visible') clearPassword(); }} />

<section class="panel" aria-labelledby="role-actions-heading">
  <h2 id="role-actions-heading">{t('Role administration', '角色管理')}</h2>
  {#if permitted && outstanding}
    <button type="button" onclick={recover} disabled={busy || model.busy}>{t('Recover role request', '恢复角色请求')}</button>
  {/if}
  {#if !desktop}
    <p>{t('Use the desktop view to create or edit roles.', '请在桌面视图创建或编辑角色。')}</p>
  {:else if !permitted}
    <p>{t('Role administration requires permission to recover the original request.', '角色管理需要恢复原请求的权限。')}</p>
  {:else}
    {#if !elevated}
      <form onsubmit={authenticate}>
        <label for="roles-step-up">{t('Password for reauthentication', '重新验证密码')}</label>
        <input id="roles-step-up" type="password" autocomplete="current-password" required
          bind:this={passwordInput} bind:value={password} />
        <button type="submit" disabled={busy || model.busy || !!model.pending}>{t('Verify identity', '验证身份')}</button>
      </form>
    {/if}
    <form onsubmit={submit}>
      <fieldset disabled={blocked}>
        <legend>{t('Role create and edit', '创建与编辑角色')}</legend>
        <label for="roles-mode">{t('Action', '操作')}</label>
        <select id="roles-mode" bind:value={mode} onchange={() => { clearDraft(); selected = ''; }}>
          <option value="create">{t('Create role', '创建角色')}</option>
          <option value="edit">{t('Edit existing role', '编辑现有角色')}</option>
        </select>
        {#if mode === 'edit'}
          <label for="roles-target">{t('Role to review', '待审阅角色')}</label>
          <select id="roles-target" bind:value={selected} onchange={clearDraft}>
            <option value="">{t('Choose a role', '选择角色')}</option>
            {#each options as role (role.id)}<option value={role.id}>{role.name}</option>{/each}
          </select>
          <button type="button" onclick={reviewRole} disabled={!selected}>{t('Review current role', '审阅当前角色')}</button>
        {/if}
        {#if mode === 'create' || reviewed}
          <label for="roles-name">{t('Role name', '角色名称')}</label>
          <input id="roles-name" maxlength="256" bind:value={name} required oninput={() => { confirmed = false; }} />
          <details>
            <summary>{t('Capabilities', '权限')} · {scopes.length}</summary>
            <label for="roles-filter">{t('Filter capabilities', '筛选权限')}</label>
            <input id="roles-filter" maxlength="128" bind:value={scopeFilter} />
            <ul class="role-capabilities">
              {#each availableScopes as scope (scope)}
                <li><label class="check"><input type="checkbox" checked={scopes.includes(scope)}
                  onchange={(event) => changeScope(scope, event.currentTarget.checked)} /> <span class="mono">{scope}</span></label></li>
              {/each}
            </ul>
          </details>
          {#if reviewed && changes && plan}
            {#if name !== reviewed.name}<p>{reviewed.name} → {name}</p>{/if}
            {#if changes.added.length}<p>{t('Added capabilities', '新增权限')} · {changes.added.join(', ')}</p>{/if}
            {#if changes.removed.length}<p>{t('Removed capabilities', '移除权限')} · {changes.removed.join(', ')}</p>{/if}
            <label class="check"><input type="checkbox" bind:checked={confirmed} />
              {t('Apply these changes to every account assigned this role, including this account if applicable.',
                 '将这些变更应用到使用此角色的所有账号，包括分配了此角色的当前账号。')}</label>
          {/if}
          <button class="primary" type="submit" disabled={!plan || (mode === 'edit' && !confirmed)}>
            {mode === 'create' ? t('Create role', '创建角色') : t('Save role changes', '保存角色变更')}
          </button>
        {/if}
      </fieldset>
    </form>
  {/if}
  {#if failure}<p class="notice warning" role="alert">{failure}</p>{/if}
  {#if outcome}<p class="notice" role="status">{outcome}</p>{/if}
</section>

<style>
  .role-capabilities {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(15rem, 1fr));
    list-style: none;
    margin-block: 0.5rem;
    padding: 0;
    gap: 0.25rem 1rem;
  }
</style>
