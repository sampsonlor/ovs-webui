<script lang="ts">
  import { untrack } from 'svelte';
  import type { Model } from './model';
  import { controller } from './model';
  import { has } from './policy';
  import type { ObjectBinding, TopologyNode, TopologyRequest } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { label, type Locale } from './preferences';
  let {model, desktop, expert, locale}:{model:Model;desktop:boolean;expert:boolean;locale:Locale}=$props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const data=$derived(model.resource.value);
  const reviewPolicy = $derived(data?.review_policy === 'High risk: review management connectivity and sole uplinks. New changes require desktop, current root object/name grants, native schema and Safe Apply. Foreign references, unsupported domains and host network dependencies block execution.'
    ? t('High risk: review management connectivity and sole uplinks. New changes require desktop, current root object/name grants, native schema and Safe Apply. Foreign references, unsupported domains and host network dependencies block execution.', '高风险。请审阅管理连通性和唯一上行链路。新变更需要桌面端、当前本机对象或名称授权、原生 schema 和安全应用。外部引用、不支持的功能域和主机网络依赖都会阻止执行。')
    : data?.review_policy ?? t('Topology changes require High-risk Safe Apply.', '拓扑变更需要执行高风险安全应用。'));
  const nodes=$derived((Array.isArray(data?.nodes)?data.nodes:[]) as TopologyNode[]);
  const authority=$derived((data?.authority??{}) as Record<string,boolean>);
  let selected=$state(untrack(()=>new URLSearchParams(model.query).get('target')??''));
  let operation=$state('port.create');
  let name=$state('');
  let nativeType=$state<'internal'|'system'>('internal');
  let interfaceNames=$state('');
  let destination=$state('');
  let peer=$state('');
  let ofport=$state('');
  let sources=$state<string[]>([]);
  let members=$state<string[]>([]);
  let reviewed=$state(false);
  let error=$state('');
  const current=$derived(nodes.find(n=>n.binding.management_id===selected));
  const creatingBridge=$derived(operation==='bridge.create-isolated');
  const objectTable=$derived(operation.startsWith('interface.')?'Interface':operation==='port.create'||operation==='bond.create'||operation==='bridge.delete-tree'?'Bridge':'Port');
  const reason=$derived(!desktop?t('New topology changes require desktop. Tablet and mobile support review and existing Safe Apply recovery.', '准备新的拓扑变更需要桌面端。平板和手机可审阅并恢复已有的安全应用。'):!model.sessionReady?t('Current session is unavailable.', '当前会话不可用。'):!has(model.session,'workspace.write')?t('Workspace write permission is required.', '此操作需要候选配置写入权限。'):model.resource.status!=='ready'||data?.state!=='fresh'?t('Current provider evidence is unavailable or stale.', '当前提供方证据不可用或已过期。'):creatingBridge?(!has(model.session,'ovs.bridge.create')?t('Bridge creation permission is required.', '此操作需要网桥创建权限。'):''):data?.editable!==true?t('Current schema, provider, topology permission or root authority is unavailable.', '当前缺少受支持的 schema、提供方、拓扑权限或本机 root 授权。'):!current||current.binding.table!==objectTable?t('Select an existing immutable object.', '请选择一个身份已固定的现有对象。'):!authority[selected]?t('This object has no root topology authority, has foreign domain dependencies or uses an unsupported device type.', '此对象缺少本机拓扑授权、存在其他域的依赖，或设备类型不受支持。'):'');
  const operations = $derived([
    ['bridge.create-isolated', t('Create isolated Bridge', '创建独立网桥')],
    ['port.create', t('Create Port + Interface', '创建端口和接口')],
    ['bond.create', t('Create Bond Port + Interfaces', '创建聚合端口和成员接口')],
    ['port.delete', t('Delete Port + member Interfaces', '删除端口和成员接口')],
    ['bridge.delete-tree', t('Delete Bridge + its Ports and Interfaces', '删除网桥及其端口和接口')],
    ['port.move', t('Move Port to another Bridge', '将端口移至另一网桥')],
    ['bond.members.set', t('Change Bond members explicitly', '显式调整聚合成员')],
    ['interface.ofport.set', t('Request OpenFlow port number', '申请 OpenFlow 端口号')],
    ['interface.ofport.clear', t('Use automatic OpenFlow allocation', '自动分配 OpenFlow 端口号')],
    ['interface.patch.connect', t('Convert two internal Interfaces to reciprocal Patch peers', '将两个内部接口转换为互为对端的 Patch 接口')],
    ['interface.patch.disconnect', t('Convert reciprocal Patch peers to internal Interfaces', '将一对 Patch 接口转换为内部接口')],
  ]);
  function binding(id:string):ObjectBinding {
    const n=nodes.find(n=>n.binding.management_id===id);if(!n || n.binding.table==='Mirror')throw new Error(t('Selected core object is no longer present. Refresh and review the topology.', '所选核心对象已不存在。请刷新并重新审阅拓扑。'));return n.binding;
  }
  function objectPath(n:TopologyNode) {return `/${({Bridge:'bridges',Port:'ports',Interface:'interfaces',Mirror:'switching/mirrors'} as Record<string,string>)[n.binding.table]}/${n.binding.management_id}`;}
  async function stage(event:SubmitEvent) {
    event.preventDefault();error='';if(reason||model.busy||model.pending||!reviewed)return;
    try {
      let intent:object;
      if(creatingBridge) intent={intent_id:crypto.randomUUID(),operation,name};
      else {
        const request:TopologyRequest={};
        if(operation==='port.create'||operation==='bond.create') {request.name=name;request.native_type=operation==='bond.create'?'system':nativeType;if(operation==='bond.create')request.interface_names=interfaceNames.split(',').map(v=>v.trim()).filter(Boolean);}
        if(operation==='port.move')request.destination_bridge=binding(destination);
        if(operation==='bond.members.set'){request.source_ports=sources.map(binding);request.member_interfaces=members.map(binding);}
        if(operation==='interface.ofport.set'){if(!/^[1-9][0-9]*$/.test(ofport)||Number(ofport)>65279)throw new Error(t('Enter an integer from 1 to 65279.', '请输入 1 到 65279 的整数。'));request.ofport_request=Number(ofport);}
        if(operation.startsWith('interface.patch.'))request.peer=binding(peer);
        intent={intent_id:crypto.randomUUID(),operation,object:binding(selected),topology:request};
      }
      await controller.stageNativeIntent(intent);
    }catch(e){error=e instanceof Error?e.message:t('Unable to prepare the topology change.', '无法准备拓扑变更。');}
  }
