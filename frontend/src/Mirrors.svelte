<script lang="ts">
  import type { MirrorConfiguration, MirrorPort, Resource, TopologyNode } from '../../clients/typescript/public-v1.generated';
  import type { Model } from './model';
  import { controller } from './model';
  import { has } from './policy';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { mirrorMessage } from './mirror';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const creating=$derived(model.path==='/switching/mirrors/new');
  const detail=$derived(!creating && model.path.split('/').length===4);
  const data=$derived(model.resource.value);
  const item=$derived(detail?data as unknown as Resource|null:null);
  const native=$derived(item?.native_mirror);
  const counters=$derived(record(record(item?.fields).statistics));
  const items=$derived(!detail && !creating && Array.isArray(data?.items)?data.items as Resource[]:[]);
  const nodes=$derived(creating && Array.isArray(data?.nodes)?data.nodes as TopologyNode[]:[]);
  function record(value:unknown):Record<string,unknown>{return value && typeof value==='object' && !Array.isArray(value)?value as Record<string,unknown>:{};}
  const authority=$derived(record(data?.mirror_authority));
  const targets=$derived(record(data?.mirror_creation_targets));
  const candidate=$derived(model.workspace.value?.candidate);
  const blocked=$derived(model.busy || !!model.pending || !model.sessionReady || !candidate || !!candidate.consumed_by || candidate.intents.length!==0);
  let initialized=$state(''),bridge=$state(''),name=$state('');
  let selectAll=$state(false),sources=$state<string[]>([]),destinations=$state<string[]>([]),vlans=$state('');
  let outputKind=$state('port'),outputPort=$state(''),outputVLAN=$state(''),snaplen=$state('');
  let reviewed=$state(false),deletionReviewed=$state(false);
  const currentBridge=$derived(nodes.find(n=>n.binding.table==='Bridge' && n.binding.management_id===bridge));
  const names=$derived(Object.entries(targets).filter(([target,allowed])=>allowed===true && target.startsWith(bridge+':')).map(([target])=>target.slice(bridge.length+1)).sort());
  const ports=$derived.by(()=>{
    if(!creating)return native?.ports??[];
    return (currentBridge?.links??[]).flatMap(binding=>{
      const node=nodes.find(n=>n.binding.table==='Port' && n.binding.management_id===binding.management_id);
      if(!node || node.binding.table!=='Port')return [];
      const editable=authority[binding.management_id]===true && node.links.length===1 && authority[node.links[0].management_id]===true;
      return [{binding:{...binding,table:'Port' as const},name:node.name,editable,output_eligible:editable && node.name!==currentBridge?.name} satisfies MirrorPort];
    });
  });
  $effect(()=>{
    const identity=creating?'new':item?`${item.id}:${String(item.config_revision)}`:'';
    if(identity && identity!==initialized){
      initialized=identity;reviewed=false;deletionReviewed=false;
      const config=native?.configuration;
      selectAll=config?.select_all??false;sources=[...config?.source_port_ids??[]];destinations=[...config?.destination_port_ids??[]];
      vlans=config?.select_vlans.join(', ')??'';outputKind=config?.output_vlan!==null && config?.output_vlan!==undefined?'vlan':'port';
      outputPort=config?.output_port_id??'';outputVLAN=config?.output_vlan??'';snaplen=config?.snaplen??'';
      if(creating){bridge='';name='';}
    }
  });
  $effect(()=>{void [bridge,name,selectAll,sources.join(','),destinations.join(','),vlans,outputKind,outputPort,outputVLAN,snaplen];reviewed=false;});
  const available=$derived(desktop && model.resource.status==='ready' && has(model.session,'workspace.write') && has(model.session,'ovs.mirror.write') && (creating?data?.mirror_editable===true && !!currentBridge && authority[bridge]===true && targets[bridge+':'+name]===true:native?.execution.available===true));
  function config():MirrorConfiguration{return {select_all:selectAll,source_port_ids:selectAll?[]:[...sources],destination_port_ids:selectAll?[]:[...destinations],select_vlans:vlans.trim()?vlans.split(',').map(v=>v.trim()):[],output_port_id:outputKind==='port'?outputPort||null:null,output_vlan:outputKind==='vlan'?outputVLAN.trim()||null:null,snaplen:snaplen.trim()||null};}
  function stage(event:SubmitEvent,remove=false){
    event.preventDefault();if(!available || blocked || (remove?!deletionReviewed:!reviewed))return;
    const object=creating?currentBridge?.binding:item && typeof item.ovs_uuid==='string' && typeof item.instance_generation==='string'?{management_id:item.id,ovs_uuid:item.ovs_uuid,instance_generation:item.instance_generation,table:'Mirror'}:null;
    if(!object)return;
    void controller.stageNativeIntent({intent_id:crypto.randomUUID(),operation:remove?'mirror.session.delete':creating?'mirror.session.create':'mirror.session.configure',object,topology:remove?{}:{...(creating?{name}:{}),mirror:config()}});
  }
  function portName(id:string){return ports.find(p=>p.binding.management_id===id)?.name??t("Unavailable Port", "端口不可用");}
  function selectors(ids:string[]){return ids.length?ids.map(portName).join(', '):t("None", "无");}
  function next(cursor:string){const q=new URLSearchParams(model.query);q.set('cursor',cursor);return '/switching/mirrors?'+q;}
