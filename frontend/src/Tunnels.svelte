<script lang="ts">
  import type { Resource, TopologyNode } from '../../clients/typescript/public-v1.generated';
  import type { Model } from './model';
  import { controller } from './model';
  import { has } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { tunnelMessage, tunnelOption } from './tunnel';
  let { model, expert, desktop, locale }: {model: Model; expert: boolean; desktop: boolean; locale: Locale} = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const creating = $derived(model.path === '/switching/tunnels/new');
  const detail = $derived(!creating && model.path.split('/').length === 4);
  const data = $derived(model.resource.value);
  const item = $derived(detail ? data as unknown as Resource|null : null);
  const native = $derived(item?.native_tunnel);
  const items = $derived(!detail && !creating && Array.isArray(data?.items) ? data.items as Resource[] : []);
  const nodes = $derived(creating && Array.isArray(data?.nodes) ? data.nodes as TopologyNode[] : []);
  function record(value:unknown):Record<string,unknown> { return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string,unknown> : {}; }
  const authority = $derived(record(data?.tunnel_authority));
  const targets = $derived(record(data?.tunnel_creation_targets));
  const types = $derived(creating && Array.isArray(data?.tunnel_runtime_types) ? data.tunnel_runtime_types.filter((v):v is string => typeof v === 'string' && ['vxlan','geneve','gre'].includes(v)) : ['vxlan','geneve','gre']);
  const source = $derived(record(item?.source));
  const candidate = $derived(model.workspace.value?.candidate);
  const blocked = $derived(model.busy || !!model.pending || !model.sessionReady || !candidate || !!candidate.consumed_by || candidate.intents.length !== 0);
  let initialized = $state('');
  let bridge = $state('');
  let name = $state('');
  let nativeType = $state('');
  let remote = $state('');
  let local = $state('');
  let key = $state('');
  let destination = $state('');
  let reviewed = $state(false);
  let deletionReviewed = $state(false);
  $effect(() => {
    const identity = creating ? 'new' : typeof item?.id === 'string' ? item.id : '';
    if (identity && initialized !== identity) {
      initialized = identity; reviewed = false; deletionReviewed = false;
      const config = native?.configuration;
      nativeType = config?.native_type ?? '';
      remote = config?.options.remote_ip ?? ''; local = config?.options.local_ip ?? '';
      key = config?.options.key ?? ''; destination = config?.options.dst_port ?? '';
      if (creating) { bridge = ''; name = ''; }
    }
  });
  const currentBridge = $derived(nodes.find(n => n.binding.table === 'Bridge' && n.binding.management_id === bridge));
  const names = $derived(Object.entries(targets).filter(([target, allowed]) => allowed === true && target.startsWith(bridge+':')).map(([target]) => target.slice(bridge.length+1)).sort());
  const available = $derived(desktop && model.resource.status === 'ready' && has(model.session,'workspace.write') && has(model.session,'ovs.tunnel.static.write') && (creating ? data?.tunnel_editable === true && !!currentBridge && authority[bridge] === true && targets[bridge+':'+name] === true : native?.execution.available === true));
  function options() { return {remote_ip:remote.trim() || null,local_ip:local.trim() || null,key:key.trim() || null,dst_port:destination.trim() || null}; }
  function stage(event:SubmitEvent, remove = false) {
    event.preventDefault(); if (!available || blocked || (remove ? !deletionReviewed : !reviewed)) return;
    const object = creating ? currentBridge?.binding : item && typeof item.management_id === 'string' && typeof item.ovs_uuid === 'string' && typeof item.instance_generation === 'string' ? {management_id:item.management_id,ovs_uuid:item.ovs_uuid,instance_generation:item.instance_generation,table:'Port'} : null;
    if (!object) return;
    void controller.stageNativeIntent({intent_id:crypto.randomUUID(),operation:remove?'tunnel.static.delete':creating?'tunnel.static.create':'tunnel.static.configure',object,topology:remove?{}:{...(creating?{name}:{}),tunnel:{native_type:nativeType,options:options()}}});
  }
  function next(cursor:string) { const q = new URLSearchParams(model.query);q.set('cursor',cursor);return '/switching/tunnels?'+q; }
  function observed(value:unknown):string {
    if(Array.isArray(value)) return value.length===1 ? observed(value[0]) : value.length===0 ? t('Not reported', '未报告') : t('Unknown', '未知');
    return typeof value==='string' || typeof value==='number' ? String(value) : t('Unknown', '未知');
  }
