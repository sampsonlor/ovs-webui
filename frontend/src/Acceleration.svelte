<script lang="ts">
  import type { RuntimeAccelerationEvidence } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { controller, type Load } from './model';
  import { observationLabel, observationReason } from './management-observation';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber } from './visibility-observation';
  import { dpdkRoute, offloadRoute, type AccelerationKind } from './acceleration';

  let {
    load, kind, expert, locale,
  }: { load: Load<RuntimeAccelerationEvidence>; kind: AccelerationKind; expert: boolean; locale: Locale } = $props();

  const t = (en: string, zh: string) => label(locale, en, zh);
  const evidence = $derived(load.status === 'ready' ? load.value : undefined);
  const ovs = $derived(evidence?.ovs.state === 'ready' ? evidence.ovs.observation : undefined);
  const host = $derived(evidence?.host);
  type Sample = { state: string; value?: string | number | boolean | number[]; reason_code?: string };
  type Field = { label: string; sample: Sample };
  const configuration = $derived(ovs && (kind === 'dpdk'
    ? [
        { label: t('DPDK initialization setting', 'DPDK 初始化设置'), sample: ovs.dpdk.init_mode },
        { label: t('Configured socket memory (MiB)', '已配置的插槽内存（MiB）'), sample: ovs.dpdk.socket_memory_mib },
        { label: t('Configured PMD CPU count', '已配置的 PMD CPU 数量'), sample: ovs.dpdk.configured_pmd_cpus },
      ]
    : [
        { label: t('Configured hardware offload', '已配置的硬件卸载'), sample: ovs.offload.configured },
        { label: t('Configured TC policy', '已配置的 TC 策略'), sample: ovs.offload.tc_policy },
      ]));
  const runtime = $derived(ovs && (kind === 'dpdk'
    ? [
        { label: t('OVS-reported initialization', 'OVS 报告的初始化状态'), sample: ovs.dpdk.reported_initialized },
        { label: t('OVS-reported DPDK version', 'OVS 报告的 DPDK 版本'), sample: ovs.dpdk.reported_version },
        { label: t('Runtime PMD threads', '运行时 PMD 线程'), sample: ovs.dpdk.pmd_threads },
        { label: t('Runtime RX queues', '运行时 RX 队列'), sample: ovs.dpdk.rx_queues },
        { label: t('Process NUMA affinity', '进程 NUMA 亲和性'), sample: ovs.dpdk.numa_affinity },
      ]
    : [
        { label: t('Runtime hardware support', '运行时硬件支持'), sample: ovs.offload.hardware_support },
        { label: t('Runtime hardware flows', '运行时硬件流'), sample: ovs.offload.hardware_flows },
        { label: t('Observed software fallback', '观测到的软件回退'), sample: ovs.offload.software_fallback },
      ]));

  const states: Record<string, string> = {
    ready: '就绪',
    stale: '已过期',
    unknown: '未知',
    unavailable: '不可用',
    observed: '已观测',
    partial: '部分可用',
    configured: '已配置',
    unset: '未设置',
    withheld: '未获授权',
  };

  const reasons: Record<string, string> = {
    ACCELERATION_OVSDB_UNAVAILABLE: 'OVSDB 加速观测不可用。',
    ACCELERATION_CACHE_BUSY: '加速观测正在更新，请刷新后查看。',
    ACCELERATION_OVSDB_STALE: 'OVSDB 加速观测已过期。',
    ACCELERATION_ROOT_UNPROVEN: '无法验证 OVSDB 根对象。',
    ACCELERATION_HOST_EVIDENCE_EXPIRED: 'Linux 主机证据已过期。',
    ACCELERATION_LINUX_EVIDENCE_UNAVAILABLE: 'Linux 主机证据不可用。',
    ACCELERATION_LINUX_EVIDENCE_PARTIAL: 'Linux 主机证据仅覆盖部分字段。',
    ACCELERATION_LINUX_CANCELLED: 'Linux 观测已取消。',
    ACCELERATION_LINUX_BUSY: 'Linux 观测正在进行，请刷新后查看。',
    ACCELERATION_LINUX_TIMEOUT: 'Linux 观测超时。',
    ACCELERATION_SYSFS_UNAVAILABLE: 'Linux sysfs 数据源不可用。',
    ACCELERATION_SYSFS_UNPROVEN: '无法验证 Linux sysfs 数据源。',
  };

  function condition(value: string | undefined, englishLabel = false): string {
    if (!value || !Object.hasOwn(states, value)) return t('Unknown', '未知');
    return t(englishLabel ? observationLabel(value) : value, states[value]);
  }

  function reason(code: string): string {
    return locale === 'zh-CN' && Object.hasOwn(reasons, code) ? reasons[code] : observationReason(code, locale);
  }

  function format(value: string | number | boolean | number[] | undefined): string {
    if (value === true) return t('Yes', '是');
    if (value === false) return t('No', '否');
    if (Array.isArray(value)) return value.join(', ');
    return typeof value === 'number' ? observationNumber(value, locale) : value ?? t('Unknown', '未知');
  }

  function poolSize(size: number): string {
    return size === 2048 ? '2 MiB' : size === 1048576 ? '1 GiB' : `${size} KiB`;
  }
