<script lang="ts">
  import type { Load } from './model';
  import { label, type Locale } from './preferences';

  let { load, locale, message }: { load: Load<unknown>; locale: Locale; message?: string } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
</script>

{#if load.status !== 'ready'}
  <div class="notice" role="status">
    <strong>{load.status === 'loading'
        ? t('Loading authoritative state…', '正在读取观测状态…')
        : load.status === 'denied'
          ? t('Permission denied', '权限不足')
          : t('Unavailable', '不可用')}</strong>
    {#if load.error}
      <p>
        {#if message}{message} {/if}<code>{load.error}</code>
        {t('Refresh to read current evidence.', '请刷新以读取最新观测。')}
      </p>
    {/if}
  </div>
{/if}
