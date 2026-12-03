<script lang="ts">
  import type { Model } from './model';
  import { controller, refPath } from './model';
  import { interfaceFields, field, availability, observation, deviceObservation, pciAssociation } from './interface-observation';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import LinuxDevice from './LinuxDevice.svelte';
  import InterfaceConfiguration from './InterfaceConfiguration.svelte';
  import InterfaceNativeType from './InterfaceNativeType.svelte';
  import InterfacePolicing from './InterfacePolicing.svelte';
  import { has, mtuEditReason, policingEditReason } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const item = $derived(model.interface.value);
  const identity = $derived(item?.management_id ?? model.path.split('/')[2]);
  const mtuReason = $derived(item ? mtuEditReason(item, model.session, desktop, locale) : '');
  const rateReason = $derived(item ? policingEditReason(item, model.session, desktop, locale) : '');
  const deviceFields = [
    ['driver_name', 'Driver', '驱动'],
    ['driver_version', 'Driver version', '驱动版本'],
    ['firmware_version', 'Firmware version', '固件版本'],
    ['bus_info', 'Reported bus', '报告的总线'],
    ['numa_id', 'NUMA node', 'NUMA 节点'],
    ['if_type', 'Reported device type', '报告的设备类型'],
  ] as const;
</script>

{#snippet time(value: string | null | undefined)}
  {#if value}<time datetime={value}>{formatTime(locale, value) ?? value}</time>
  {:else}{t('Not observed', '未观测')}{/if}
{/snippet}

{#snippet status(value: string | undefined)}
  <Status {value} text={observationStatus('observation', value, locale)} />
{/snippet}

<div class="breadcrumbs">
  <Link href={`/interfaces${model.query}`}>{t('Interfaces', '接口')}</Link><span>› {item?.name ?? t('Interface', '接口')}</span>
</div>
<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Switching / Interface detail', '交换配置 / 接口详情')}</p>
    <h1>{item?.name ?? t('Interface', '接口')}</h1>
    <p>{t('Native configuration and observations for this exact Interface identity.', '此接口标识对应的原生配置和观测。')}</p>
  </div>
  <button onclick={() => controller.refresh()}>{t('Refresh resource', '刷新资源')}</button>
</header>
<p class="actions">
  <Link href={`/visibility/statistics/${encodeURIComponent(identity)}`}>{t('Review Interface statistics', '查看接口统计')}</Link>
  <Link href={`/visibility/neighbors?interface_id=${encodeURIComponent(identity)}`}>{t('Review Interface neighbors', '查看接口邻居')}</Link>
  <Link href={`/visibility/lldp?interface_id=${encodeURIComponent(identity)}`}>{t('Review Interface LLDP', '查看接口 LLDP')}</Link>
</p>
<LoadNotice load={model.interface} {locale} />
{#if model.interface.error === 'NOT_FOUND'}
  <p class="notice warning">{t('This Interface identity is no longer available. A same-name replacement has its own identity.', '此接口标识已失效，同名的替换接口有独立标识。')}</p>
{/if}
{#if refPath({kind:'interface', id:identity})}
  <section class="panel" aria-label={t('Interface shared evidence', '接口共享证据')}>
    <h2>{t('Events & Audit', '事件与审计')}</h2>
    <p>{t('Review shared records for this exact Interface identity, including associated MTU and policing execution and Safe Apply evidence. Retained records may not cover older changes.', '查看此接口标识的共享记录，包括关联的 MTU、限速操作和安全应用证据。早期变更可能已超出记录保留范围。')}</p>
    <div class="actions">
      {#each [['events', 'Events', '事件', 'events.read'], ['audit', 'Audit', '审计', 'audit.read']] as [collection, en, zh, capability]}
        {#if model.sessionReady && has(model.session, capability)}
          <Link href={`/operations/${collection}?object_id=${encodeURIComponent(identity)}`}>{t(`Open Interface ${en}`, `打开接口${zh}`)}</Link>
        {:else}
          <span>{t(`${en} unavailable with current authorization.`, `当前权限无法查看${zh}。`)}</span>
        {/if}
      {/each}
    </div>
  </section>
{/if}
{#if item}
  <div class="summary">
    {@render status(item.source.freshness)}
    <span>{t('Observed', '观测时间')} {@render time(item.source.observed_at)}</span>
    <Status value={item.source.confidence} text={observationStatus('confidence', item.source.confidence, locale)} />
  </div>
  {#if item.source.freshness !== 'fresh'}
    <p class="notice warning" role="status">{t('Stale observation. Refresh before relying on these values.', '观测已过期，请刷新后再参考这些数据。')}</p>
  {/if}
  <section class="panel">
    <h2>{t('Bridge → Port → Interface', '网桥 → 端口 → 接口')}</h2>
    <div class="topology">
      {#if item.bridge_ref && refPath(item.bridge_ref)}
        <Link href={refPath(item.bridge_ref)!}>{t('Bridge', '网桥')} · {item.bridge_ref.id.slice(0, 8)}</Link>
      {:else}
        <span>{t('Bridge unknown', '网桥未知')}</span>
      {/if}
      <span>→</span><Link href={`/ports/${item.port_ref.id}`}>{t('Port', '端口')} · {item.port_ref.id.slice(0, 8)}</Link>
      <span>→</span><strong>{item.name}</strong>
    </div>
    <p>{item.local_interface === true ? t('Local internal Interface.', '本地内部接口。')
      : item.port_kind === 'bond' ? t('This Interface is a member of a Bond Port.', '此接口属于 Bond 端口。')
      : t('This Interface belongs to a single-interface Port.', '此接口属于单接口端口。')}</p>
  </section>
  <section class="panel">
    <h2>{t('Native Interface fields', '接口原生字段')}</h2>
    <p>{t('Observed MTU is the current device value. Requested MTU is a separate configuration value.', '观测 MTU 来自当前设备，请求的 MTU 来自配置。')}</p>
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll the native fields.) -->
    <div class="table-scroll" tabindex="0" role="region" aria-label={t('Native Interface fields', '接口原生字段')}>
      <table>
        <thead><tr>
          <th scope="col">{t('Field', '字段')}</th><th scope="col">{t('Native value', '原生值')}</th>
          <th scope="col">{t('Availability', '可用性')}</th>
          {#if expert}<th scope="col">{t('Source / observation', '来源 / 观测')}</th>{/if}
        </tr></thead>
        <tbody>
          {#each interfaceFields as [name, en, zh]}
            {@const nativeSource = field(item, name)?.source}
            <tr>
              <th scope="row">{t(en, zh)}{#if expert}<small>{name}</small>{/if}</th>
              <td>{observation(item, name, locale)}</td><td>{@render status(availability(item, name))}</td>
              {#if expert}
                <td>{nativeSource?.provider_id ?? t('Unavailable', '不可用')} · {nativeSource?.authority ?? t('Unknown', '未知')}
                  <small>{nativeSource?.freshness ?? t('Unavailable', '不可用')} · {nativeSource?.confidence ?? t('Unknown', '未知')}</small>
                  <small>{@render time(nativeSource?.observed_at)}</small>
                </td>
              {/if}
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  </section>
  <InterfaceConfiguration {item} {expert} {locale} />
  <InterfacePolicing {item} {expert} {locale} />
  <section class="panel" aria-label={t('Policing configuration change', '限速配置变更')}>
    <h2>{t('Policing change', '限速变更')}</h2>
    <p>{t('Ingress authority:', '入站限速管理权：')} {typeof item.policing_ownership === 'string' ? item.policing_ownership : t('Unknown', '未知')}.</p>
    {#if !rateReason}
      <Link href={`/interfaces/${item.management_id}/policing`}>{t('Edit ingress policing →', '编辑入站限速 →')}</Link>
    {:else}<p class="muted">{rateReason}</p>{/if}
  </section>
  <InterfaceNativeType {item} {expert} {locale} />
  <section class="panel">
    <h2>{t('Type and attachment changes', '类型和关联变更')}</h2>
    <p>{t('Review requested OpenFlow allocation, supported type transitions and owning Port membership through the shared topology workflow. Root authority and High-risk Safe Apply are required.', '在共享拓扑流程中审阅 OpenFlow 分配请求、类型转换和端口成员关系。这些变更需要 Root 授权及高风险安全应用。')}</p>
    <Link href={`/switching/topology?target=${item.management_id}`}>{t('Review topology operations →', '查看拓扑操作 →')}</Link>
  </section>
  <LinuxDevice {item} {expert} {locale} />
  <div class="columns">
    <section class="panel">
      <h2>{t('OVS reported device status', 'OVS 报告的设备状态')}</h2>
      <dl>
        {#each deviceFields as [key, en, zh]}<dt>{t(en, zh)}</dt><dd>{deviceObservation(item, key, locale)}</dd>{/each}
        <dt>{t('Reported PCI bus', '报告的 PCI 总线')}</dt><dd>{pciAssociation(item, locale)}</dd>
      </dl>
      <p class="muted">{t('Source: OVS Interface status. Reported bus and driver hints are independent of the host association above.', '数据来自 OVS 接口状态。总线和驱动提示独立于上方的主机设备关联。')}</p>
    </section>
    <section class="panel">
      <h2>{t('Configuration context', '配置上下文')}</h2>
      <dl>
        <dt>{t('Ownership', '管理权')}</dt><dd>{typeof item.ownership === 'string' ? item.ownership : t('Unknown', '未知')}</dd>
        <dt>{t('MTU authority', 'MTU 管理权')}</dt><dd>{typeof item.mtu_ownership === 'string' ? item.mtu_ownership : t('Unknown', '未知')}</dd>
      </dl>
      {#if !mtuReason}
        <Link href={`/interfaces/${item.management_id}/mtu`}>{t('Edit MTU request →', '编辑 MTU 请求 →')}</Link>
      {:else}<p class="muted">{mtuReason}</p>{/if}
      <p>{t('Review supported Port changes through its Candidate workflow.', '在所属端口的候选配置流程中审阅受支持的端口变更。')}</p>
      <Link href={`/ports/${item.port_ref.id}`}>{t('Review owning Port →', '查看所属端口 →')}</Link>
      {#if expert}
        <h3>{t('Observed safe options', '观测到的安全选项')}</h3>
        {@render status(availability(item, 'options'))}
        {#if availability(item, 'options') === 'known'}<pre>{JSON.stringify(item.options, null, 2)}</pre>
        {:else}<p>{observation(item, 'options', locale)}</p>{/if}
        <p class="muted">{t('Only the reported safe option subset is shown. An empty subset does not prove that all native options are empty.', '此处展示已报告的安全选项子集。原生选项可能还有未展示的值。')}</p>
      {/if}
    </section>
  </div>
  {#if expert}
    <details open>
      <summary>{t('Native identity and evidence', '原生标识与证据')}</summary>
      <dl>
        <dt>{t('Management ID', '管理 ID')}</dt><dd class="mono">{item.management_id}</dd>
        <dt>OVS UUID</dt><dd class="mono">{item.ovs_uuid}</dd>
        <dt>{t('Generation', '代次')}</dt><dd class="mono">{item.instance_generation}</dd>
        <dt>{t('Configuration revision', '配置修订版本')}</dt><dd class="mono">{item.config_revision}</dd>
      </dl>
      <pre>{JSON.stringify(item.fields, null, 2)}</pre>
    </details>
  {/if}
{/if}