</script>

<section aria-label={t("Native Mirror sessions", "原生镜像会话")}>
  <p class="eyebrow">{t("Switching", "交换")}</p><h1>{t("Mirrors", "镜像")}</h1>
  <p>{t("Review native Bridge Mirror sessions, traffic selectors and copy destinations. Configuration and counters do not prove packet delivery.", "查看网桥的原生镜像会话、流量选择条件和复制目的地。配置和计数无法证明数据包已到达接收端。")}</p>
  <LoadNotice load={model.resource} {locale} />
  {#if !creating && !detail}
    {#if desktop && has(model.session,'workspace.write') && has(model.session,'ovs.mirror.write')}<p><Link href="/switching/mirrors/new">{t("Create Mirror session →", "创建镜像会话 →")}</Link></p>{/if}
    <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the native inventory.) -->
    <div class="table-scroll" role="region" aria-label={t("Mirror inventory", "镜像清单")} tabindex="0">
      <table><caption>{t("Observed native Mirror sessions in this page", "本页观测到的原生镜像会话")}</caption><thead><tr><th>{t("Session", "会话")}</th><th>{t("Observation", "观测")}</th><th>{t("Configuration", "配置")}</th></tr></thead><tbody>
      {#each items as entry(entry.id)}<tr><th scope="row"><Link href={`/switching/mirrors/${entry.id}`}>{typeof entry.name==='string'?entry.name:t("Mirror session", "镜像会话")}</Link></th><td title={entry.state}>{observationStatus('observation', entry.state, locale)}</td><td>{entry.native_mirror?.execution.available?t("Review available", "可审阅"):mirrorMessage(entry.native_mirror?.execution.reason, locale)}</td></tr>{/each}
    </tbody></table></div>
    {#if model.resource.status==='ready' && items.length===0}<p>{t("No Mirror sessions in this observation.", "此观测中没有镜像会话。")}</p>{/if}
    {#if typeof data?.next_cursor==='string'}<Link href={next(data.next_cursor)}>{t("Next page →", "下一页 →")}</Link>{/if}
  {:else if creating || item}
    <Link href="/switching/mirrors">{t("← Mirrors", "← 镜像")}</Link><h2>{creating?t("Create Mirror session", "创建镜像会话"):typeof item?.name==='string'?item.name:t("Mirror details", "镜像详情")}</h2>
    {#if creating}<p>{t("This selector lists locally provisioned Mirror Bridges and their observed Ports. Validation checks the complete native dependency graph.", "可选择已配置本地管理的镜像网桥及其已观测端口。校验会检查完整的原生依赖关系。")}</p>{/if}
    {#if creating && model.resource.status==='ready' && data?.mirror_editable!==true}<p role="status">{t("Creation is unavailable. Review a fresh, complete Bridge configuration and local management ownership.", "当前无法创建会话。请检查最新且完整的网桥配置及本地管理授权。")}</p>{/if}
    {#if !creating && native}
      {@const observedAt = native.source?.observed_at}
      <p>{t("Configuration:", "配置：")} <span title={native.configuration_availability}>{native.configuration_availability === 'unsupported' ? t("unsupported", "不支持") : observationStatus('observation', native.configuration_availability, locale)}</span> · {t("Observation:", "观测：")} <span title={item?.state}>{observationStatus('observation', item?.state, locale)}</span></p>
      {#if observedAt}<p>{t("Observed", "观测时间")} <time datetime={observedAt}>{formatTime(locale, observedAt) ?? observedAt}</time></p>{/if}
      {#if native.configuration}{@const c=native.configuration}<dl><dt>{t("Source traffic entering Ports", "进入源端口的流量")}</dt><dd>{c.select_all?t("All eligible Bridge Ports", "网桥中所有符合条件的端口"):selectors(c.source_port_ids)}</dd><dt>{t("Destination traffic leaving Ports", "离开目的端口的流量")}</dt><dd>{c.select_all?t("All eligible Bridge Ports", "网桥中所有符合条件的端口"):selectors(c.destination_port_ids)}</dd><dt>{t("VLAN filter", "VLAN 筛选")}</dt><dd>{c.select_vlans.length?c.select_vlans.join(', '):t("All VLANs", "全部 VLAN")}</dd><dt>{t("Copy destination", "复制目的地")}</dt><dd>{c.output_port_id?portName(c.output_port_id):c.output_vlan?`RSPAN VLAN ${c.output_vlan}`:t("Unknown", "未知")}</dd><dt>{t("Snap length", "截取长度")}</dt><dd>{c.snaplen?`${c.snaplen} ${t("bytes", "字节")}`:t("Native default (unset)", "原生默认值（未设置）")}</dd></dl>{/if}
      {#if native.bridge_ref}<p><Link href={`/bridges/${native.bridge_ref.id}`}>{t("Review Bridge and Ports", "查看网桥和端口")}</Link></p>{/if}
      <p><Link href={`/operations/events?object_id=${item?.id}`}>{t("Mirror events", "镜像事件")}</Link> · <Link href={`/operations/audit?object_id=${item?.id}`}>{t("Mirror audit", "镜像审计")}</Link></p>
      <section class="panel"><h3>{t("Native copy counters", "原生复制计数器")}</h3><p>{t("Daemon observations are cumulative counters and do not establish delivery at the receiver.", "守护进程提供累计计数，无法确认接收端已收到数据包。")}</p>{#if counters.availability==='known'}<dl>{#each Object.entries(record(counters.value)) as [key,value]}<dt>{key}</dt><dd>{typeof value==='string' || typeof value==='number'?String(value):t("Unknown", "未知")}</dd>{/each}</dl>{#if Object.keys(record(counters.value)).length===0}<p>{t("No counters reported by this native observation.", "此原生观测未报告计数。")}</p>{/if}{:else}<p>{t("Copy counters are unavailable in this observation.", "此观测中的复制计数不可用。")}</p>{/if}</section>
      {#if item?.state!=='fresh'}<p class="notice warning">{t("Values are last observed. Configuration changes require a fresh observation.", "当前显示上次观测值。更改配置需要最新观测。")}</p>{/if}
    {/if}
    {#if !desktop}<p>{t("Review mode. Use a desktop to prepare a new Mirror change.", "当前为查看模式。请使用桌面端准备镜像变更。")}</p>
    {:else if creating || native?.execution.available}
      <form onsubmit={event=>stage(event)} aria-label={creating?t("Prepare Mirror creation", "准备创建镜像"):t("Prepare Mirror change", "准备镜像变更")}><fieldset disabled={blocked || (creating?data?.mirror_editable!==true:!available)}><legend>{t("Native Mirror selectors and output", "原生镜像选择条件和输出")}</legend>
        {#if creating}<label for="mirror-bridge">{t("Bridge", "网桥")}</label><select id="mirror-bridge" required bind:value={bridge} onchange={()=>{name='';sources=[];destinations=[];outputPort='';}}><option value="">{t("Select Bridge", "选择网桥")}</option>{#each nodes.filter(n=>n.binding.table==='Bridge') as node(node.binding.management_id)}<option value={node.binding.management_id}>{node.name}</option>{/each}</select><label for="mirror-name">{t("New immutable session name", "新会话名称（不可更改）")}</label><select id="mirror-name" required bind:value={name}><option value="">{t("Select available name", "选择可用名称")}</option>{#each names as value}<option {value}>{value}</option>{/each}</select>{#if bridge && names.length===0}<p>{t("No session names are available for local management on this Bridge.", "此网桥没有可由本地管理的会话名称。")}</p>{/if}{/if}
        <label class="check"><input type="checkbox" bind:checked={selectAll}/>{t("Select all Bridge Ports in both directions", "选择网桥全部端口的双向流量")}</label>
        {#if !selectAll}<fieldset><legend>{t("Traffic entering source Ports", "进入源端口的流量")}</legend>{#each ports as port(port.binding.management_id)}<label class="check"><input type="checkbox" value={port.binding.management_id} bind:group={sources} disabled={!port.editable}/>{port.name}</label>{/each}</fieldset><fieldset><legend>{t("Traffic leaving destination Ports", "离开目的端口的流量")}</legend>{#each ports as port(port.binding.management_id)}<label class="check"><input type="checkbox" value={port.binding.management_id} bind:group={destinations} disabled={!port.editable}/>{port.name}</label>{/each}</fieldset>{/if}
        <label for="mirror-vlans">{t("VLAN filter (optional, comma separated)", "VLAN 筛选（可选，以逗号分隔）")}</label><input id="mirror-vlans" maxlength="1535" bind:value={vlans}/><p>{t("Empty selects all VLANs; 0 selects untagged traffic. The VLAN filter also applies when all Ports are selected.", "留空会选择全部 VLAN。0 表示无标签流量。选择全部端口时，VLAN 筛选仍然生效。")}</p>
        <label for="mirror-output-kind">{t("Copy destination type", "复制目的地类型")}</label><select id="mirror-output-kind" bind:value={outputKind}><option value="port">{t("Reserved output Port", "保留的输出端口")}</option><option value="vlan">RSPAN VLAN</option></select>
        {#if outputKind==='port'}<label for="mirror-output-port">{t("Output Port", "输出端口")}</label><select id="mirror-output-port" required bind:value={outputPort}><option value="">{t("Select output Port", "选择输出端口")}</option>{#each ports.filter(p=>p.output_eligible) as port(port.binding.management_id)}<option value={port.binding.management_id}>{port.name}</option>{/each}</select><p class="notice warning">{t("OVS reserves this Port for mirrored traffic and discards frames received on it. Review management connectivity before choosing an output.", "OVS 将此端口保留给镜像流量，并丢弃从此端口接收的帧。选择输出端口前，请确认管理连接。")}</p>{:else}<label for="mirror-output-vlan">RSPAN VLAN</label><input id="mirror-output-vlan" required inputmode="numeric" pattern="[0-9]+" maxlength="4" bind:value={outputVLAN}/><p class="notice warning">{t("Copies can leave multiple eligible Bridge Ports. Review VLAN membership, loop risk and every connected device before using RSPAN.", "复制流量可能从网桥的多个符合条件的端口发出。使用 RSPAN 前，请检查 VLAN 成员关系、环路风险和所有已连接设备。")}</p>{/if}
        <label for="mirror-snaplen">{t("Snap length in bytes (optional)", "截取长度，单位为字节（可选）")}</label><input id="mirror-snaplen" inputmode="numeric" pattern="[0-9]*" maxlength="5" bind:value={snaplen}/><p>{t("Use 14–65535 bytes, or leave empty for native unset. Broad Port/VLAN selection can increase load.", "可填写 14–65535 字节，留空表示原生配置未设置。选择较多端口或 VLAN 可能增加负载。")}</p>
        {#if blocked && candidate?.intents.length}<p>{t("Review or discard the existing Candidate before preparing another Mirror change.", "准备另一项镜像变更前，请先审阅或丢弃现有候选变更。")}</p>{/if}
        <label class="check"><input type="checkbox" bind:checked={reviewed}/>{t("I reviewed the selectors, copy destination and management connectivity.", "我已检查选择条件、复制目的地和管理连接。")}</label><button type="submit" disabled={!available || !reviewed}>{t("Stage Mirror change", "暂存镜像变更")}</button>
      </fieldset></form>
      {#if !creating}<form onsubmit={event=>stage(event,true)} aria-label={t("Prepare Mirror deletion", "准备删除镜像")}><fieldset disabled={!available || blocked}><legend>{t("Delete Mirror session", "删除镜像会话")}</legend><p>{t("Removes this session from its Bridge. Recovery recreates the captured session with a fresh identity.", "从所属网桥移除此会话。恢复时会按已保存的配置重新创建会话，并分配新的标识。")}</p><label class="check"><input type="checkbox" bind:checked={deletionReviewed}/>{t("I reviewed the Mirror deletion and affected monitoring.", "我已检查镜像删除及受影响的监控。")}</label><button type="submit" disabled={!deletionReviewed}>{t("Stage Mirror deletion", "暂存镜像删除")}</button></fieldset></form>{/if}
    {:else}<p role="status">{mirrorMessage(native?.execution.reason || native?.reason, locale)}</p>{/if}
    {#if expert && !creating && native}<dl><dt>{t("Management ID", "管理标识")}</dt><dd class="mono">{item?.id}</dd><dt>{t("Native fields", "原生字段")}</dt><dd>{t("Mirror selectors, output_port / output_vlan and snaplen; Bridge.mirrors membership", "Mirror 选择条件、output_port / output_vlan、snaplen 和 Bridge.mirrors 关联")}</dd><dt>{t("Configuration boundary", "配置范围")}</dt><dd>{native.reason || native.execution.reason || t("Qualified for review", "符合审阅条件")}</dd></dl>{/if}
  {/if}
</section>