</script>

{#snippet fieldValue(field: Sample)}
  {#if field.value !== undefined}
    {format(field.value)} <small>{condition(field.state, true)}</small>
  {:else}<Status value={field.state} text={condition(field.state)} />{/if}
  {#if expert && field.reason_code}<small><code>{field.reason_code}</code></small>{/if}
{/snippet}

{#snippet observation(fields: Field[] | undefined, source: string | undefined)}
  <p><Status value={evidence?.ovs.state} text={condition(evidence?.ovs.state)} /></p>
  {#if fields && ovs}
    <p>{t('Sampled', '采样时间')} <time datetime={ovs.observed_at}>{formatTime(locale, ovs.observed_at) ?? t('Unknown', '未知')}</time></p>
    {#if expert}
      <p>{t('Source', '来源')} <code>{source}</code></p>
      <p>{t('Generation', '实例世代')} <code>{ovs.instance_generation}</code></p>
    {/if}
    <dl>
      {#each fields as field (field.label)}
        <dt>{field.label}</dt><dd>{@render fieldValue(field.sample)}</dd>
      {/each}
    </dl>
  {:else if evidence?.ovs.reason_code}
    <p>{reason(evidence.ovs.reason_code)}</p>
    {#if expert}<p><code>{evidence.ovs.reason_code}</code></p>{/if}
  {/if}
{/snippet}

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Visibility', '可视化')}</p>
    <h1>{kind === 'dpdk' ? 'DPDK' : t('Hardware Offload', '硬件卸载')}</h1>
    <p>{kind === 'dpdk' ? t('Review DPDK settings, runtime observations, and Linux huge pages.', '查看 DPDK 配置、运行态观测及 Linux 大页。') : t('Review hardware offload settings and runtime observations.', '查看硬件卸载配置和运行态观测。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh observations', '刷新观测')}</button>
</header>

{#if load.error === 'ACCELERATION_EVIDENCE_INVALID'}
  <p class="notice warning" role="status">{t('The server returned incomplete acceleration evidence.', '服务端返回的加速观测证据不完整。')}</p>
  {#if expert}<p><code>{load.error}</code></p>{/if}
{:else}
  <LoadNotice {load} {locale} />
{/if}
{#if evidence}
  <section class="panel" aria-labelledby="acceleration-config-heading">
    <h2 id="acceleration-config-heading">{t('OVSDB configuration', 'OVSDB 配置')}</h2>
    {@render observation(configuration, ovs?.configuration_source)}
  </section>
  <section class="panel" aria-labelledby="acceleration-runtime-heading">
    <h2 id="acceleration-runtime-heading">{t('OVS-reported runtime', 'OVS 报告的运行态')}</h2>
    {@render observation(runtime, ovs?.reported_runtime_source)}
  </section>

  {#if kind === 'dpdk'}
    <section class="panel" aria-labelledby="acceleration-host-heading">
      <h2 id="acceleration-host-heading">{t('Linux global memory and NUMA', 'Linux 全局内存和 NUMA')}</h2>
      {#if host}
        <p><Status value={host.state} text={condition(host.state)} /></p>
        {#if host.observed_at}<p>{t('Sampled', '采样时间')} <time datetime={host.observed_at}>{formatTime(locale, host.observed_at) ?? t('Unknown', '未知')}</time></p>{/if}
        {#if expert}<p>{t('Source', '来源')} <code>{host.source}</code></p>{/if}
        {#if host.reason_code}
          <p>{reason(host.reason_code)}</p>
          {#if expert}<p><code>{host.reason_code}</code></p>{/if}
        {/if}
        {#if host.state === 'observed' || host.state === 'partial'}
          <dl><dt>{t('Online NUMA nodes', '在线 NUMA 节点')}</dt><dd>{@render fieldValue(host.online_numa_nodes)}</dd></dl>
          {#each host.huge_pages as pool (pool.size_kib)}
            <h3>{poolSize(pool.size_kib)} {t('huge pages', '大页')}</h3>
            <dl>
              <dt>{t('Persistent pages', '持久大页')}</dt><dd>{@render fieldValue(pool.persistent_pages)}</dd>
              <dt>{t('Free pages', '空闲大页')}</dt><dd>{@render fieldValue(pool.free_pages)}</dd>
              {#if expert}
                <dt>{t('Reserved pages', '预留大页')}</dt><dd>{@render fieldValue(pool.reserved_pages)}</dd>
                <dt>{t('Surplus pages', '额外大页')}</dt><dd>{@render fieldValue(pool.surplus_pages)}</dd>
              {/if}
            </dl>
          {/each}
        {/if}
      {:else}
        <p>{t('Current Linux host evidence is unavailable.', '当前 Linux 主机证据不可用。')}</p>
      {/if}
    </section>
  {/if}

  <nav class="actions" aria-label={t('Related acceleration observations', '相关加速观测')}>
    <Link href={kind === 'dpdk' ? offloadRoute : dpdkRoute}>
      {kind === 'dpdk' ? t('Hardware Offload', '硬件卸载') : 'DPDK'}
    </Link>
  </nav>
{/if}
