<script lang="ts">
  import type { DiffField } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import TopologyDiff from './TopologyDiff.svelte';
  import { isTelemetryOperation, telemetryDiffLabels } from './telemetry';
  import { label, type Locale } from './preferences';
  let { fields, expert = false, locale }: { fields: DiffField[]; expert?: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const internalPorts = $derived(fields.filter((field) => field.operation === 'port.create-internal'));
  const portDeletions = $derived(fields.filter((field) => field.operation === 'port.delete-internal'));
  const deletions = $derived(fields.filter((field) => field.operation === 'bridge.delete-isolated'));
  const qinq = $derived(fields.filter((field) => field.field === 'qinq_context'));
  const mtu = $derived(fields.some((field) => field.operation === 'interface.mtu.set' || field.operation === 'interface.mtu.clear'));
  const policing = $derived(fields.some((field) => field.operation === 'interface.policing.set'));
  const qos = $derived(fields.some((field) => field.operation === 'qos.configure'));
  const qosDetach = $derived(fields.some((field) => field.operation === 'qos.detach'));
  const qosAttach = $derived(fields.some((field) => field.operation === 'qos.attach'));
  const qosCreate = $derived(fields.some((field) => field.operation === 'qos.create'));
  const telemetry = $derived(fields.some(field => isTelemetryOperation(field.operation)));
  const telemetryClear = $derived(fields.some(field => field.operation === 'telemetry.exporter.clear'));
  function display(value: unknown, field: DiffField, side: 'before' | 'current' | 'after') {
    if (isTelemetryOperation(field.operation)) {
      if (value === 'configured') return t('Configured', '已配置');
      if (value === 'unconfigured') return t('Not configured', '未配置');
      if (value == null && side === 'current' && field.conflict) return t('Unavailable', '不可用');
      if (field.field === 'Collector targets') return Array.isArray(value) && value.length ? value.join(', ') : t('None', '无');
      if (value == null) {
        if (field.field.endsWith(' exporter')) return t('Unavailable', '不可用');
        const state = fields.find(next => next.intent_id === field.intent_id && next.field.endsWith(' exporter'))?.[side];
        return state === 'unconfigured' ? t('Not configured', '未配置') : t('Unset native value', '原生值未设置');
      }
      return String(value);
    }
    if (field.operation === 'qos.create') {
      if (value === null || value === undefined) return side === 'current' && field.conflict ? t('Unavailable', '不可用') : t('Not present', '不存在');
      return String(value);
    }
    if (field.operation === 'qos.configure' && value === null) return t('Unavailable', '不可用');
    if ((field.operation === 'qos.detach' || field.operation === 'qos.attach') && field.field === 'Port QoS binding') {
      if (typeof value !== 'string') return t('Unavailable', '不可用');
      return value === 'unbound' ? t('Unbound', '未绑定') : `QoS · ${value.slice(0, 8)}`;
    }
    if (field.operation === 'qos.attach' && value === null) {
      return side === 'current' && field.conflict ? t('Unavailable', '不可用') : t('Unbound', '未绑定');
    }
    if(field.operation==='bridge.multicast.configure')return value===null ? (field.conflict&&side==='current'?t('Unavailable or native default · review conflict', '不可用或采用原生默认值 · 请审阅冲突'):t('Native default (unset)', '原生默认值（未设置）')) : typeof value==='boolean'?(value?t('Enabled', '已启用'):t('Disabled', '已停用')):String(value);
 if(field.operation==='port.isolation.set') return typeof value==='boolean' ? (value ? t('Protected', '已保护') : t('Unprotected', '未保护')) : t('Unavailable', '不可用');
    if ((field.operation === 'bridge.spanning-tree.prepare' || field.operation === 'bridge.spanning-tree.configure') && value === null) return field.conflict && side === 'current' ? t('Native default / unavailable · review conflict', '原生默认值或不可用 · 请审阅冲突') : t('Native default (unset)', '原生默认值（未设置）');
    if ((field.operation === 'bridge.spanning-tree.prepare' || field.operation === 'bridge.spanning-tree.configure')) return typeof value === 'boolean' ? (value ? t('Enabled', '已启用') : t('Disabled', '已停用')) : String(value);
    if (field.operation === 'interface.policing.set' && value !== null && value !== undefined) {
      if (field.field.endsWith('_burst') && value === 0) return t('0 · OVS-selected default preserved', '0 · 保留 OVS 选择的默认值');
      if (field.field === 'ingress_policing_rate') return `${value} kbit/s${value === 0 ? t(' · disabled', ' · 已停用') : ''}`;
      if (field.field === 'ingress_policing_kpkts_rate') return `${value} kpps${value === 0 ? t(' · disabled', ' · 已停用') : ''}`;
    }
    if (field.field === 'mtu_request' && value === null) return field.conflict && side === 'current' ? t('Automatic / unavailable · review conflict', '自动或不可用 · 请审阅冲突') : t('Automatic · empty native request', '自动 · 原生请求为空');
    if (field.field === 'qinq_context' && value && typeof value === 'object') {
      const context = value as Record<string, unknown>;
      return `TPID ${context.ethertype ?? t('802.1ad (native default)', '802.1ad（原生默认值）')} · ${t('preserved', '已保留')}`;
    }
    if (Array.isArray(value) && value.length === 0 && ['trunks', 'cvlans'].includes(field.field)) {
      let mode = fields.find((other) => other.intent_id === field.intent_id && other.field === 'vlan_mode')?.[side];
      if (mode === null) {
        const tag = fields.find((other) => other.intent_id === field.intent_id && other.field === 'tag')?.[side];
        if (tag !== undefined) mode = tag === null ? 'trunk' : 'access';
      }
      if (field.field === 'cvlans') return mode === 'dot1q-tunnel' ? t('∅ · all customer VLANs', '∅ · 所有客户 VLAN') : t('∅ · not used', '∅ · 未使用');
      return ['trunk', 'native-tagged', 'native-untagged'].includes(String(mode)) ? t('∅ · all VLANs', '∅ · 所有 VLAN') : t('∅ · not used', '∅ · 未使用');
    }
    if (field.operation === 'port.delete-internal') {
      if (value === 'absent') return t('Not present', '不存在');
      if (value && typeof value === 'object') {
        const graph = value as Record<string, unknown>;
        if ('state' in graph) return t('Removed · rollback recreates with new identities', '已移除 · 回滚会用新标识重建对象');
        const config = graph.configuration as Record<string, unknown>;
        return `${String(config.bridge_name)} → ${String(config.name)} · internal · ${t('access VLAN', '接入 VLAN')} ${String(config.vlan_id)}`;
      }
    }
    if (field.operation === 'port.create-internal' && value === 'absent') return t('Not present', '不存在');
    if (field.operation === 'port.create-internal' && value === 'name occupied') return t('Name in use', '名称已被占用');
    if (field.operation === 'port.create-internal' && value && typeof value === 'object') {
      const port = value as Record<string, unknown>;
      return `${String(port.bridge)} → ${String(port.name)} · internal · ${t('access VLAN', '接入 VLAN')} ${String(port.tag)}`;
    }
    if (field.operation === 'bridge.delete-isolated' && value && typeof value === 'object') {
      const graph = value as Record<string, unknown>;
      return 'state' in graph
        ? t('Removed · rollback recreates with new identities', '已移除 · 回滚会用新标识重建对象')
        : String(graph.name) + t(' · Bridge → local Port → internal Interface', ' · 网桥 → 本地端口 → 内部接口');
    }
    return text(value, field.field);
  }
  const text = (value: unknown, field: string) =>
    value === null || value === undefined
      ? t('Native default / unknown', '原生默认值或未知')
      : Array.isArray(value) && value.length === 0
        ? field === 'trunks'
          ? t('∅ · all VLANs', '∅ · 所有 VLAN')
          : '∅'
        : JSON.stringify(value);
  const treeFields: Record<string, [string, string]> = {
    'stp_enable': ['STP enabled', '启用 STP'],
    'rstp_enable': ['RSTP enabled', '启用 RSTP'],
    'other_config.stp-priority': ['STP priority', 'STP 优先级'],
    'other_config.stp-hello-time': ['STP hello time (seconds)', 'STP Hello 间隔（秒）'],
    'other_config.stp-max-age': ['STP max age (seconds)', 'STP 最大老化时间（秒）'],
    'other_config.stp-forward-delay': ['STP forward delay (seconds)', 'STP 转发延迟（秒）'],
    'other_config.rstp-priority': ['RSTP priority', 'RSTP 优先级'],
    'other_config.rstp-max-age': ['RSTP max age (seconds)', 'RSTP 最大老化时间（秒）'],
    'other_config.rstp-forward-delay': ['RSTP forward delay (seconds)', 'RSTP 转发延迟（秒）'],
  };
  const telemetryLabelsZh: Record<string, string> = {
    'sflow exporter': 'sFlow 导出器',
    'netflow exporter': 'NetFlow 导出器',
    'ipfix exporter': 'IPFIX 导出器',
    'Collector targets': '采集目标',
    sampling: '采样率',
    polling: '轮询间隔（秒）',
    active_timeout: '活跃流超时（秒）',
    obs_domain_id: '观测域 ID',
    obs_point_id: '观测点 ID',
  };
  const reviewLabels: Record<string, [string, string]> = {
    vlan_mode: ['VLAN mode', 'VLAN 模式'],
    tag: ['VLAN tag', 'VLAN 标签'],
    trunks: ['Trunk VLANs', '中继 VLAN'],
    cvlans: ['Customer VLANs', '客户 VLAN'],
    qinq_context: ['QinQ context', 'QinQ 配置依据'],
    lacp: ['LACP mode', 'LACP 模式'],
    bond_mode: ['Bond mode', 'Bond 模式'],
    'other_config.lacp-fallback-ab': ['LACP active-backup fallback', 'LACP 主备回退'],
    protected: ['Protected Port', '受保护端口'],
    mcast_snooping_enable: ['Multicast snooping enabled', '启用组播侦听'],
    'other_config.mcast-snooping-aging-time': ['Multicast aging time (seconds)', '组播老化时间（秒）'],
    'other_config.mcast-snooping-table-size': ['Multicast table size', '组播表大小'],
    'other_config.mcast-snooping-disable-flood-unregistered': ['Restrict unregistered multicast flooding', '限制未注册组播泛洪'],
    mtu_request: ['MTU request (bytes)', '请求 MTU（字节）'],
    mtu_default_dependency: ['Automatic MTU dependency (bytes)', '自动 MTU 依赖（字节）'],
    ingress_policing_rate: ['Ingress bandwidth (kbit/s)', '入口带宽（kbit/s）'],
    ingress_policing_kpkts_rate: ['Ingress packet rate (kpps)', '入口包速率（kpps）'],
    ingress_policing_burst: ['Ingress bandwidth burst', '入口带宽突发量'],
    ingress_policing_kpkts_burst: ['Ingress packet burst', '入口包突发量'],
  };
  const objectLabels: Record<string, [string, string]> = {
    Bridge: ['Bridge', '网桥'], Port: ['Port', '端口'], Interface: ['Interface', '接口'],
  };
  function objectLabel(table: string) {
    return Object.hasOwn(objectLabels, table) ? t(...objectLabels[table]) : table;
  }
  function fieldLabel(field: DiffField) {
    if (field.operation === 'port.create-internal') return t('Create internal Port', '创建内部端口');
    if (field.operation === 'port.delete-internal') return t('Delete internal Port', '删除内部端口');
    if (field.operation === 'bridge.spanning-tree.prepare' || field.operation === 'bridge.spanning-tree.configure')
      return Object.hasOwn(treeFields, field.field) ? t(...treeFields[field.field]) : field.field;
    if (isTelemetryOperation(field.operation)) {
      const labels = locale === 'zh-CN' ? telemetryLabelsZh : telemetryDiffLabels;
      return Object.hasOwn(labels, field.field) ? labels[field.field] : field.field;
    }
    return Object.hasOwn(reviewLabels, field.field) ? t(...reviewLabels[field.field]) : field.field;
  }
  function nativeField(field: DiffField): string {
    const key = field.field;
    if (field.authority !== 'ovsdb-configuration' || key === 'qinq_context') return '';
    if (isTelemetryOperation(field.operation)) {
      if (key === 'Collector targets') return 'targets';
      if (!key.endsWith(' exporter') && Object.hasOwn(telemetryLabelsZh, key)) return key;
      return '';
    }
    return Object.hasOwn(treeFields, key) || Object.hasOwn(reviewLabels, key) ? key : '';
  }
</script>

{#if mtu}<div class="notice warning"><strong>{t('Interface MTU request', '接口 MTU 请求')}</strong><p>{t('Values are bytes. Review the peer and management path before Safe Apply. The confirmation window waits for the actual device MTU; automatic mode depends on the current Bridge devices. Rollback restores the original explicit or empty request with captured dependencies and verifies the actual device value.', '数值单位为字节。安全应用前，请审阅对端和管理路径。服务端观测到设备实际 MTU 后才开始确认计时。自动模式依赖当前网桥的设备。回滚会按已记录的依赖恢复原有显式值或空请求，并核对设备实际值。')}</p></div>{/if}
{#if policing}<div class="notice warning"><strong>{t('Interface ingress policing', '接口入口限速')}</strong><p>{t('Bandwidth is kbit/s; packet rate is kpps. Only one rate is enabled. Both burst values remain zero, preserving OVS-selected defaults. Review the management path before Safe Apply. The server separately checks supported installed Linux rules and native configuration before confirmation and after rollback; this does not measure actual traffic effectiveness. Changed attachment or conflicting rules require a new review.', '带宽单位为 kbit/s，包速率单位为 kpps。仅启用一种速率。两项突发值均保持为零，沿用 OVS 选择的默认值。安全应用前请审阅管理路径。服务端会在确认前及回滚后分别检查已安装且受支持的 Linux 规则和原生配置。实际限速效果需另行测量。连接关系变化或规则冲突时，请重新审阅。')}</p></div>{/if}
{#if qos}<div class="notice warning"><strong>{t('QoS rate change', 'QoS 速率变更')}</strong><p>{t('Review the affected Port and management path before Safe Apply. The server checks the native configuration and installed Linux rates before confirmation and after rollback.', '安全应用前，请审阅受影响的端口和管理路径。服务端会在确认前及回滚后检查原生配置和 Linux 已安装的速率。')}</p></div>{/if}
{#if qosDetach}<div class="notice warning"><strong>{t('Remove egress shaping from this Port', '移除此端口的出口整形')}</strong><p>{t('Traffic can use the Port without the configured rates after detachment. The QoS and Queue objects remain available for guarded rollback. Review the affected traffic and management path before Safe Apply.', '解绑后，流量可通过端口，原速率设置不再生效。保护性回滚可继续使用已保留的 QoS 与队列对象。安全应用前，请审阅受影响的流量和管理路径。')}</p></div>{/if}
{#if qosAttach}<div class="notice warning"><strong>{t('Apply egress shaping to this Port', '为此端口应用出口整形')}</strong><p>{t('Review the affected traffic and management path before Safe Apply. The server verifies that Linux installs the reviewed HFSC configuration. Rollback restores the Port\'s unshaped default scheduler.', '安全应用前，请审阅受影响的流量和管理路径。服务端会核对 Linux 是否已安装审阅过的 HFSC 配置。回滚会恢复端口原有的默认调度器。')}</p></div>{/if}
{#if qosCreate}<div class="notice"><strong>{t('Create an unbound QoS profile', '创建未绑定的 QoS 配置')}</strong><p>{t('Safe Apply verifies the saved HFSC profile and dedicated Queues. Rollback removes them while the configuration and references still match the creation.', '安全应用会验证已保存的 HFSC 配置和专用队列。配置及引用仍与创建时一致时，回滚会移除这些对象。')}</p></div>{/if}
{#if telemetry}
  <div class="notice warning">
    <strong>{t('Bridge exporter Safe Apply', '网桥导出器安全应用')}</strong>
    {#if telemetryClear}
      <p>{t('Disabling the exporter stops export to the listed collector destinations. Guarded rollback can restore the configuration with a fresh exporter identity.', '停用导出器后，将停止向列出的采集目标发送数据。保护性回滚可使用新的导出器标识恢复配置。')}</p>
    {:else}
      <p>{t('Review the UDP collector destinations and the basic settings. Export traffic and switch load may change. Guarded rollback can restore the prior exporter configuration.', '请审阅 UDP 采集目标和基本设置。导出流量及交换负载可能变化。保护性回滚可恢复先前的导出器配置。')}</p>
    {/if}
    <p>{t('Safe Apply checks OVSDB configuration and daemon acknowledgement. Collector delivery is unverified.', '安全应用会检查 OVSDB 配置及守护进程确认。请另行核对采集端收包情况。')}</p>
  </div>
{/if}
{#if qinq.length}
  <div class="notice warning"><strong>{t('QinQ service and customer VLANs', 'QinQ 服务 VLAN 与客户 VLAN')}</strong><p>{t('The service VLAN is the outer tag. An empty customer VLAN list permits all customer VLANs. The native TPID is preserved; external dependency changes block reuse of this review and guarded rollback.', '服务 VLAN 使用外层标签。客户 VLAN 清单为空时允许所有客户 VLAN。保留原生 TPID。外部依赖发生变化时，请重新审阅，保护性回滚也会被阻止。')}</p></div>
  {#if expert}{#each qinq as field}<details><summary>{t('QinQ native dependency evidence', 'QinQ 原生依赖证据')}</summary><pre>{JSON.stringify({ original: field.before, current: field.current }, null, 2)}</pre></details>{/each}{/if}
{/if}
{#if internalPorts.length}
  <div class="notice">
    <strong>{t('New internal access Port and Interface', '新建内部接入端口及接口')}</strong>
    <p>{t('The existing Bridge and local port are preserved. Rollback removes the new pair only while its configuration and parent membership are unchanged. Host IP configuration is a separate operation.', '保留现有网桥和本地端口。新增端口和接口的配置及所属关系仍与创建时一致时，回滚才会将其移除。主机 IP 需单独配置。')}</p>
  </div>
  {#if expert}{#each internalPorts as field}<details><summary>{t('Parent binding and new object identities', '父对象绑定与新对象标识')}</summary><pre>{JSON.stringify({ port: field.object, target: field.after }, null, 2)}</pre></details>{/each}{/if}
{/if}

{#if portDeletions.length}
  <div class="notice warning">
    <strong>{t('Delete internal access Port and Interface', '删除内部接入端口及接口')}</strong>
    <p>{t('The parent Bridge, local port and other members are preserved. Rollback recreates this pair with new identities and the same access VLAN. Changed configuration, references or host dependencies block deletion or recovery.', '保留所属网桥、本地端口及其他成员。回滚会使用新标识重新创建端口及接口，并恢复相同的接入 VLAN。配置、引用或主机依赖变化时，删除或恢复将被阻止。')}</p>
  </div>
  {#if expert}{#each portDeletions as field}<details><summary>{t('Original and reserved replacement identities', '原对象标识与预留替换标识')}</summary><pre>{JSON.stringify({ original: field.before, proposed: field.after }, null, 2)}</pre></details>{/each}{/if}
{/if}

{#if deletions.length}
  <div class="notice warning">
    <strong>{t('Rollback recreates with new identities', '回滚会使用新标识重新创建对象')}</strong>
    <p>{t('Deletion removes the isolated Bridge and its local Port and Interface. Recovery creates new objects; old identities remain retired. Changed configuration or external dependencies block deletion or recovery.', '删除操作移除独立网桥及其本地端口和接口。恢复会创建新对象，旧标识仍处于退役状态。配置或外部依赖变化时，删除或恢复将被阻止。')}</p>
  </div>
  {#if expert}
    {#each deletions as field}
      <details>
        <summary>{t('Original and reserved replacement identities', '原对象标识与预留替换标识')}</summary>
        <pre>{JSON.stringify({ original: field.before, proposed: field.after }, null, 2)}</pre>
      </details>
    {/each}
  {/if}
{/if}

{#each fields.filter(field => field.field === 'native_topology') as field}<TopologyDiff {field} {expert} {locale} />{/each}
{#if fields.some(field => field.field !== 'native_topology') || fields.length === 0}
<!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll a wide Diff.) -->
<div class="table-scroll diff-scroll" tabindex="0" role="region" aria-label={t('Configuration Diff', '配置差异')}>
  <table>
    <caption>{t('Original → Current → Yours · values supplied by the server', '原始值 → 当前值 → 提议值 · 由服务端提供')}</caption>
    <thead>
      <tr>
        <th scope="col" class="object-column">{t('Object / field', '对象 / 字段')}</th>
        <th scope="col">{t('Original', '原始值')}</th>
        <th scope="col">{t('Current', '当前值')}</th>
        <th scope="col">{t('Yours', '提议值')}</th>
      </tr>
    </thead>
    <tbody>
      {#each fields.filter(field => field.field !== 'native_topology') as field}
        {@const id = field.object.management_id}
        {@const reference = objectLabel(field.object.table) + ' · ' + id.slice(0, 8)}
        {@const native = expert ? nativeField(field) : ''}
        <tr class:conflict={field.conflict}>
          <th scope="row">
            {#if field.operation !== 'qos.create'}
              <span class="diff-object">
                {#if field.object.table === 'Port' && !['port.create-internal', 'port.delete-internal'].includes(field.operation ?? '')}
                  <Link href={`/ports/${id}`}>{id.slice(0, 8)}</Link>
                {:else if field.object.table === 'Interface'}
                  <Link href={`/interfaces/${id}`}>{reference}</Link>
                {:else if isTelemetryOperation(field.operation)}
                  <Link href={`/visibility/telemetry/${id}`}>{reference}</Link>
                {:else}{reference}{/if}
              </span>
            {/if}
            <span>{fieldLabel(field)}</span>
            {#if native}<code class="diff-native-field">{native}</code>{/if}
            {#if field.conflict}<span class="badge">{t('Conflict', '冲突')}</span>{/if}
          </th>
          <td>{display(field.before, field, 'before')}</td>
          <td>{display(field.current, field, 'current')}</td>
          <td>{display(field.after, field, 'after')}</td>
        </tr>
      {:else}
        <tr><td colspan="4">{t('No field changes to review.', '没有待审阅的字段变更。')}</td></tr>
      {/each}
    </tbody>
  </table>
</div>
{/if}

<style>
  .diff-scroll { min-inline-size: 0; overflow-x: auto; }
  .diff-scroll table { min-inline-size: 42rem; table-layout: fixed; }
  .diff-scroll .object-column { inline-size: max(10rem, 28%); }
  .diff-object { display: block; margin-block-end: 0.25rem; }
  .diff-object :global(a) { white-space: nowrap; overflow-wrap: normal; }
  .diff-native-field { display: block; margin-block-start: 0.25rem; }
</style>