</script>

<section aria-label={t('Native static tunnels', '原生静态隧道')}>
  <p class="eyebrow">{t('Switching', '交换')}</p><h1>{t('Tunnels', '隧道')}</h1>
  <p>{t('Review native tunnel Ports and their endpoints. Configured endpoints and OVS port status do not prove remote reachability.', '查看原生隧道端口及其端点。远端可达性需要独立验证。')}</p>
  <LoadNotice load={model.resource} {locale} />
  {#if !detail && !creating}
    {#if desktop && has(model.session,'workspace.write') && has(model.session,'ovs.tunnel.static.write')}<p><Link href="/switching/tunnels/new">{t('Create static tunnel →', '创建静态隧道 →')}</Link></p>{/if}
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the native tunnel columns.) -->
    <div class="table-scroll" tabindex="0" role="region" aria-label={t('Tunnel inventory', '隧道清单')}><table><caption>{t('Observed tunnel Ports in this page', '本页观测到的隧道端口')}</caption><thead><tr><th>{t('Tunnel', '隧道')}</th><th>{t('Type', '类型')}</th><th>{t('Remote endpoint', '远端')}</th><th>{t('Observation', '观测')}</th><th>{t('Configuration', '配置')}</th></tr></thead><tbody>
      {#each items as entry(entry.id)}<tr><th scope="row"><Link href={`/switching/tunnels/${entry.id}`}>{typeof entry.name === 'string' ? entry.name : t('Tunnel', '隧道')}</Link></th><td>{entry.native_tunnel?.native_type??t('Unknown','未知')}</td><td>{entry.native_tunnel?.configuration?.options.remote_ip??t('Unknown','未知')}</td><td>{entry.state === 'observed' ? observationStatus('evidence', entry.state, locale) : observationStatus('observation', entry.state, locale)}</td><td>{entry.native_tunnel?.execution.available? t('Review available', '可供审阅') : tunnelMessage(entry.native_tunnel?.execution.reason, locale)}</td></tr>{/each}
    </tbody></table></div>
    {#if model.resource.status==='ready' && items.length===0}<p>{t('No tunnel Ports in this observation.', '此观测中没有隧道端口。')}</p>{/if}
    {#if typeof data?.next_cursor==='string'}<Link href={next(data.next_cursor)}>{t('Next page →', '下一页 →')}</Link>{/if}
  {:else if creating || item}
    <Link href="/switching/tunnels">{t('← Tunnels', '← 隧道')}</Link>
    <h2>{creating ? t('Create static tunnel', '创建静态隧道') : typeof item?.name === 'string' ? item.name : t('Tunnel details', '隧道详情')}</h2>
    {#if creating && model.resource.status==='ready' && data?.tunnel_editable!==true}<p role="status">{t('Creation is unavailable. Review a fresh, complete native topology, local management ownership and supported tunnel types before preparing a change.', '当前无法创建隧道。准备变更前，请核对最新的完整原生拓扑、本地管理权及支持的隧道类型。')}</p>{/if}
    {#if !creating && native}
      <p>{t('Native type:', '原生类型')} <strong>{native.native_type??t('Unknown','未知')}</strong> · {t('Configuration:', '配置')} {observationStatus('observation', native.configuration_availability, locale)}</p>
      <p>{t('Observation:', '观测')}{' '}{observationStatus('observation', typeof source.freshness === 'string' ? source.freshness : undefined, locale)} ·
        {#if typeof source.observed_at === 'string'}<time datetime={source.observed_at}>{formatTime(locale, source.observed_at) ?? source.observed_at}</time>
        {:else}{t('Unknown time', '时间未知')}{/if}</p>
      {#if source.freshness!=='fresh'}<p class="notice warning" role="status">{t('Values are last observed. Configuration changes require a fresh native observation.', '当前显示上次观测值。变更配置需要最新的原生观测。')}</p>{/if}
      <dl><dt>{t('Remote IP', '远端 IP')}</dt><dd>{tunnelOption(native, 'remote_ip', locale)}</dd><dt>{t('Local IP', '本地 IP')}</dt><dd>{tunnelOption(native, 'local_ip', locale)}</dd><dt>{t('Key / VNI', '键 / VNI')}</dt><dd>{tunnelOption(native, 'key', locale)}</dd><dt>{t('UDP destination port', 'UDP 目的端口')}</dt><dd>{tunnelOption(native, 'dst_port', locale)}</dd></dl>
      <p>{#if native.bridge_ref}<Link href={`/bridges/${native.bridge_ref.id}`}>{t('Review Bridge', '查看网桥')}</Link> · {/if}<Link href={`/ports/${item?.id}`}>{t('Review Port', '查看端口')}</Link>{#if native.interface_ref} · <Link href={`/interfaces/${native.interface_ref.id}`}>{t('Review Interface', '查看接口')}</Link>{/if}</p>
      <p><Link href={`/operations/events?object_id=${item?.id}`}>{t('Port events', '端口事件')}</Link> · <Link href={`/operations/audit?object_id=${item?.id}`}>{t('Port audit', '端口审计')}</Link></p>
      {#if native.operational}<section class="panel"><h3>{t('Native port status', '原生端口状态')}</h3><p>{t('Observed port number:', '观测到的端口号')} {observed(native.operational.ofport)} · {t('Link:', '链路')} {observed(native.operational.link_state)}</p><p>{t('Native status is a local OVS observation. Review routing and both tunnel endpoints separately.', '此状态来自本地 OVS。请分别核对路由和两端的隧道配置。')}</p></section>{/if}
    {/if}
    {#if !desktop}<p>{t('Review mode. Use a desktop to prepare a new tunnel change.', '当前为查阅模式。请使用桌面端准备隧道变更。')}</p>
    {:else if creating || native?.execution.available}
      <form onsubmit={event=>stage(event)} aria-label={creating ? t('Prepare static tunnel creation', '准备创建静态隧道') : t('Prepare static tunnel change', '准备静态隧道变更')}>
        <fieldset disabled={blocked || (creating ? data?.tunnel_editable!==true : !available)}><legend>{t('Native static endpoints', '原生静态端点')}</legend>
          {#if creating}<label for="tunnel-bridge">{t('Bridge', '网桥')}</label><select id="tunnel-bridge" required bind:value={bridge} onchange={()=>{name='';reviewed=false;}}><option value="">{t('Select Bridge', '选择网桥')}</option>{#each nodes.filter(n=>n.binding.table==='Bridge') as node(node.binding.management_id)}<option value={node.binding.management_id}>{node.name}</option>{/each}</select><label for="tunnel-name">{t('New immutable tunnel name', '新隧道名称（创建后固定）')}</label><select id="tunnel-name" required bind:value={name}><option value="">{t('Select available name', '选择可用名称')}</option>{#each names as value}<option {value}>{value}</option>{/each}</select>{#if bridge && names.length===0}<p>{t('No new tunnel names are available for local management on this Bridge.', '此网桥暂无可由本地管理的新隧道名称。')}</p>{/if}{/if}
          <label for="tunnel-type">{t('Tunnel type', '隧道类型')}</label><select id="tunnel-type" required bind:value={nativeType}><option value="">{t('Select native type', '选择原生类型')}</option>{#each types as value}<option {value}>{value==='vxlan'?'VXLAN':value==='geneve'?'Geneve':'GRE'}</option>{/each}</select>
          <label for="tunnel-remote">{t('Remote IP address', '远端 IP 地址')}</label><input id="tunnel-remote" required maxlength="128" placeholder="192.0.2.20" bind:value={remote}/>
          <label for="tunnel-local">{t('Local IP address (optional)', '本地 IP 地址（可选）')}</label><input id="tunnel-local" maxlength="128" bind:value={local}/>
          <label for="tunnel-key">{t('Key / VNI (optional)', '键 / VNI（可选）')}</label><input id="tunnel-key" inputmode="numeric" maxlength="10" pattern="[0-9]*" bind:value={key}/>
          <label for="tunnel-destination">{t('UDP destination port (optional)', 'UDP 目的端口（可选）')}</label><input id="tunnel-destination" inputmode="numeric" maxlength="5" pattern="[0-9]*" bind:value={destination}/>
          <p>{t('VXLAN and Geneve keys use 24 bits; GRE uses 32 bits and has no UDP destination port. Empty optional fields preserve native unset semantics in review and recovery.', 'VXLAN 和 Geneve 的键为 24 位，GRE 为 32 位且无需 UDP 目的端口。可选字段留空时，审阅和恢复会保留原生未设置状态。')}</p>
          <p class="notice warning">{t('Review endpoint routing and management connectivity. This change configures the tunnel Port only; underlay addresses and routes require their own workflow.', '请核对端点路由和管理连通性。此处配置隧道端口，底层地址与路由使用各自的流程。')}</p>
          {#if blocked && candidate?.intents.length}<p>{t('Review or discard the existing Candidate before preparing another tunnel change.', '准备另一项隧道变更前，请审阅或丢弃现有候选配置。')}</p>{/if}
          {#if creating && bridge && authority[bridge]!==true}<p>{t('This Bridge has no current local management ownership or uses an unsupported native combination.', '此网桥缺少当前本地管理权，或使用了不支持的原生组合。')}</p>{/if}
          <label class="check"><input type="checkbox" bind:checked={reviewed}/>{t('I reviewed the endpoints and management connectivity.', '我已核对端点和管理连通性。')}</label>
          <button type="submit" disabled={!available || !reviewed}>{t('Stage tunnel change', '暂存隧道变更')}</button>
        </fieldset>
      </form>
      {#if !creating}<form onsubmit={event=>stage(event,true)} aria-label={t('Prepare static tunnel deletion', '准备删除静态隧道')}><fieldset disabled={!available || blocked}><legend>{t('Delete tunnel', '删除隧道')}</legend><p>{t('Deletes this Port and Interface. Recovery recreates deleted objects with fresh identities and the captured native configuration.', '删除此端口和接口。恢复时将按捕获的原生配置重新创建对象，并分配新标识。')}</p><label class="check"><input type="checkbox" bind:checked={deletionReviewed}/>{t('I reviewed the tunnel deletion and its affected connectivity.', '我已核对隧道删除及受影响的连通性。')}</label><button type="submit" disabled={!deletionReviewed}>{t('Stage tunnel deletion', '暂存隧道删除')}</button></fieldset></form>{/if}
    {:else}<p role="status">{tunnelMessage(native?.execution.reason, locale)}</p>{/if}
    {#if expert && !creating && native}<dl><dt>{t('Management ID', '管理标识')}</dt><dd class="mono">{item?.id}</dd><dt>{t('Native field group', '原生字段组')}</dt><dd>Interface.type and static remote_ip / local_ip / key / dst_port options</dd><dt>{t('Configuration boundary', '配置边界')}</dt><dd>{native.reason || native.execution.reason || t('Qualified for review', '可供审阅')}</dd></dl>{/if}
  {/if}
</section>
