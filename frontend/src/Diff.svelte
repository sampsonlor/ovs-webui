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
      if (value === 'configured') return 'Configured';
      if (value === 'unconfigured') return 'Not configured';
      if (value == null && side === 'current' && field.conflict) return 'Unavailable';
      if (field.field === 'Collector targets') return Array.isArray(value) && value.length ? value.join(', ') : 'None';
      if (value == null) {
        if (field.field.endsWith(' exporter')) return 'Unavailable';
        const state = fields.find(next => next.intent_id === field.intent_id && next.field.endsWith(' exporter'))?.[side];
        return state === 'unconfigured' ? 'Not configured' : 'Unset native value';
      }
      return String(value);
    }
    if (field.operation === 'qos.create') {
      if (value === null || value === undefined) return side === 'current' && field.conflict ? 'Unavailable' : 'Not present';
      return String(value);
    }
    if (field.operation === 'qos.configure' && value === null) return 'Unavailable';
    if ((field.operation === 'qos.detach' || field.operation === 'qos.attach') && field.field === 'Port QoS binding') {
      if (typeof value !== 'string') return 'Unavailable';
      return value === 'unbound' ? 'Unbound' : `QoS · ${value.slice(0, 8)}`;
    }
    if (field.operation === 'qos.attach' && value === null) {
      return side === 'current' && field.conflict ? 'Unavailable' : 'Unbound';
    }
    if(field.operation==='bridge.multicast.configure')return value===null ? (field.conflict&&side==='current'?'Unavailable or native default · review conflict':'Native default (unset)') : typeof value==='boolean'?(value?'Enabled':'Disabled'):String(value);
 if(field.operation==='port.isolation.set') return typeof value==='boolean' ? (value ? 'Protected' : 'Unprotected') : 'Unavailable';
    if ((field.operation === 'bridge.spanning-tree.prepare' || field.operation === 'bridge.spanning-tree.configure') && value === null) return field.conflict && side === 'current' ? 'Native default / unavailable · review conflict' : 'Native default (unset)';
    if ((field.operation === 'bridge.spanning-tree.prepare' || field.operation === 'bridge.spanning-tree.configure')) return typeof value === 'boolean' ? (value ? 'Enabled' : 'Disabled') : String(value);
    if (field.operation === 'interface.policing.set' && value !== null && value !== undefined) {
      if (field.field.endsWith('_burst') && value === 0) return '0 · OVS-selected default preserved';
      if (field.field === 'ingress_policing_rate') return `${value} kbit/s${value === 0 ? ' · disabled' : ''}`;
      if (field.field === 'ingress_policing_kpkts_rate') return `${value} kpps${value === 0 ? ' · disabled' : ''}`;
    }
    if (field.field === 'mtu_request' && value === null) return field.conflict && side === 'current' ? 'Automatic / unavailable · review conflict' : 'Automatic · empty native request';
    if (field.field === 'qinq_context' && value && typeof value === 'object') {
      const context = value as Record<string, unknown>;
      return `TPID ${context.ethertype ?? '802.1ad (native default)'} · preserved`;
    }
    if (Array.isArray(value) && value.length === 0 && ['trunks', 'cvlans'].includes(field.field)) {
      let mode = fields.find((other) => other.intent_id === field.intent_id && other.field === 'vlan_mode')?.[side];
      if (mode === null) {
        const tag = fields.find((other) => other.intent_id === field.intent_id && other.field === 'tag')?.[side];
        if (tag !== undefined) mode = tag === null ? 'trunk' : 'access';
      }
      if (field.field === 'cvlans') return mode === 'dot1q-tunnel' ? '∅ · all customer VLANs' : '∅ · not used';
      return ['trunk', 'native-tagged', 'native-untagged'].includes(String(mode)) ? '∅ · all VLANs' : '∅ · not used';
    }
    if (field.operation === 'port.delete-internal') {
      if (value === 'absent') return 'Not present';
      if (value && typeof value === 'object') {
        const graph = value as Record<string, unknown>;
        if ('state' in graph) return 'Removed · rollback recreates with new identities';
        const config = graph.configuration as Record<string, unknown>;
        return `${String(config.bridge_name)} → ${String(config.name)} · internal · access VLAN ${String(config.vlan_id)}`;
      }
    }
    if (field.operation === 'port.create-internal' && value === 'absent') return 'Not present';
    if (field.operation === 'port.create-internal' && value === 'name occupied') return 'Name in use';
    if (field.operation === 'port.create-internal' && value && typeof value === 'object') {
      const port = value as Record<string, unknown>;
      return `${String(port.bridge)} → ${String(port.name)} · internal · access VLAN ${String(port.tag)}`;
    }
    if (field.operation === 'bridge.delete-isolated' && value && typeof value === 'object') {
      const graph = value as Record<string, unknown>;
      return 'state' in graph
        ? 'Removed · rollback recreates with new identities'
        : String(graph.name) + ' · Bridge → local Port → internal Interface';
    }
    return text(value, field.field);
  }
  const text = (value: unknown, field: string) =>
    value === null || value === undefined
      ? 'Native default / unknown'
      : Array.isArray(value) && value.length === 0
        ? field === 'trunks'
          ? '∅ · all VLANs'
          : '∅'
        : JSON.stringify(value);
  const treeFields: Record<string, string> = {'stp_enable':'STP enabled', 'rstp_enable':'RSTP enabled', 'other_config.stp-priority':'STP priority', 'other_config.stp-hello-time':'STP hello time (seconds)', 'other_config.stp-max-age':'STP max age (seconds)', 'other_config.stp-forward-delay':'STP forward delay (seconds)', 'other_config.rstp-priority':'RSTP priority', 'other_config.rstp-max-age':'RSTP max age (seconds)', 'other_config.rstp-forward-delay':'RSTP forward delay (seconds)'};
  const reviewLabels: Record<string, [string, string]> = {
    vlan_mode: ['VLAN mode', 'VLAN 模式'],
    tag: ['VLAN tag', 'VLAN 标签'],
    trunks: ['Trunk VLANs', '中继 VLAN'],
    cvlans: ['Customer VLANs', '客户 VLAN'],
    qinq_context: ['QinQ context', 'QinQ 配置依据'],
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
      return treeFields[field.field] ?? field.field;
    if (isTelemetryOperation(field.operation)) return telemetryDiffLabels[field.field] ?? field.field;
    return Object.hasOwn(reviewLabels, field.field) ? t(...reviewLabels[field.field]) : field.field;
  }
