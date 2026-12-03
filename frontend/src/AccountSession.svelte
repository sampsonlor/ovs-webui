<script lang="ts">
  import type { Session } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import { aboutRoute, settingsRoute } from './administration';
  import { formatTime, label, type Locale } from './preferences';
  import { canUseVlanTransfer, vlanTransferRoute } from './vlan-transfer';

  let { session, ready, expert, locale, busy, signOut }: {
    session: Session; ready: boolean; expert: boolean; locale: Locale; busy: boolean; signOut: () => void;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const expires = $derived(formatTime(locale, session.expires_at));
  const roles = $derived(session.assigned_role_names);
</script>

<header class="page-heading">
  <div>
    <h1>{t('Account & access', '账号与访问')}</h1>
    <p>{t('Current session claims come from the management service.', '当前会话信息由管理服务提供。')}</p>
  </div>
  <button type="button" onclick={signOut} disabled={busy}>{t('Sign out', '退出登录')}</button>
</header>

{#if ready}
  <section class="panel account-session" aria-label={t('Current session', '当前会话')}>
    <h2>{session.display_name}</h2>
    <dl>
      <dt>{t('Session state', '会话状态')}</dt>
      <dd>{t('Verified', '已核实')}</dd>
      <dt>{t('Session expires', '会话过期时间')}</dt>
      <dd>{#if expires}<time datetime={session.expires_at}>{expires}</time>{:else}{t('Unknown', '未知')}{/if}</dd>
      {#if expert}<dt>{t('Principal', '主体标识')}</dt><dd class="mono">{session.principal_id}</dd>{/if}
      <dt>{t('Depth', '详情级别')}</dt>
      <dd>{expert ? t('Expert', '专家') : t('Standard', '标准')}</dd>
    </dl>
    <h3>{t('Assigned roles', '已分配角色')}</h3>
    {#if roles?.length}
      <ul class="capabilities" aria-label={t('Assigned roles', '已分配角色')}>
        {#each roles as role (role)}<li>{role}</li>{/each}
      </ul>
    {:else if roles}
      <p>{t('No roles are assigned to this account.', '此账号尚未分配角色。')}</p>
    {:else}
      <p>{t('Role assignments are unavailable for this session.', '当前会话无法读取角色分配。')}</p>
    {/if}
    <h3>{t('Effective capabilities', '有效权限')}</h3>
    {#if session.effective_capabilities.length}
      <ul class="capabilities" aria-label={t('Effective capabilities', '有效权限')}>
        {#each session.effective_capabilities as cap (cap)}<li>{cap}</li>{/each}
      </ul>
    {:else}
      <p>{t('This session has no effective capabilities.', '当前会话没有有效权限。')}</p>
    {/if}
  </section>
{:else}
  <p class="notice warning" role="status">{t('The current session could not be verified.', '暂时无法核验当前会话。')}</p>
{/if}

<nav class="actions" aria-label={t('Account help', '账号帮助')}>
  <Link href={settingsRoute}>{t('Display preferences', '显示偏好')}</Link>
  <Link href={aboutRoute}>{t('About & Support', '关于与支持')}</Link>
  {#if ready && canUseVlanTransfer(session)}
    <Link href={vlanTransferRoute}>{t('Configuration Transfer', '配置导入导出')}</Link>
  {/if}
</nav>

<style>
  .account-session { overflow-wrap: anywhere; }
</style>
