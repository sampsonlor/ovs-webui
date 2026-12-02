<script lang="ts">
  import Link from './Link.svelte';
  import { controller, navigate, type Model } from './model';
  import {
    canReadSecurity, securityKind, securityQuery, securityTitle, securityURL, userAccessRoute,
  } from './administration';
  import { formatTime, label, type Locale } from './preferences';
  import RoleActions from './RoleActions.svelte';
  import TokenActions from './TokenActions.svelte';
  import UserActions from './UserActions.svelte';
  import TLSEnrollment from './TLSEnrollment.svelte';

  let { model, locale, expert }: { model: Model; locale: Locale; expert: boolean } = $props();
  const kind = $derived(securityKind(model.path, model.query));
  const routeQuery = $derived(model.query);
  const query = $derived(securityQuery(routeQuery));
  const selected = $derived(model.sessionReady && model.security.status === 'ready' &&
    !!kind && model.security.value?.kind === kind && canReadSecurity(model.session, kind)
      ? model.security.value : null);
  const t = (en: string, zh: string) => label(locale, en, zh);
  let filter = $state('');
  $effect(() => { filter = query.filter; });
  function applyFilter(event: SubmitEvent) {
    event.preventDefault();
    if (kind) navigate(securityURL(kind, filter.trim()));
  }
  function tokenState(revoked: boolean, expiry: string) {
    if (revoked) return t('Revoked', '已撤销');
    const end = Date.parse(expiry);
    const now = Date.parse(model.session?.server_time ?? '');
    if (!Number.isFinite(end) || !Number.isFinite(now)) return t('Unknown', '未知');
    return end <= now ? t('Expired', '已过期') : t('Issued', '已签发');
  }
</script>