</script>

<header class="page-heading"><div><p class="eyebrow">{t('Switching / Core topology', '交换 / 核心拓扑')}</p><h1>{t('Topology and native operations', '拓扑和原生操作')}</h1><p>{t('Review Bridge → Port → Interface relationships. A Bond is a Port with multiple Interfaces.', '查看网桥 → 端口 → 接口关系。聚合端口可包含多个接口。')}</p></div><Link href="/interfaces">{t('Interface inventory →', '接口清单 →')}</Link></header>
<LoadNotice load={model.resource} {locale}/>
{#if data}
  <p class="notice warning">{String(reviewPolicy)}</p>
  {#if data.truncated}<p class="notice warning" role="alert">{t('This bounded editor shows 64 objects. Configuration is disabled because the selector is incomplete. Use the paginated inventory to review the full switch.', '此编辑器仅显示 64 个对象。列表不完整，配置操作已禁用。请使用分页清单审阅完整交换机。')}</p>{/if}
  <section class="panel"><h2>{t('Current native relationships', '当前原生关系')}</h2>
    {#each nodes.filter(n=>n.binding.table==='Bridge') as bridge (bridge.binding.management_id)}
      <details open><summary><Link href={objectPath(bridge)}>{bridge.name}</Link> · {t('Bridge', '网桥')} · {bridge.native_type || t('native system default', '原生系统默认值')}</summary><ul>
        {#each bridge.links as portBinding (portBinding.management_id)}
          {@const port=nodes.find(n=>n.binding.management_id===portBinding.management_id)}
          <li>{#if port}<Link href={objectPath(port)}>{port.name}</Link> · {port.links.length>1?t('Bond Port', '聚合端口'):t('Port', '端口')}<ul>{#each port.links as ifaceBinding (ifaceBinding.management_id)}{@const iface=nodes.find(n=>n.binding.management_id===ifaceBinding.management_id)}<li>{#if iface}<Link href={objectPath(iface)}>{iface.name}</Link> · {t('Interface', '接口')} · {iface.native_type||t('native system default', '原生系统默认值')}{#if expert}<small class="mono">{iface.binding.management_id}</small>{/if}{:else}{t('Interface outside this bounded view', '接口超出当前页面范围')}{/if}</li>{/each}</ul>{:else}{t('Port outside this bounded view', '端口超出当前页面范围')}{/if}</li>
        {/each}
      </ul></details>
    {/each}
  </section>
  {#if reason}<p class="notice warning" role="status">{reason}</p>{/if}
  <form class="panel form-panel" onsubmit={stage}>
    <h2>{t('Prepare a semantic change', '准备拓扑变更')}</h2>
    <label for="topology-operation">{t('Operation', '操作')}</label><select id="topology-operation" bind:value={operation} onchange={()=>{sources=[];members=[];reviewed=false;}}>{#each operations as [value,label]}<option {value}>{label}</option>{/each}</select>
    {#if !creatingBridge}<label for="topology-object">{t('Existing object', '现有对象')}</label><select id="topology-object" bind:value={selected} onchange={()=>{sources=[];members=[];reviewed=false;}}><option value="">{t('Select object', '请选择对象')}</option>{#each nodes.filter(n=>n.binding.table===objectTable) as node (node.binding.management_id)}<option value={node.binding.management_id}>{node.binding.table} · {node.name} · {node.binding.management_id.slice(0,8)}</option>{/each}</select>{/if}
    <fieldset disabled={!!reason||model.busy||!!model.pending||!model.sessionReady}>
      <legend>{t('Change parameters', '变更参数')}</legend>
      {#if creatingBridge||operation==='port.create'||operation==='bond.create'}
        <label for="topology-name">{t('New immutable name', '新对象名称')}</label><input id="topology-name" required maxlength="15" pattern="[a-zA-Z][a-zA-Z0-9_.-]*" bind:value={name}/>
        <p>{t('A new name requires a root creation grant. Renaming an existing identity is unavailable; delete and recreate through reviewed Candidates.', '新名称需要本机创建授权。现有身份无法改名，可通过经审阅的候选配置删除并重建。')}</p>
      {/if}
      {#if operation==='port.create'}<label for="topology-type">{t('Interface type', '接口类型')}</label><select id="topology-type" bind:value={nativeType}><option value="internal">{t('Internal virtual Interface', '内部虚拟接口')}</option><option value="system">{t('Existing Linux system device', '现有 Linux 系统设备')}</option></select>{/if}
      {#if operation==='bond.create'}<label for="topology-interfaces">{t('Existing Linux device names, comma separated', '现有 Linux 设备名称，以逗号分隔')}</label><input id="topology-interfaces" required bind:value={interfaceNames}/><p>{t('2–8 explicitly granted, unattached devices. Creates active-backup with LACP off. Review Bond/LACP and VLAN changes separately after creation.', '选择 2–8 个已明确授权且未接入的设备。创建时使用 active-backup，关闭 LACP。创建后请单独审阅 Bond/LACP 和 VLAN 变更。')}</p>{/if}
      {#if operation==='port.move'}<label for="topology-destination">{t('Destination Bridge', '目标网桥')}</label><select id="topology-destination" required bind:value={destination}><option value="">{t('Select Bridge', '请选择网桥')}</option>{#each nodes.filter(n=>n.binding.table==='Bridge') as node}<option value={node.binding.management_id}>{node.name} · {node.binding.management_id.slice(0,8)}</option>{/each}</select>{/if}
      {#if operation==='bond.members.set'}
        <p>{t('Select the complete desired member set. Adding a member requires its standalone source Port to be explicitly selected. Removing a member creates a separate Port and requires a new name grant; it is never silently deleted.', '请选择完整的目标成员集合。添加成员时须显式选择其原独立端口。移除成员会创建独立端口并需要新名称授权。')}</p>
        <fieldset><legend>{t('Explicit source Ports to consume', '明确选择将合并的源端口')}</legend>{#each nodes.filter(n=>n.binding.table==='Port'&&n.binding.management_id!==selected&&n.links.length===1) as node}<label><input type="checkbox" value={node.binding.management_id} bind:group={sources}/>{node.name}</label>{/each}</fieldset>
        <fieldset><legend>{t('Complete desired Interface membership', '完整的目标接口成员')}</legend>{#each nodes.filter(n=>n.binding.table==='Interface'&&(n.native_type===''||n.native_type==='system')) as node}<label><input type="checkbox" value={node.binding.management_id} bind:group={members}/>{node.name}</label>{/each}</fieldset>
      {/if}
      {#if operation==='interface.ofport.set'}<label for="topology-ofport">{t('Requested OpenFlow port number', '申请的 OpenFlow 端口号')}</label><input id="topology-ofport" inputmode="numeric" required bind:value={ofport}/><p>{t('1–65279. Requested and actual allocation remain separate; confirmation needs actual allocation proof.', '可申请 1–65279。申请值与实际分配分别显示，确认前需核实实际分配。')}</p>{/if}
      {#if operation.startsWith('interface.patch.')}<label for="topology-peer">{t('Explicit peer Interface', '指定对端接口')}</label><select id="topology-peer" required bind:value={peer}><option value="">{t('Select Interface', '请选择接口')}</option>{#each nodes.filter(n=>n.binding.table==='Interface'&&n.binding.management_id!==selected) as node}<option value={node.binding.management_id}>{node.name} · {node.native_type}</option>{/each}</select><p>{t('Only standalone, non-local internal ↔ reciprocal Patch pairs with compatible empty MTU/allocation and disabled policing configuration. Provider-specific, tunnel and DPDK transitions require their own domain workflow.', '仅支持符合条件的独立、非本地内部接口与互为对端的 Patch 接口。MTU 和端口分配请求须为空，入站限速须禁用。提供方专用、隧道及 DPDK 类型请使用对应流程。')}</p>{/if}
      {#if operation.includes('delete')}<p class="notice warning">{t('This deletes native objects. Strong-reference garbage collection is verified. Recovery reserves fresh identities; historical links remain attached to the deleted objects.', '此操作会删除原生对象，并核验强引用垃圾回收。恢复时会预留新身份，历史链接仍指向已删除对象。')}</p>{/if}
      <label><input type="checkbox" required bind:checked={reviewed}/>{t('I have reviewed the selected identities, source ownership, management path and sole-uplink risk.', '我已审阅所选身份、来源归属、管理路径和唯一上行链路风险。')}</label>
      <button class="primary" type="submit" disabled={!reviewed}>{t('Stage in Candidate', '暂存到候选配置')}</button>
    </fieldset>
    {#if error}<p class="notice warning" role="alert">{error}</p>{/if}
    <p>{t('Staging changes the shared Candidate only. Review Diff and Validation before Safe Apply. Unknown configuration is preserved by the server; Standard and Expert use the same permissions.', '暂存只更新共享候选配置。安全应用前请审阅差异与校验。服务器会保留未知配置，标准和专家模式使用相同权限。')}</p>
  </form>
{/if}
