<script lang="ts">
  import type {
    Interface,
    LinuxHardwareField,
  } from '../../clients/typescript/public-v1.generated';
  import { linuxObservation, linuxReason } from './interface-observation';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  import Status from './Status.svelte';
  let { item, expert, locale }: { item: Interface; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const device = $derived(item.linux_device);
  const fields = [
    ['carrier', 'Linux carrier', 'Linux 载波'],
    ['operstate', 'Linux operational state', 'Linux 运行状态'],
    ['mtu', 'Linux device MTU', 'Linux 设备 MTU'],
    ['speed_mbps', 'Linux link speed', 'Linux 链路速率'],
    ['duplex', 'Linux duplex', 'Linux 双工模式'],
    ['pci_address', 'Host PCI association', '主机 PCI 关联'],
    ['driver', 'Host device driver', '主机设备驱动'],
    ['vendor_id', 'PCI vendor ID', 'PCI 厂商 ID'],
    ['device_id', 'PCI device ID', 'PCI 设备 ID'],
    ['numa_node', 'NUMA node', 'NUMA 节点'],
  ] as const;
  const hardware = $derived(
    device?.availability === 'known' &&
      device.source.freshness === 'fresh' &&
      device.source.confidence === 'proven'
      ? device.hardware
      : undefined,
  );
  const hardwareFields = [
    ['pci_function', 'PCI function', 'PCI 功能'],
    ['switch_port', 'Switch port type', '交换端口类型'],
    ['connector', 'Connector medium', '接口介质'],
  ] as const;
  const hardwareLabels: Record<string, readonly [string, string]> = {
    'sr-iov-pf': ['SR-IOV physical function (PF)', 'SR-IOV 物理功能（PF）'],
    'sr-iov-vf': ['SR-IOV virtual function (VF)', 'SR-IOV 虚拟功能（VF）'],
    'physical-port': ['Physical switch port', '物理交换端口'],
    'pci-pf-representor': ['PCI PF representor', 'PCI PF 代表端口'],
    'pci-vf-representor': ['PCI VF representor', 'PCI VF 代表端口'],
    'pci-sf-representor': ['PCI SF representor', 'PCI SF 代表端口'],
    'twisted-pair': ['Twisted pair', '双绞线'],
    aui: ['AUI', 'AUI'],
    mii: ['MII', 'MII'],
    bnc: ['BNC', 'BNC'],
    fibre: ['Fiber', '光纤'],
    'direct-attach': ['Direct attach', '直连线缆'],
  };

  function hardwareValue(field: LinuxHardwareField | undefined): string | undefined {
    if (
      field?.availability !== 'known' ||
      field.source.freshness !== 'fresh' ||
      field.source.confidence !== 'proven' ||
      !field.value
    )
      return undefined;
    return Object.hasOwn(hardwareLabels, field.value) ? t(...hardwareLabels[field.value]) : field.value;
  }
</script>

{#snippet sample(value: string | null | undefined)}
  {#if value}
    {t('Sampled', '采样时间')} <time datetime={value}>{formatTime(locale, value) ?? value}</time>
  {:else}{t('Not sampled', '未采样')}{/if}
{/snippet}

<section class="panel" aria-labelledby="linux-device-heading">
  <h2 id="linux-device-heading">{t('Linux device observations', 'Linux 设备观测')}</h2>
  <p>{t('The shared host sample reports Linux carrier and device state. OVS reports its link state separately.', '共享主机样本报告 Linux 载波和设备状态。OVS 链路状态由 OVS 单独报告。')}</p>
  <div class="summary">
    <Status value={device?.availability ?? 'unavailable'} text={observationStatus('observation', device?.availability ?? 'unavailable', locale)} />
    <span>{@render sample(device?.source.observed_at)}</span>
    <Status value={device?.source.freshness ?? 'unavailable'} text={observationStatus('observation', device?.source.freshness ?? 'unavailable', locale)} />
  </div>
  {#if device?.availability !== 'known'}<p class="notice warning" role="status">{linuxReason(item, locale)}</p>{/if}
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll the observations.) -->
  <div class="table-scroll" tabindex="0" role="region" aria-label={t('Linux device observations', 'Linux 设备观测')}>
    <table>
      <thead><tr><th scope="col">{t('Field', '字段')}</th><th scope="col">{t('Host value', '主机值')}</th><th scope="col">{t('Availability', '可用性')}</th></tr></thead>
      <tbody>
        {#each fields as [key, en, zh]}
          {@const current = device?.availability === 'known' ? device.fields[key] : undefined}
          {@const state = current?.availability ?? 'unavailable'}
          <tr>
            <th scope="row">{t(en, zh)}{#if expert}<small>{key}</small>{/if}</th>
            <td>{linuxObservation(item, key, locale)}</td>
            <td><Status value={state} text={observationStatus('observation', state, locale)} neutral={current?.reason === 'LINUX_HARDWARE_ASSOCIATION_UNPROVEN'} /></td>
          </tr>
        {/each}
    {#each hardwareFields as [key, en, zh]}
      {@const field = hardware?.[key]}
      {@const value = hardwareValue(field)}
      <tr>
        <th scope="row">{t(en, zh)}{#if expert}<small>{key}</small>{/if}</th>
        <td>
          {value ?? t('Unknown', '未知')}
          {#if expert && field}
            <small>{field.source.provider_id} · {field.source.authority}</small>
            <small>{@render sample(field.source.observed_at)}</small>
          {/if}
        </td>
        <td><Status value={value === undefined ? 'unknown' : 'known'} text={value === undefined ? t('unknown', '未知') : t('known', '已知')} neutral /></td>
      </tr>
    {/each}
  </tbody></table></div>
  {#if expert}
    <details>
      <summary>{t('Linux association evidence', 'Linux 关联证据')}</summary>
      <dl>
        <dt>{t('Matched ifindex', '匹配的接口索引')}</dt><dd>{device?.ifindex ?? t('Not proven', '未证实')}</dd>
        <dt>{t('Provider', '提供程序')}</dt><dd>{device?.source.provider_id ?? t('Unavailable', '不可用')}</dd>
        <dt>{t('Authority', '证据来源')}</dt><dd>{device?.source.authority ?? t('Unknown', '未知')}</dd>
        <dt>{t('Confidence', '置信度')}</dt><dd>{device?.source.confidence ?? t('unknown', '未知')}</dd>
      </dl>
      <pre>{JSON.stringify(device, null, 2)}</pre>
    </details>
  {/if}
</section>