{#if kind}
  <header class="page-heading">
    <div>
      <h1>{model.path === userAccessRoute ? t('Users & Roles', '用户与角色') : securityTitle(locale, kind)}</h1>
    </div>
    <button type="button" onclick={() => controller.refresh()} disabled={!model.sessionReady}>
      {t('Refresh', '刷新')}
    </button>
  </header>
  {#if model.path === userAccessRoute && model.sessionReady}
    <nav class="actions" aria-label={t('Access directory', '访问管理目录')}>
      {#each ['users', 'roles'] as option}
        {#if (option === 'users' || option === 'roles') && canReadSecurity(model.session, option)}
          <Link href={securityURL(option)} current={option === kind}>{securityTitle(locale, option)}</Link>
        {/if}
      {/each}
    </nav>
  {/if}

  {#if model.sessionReady && canReadSecurity(model.session, kind)}
    <form class="panel" onsubmit={applyFilter}>
      <label>{t('Filter by name', '按名称筛选')}<input bind:value={filter} maxlength="128" /></label>
      <button type="submit">{t('Filter', '筛选')}</button>
    </form>
  {/if}

  {#if kind === 'tokens' && model.sessionReady && canReadSecurity(model.session, 'tokens')}
    {#key (model.session?.principal_id ?? '') + model.query}
      <TokenActions {model} {locale} tokens={selected?.kind === 'tokens' ? selected.data.items : []} />
    {/key}
  {/if}
  {#if kind === 'users' && model.sessionReady && canReadSecurity(model.session, 'users')}
    {#key (model.session?.principal_id ?? '') + model.query}
      <UserActions {model} {locale} users={selected?.kind === 'users' ? selected.data.items : []} />
    {/key}
  {/if}
  {#if kind === 'roles' && model.sessionReady && canReadSecurity(model.session, 'roles')}
    {#key (model.session?.principal_id ?? '') + model.query}
      <RoleActions {model} {locale} roles={selected?.kind === 'roles' ? selected.data.items : []} />
    {/key}
  {/if}

  {#if kind === 'certificates' && model.sessionReady && canReadSecurity(model.session, 'certificates')}
    {#key (model.session?.principal_id ?? '') + model.query}
      <TLSEnrollment {model} {locale} page={selected?.kind === 'certificates' ? selected.data : null} />
    {/key}
  {/if}

  {#if !selected}
    <section class="notice" role="status">
      <strong>
        {model.security.status === 'denied' || (model.sessionReady && !canReadSecurity(model.session, kind))
          ? t('Permission denied', '权限不足')
          : !model.sessionReady || model.security.status === 'unavailable'
            ? t('Current records are unavailable', '当前记录不可用')
            : t('Loading current records…', '正在加载当前记录…')}
      </strong>
      {#if model.security.error}<p class="mono">{model.security.error}</p>{/if}
      {#if query.cursor}<Link href={securityURL(kind, query.filter)}>{t('Return to first page', '返回第一页')}</Link>{/if}
    </section>
  {:else}
    <section class="panel" aria-labelledby="access-records">
      <h2 id="access-records">{securityTitle(locale, kind)}</h2>
      {#if selected.data.items.length === 0}
        <p>{t('No visible records match this query.', '没有符合查询条件的可见记录。')}</p>
      {:else}
        <!-- svelte-ignore a11y_no_noninteractive_tabindex (The table must be scrollable by keyboard.) -->
        <div class="table-scroll" role="region" aria-labelledby="access-records" tabindex="0">
          <table>
            {#if selected.kind === 'users'}
              <thead><tr><th scope="col">{t('Username', '用户名')}</th><th scope="col">{t('Account state', '账号状态')}</th><th scope="col">{t('Assigned roles', '已分配角色')}</th></tr></thead>
              <tbody>
                {#each selected.data.items as item (item.id)}
                  <tr>
                    <th scope="row">{item.username}{#if expert}<small class="mono">{item.id}</small>{/if}</th>
                    <td>{item.disabled ? t('Disabled', '已停用') : t('Enabled', '已启用')}</td>
                    <td>
                      {#if item.role_ids.length}
                        <details>
                          <summary>{new Intl.NumberFormat(locale).format(item.role_ids.length)} {item.role_ids.length === 1 ? t('role', '个角色') : t('roles', '个角色')}</summary>
                          <ul>{#each item.role_ids as id (id)}<li class="mono">{id}</li>{/each}</ul>
                        </details>
                      {:else}{t('None assigned', '未分配')}{/if}
                    </td>
                  </tr>
                {/each}
              </tbody>
            {:else if selected.kind === 'roles'}
              <thead><tr><th scope="col">{t('Role', '角色')}</th><th scope="col">{t('Capabilities', '权限')}</th></tr></thead>
              <tbody>
                {#each selected.data.items as item (item.id)}
                  <tr>
                    <th scope="row">{item.name}{#if expert}<small class="mono">{item.id}</small>{/if}</th>
                    <td>{#if item.capabilities.length}
                      <details>
                        <summary>{locale === 'zh-CN'
                          ? `${item.capabilities.length} 项权限` : `${item.capabilities.length} ${item.capabilities.length === 1 ? 'capability' : 'capabilities'}`}</summary>
                        <ul>{#each item.capabilities as name (name)}<li class="mono">{name}</li>{/each}</ul>
                      </details>
                    {:else}{t('None granted', '未授权')}{/if}</td>
                  </tr>
                {/each}
              </tbody>
            {:else if selected.kind === 'tokens'}
              <thead><tr><th scope="col">{t('Token name', '令牌名称')}</th><th scope="col">{t('Owner', '所有者')}</th><th scope="col">{t('State', '状态')}</th><th scope="col">{t('Expires', '过期时间')}</th><th scope="col">{t('Last used', '最后使用')}</th><th scope="col">{t('Scopes', '权限范围')}</th></tr></thead>
              <tbody>
                {#each selected.data.items as item (item.id)}
                  {@const lastUsed = typeof item.last_used_at === 'string' ? formatTime(locale, item.last_used_at) : null}
                  <tr>
                    <th scope="row">{item.name}{#if expert}<small class="mono">{item.id}</small>{/if}</th>
                    <td>
                      {#if typeof item.principal_id === 'string'}
                        {item.principal_id === model.session?.principal_id ? t('Current account', '当前账户') : t('Other account', '其他账户')}
                        {#if expert}<small class="mono">{item.principal_id}</small>{/if}
                      {:else}
                        {t('Unknown', '未知')}
                      {/if}
                    </td>
                    <td>{tokenState(item.revoked, item.expires_at)}</td>
                    <td><time datetime={item.expires_at}>{formatTime(locale, item.expires_at) ?? t('Unknown', '未知')}</time></td>
                    <td>
                      {#if lastUsed && typeof item.last_used_at === 'string'}
                        <time datetime={item.last_used_at}>{lastUsed}</time>
                      {:else}
                        {item.last_used_at === null ? t('Never used', '尚未使用') : t('Unknown', '未知')}
                      {/if}
                    </td>
                    <td>{#if item.scopes.length}<ul>{#each item.scopes as scope (scope)}<li class="mono">{scope}</li>{/each}</ul>{:else}{t('None', '无')}{/if}</td>
                  </tr>
                {/each}
              </tbody>
            {:else}
              <thead><tr><th scope="col">{t('Hostname', '主机名')}</th><th scope="col">{t('State', '状态')}</th><th scope="col">{t('Valid until', '有效期至')}</th>{#if expert}<th scope="col">{t('Fingerprint', '指纹')}</th>{/if}</tr></thead>
              <tbody>
                {#each selected.data.items as item (item.id)}
                  <tr>
                    <th scope="row">{String(item.hostname)}{#if expert}<small class="mono">{item.id}</small>{/if}</th>
                    <td>{item.state}</td>
                    <td><time datetime={String(item.not_after)}>{formatTime(locale, String(item.not_after)) ?? t('Unknown', '未知')}</time></td>
                    {#if expert}<td class="mono">{String(item.fingerprint)}</td>{/if}
                  </tr>
                {/each}
              </tbody>
            {/if}
          </table>
        </div>
      {/if}
      {#if selected.data.truncated}<p class="muted">{t('Additional records are available.', '还有更多记录。')}</p>{/if}
      <div class="actions">
        {#if query.cursor}<Link href={securityURL(kind, query.filter)}>{t('First page', '第一页')}</Link>{/if}
        {#if selected.data.next_cursor}
          <Link href={securityURL(kind, query.filter, selected.data.next_cursor)}>{t('Next page', '下一页')}</Link>
        {/if}
      </div>
    </section>
  {/if}
{/if}
