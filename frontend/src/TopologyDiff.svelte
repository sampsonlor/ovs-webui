<script lang="ts">
  import type { DiffField, TopologyMemberName, TopologyNode } from '../../clients/typescript/public-v1.generated';
  import { label, type Locale } from './preferences';
  import { capturedTopologyName, topologyBindingKey, topologyTunnelFields } from './topology-diff';

  let { field, expert, locale }: { field: DiffField; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const objectNames: Record<string, [string, string]> = {
    Bridge: ['Bridge', '网桥'], Port: ['Port', '端口'], Interface: ['Interface', '接口'], Mirror: ['Mirror', '镜像'],
  };
  const fieldNames: Record<string, [string, string]> = {
    tunnel: ['Tunnel settings', '隧道设置'],
    tunnel_reason: ['Tunnel status code', '隧道状态码'],
    vlan_mode: ['VLAN mode', 'VLAN 模式'],
    tag: ['VLAN tag', 'VLAN 标签'],
    trunks: ['Trunk VLANs', 'Trunk VLAN'],
    cvlans: ['Customer VLANs', '客户 VLAN'],
    lacp: ['LACP mode', 'LACP 模式'],
    bond_mode: ['Bond mode', 'Bond 模式'],
    'lacp-fallback-ab': ['LACP fallback', 'LACP 回退'],
    ofport_request: ['Requested OpenFlow port', '请求的 OpenFlow 端口'],
    mtu_request: ['Requested MTU', '请求的 MTU'],
    ingress_policing_rate: ['Ingress bandwidth limit', '入口带宽限制'],
    ingress_policing_burst: ['Ingress bandwidth burst', '入口带宽突发量'],
    ingress_policing_kpkts_rate: ['Ingress packet rate limit', '入口包速率限制'],
    ingress_policing_kpkts_burst: ['Ingress packet burst', '入口包突发量'],
    patch_peer: ['Patch peer', 'Patch 对端'],
  };
  function objectName(table: string): string {
    return Object.hasOwn(objectNames, table) ? t(...objectNames[table]) : table;
  }
  function fieldName(key: string): string {
    if (key === 'mirror') return t('Mirror selectors and output', '镜像选择器与输出');
    return !expert && Object.hasOwn(fieldNames, key) ? t(...fieldNames[key]) : key;
  }

  function nodes(value: unknown): TopologyNode[] {
    return Array.isArray(value) ? value as TopologyNode[] : [];
  }
  const original = $derived(nodes(field.before));
  const current = $derived(nodes(field.current));
  const yours = $derived(nodes(field.after));
  const sides = $derived([
    { nodes: original, names: field.topology_member_names?.draft },
    { nodes: current, names: field.topology_member_names?.current },
    { nodes: yours, names: field.topology_member_names?.draft },
  ]);
  const objects = $derived([...new Map([...original, ...current, ...yours].map(
    (node) => [topologyBindingKey(node.binding), node],
  )).values()]);
  function membership(node: TopologyNode, side: TopologyNode[], names?: TopologyMemberName[]) {
    return node.links.map((binding) => capturedTopologyName(binding, side, names) ??
      `${t('Name unavailable', '名称不可用')} (${objectName(binding.table)} ${binding.management_id.slice(0, 8)})`).join(', ');
  }
  function displayValue(value: unknown): string {
    if (Array.isArray(value))
      return value.length ? value.map(displayValue).join(', ') : t('Native default / empty', '原生默认值 / 空');
    if (value && typeof value === 'object')
      return Object.entries(value).map(([key, entry]) => `${key}: ${displayValue(entry)}`).join(' · ');
    return value === null || value === undefined ? t('Unknown', '未知') : String(value);
  }
  function mirrorSummary(value: unknown, side: TopologyNode[]) {
    const unknown = t('Unknown', '未知');
    if (!value || typeof value !== 'object') return t('Unknown native selectors', '原生选择器未知');
    const configuration = value as Record<string, unknown>;
    const port = (id: unknown) => typeof id === 'string'
      ? side.find(node => node.binding.table === 'Port' && node.binding.management_id === id)?.name ?? t('Unavailable Port', '端口不可用')
      : unknown;
    const selected = (ids: unknown) => Array.isArray(ids) ? ids.length ? ids.map(port).join(', ') : t('None', '无') : unknown;
    const all = t('All Bridge Ports', '网桥的所有端口');
    const vlans = Array.isArray(configuration.select_vlans)
      ? configuration.select_vlans.length ? configuration.select_vlans.join(', ') : t('All VLANs', '所有 VLAN')
      : unknown;
    const output = configuration.output_port_id ? port(configuration.output_port_id)
      : configuration.output_vlan ? `RSPAN VLAN ${configuration.output_vlan}` : unknown;
    const length = configuration.snaplen === null ? t('Native default (unset)', '原生默认值（未设定）')
      : typeof configuration.snaplen === 'string' ? t(`${configuration.snaplen} bytes`, `${configuration.snaplen} 字节`) : unknown;
    return [
      `${t('Entering', '进入')}: ${configuration.select_all === true ? all : selected(configuration.source_port_ids)}`,
      `${t('leaving', '离开')}: ${configuration.select_all === true ? all : selected(configuration.destination_port_ids)}`,
      `${t('VLAN filter', 'VLAN 过滤')}: ${vlans}`,
      `${t('output', '输出')}: ${output}`,
      `${t('snap length', '抓取长度')}: ${length}`,
    ].join(' · ');
  }
</script>

<section class="panel" aria-label={t('Native topology Diff', '原生拓扑差异')}>
  <h2>{t('Native topology', '原生拓扑')} · {field.operation}</h2>
  <p class="notice warning">{t(
    "High-risk Safe Apply. Review the management path and sole uplink. Deletion retires identities. Recovery recreates deleted objects with fresh identities. Unknown configuration stays in the server's protected recovery image.",
    '此操作需要高风险安全应用。请审阅管理路径和唯一上行。删除会注销原身份，恢复会为重新创建的对象分配新身份。未知配置保存在服务端受保护的恢复镜像中。',
  )}</p>
  {#if field.conflict}
    <p class="notice warning">{t(
      'Configuration or ownership changed. Discard and restage against the current topology. A new review is required.',
      '配置或归属已变化。请丢弃本次变更，按当前拓扑重新暂存并审阅。',
    )}</p>
  {/if}
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard access to a wide review table.) -->
  <div class="table-scroll topology-scroll" tabindex="0" role="region" aria-label={t(
    'Topology original current and yours', '拓扑原始值、当前值和提议值',
  )}>
    <table>
      <caption>{t('Original → Current → Yours · immutable objects and native settings', '原始值 → 当前值 → 提议值 · 不可变对象与原生配置')}</caption>
      <thead>
        <tr>
          <th scope="col" class="object-column">{t('Object', '对象')}</th>
          <th scope="col">{t('Original', '原始值')}</th>
          <th scope="col">{t('Current', '当前值')}</th>
          <th scope="col">{t('Yours', '提议值')}</th>
        </tr>
      </thead>
      <tbody>
        {#each objects as object (topologyBindingKey(object.binding))}
          <tr>
            <th scope="row">
              <span class="object-name">{object.name}</span>
              <span class="object-type">{objectName(object.binding.table)}</span>
              {#if expert}<small class="mono">{object.binding.management_id}<br />{object.binding.ovs_uuid}</small>{/if}
            </th>
            {#each sides as side}
              {@const entry = side.nodes.find(node => topologyBindingKey(node.binding) === topologyBindingKey(object.binding))}
              <td>
                {#if entry}
                  <p>{entry.binding.table === 'Port' && entry.links.length > 1 ? t('Bond Port', 'Bond 端口') : objectName(entry.binding.table)}{entry.native_type && !entry.configuration_summary?.tunnel ? ` · ${entry.native_type}` : ''}</p>
                  {#if entry.links.length}<p>{t('Members', '成员')}: {membership(entry, side.nodes, side.names)}</p>{/if}
                  {#if entry.configuration_summary}
                    <dl>
                      {#each Object.entries(entry.configuration_summary) as [key, value]}
                        {#if key === 'tunnel'}
                          {#each topologyTunnelFields(value, entry.configuration_summary.tunnel_reason, locale, expert) as setting (setting.field)}
                            <dt>{#if expert}<code>{setting.name}</code>{:else}{setting.name}{/if}</dt>
                            <dd>{setting.value}</dd>
                          {:else}
                            <dt>{fieldName(key)}</dt><dd>{t('Unknown', '未知')}</dd>
                          {/each}
                        {:else}
                          <dt>{fieldName(key)}</dt>
                          <dd>{key === 'mirror' ? mirrorSummary(value, side.nodes) : displayValue(value)}</dd>
                        {/if}
                      {/each}
                    </dl>
                  {/if}
                  {#if expert}<small class="mono">{t('Configuration digest', '配置摘要')}: {entry.configuration_digest}</small>{/if}
                {:else}
                  <span>{t('Not present', '不存在')}</span>
                {/if}
              </td>
            {/each}
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
</section>

<style>
  .topology-scroll { min-inline-size: 0; overflow-x: auto; }
  table { min-inline-size: 42rem; table-layout: fixed; }
  .object-column { width: 28%; }
  thead th, .object-type { white-space: nowrap; }
  .object-name, .object-type { display: block; }
  .object-name { overflow-wrap: anywhere; }
</style>
