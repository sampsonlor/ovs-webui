<script lang="ts">
  import { onDestroy, tick } from 'svelte';
  import type { Accepted, Role, Session, User } from '../../clients/typescript/public-v1.generated';
  import { APIError } from './api';
  import { canReadSecurity, checkedSecurityPage, securityEndpoint } from './administration';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';
  import { tokenElevationRemaining as elevationRemaining } from './token-actions';
  import {
    canAssignRole, canOperateUsers, checkedUser, userChangeID, userChangePath,
    userCreatePath, userPasswordID, validCreateUser, validUserPasswordReset, validUserRoleUpdate, validUserStatus,
  } from './user-actions';

  let { model, users, locale }: { model: Model; users: readonly User[]; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let width = $state(window.innerWidth);
  const desktop = $derived(width >= 1100);
  const permitted = $derived(model.sessionReady && canOperateUsers(model.session));
  const rolePermission = $derived(model.sessionReady && canReadSecurity(model.session, 'roles'));
  const outstanding = $derived(!!model.pending && (
    model.pending.path === userCreatePath || !!userChangeID(model.pending.path) || !!userPasswordID(model.pending.path)));
  let mounted = true;
  let elevated = $state(false);
  let busy = $state(false);
  let working = $state('');
  let message = $state('');
  let failure = $state('');
  let stepUp = $state('');
  let initialPassword = $state('');
  let resetPassword = $state('');
  let passwordBox: HTMLInputElement | undefined = $state();
  let stepUpBox: HTMLInputElement | undefined = $state();
  let resetPasswordBox: HTMLInputElement | undefined = $state();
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
  let reviewCycle = 0;
  type ReviewAction = 'status' | 'roles' | 'password';
  let reviewAction = $state<ReviewAction>('status');
  let targetRoleFilter = $state('');
  let appliedTargetRoleFilter = $state('');
  let targetRoleCursor = $state('');
  let nextTargetRoleCursor = $state('');
  let targetRoleState = $state<'idle' | 'loading' | 'ready' | 'unavailable'>('idle');
  let targetRoleChoices = $state<Role[]>([]);
  let targetRoleRecords = $state<Record<string, Role>>({});
  let editedRoleIDs = $state<string[]>([]);
  const writeBlocked = $derived(!desktop || !permitted || !elevated || busy || model.busy || !!model.pending);
  const createRolesReady = $derived(assigned.every((id) => rolePermission &&
    roles.some((role) => role.id === id && canAssignRole(model.session, role))));
  const createInput = $derived({ username, password: initialPassword, role_ids: [...assigned] });
  const canCreate = $derived(createRolesReady && validCreateUser(createInput, model.session));
  const ownAccount = $derived(reviewed?.id === model.session?.principal_id);
  const roleDraftReady = $derived(!!reviewed && validUserRoleUpdate(reviewed, editedRoleIDs, model.session) &&
    editedRoleIDs.every((id) => {
      const record = targetRoleRecords[id];
      return record ? canAssignRole(model.session, record) : reviewed?.role_ids.includes(id);
    }));
  const canResetPassword = $derived(!!reviewed && validUserPasswordReset(reviewed, resetPassword, model.session));

  function clearResetPassword() {
    if (resetPasswordBox) resetPasswordBox.value = '';
    resetPassword = '';
  }
  function clearPasswords() {
    if (stepUpBox) stepUpBox.value = '';
    if (passwordBox) passwordBox.value = '';
    stepUp = '';
    initialPassword = '';
    clearResetPassword();
  }
  function clearRoleDraft() {
    targetRoleFilter = '';
    appliedTargetRoleFilter = '';
    targetRoleCursor = '';
    nextTargetRoleCursor = '';
    targetRoleState = 'idle';
    targetRoleChoices = [];
    targetRoleRecords = {};
    editedRoleIDs = [];
  }
  function clearReview() {
    reviewCycle += 1;
    reviewed = null;
    confirmed = false;
    reviewAction = 'status';
    clearRoleDraft();
    clearResetPassword();
  }
  onDestroy(() => { mounted = false; clearPasswords(); });
  $effect(() => {
    const remaining = elevationRemaining(model.session);
    elevated = remaining > 0;
    if (remaining <= 0) return;
    const timer = window.setTimeout(() => {
      elevated = false;
      clearPasswords();
    }, remaining);
    return () => window.clearTimeout(timer);
  });
  $effect(() => {
    if (!permitted || !desktop) {
      clearPasswords();
      clearReview();
    }
    if (!rolePermission) {
      roles = [];
      assigned = [];
      roleState = 'idle';
      nextRoleCursor = '';
      if (reviewAction === 'roles') clearReview();
    }
  });

  function authority(session: Session | null) {
    return session ? JSON.stringify([
      session.principal_id, session.csrf_token, session.request_epochs.management, session.effective_capabilities,
    ]) : '';
  }
  const reviewedAuthority = $derived(authority(model.session));
  let lastAuthority = '';
  $effect(() => {
    if (lastAuthority && reviewedAuthority !== lastAuthority) clearReview();
    lastAuthority = reviewedAuthority;
  });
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
      clearReview();
      failure = t('The account changed. Review its current record before submitting again.', '账号已变更，请查看当前记录后重新提交。');
    } else if (code === 'CAPABILITY_CEILING_EXCEEDED' || code === 'ROLE_NOT_FOUND') {
      roleState = 'idle';
      roles = [];
      assigned = [];
      clearReview();
      failure = code === 'CAPABILITY_CEILING_EXCEEDED'
        ? t('The current account or requested roles exceed your grants. Review the account and roles before submitting again.',
            '当前账号或拟分配角色超出你的授权范围，请核对账号和角色后再提交。')
        : t('Review the current account and role records before submitting again.', '请核对当前账号和角色记录后再提交。');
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
      const page = await readRolePage(filter, cursor);
      if (!active() || !canReadSecurity(controller.state.session, 'roles')) return;
      roles = page.items.filter((role) => canAssignRole(controller.state.session, role));
      nextRoleCursor = page.next_cursor ?? '';
      roleState = 'ready';
    } catch {
      if (active()) roleState = 'unavailable';
    } finally {
      if (mounted && roleState === 'loading') roleState = 'idle';
    }
  }
  async function readRolePage(filter: string, cursor: string) {
    const query = new URLSearchParams({ filter, cursor });
    const received = checkedSecurityPage('roles', await controller.api.read(securityEndpoint('roles', `?${query}`)));
    if (received?.kind !== 'roles') throw new Error('ROLE_RESPONSE_INVALID');
    return received.data;
  }
  function sameReview(target: User, mode: ReviewAction) {
    const active = currentReview();
    const cycle = reviewCycle;
    return () => active() && reviewCycle === cycle && selected === target.id && reviewed?.id === target.id &&
      reviewed.revision === target.revision && reviewAction === mode;
  }
  async function openReviewAction(mode: ReviewAction) {
    if (writeBlocked || !reviewed || ownAccount || (mode === 'roles' && !rolePermission)) return;
    reviewCycle += 1;
    const cycle = reviewCycle;
    confirmed = false;
    failure = '';
    clearResetPassword();
    clearRoleDraft();
    reviewAction = mode;
    if (mode === 'roles') editedRoleIDs = [...reviewed.role_ids];
    const focus = mode === 'roles' ? 'users-assignment-filter' : mode === 'password' ? 'users-reset-password' : 'users-status-target';
    await tick();
    if (mounted && cycle === reviewCycle) document.getElementById(focus)?.focus();
  }
  async function loadTargetRoles(filter: string, cursor = '') {
    const target = reviewed;
    if (!target || !rolePermission || writeBlocked || reviewAction !== 'roles' || targetRoleState === 'loading') return;
    const stillCurrent = sameReview(target, 'roles');
    if (!stillCurrent()) return;
    targetRoleState = 'loading';
    targetRoleChoices = [];
    appliedTargetRoleFilter = filter;
    targetRoleCursor = cursor;
    nextTargetRoleCursor = '';
    try {
      const page = await readRolePage(filter, cursor);
      if (!stillCurrent() || !canReadSecurity(controller.state.session, 'roles')) return;
      const records = { ...targetRoleRecords };
      for (const role of page.items) records[role.id] = role;
      targetRoleRecords = records;
      targetRoleChoices = page.items.filter((role) => canAssignRole(controller.state.session, role));
      nextTargetRoleCursor = page.next_cursor ?? '';
      targetRoleState = 'ready';
    } catch {
      if (stillCurrent()) targetRoleState = 'unavailable';
    } finally {
      if (stillCurrent() && targetRoleState === 'loading') targetRoleState = 'idle';
    }
  }
  function editRoleID(id: string, checked: boolean) {
    if (writeBlocked || !rolePermission || reviewAction !== 'roles') return;
    if (checked) {
      const record = targetRoleRecords[id];
      if (!record || !canAssignRole(model.session, record) || editedRoleIDs.includes(id) || editedRoleIDs.length >= 64) return;
      editedRoleIDs = [...editedRoleIDs, id];
    } else {
      editedRoleIDs = editedRoleIDs.filter((role) => role !== id);
    }
    confirmed = false;
  }
  async function reviewUser() {
    const path = userChangePath(selected);
    const active = currentReview();
    if (!path || busy || model.busy || !active()) return;
    const expected = selected;
    clearReview();
    const cycle = reviewCycle;
    busy = true;
    working = 'review';
    failure = '';
    try {
      const user = checkedUser(await controller.api.read(path), expected);
      if (!active() || selected !== expected || reviewCycle !== cycle) return;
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
  async function changeReviewedAccount(event: SubmitEvent) {
    event.preventDefault();
    if (writeBlocked || !confirmed || !reviewed) return;
    const target = reviewed;
    const mode = reviewAction;
    const stillCurrent = sameReview(target, mode);
    if (!stillCurrent()) return;
    let submit: () => Promise<Accepted>;
    let completed: string;
    if (mode === 'roles') {
      if (!roleDraftReady || targetRoleState === 'loading') return;
      const roleIDs = [...editedRoleIDs];
      submit = () => controller.api.setUserRoles(target, roleIDs, stillCurrent);
      completed = t('Role assignments updated. Refreshing user records.', '角色分配已更新，正在刷新用户记录。');
    } else if (mode === 'password') {
      if (!canResetPassword) return;
      const password = resetPassword;
      submit = () => controller.api.resetLocalUserPassword(target, password, stillCurrent);
      completed = t('Password reset. Refreshing user records.', '密码已重置，正在刷新用户记录。');
    } else {
      const disabled = !target.disabled;
      if (!validUserStatus(target, disabled, model.session)) return;
      submit = () => controller.api.setUserDisabled(target, disabled, stillCurrent);
      completed = disabled ? t('Account disabled. Refreshing user records.', '账号已停用，正在刷新用户记录。')
        : t('Account enabled. Refreshing user records.', '账号已启用，正在刷新用户记录。');
    }
    clearResetPassword();
    busy = true;
    working = mode;
    failure = '';
    message = '';
    try {
      await submit();
      if (!stillCurrent()) return;
      message = completed;
      clearReview();
    } catch (error) {
      if (stillCurrent()) report(error);
    } finally {
      busy = false;
      working = '';
      await controller.refresh();
    }
  }
  async function recover() {
    const pending = model.pending;
    if (!pending || !outstanding || busy || model.busy || !permitted) return;
    const active = currentReview(false);
    busy = true;
    working = 'recover';
    failure = '';
    message = '';
    try {
      const receipt = await controller.api.recoverManagedUser(pending, active);
      if (!active()) return;
      if (['accepted', 'completed'].includes(receipt.state) && receipt.resource_ref?.kind === 'user') {
        message = t(`Recovered original receipt for user ${receipt.resource_ref.id}.`, `已恢复用户 ${receipt.resource_ref.id} 的原请求回执。`);
        clearReview();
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

      <form onsubmit={changeReviewedAccount}>
        <fieldset disabled={writeBlocked}>
          <legend>{t('Review an existing account', '审阅已有账号')}</legend>
          <label for="users-status-target">{t('Account to review', '待审阅账号')}</label>
          <select id="users-status-target" bind:value={selected} onchange={clearReview}>
            <option value="">{t('Choose a user', '选择用户')}</option>
            {#each users as user (user.id)}<option value={user.id}>{user.username}</option>{/each}
          </select>
          <button type="button" disabled={!selected} onclick={reviewUser}>{t('Review current account', '审阅当前账号')}</button>
          {#if reviewed}
            <p>{reviewed.username} · {reviewed.disabled ? t('Disabled', '已停用') : t('Enabled', '已启用')}</p>
            <p class="mono">{reviewed.id}</p>
            <p>{t('Current role assignments', '当前角色分配')} · {reviewed.role_ids.length}</p>
            {#if rolePermission && reviewed.new_session_capabilities}
              <details>
                <summary>{t('Capabilities for new sessions', '新会话可用权限')}</summary>
                {#if reviewed.disabled}
                  <p>{t('This account is disabled and cannot sign in.', '此账号已停用，无法登录。')}</p>
                {:else if !reviewed.new_session_capabilities.length}
                  <p>{t('No capabilities are assigned for new sessions.', '新会话暂无分配的权限。')}</p>
                {:else}
                  <p>{t('Based on current roles. Existing sessions and API tokens have their own grant limits.', '根据当前角色计算。现有会话和 API 令牌受各自的授权范围限制。')}</p>
                  <ul class="mono">
                    {#each reviewed.new_session_capabilities as capability (capability)}<li>{capability}</li>{/each}
                  </ul>
                {/if}
              </details>
            {/if}
            {#if ownAccount}
              <p>{t('Use a separate administrator account to change this account and recover its receipt.', '请使用另一个管理员账号变更此账号并恢复回执。')}</p>
            {:else if reviewAction === 'status'}
              <label class="check"><input type="checkbox" bind:checked={confirmed} />
                {reviewed.disabled ? t('Confirm enabling this account.', '确认启用此账号。')
                  : t('Confirm disabling this account and invalidating its sessions and tokens.', '确认停用此账号并使其会话及令牌失效。')}
              </label>
              <button type="submit" disabled={!confirmed}>{reviewed.disabled ? t('Enable account', '启用账号') : t('Disable account', '停用账号')}</button>
              <div class="actions">
                {#if rolePermission}
                  <button type="button" onclick={() => openReviewAction('roles')}>{t('Edit role assignments', '编辑角色分配')}</button>
                {/if}
                <button type="button" onclick={() => openReviewAction('password')}>{t('Reset account password', '重置账号密码')}</button>
              </div>
            {:else}
              <button type="button" onclick={() => openReviewAction('status')}>{t('Return to account status', '返回账号状态')}</button>
              {#if reviewAction === 'roles'}
                <h3>{t('Edit role assignments', '编辑角色分配')}</h3>
                <label for="users-assignment-filter">{t('Find roles to assign', '搜索待分配角色')}</label>
                <input id="users-assignment-filter" maxlength="128" bind:value={targetRoleFilter}
                  onkeydown={(event) => {
                    if (event.key !== 'Enter' || event.isComposing) return;
                    event.preventDefault();
                    void loadTargetRoles(targetRoleFilter.trim());
                  }} />
                <button type="button" disabled={targetRoleState === 'loading'} onclick={() => loadTargetRoles(targetRoleFilter.trim())}>
                  {t('Find roles for account', '查找账号角色')}
                </button>
                {#if targetRoleState === 'loading'}
                  <p role="status">{t('Loading assignable roles…', '正在加载可分配角色…')}</p>
                {:else if targetRoleState === 'unavailable'}
                  <p role="status">{t('Role choices are unavailable. Search again to reload them.', '无法获取角色选项，请重新搜索。')}</p>
                {:else if targetRoleState === 'ready' && targetRoleChoices.length === 0}
                  <p role="status">{t('No assignable roles on this page.', '本页没有可分配的角色。')}</p>
                {/if}
                {#each targetRoleChoices as role (role.id)}
                  <label class="check">
                    <input type="checkbox" checked={editedRoleIDs.includes(role.id)}
                      disabled={!editedRoleIDs.includes(role.id) && editedRoleIDs.length >= 64}
                      onchange={(event) => editRoleID(role.id, event.currentTarget.checked)} /> {role.name}
                  </label>
                {/each}
                {#if targetRoleCursor || nextTargetRoleCursor}
                  <div class="actions">
                    {#if targetRoleCursor}<button type="button" onclick={() => loadTargetRoles(appliedTargetRoleFilter)}>{t('First assignable role page', '可分配角色第一页')}</button>{/if}
                    {#if nextTargetRoleCursor}<button type="button" onclick={() => loadTargetRoles(appliedTargetRoleFilter, nextTargetRoleCursor)}>{t('Next assignable role page', '可分配角色下一页')}</button>{/if}
                  </div>
                {/if}
                <h4>{t('Proposed role assignments', '拟分配角色')}</h4>
                <p>{t('Selections stay in this list when you search or change pages.', '搜索或换页时，所选角色保留在此列表中。')}</p>
                {#if editedRoleIDs.length === 0}
                  <p class="muted">{t('No roles selected.', '未选择角色。')}</p>
                {:else}
                  <ul>
                    {#each editedRoleIDs as id (id)}
                      <li>
                        {targetRoleRecords[id]?.name ?? t('Role name unavailable', '角色名称不可用')}
                        <small class="mono">{id}</small>
                        <button type="button" onclick={() => editRoleID(id, false)}
                          aria-label={t(`Remove assignment ${targetRoleRecords[id]?.name ?? id}`, `移除角色分配 ${targetRoleRecords[id]?.name ?? id}`)}>
                          {t('Remove', '移除')}
                        </button>
                        {#if targetRoleRecords[id] && !canAssignRole(model.session, targetRoleRecords[id])}
                          <small>{t('Outside your assignment scope.', '超出你的可分配范围。')}</small>
                        {/if}
                      </li>
                    {/each}
                  </ul>
                {/if}
                <label class="check"><input type="checkbox" bind:checked={confirmed} />
                  {t('Confirm replacing these role assignments.', '确认替换这些角色分配。')}
                </label>
                <button type="submit" disabled={!confirmed || !roleDraftReady || targetRoleState === 'loading'}>{t('Save role assignments', '保存角色分配')}</button>
              {:else}
                <h3>{t('Reset account password', '重置账号密码')}</h3>
                <label for="users-reset-password">{t('New account password', '新账号密码')}</label>
                <input id="users-reset-password" type="password" maxlength="1024" autocomplete="new-password"
                  bind:this={resetPasswordBox} bind:value={resetPassword} required aria-describedby="users-reset-password-policy" />
                <small id="users-reset-password-policy">{t('Use 12 to 1,024 UTF-8 bytes.', '请输入 12 至 1,024 个 UTF-8 字节。')}</small>
                <label class="check"><input type="checkbox" bind:checked={confirmed} />
                  {t('Confirm resetting the password and invalidating sessions and tokens.', '确认重置密码并使该账号的会话和令牌失效。')}
                </label>
                <button type="submit" disabled={!confirmed || !canResetPassword}>{t('Reset password', '重置密码')}</button>
              {/if}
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
