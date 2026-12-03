<script lang="ts">
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { checkedRuntime } from './administration';
  import { observationStatus } from './management-observation';
  import type { Load } from './model';
  import { label, type Locale } from './preferences';

  let { load, locale }: { load: Load<unknown>; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const runtime = $derived(load.status === 'ready' ? checkedRuntime(load.value) : null);
  const status = $derived(load.status === 'ready' && !runtime
    ? { ...load, status: 'unavailable' as const, value: null, error: 'RESPONSE_SHAPE_INVALID' }
    : load);
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Overview', '概览')}</p>
    <h1>{t('Management overview', '管理概览')}</h1>
    <p>{t('Readiness and shared workflow entry points.', '查看服务就绪状态和共享工作流入口。')}</p>
  </div>
</header>
<LoadNotice load={status} {locale} />
{#if runtime}
  <section class="panel">
    <h2>{t('Service readiness', '服务就绪状态')}</h2>
    <dl>
      <dt>{t('Runtime', '运行状态')}</dt>
      <dd><Status value={runtime.state} text={observationStatus(runtime.state, locale)} /></dd>
      <dt>{t('Configuration capability', '配置能力')}</dt>
      <dd>
        {runtime.configuration_ready
          ? t('Available, subject to validation', '可用，变更仍需校验')
          : t('Unavailable', '不可用')}
      </dd>
    </dl>
  </section>
{/if}
<div class="columns">
  <section class="panel">
    <h2>{t('Switching', '交换配置')}</h2>
    <p>{t('Review real Ports and their Bridge / Interface relationships.', '查看原生端口及其网桥和接口关系。')}</p>
    <Link href="/ports">{t('Open Ports →', '打开端口 →')}</Link>
  </section>
  <section class="panel">
    <h2>{t('Change Control', '变更控制')}</h2>
    <p>{t('Continue your durable workspace and inspect server-owned transaction evidence.', '继续已保存的工作区，查看服务端记录的事务证据。')}</p>
    <Link href="/changes/candidate">{t('Open Candidate →', '打开候选变更 →')}</Link>
  </section>
</div>
