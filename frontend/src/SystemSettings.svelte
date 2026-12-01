<script lang="ts">
  import { label, type Preferences } from './preferences';

  let { value, update, saved }: {
    value: Preferences;
    update: (change: Partial<Preferences>) => void;
    saved: boolean;
  } = $props();
  const t = (en: string, zh: string) => label(value.locale, en, zh);
</script>

<header class="page-heading">
  <div>
    <h1>{t('System Settings', '系统设置')}</h1>
    <p>{t('Preferences for this account in this browser.', '此账号在当前浏览器中的偏好。')}</p>
  </div>
</header>
<section class="panel" aria-labelledby="display-preferences">
  <h2 id="display-preferences">{t('Display preferences', '显示偏好')}</h2>
  <div class="columns">
    <label>{t('Language', '语言')}
      <select value={value.locale} onchange={(event) => update({ locale: event.currentTarget.value === 'zh-CN' ? 'zh-CN' : 'en-US' })}>
        <option lang="en" value="en-US">English</option>
        <option lang="zh-CN" value="zh-CN">简体中文</option>
      </select>
    </label>
    <label>{t('Color theme', '配色主题')}
      <select value={value.theme} onchange={(event) => update({ theme: event.currentTarget.value === 'dark' ? 'dark' : 'light' })}>
        <option value="light">{t('Light', '浅色')}</option>
        <option value="dark">{t('Dark', '深色')}</option>
      </select>
    </label>
    <label>{t('View depth', '详情级别')}
      <select value={value.depth} onchange={(event) => update({ depth: event.currentTarget.value === 'expert' ? 'expert' : 'standard' })}>
        <option value="standard">{t('Standard', '标准')}</option>
        <option value="expert">{t('Expert', '专家')}</option>
      </select>
    </label>
  </div>
  <p class="muted">{t('Effective permissions come from your current session.', '有效权限由当前会话决定。')}</p>
  {#if !saved}
    <p class="notice warning" role="status">{t('This browser did not save the preferences. They apply to the current tab.', '浏览器未能保存偏好，设置将在当前标签页生效。')}</p>
  {/if}
</section>
