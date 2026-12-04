<script lang="ts">
  import Link from './Link.svelte';
  import { refreshAtObservationDeadline } from './management-observation';
  import { controller, type Load } from './model';
  import {
    currentManagementNetwork, managementNetworkDeadline, managementNetworkReasons, managementNetworkRoute, type ManagementNetworkView,
  } from './management-network';
  import { formatTime, label, type Locale } from './preferences';

  let { load, sessionReady, permitted, invalidLink, locale, expert, tick }: {
    load: Load<ManagementNetworkView>; sessionReady: boolean; permitted: boolean; invalidLink: boolean;
    locale: Locale; expert: boolean; tick: number;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let expiryTick = $state(0);
  $effect(() => refreshAtObservationDeadline(managementNetworkDeadline(load), (now) => { expiryTick = now; }));
  const view = $derived(currentManagementNetwork(load, Math.max(tick, expiryTick, performance.now())));
  const states = {
    unconfigured: ['Unconfigured', '未配置'],
    unavailable: ['Unavailable', '不可用'],
    stale: ['Stale', '已过期'],
    unbound: ['Unbound', '未绑定'],
  } as const;
</script>

<header class="page-heading">
  <div><h1>{t('Management Network', '管理网络')}</h1></div>
  {#if sessionReady && permitted && !invalidLink}
    <button type="button" onclick={() => controller.refresh()}>{t('Refresh', '刷新')}</button>
  {/if}
</header>

{#if !sessionReady}
  <p class="notice warning" role="status">{t('The current session could not be verified.', '暂时无法核验当前会话。')}</p>
{:else if !permitted || load.status === 'denied'}
  <p class="notice warning" role="status">{t('You do not have permission to read management network observations.', '当前账号没有查看管理网络观测的权限。')}</p>
{:else if invalidLink}
  <p class="notice warning" role="status">{t('This view uses the Interface approved on the host.', '此页面使用主机已批准的接口。')}
    <Link href={managementNetworkRoute}>{t('Open Management Network', '打开管理网络')}</Link>
  </p>
{:else if load.status === 'loading'}
  <p class="notice" role="status">{t('Loading management network observations…', '正在读取管理网络观测…')}</p>
{:else if !view}
  <p class="notice warning" role="status">{t('A current management network observation is unavailable.', '暂时无法取得当前管理网络观测。')}</p>
{:else}
  {@const stateText = states[view.state]}
  {@const reasonText = managementNetworkReasons[view.reason]}
  <section class="panel">
    <h2>{t('Management path evidence', '管理路径证据')}</h2>
    <dl>
      <dt>{t('Current state', '当前状态')}</dt>
      <dd>{t(stateText[0], stateText[1])}</dd>
      {#if view.interfaceID}
        <dt>{t('Approved OVS Interface', '已批准的 OVS 接口')}</dt>
        <dd><Link href={`/switching/interfaces/${view.interfaceID}`}>{t('View Interface', '查看接口')}</Link></dd>
      {/if}
      {#if view.linuxObservedAt}
        <dt>{t('Linux device sampled', 'Linux 设备采样时间')}</dt>
        <dd><time datetime={view.linuxObservedAt}>{formatTime(locale, view.linuxObservedAt)}</time></dd>
      {/if}
      {#if expert && view.generation && view.ovsObservedAt}
        <dt>{t('OVS instance generation', 'OVS 实例代际')}</dt>
        <dd class="mono">{view.generation}</dd>
        <dt>{t('OVS observed at', 'OVS 观测时间')}</dt>
        <dd><time datetime={view.ovsObservedAt}>{formatTime(locale, view.ovsObservedAt)}</time></dd>
      {/if}
    </dl>
    <p role="status">{t(reasonText[0], reasonText[1])}</p>
  </section>
{/if}
