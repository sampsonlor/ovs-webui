<script lang="ts">
  import type { LocalAAAStatus } from '../../clients/typescript/public-v1.generated';
  import { controller, type Load } from './model';
  import { formatTime, label, type Locale } from './preferences';

  let { load, sessionReady, permitted, locale, expert }: {
    load: Load<LocalAAAStatus>; sessionReady: boolean; permitted: boolean; locale: Locale; expert: boolean;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
</script>

<header class="page-heading">
  <div><h1>{t('Authentication chain', '认证链')}</h1></div>
  {#if sessionReady && permitted}
    <button type="button" onclick={() => controller.refresh()}>{t('Refresh', '刷新')}</button>
  {/if}
</header>
{#if !sessionReady}
  <p class="notice warning" role="status">{t('The current session could not be verified.', '暂时无法核验当前会话。')}</p>
{:else if !permitted || load.status === 'denied'}
  <p class="notice warning" role="status">{t('You do not have permission to read AAA policy.', '当前账号没有查看 AAA 策略的权限。')}</p>
{:else if load.status === 'loading'}
  <p class="notice" role="status">{t('Loading current AAA policy…', '正在读取当前 AAA 策略…')}</p>
{:else if load.status === 'unavailable' || !load.value}
  <p class="notice warning" role="status">{t('Current AAA policy is unavailable.', '暂时无法读取当前 AAA 策略。')}</p>
{:else}
  <section class="panel">
    <h2>{t('Active provider order', '启用的认证顺序')}</h2>
    <ol><li>{t('Local', '本地认证')}</li></ol>
    <dl>
      <dt>TACACS+</dt>
      <dd>{t('Unavailable', '不可用')}</dd>
      <dt>{t('Emergency access', '应急访问')}</dt>
      <dd>{load.value.local_administrator === 'present'
        ? t('A protected Local administrator record exists.', '已保留受保护的本地管理员记录。')
        : t('A protected Local administrator record is missing.', '缺少受保护的本地管理员记录。')}</dd>
      <dt>{t('Fallback', '回退方式')}</dt>
      <dd>{t('Choose Local explicitly on the sign-in page.', '请在登录页面明确选择本地认证。')}</dd>
      <dt>{t('Provider test', '认证测试')}</dt>
      <dd>{t('Unavailable in this deployment.', '当前部署不提供认证测试。')}</dd>
      {#if expert}
        <dt>{t('Observed at', '观测时间')}</dt>
        <dd>{formatTime(locale, load.value.source.observed_at) ?? t('Unknown', '未知')}</dd>
        <dt>{t('TACACS+ status code', 'TACACS+ 状态码')}</dt>
        <dd class="mono">{load.value.tacacs_reason}</dd>
      {/if}
    </dl>
  </section>
  <section class="panel" aria-labelledby="local-emergency-sign-in">
    <h2 id="local-emergency-sign-in">{t('Verify Local emergency sign-in', '验证本地应急登录')}</h2>
    {#if load.value.local_admin_sign_in_at}
      <p>{t('This session signed in as a protected Local administrator.', '当前会话由受保护的本地管理员登录。')}
        <time datetime={load.value.local_admin_sign_in_at}>{formatTime(locale, load.value.local_admin_sign_in_at)}</time>
      </p>
    {:else}
      <p>{t('Local emergency sign-in is unverified for this session.', '当前会话尚未验证本地应急登录。')}</p>
    {/if}
    <p>{t('To check emergency access, keep this session open. In a separate browser profile or private window, choose Local, sign in with the emergency administrator, and open this page.',
      '检查应急访问时，请保留当前会话。在另一个浏览器配置或隐私窗口中选择本地认证，使用应急管理员登录后打开此页面。')}</p>
  </section>
{/if}
