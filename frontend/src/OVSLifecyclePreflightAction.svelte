<script lang="ts">
  import { label, type Locale } from './preferences';

  let { locale, busy, elevated, recheck = false, verify, run }: {
    locale: Locale;
    busy: boolean;
    elevated: boolean;
    recheck?: boolean;
    verify: (password: string) => void;
    run: () => void;
  } = $props();
  let password = $state('');
  const t = (en: string, zh: string) => label(locale, en, zh);

  function onVerify(event: SubmitEvent) {
    event.preventDefault();
    if (busy || !password) return;
    const entered = password;
    password = '';
    verify(entered);
  }
</script>

<form class="actions" onsubmit={onVerify}>
  <label>{t('Verify your password', '输入密码以验证身份')}
    <input type="password" autocomplete="current-password" bind:value={password} required />
  </label>
  <button disabled={busy}>{t('Verify identity', '验证身份')}</button>
</form>
<button type="button" disabled={busy || !elevated} onclick={run}>
  {recheck ? t('Recheck recorded inputs', '复核已记录输入') : t('Record a read-only preflight', '记录只读预检')}
</button>
