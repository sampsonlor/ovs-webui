<script lang="ts">
  import type { Load } from './model';
  import { label, type Locale } from './preferences';
  let { load, locale = 'en-US' }: { load: Load<unknown>; locale?: Locale } = $props();
  const copy = (en: string, zh: string) => label(locale, en, zh);
</script>

{#if load.status !== 'ready'}
  <div class="notice" role="status">
    <strong
      >{load.status === 'loading'
        ? copy('Loading authoritative state…', '正在加载权威状态…')
        : load.status === 'denied'
          ? copy('Permission denied', '权限不足')
          : copy('Unavailable', '不可用')}</strong
    >{#if load.error}<p>{load.error}{copy('. Refresh to read current evidence.', '。请刷新以查看当前证据。')}</p>{/if}
  </div>
{/if}
