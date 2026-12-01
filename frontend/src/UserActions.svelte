<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { Role, Session, User } from '../../clients/typescript/public-v1.generated';
  import { APIError } from './api';
  import { canReadSecurity, checkedSecurityPage, securityEndpoint } from './administration';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';
  import { tokenElevationRemaining as elevationRemaining } from './token-actions';
  import {
    canAssignRole, canOperateUsers, checkedUser, userChangeID, userChangePath,
    userCreatePath, validCreateUser, validUserStatus,
  } from './user-actions';

  let { model, users, locale }: { model: Model; users: readonly User[]; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let width = $state(window.innerWidth);
  const desktop = $derived(width >= 1100);
  const permitted = $derived(model.sessionReady && canOperateUsers(model.session));
  const rolePermission = $derived(model.sessionReady && canReadSecurity(model.session, 'roles'));
  const outstanding = $derived(model.pending?.path === userCreatePath || !!model.pending && !!userChangeID(model.pending.path));
  let mounted = true;
  let elevated = $state(false);
  let busy = $state(false);
  let working = $state('');
  let message = $state('');
  let failure = $state('');
  let stepUp = $state('');
  let initialPassword = $state('');
  let passwordBox: HTMLInputElement | undefined = $state();
  let stepUpBox: HTMLInputElement | undefined = $state();
  let username = $state('');
  let roles = $state<Role[]>([]);
  let assigned = $state<string[]>([]);
  let roleFilter = $state('');
  let appliedRoleFilter = $state('');
  let roleCursor = $state('');
  let nextRoleCursor = $state('');
  let roleState = $state<'idle' | 'loading' | 'ready' | 'unavailable'>('idle');
  let selected = $state('');
  let reviewed = $state<User | null>(null);
  let confirmed = $state(false);
  const writeBlocked = $derived(!desktop || !permitted || !elevated || busy || model.busy || !!model.pending);
  const createRolesReady = $derived(assigned.every((id) => rolePermission &&
    roles.some((role) => role.id === id && canAssignRole(model.session, role))));
  const createInput = $derived({ username, password: initialPassword, role_ids: [...assigned] });
  const canCreate = $derived(createRolesReady && validCreateUser(createInput, model.session));
  const ownAccount = $derived(reviewed?.id === model.session?.principal_id);

  function clearPasswords() {
    if (stepUpBox) stepUpBox.value = '';
    if (passwordBox) passwordBox.value = '';
    stepUp = '';
    initialPassword = '';
  }
  onDestroy(() => { mounted = false; clearPasswords(); });
  $effect(() => {
    const remaining = elevationRemaining(model.session);
    elevated = remaining > 0;
    if (remaining <= 0) return;
    const timer = window.setTimeout(() => { elevated = false; }, remaining);
    return () => window.clearTimeout(timer);
  });
  $effect(() => {
    if (!permitted || !desktop) clearPasswords();
    if (!rolePermission) {
      roles = [];
      assigned = [];
      roleState = 'idle';
      nextRoleCursor = '';
    }
  });

  function authority(session: Session | null) {
    return session ? JSON.stringify([
      session.principal_id, session.csrf_token, session.request_epochs.management, session.effective_capabilities,
    ]) : '';
  }
  function currentReview(requireDesktop = true) {
    const initial = controller.state;
    const identity = authority(initial.session);
    return () => {
      const current = controller.state;
      return mounted && (!requireDesktop || window.innerWidth >= 1100) && document.visibilityState === 'visible' &&
        current.sessionReady && canOperateUsers(current.session) && current.path === initial.path &&
        current.query === initial.query && authority(current.session) === identity;
    };
  }
  function report(error: unknown) {
    const code = error instanceof APIError ? error.problem.code : undefined;
    if (code === 'LAST_LOCAL_ADMINISTRATOR') {
      failure = t('Keep at least one enabled local administrator.', '至少保留一名已启用的本地管理员。');
    } else if (code === 'PRECONDITION_FAILED') {
      reviewed = null;
      confirmed = false;
      failure = t('The account changed. Review its current record before submitting again.', '账号已变更，请查看当前记录后重新提交。');
    } else if (code === 'CAPABILITY_CEILING_EXCEEDED' || code === 'ROLE_NOT_FOUND') {
      roleState = 'idle';
      roles = [];
      assigned = [];
      failure = t('Review your current grants and the role records before submitting again.', '请核对当前授权和角色记录后重新提交。');
    } else {
      failure = typeof code === 'string' && /^[A-Z0-9_]{1,100}$/.test(code) ? code : 'USER_OUTCOME_REVIEW_REQUIRED';
    }
  }
  async function authenticate(event: SubmitEvent) {
    event.preventDefault();
    if (model.busy || busy || model.pending || !currentReview()()) return;
    const password = stepUp;
    clearPasswords();
    await controller.elevate(password);
  }
  async function loadRoles(filter: string, cursor = '') {
    if (!rolePermission || roleState === 'loading') return;
    const active = currentReview();
    if (!active()) return;
    roleState = 'loading';
    roles = [];
    assigned = [];
    appliedRoleFilter = filter;
    roleCursor = cursor;
    nextRoleCursor = '';
    try {
      const query = new URLSearchParams({ filter, cursor });
      const received = checkedSecurityPage('roles', await controller.api.read(securityEndpoint('roles', `?${query}`)));
      if (!active() || !canReadSecurity(controller.state.session, 'roles')) return;
      if (received?.kind !== 'roles') throw new Error('ROLE_RESPONSE_INVALID');
      roles = received.data.items.filter((role) => canAssignRole(controller.state.session, role));
      nextRoleCursor = received.data.next_cursor ?? '';
      roleState = 'ready';
    } catch {
      if (active()) roleState = 'unavailable';
    } finally {
      if (mounted && roleState === 'loading') roleState = 'idle';
    }
  }
  async function reviewUser() {
    const path = userChangePath(selected);
    const active = currentReview();
    if (!path || busy || model.busy || !active()) return;
    const expected = selected;
    reviewed = null;
    confirmed = false;
    busy = true;
    working = 'review';
    failure = '';
    try {
      const user = checkedUser(await controller.api.read(path), expected);
      if (!active() || selected !== expected) return;
      if (!user) throw new Error('USER_RESPONSE_INVALID');
      reviewed = user;
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      working = '';
    }
  }
  async function create(event: SubmitEvent) {
    event.preventDefault();
    if (writeBlocked || !canCreate) return;
    const active = currentReview();
    const input = createInput;
    clearPasswords();
    busy = true;
    working = 'create';
    failure = '';
    message = '';
    try {
      const result = await controller.api.createLocalUser(input, active);
      if (!active()) return;
      message = t(`User ${result.resource_ref?.id} created. Refreshing user records.`, `用户 ${result.resource_ref?.id} 已创建，正在刷新用户记录。`);
      username = '';
      assigned = [];
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      working = '';
      await controller.refresh();
    }
  }
  async function changeStatus(event: SubmitEvent) {
    event.preventDefault();
    if (writeBlocked || !confirmed || !reviewed) return;
    const target = reviewed;
    const disabled = !target.disabled;
    if (!validUserStatus(target, disabled, model.session)) return;
    const active = currentReview();
    busy = true;
    working = 'status';
    failure = '';
    message = '';
    try {
      await controller.api.setUserDisabled(target, disabled, () => active() && reviewed?.revision === target.revision);
      if (!active()) return;
      message = disabled ? t('Account disabled. Refreshing user records.', '账号已停用，正在刷新用户记录。')
        : t('Account enabled. Refreshing user records.', '账号已启用，正在刷新用户记录。');
      reviewed = null;
      confirmed = false;
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      working = '';
      await controller.refresh();
    }
  }
  async function recover() {
    if (!outstanding || busy || model.busy || !permitted) return;
    const active = currentReview(false);
    busy = true;
    working = 'recover';
    failure = '';
    message = '';
    try {
      const receipt = await controller.api.recover();
      if (!active()) return;
      if (['accepted', 'completed'].includes(receipt.state) && receipt.resource_ref?.kind === 'user') {
        message = t(`Recovered original receipt for user ${receipt.resource_ref.id}.`, `已恢复用户 ${receipt.resource_ref.id} 的原请求回执。`);
        reviewed = null;
        confirmed = false;
      } else failure = 'USER_OUTCOME_REVIEW_REQUIRED';
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      working = '';
      await controller.refresh();
    }
  }
</script>

<svelte:window bind:innerWidth={width} onpagehide={clearPasswords} />
<svelte:document onvisibilitychange={() => { if (document.visibilityState !== 'visible') clearPasswords(); }} />

<section class="panel" aria-labelledby="user-actions-heading">
  <h2 id="user-actions-heading">{t('User administration', '用户管理')}</h2>
  {#if permitted && outstanding}
    <div class="notice">
      <button type="button" onclick={recover} disabled={busy || model.busy}>{t('Recover user request', '恢复用户请求')}</button>
    </div>
  {/if}
  {#if !desktop}
    <p>{t('Use the desktop view to create users or change account status.', '请在桌面视图创建用户或变更账号状态。')}</p>
  {:else if !permitted}
    <p>{t('User administration requires permission to recover the original request.', '用户管理需要恢复原请求的权限。')}</p>
  {:else}
    {#if !elevated}
      <form onsubmit={authenticate}>
        <label for="users-step-up">{t('Password for reauthentication', '重新验证密码')}</label>
        <input id="users-step-up" type="password" autocomplete="current-password" bind:this={stepUpBox} bind:value={stepUp} required />
        <button type="submit" disabled={busy || model.busy || !!model.pending}>{t('Verify identity', '验证身份')}</button>
      </form>
    {/if}
    <div class="columns">
      <form onsubmit={create}>
        <fieldset disabled={writeBlocked}>
          <legend>{t('Create local user', '创建本地用户')}</legend>
          <label for="users-new-name">{t('New username', '新用户名')}</label>
          <input id="users-new-name" maxlength="128" autocomplete="off" bind:value={username} required />
          <label for="users-new-password">{t('Initial password', '初始密码')}</label>
          <input id="users-new-password" type="password" maxlength="1024" autocomplete="new-password"
            bind:this={passwordBox} bind:value={initialPassword} required aria-describedby="users-password-policy" />
          <small id="users-password-policy">{t('Use 12 to 1,024 UTF-8 bytes.', '请输入 12 至 1,024 个 UTF-8 字节。')}</small>
          {#if rolePermission}
            <details>
              <summary>{t('Initial roles', '初始角色')} · {assigned.length}</summary>
              <label for="users-role-filter">{t('Find assignable roles', '搜索可分配角色')}</label>
              <input id="users-role-filter" maxlength="128" bind:value={roleFilter} />
              <button type="button" onclick={() => loadRoles(roleFilter.trim())}>{t('Find roles', '查找角色')}</button>
              {#if roleState === 'loading'}<p role="status">{t('Loading roles…', '正在加载角色…')}</p>{/if}
              {#if roleState === 'unavailable'}<p role="status">{t('Role choices are unavailable.', '无法获取角色选项。')}</p>{/if}
              {#if roleState === 'ready' && roles.length === 0}<p role="status">{t('No assignable roles on this page.', '本页没有可分配的角色。')}</p>{/if}
              {#each roles as role (role.id)}
                <label class="check"><input type="checkbox" bind:group={assigned} value={role.id} /> {role.name}</label>
              {/each}
              {#if roleCursor || nextRoleCursor}
                <p>{t('Selecting a different page clears this page’s role selection.', '切换分页会清除本页的角色选择。')}</p>
                {#if roleCursor}<button type="button" onclick={() => loadRoles(appliedRoleFilter)}>{t('First role page', '角色第一页')}</button>{/if}
                {#if nextRoleCursor}<button type="button" onclick={() => loadRoles(appliedRoleFilter, nextRoleCursor)}>{t('Next role page', '角色下一页')}</button>{/if}
              {/if}
            </details>
          {/if}
          {#if assigned.length === 0}<p class="muted">{t('Initial roles · none selected', '初始角色 · 未选择')}</p>{/if}
          <button class="primary" type="submit" disabled={!canCreate}>{t('Create user', '创建用户')}</button>
        </fieldset>
      </form>

      <form onsubmit={changeStatus}>
        <fieldset disabled={writeBlocked}>
          <legend>{t('Change account status', '变更账号状态')}</legend>
          <label for="users-status-target">{t('Account to review', '待审阅账号')}</label>
          <select id="users-status-target" bind:value={selected} onchange={() => { reviewed = null; confirmed = false; }}>
            <option value="">{t('Choose a user', '选择用户')}</option>
            {#each users as user (user.id)}<option value={user.id}>{user.username}</option>{/each}
          </select>
          <button type="button" disabled={!selected} onclick={reviewUser}>{t('Review current account', '审阅当前账号')}</button>
          {#if reviewed}
            <p>{reviewed.username} · {reviewed.disabled ? t('Disabled', '已停用') : t('Enabled', '已启用')}</p>
            <p class="mono">{reviewed.id}</p>
            <p>{t('Current role assignments', '当前角色分配')} · {reviewed.role_ids.length}</p>
            {#if ownAccount}
              <p>{t('An administrator with a separate session can disable this account and recover its receipt.', '请由持有独立会话的管理员停用此账号并恢复回执。')}</p>
            {:else}
              <label class="check"><input type="checkbox" bind:checked={confirmed} />
                {reviewed.disabled ? t('Confirm enabling this account.', '确认启用此账号。')
                  : t('Confirm disabling this account and invalidating its sessions and tokens.', '确认停用此账号并使其会话及令牌失效。')}
              </label>
              <button type="submit" disabled={!confirmed}>{reviewed.disabled ? t('Enable account', '启用账号') : t('Disable account', '停用账号')}</button>
            {/if}
          {/if}
        </fieldset>
      </form>
    </div>
  {/if}
  {#if working}<p class="muted" role="status">{t('Waiting for the management service…', '正在等待管理服务…')}</p>{/if}
  {#if failure}<p class="notice warning" role="alert">{failure}</p>{/if}
  {#if message}<p class="notice" role="status">{message}</p>{/if}
</section>

<style>
  .columns form { min-width: 0; }
  .columns label { margin-block-end: 0; }
  .columns button, form > button { margin-block-start: 0.75rem; }
  details { margin-block-start: 0.5rem; }
</style>