</script>

{#if mtu}<div class="notice warning"><strong>Interface MTU request</strong><p>Values are bytes. Review the peer and management path before Safe Apply. The confirmation window waits for the actual device MTU; automatic mode depends on the current Bridge devices. Rollback restores the original explicit or empty request with captured dependencies and verifies the actual device value.</p></div>{/if}
{#if policing}<div class="notice warning"><strong>Interface ingress policing</strong><p>Bandwidth is kbit/s; packet rate is kpps. Only one rate is enabled. Both burst values remain zero, preserving OVS-selected defaults. Review the management path before Safe Apply. The server separately checks supported installed Linux rules and native configuration before confirmation and after rollback; this does not measure actual traffic effectiveness. Changed attachment or conflicting rules require a new review.</p></div>{/if}
{#if qos}<div class="notice warning"><strong>QoS rate change</strong><p>Review the affected Port and management path before Safe Apply. The server checks the native configuration and installed Linux rates before confirmation and after rollback.</p></div>{/if}
{#if qosDetach}<div class="notice warning"><strong>Remove egress shaping from this Port</strong><p>Traffic can use the Port without the configured rates after detachment. The QoS and Queue objects remain available for guarded rollback. Review the affected traffic and management path before Safe Apply.</p></div>{/if}
{#if qosAttach}<div class="notice warning"><strong>Apply egress shaping to this Port</strong><p>Review the affected traffic and management path before Safe Apply. The server verifies that Linux installs the reviewed HFSC configuration. Rollback restores the Port's unshaped default scheduler.</p></div>{/if}
{#if qosCreate}<div class="notice"><strong>Create an unbound QoS profile</strong><p>Safe Apply verifies the saved HFSC profile and dedicated Queues. Rollback removes them while the configuration and references still match the creation.</p></div>{/if}
{#if telemetry}
  <div class="notice warning">
    <strong>Bridge exporter Safe Apply</strong>
    {#if telemetryClear}
      <p>Disabling the exporter stops export to the listed collector destinations. Guarded rollback can restore the configuration with a fresh exporter identity.</p>
    {:else}
      <p>Review the UDP collector destinations and the basic settings. Export traffic and switch load may change. Guarded rollback can restore the prior exporter configuration.</p>
    {/if}
    <p>Safe Apply checks OVSDB configuration and daemon acknowledgement. Collector delivery is unverified.</p>
  </div>
{/if}
{#if qinq.length}
  <div class="notice warning"><strong>QinQ service and customer VLANs</strong><p>The service VLAN is the outer tag. An empty customer VLAN list permits all customer VLANs. The native TPID is preserved; external dependency changes block reuse of this review and guarded rollback.</p></div>
  {#if expert}{#each qinq as field}<details><summary>QinQ native dependency evidence</summary><pre>{JSON.stringify({ original: field.before, current: field.current }, null, 2)}</pre></details>{/each}{/if}
{/if}
{#if internalPorts.length}
  <div class="notice">
    <strong>New internal access Port and Interface</strong>
    <p>The existing Bridge and local port are preserved. Rollback removes the new pair only while its configuration and parent membership are unchanged. Host IP configuration is a separate operation.</p>
  </div>
  {#if expert}{#each internalPorts as field}<details><summary>Parent binding and new object identities</summary><pre>{JSON.stringify({ port: field.object, target: field.after }, null, 2)}</pre></details>{/each}{/if}
{/if}

{#if portDeletions.length}
  <div class="notice warning">
    <strong>Delete internal access Port and Interface</strong>
    <p>The parent Bridge, local port and other members are preserved. Rollback recreates this pair with new identities and the same access VLAN. Changed configuration, references or host dependencies block deletion or recovery.</p>
  </div>
  {#if expert}{#each portDeletions as field}<details><summary>Original and reserved replacement identities</summary><pre>{JSON.stringify({ original: field.before, proposed: field.after }, null, 2)}</pre></details>{/each}{/if}
{/if}

{#if deletions.length}
  <div class="notice warning">
    <strong>Rollback recreates with new identities</strong>
    <p>Deletion removes the isolated Bridge and its local Port and Interface. Recovery creates new objects; old identities remain retired. Changed configuration or external dependencies block deletion or recovery.</p>
  </div>
  {#if expert}
    {#each deletions as field}
      <details>
        <summary>Original and reserved replacement identities</summary>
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
            {fieldLabel(field)}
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
  .diff-scroll table { min-width: 42rem; table-layout: fixed; }
  .diff-scroll .object-column { width: 28%; }
  .diff-scroll thead th, .diff-object { white-space: nowrap; }
  .diff-object { display: block; margin-block-end: 0.25rem; }
  .diff-object :global(a) { overflow-wrap: normal; }
</style>
