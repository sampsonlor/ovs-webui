<script lang="ts">
  import type { Model } from './model';
  import type { Bridge } from '../../clients/typescript/public-v1.generated';
  import { controller } from './model';
  import Link from './Link.svelte';
  import ObservationNotice from './ObservationNotice.svelte';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import { multicastMessage } from './multicast';
  let {model,expert,desktop,locale}:{model:Model;expert:boolean;desktop:boolean;locale:Locale}=$props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const detail=$derived(model.path.split('/').length===4);
  const item=$derived(detail?model.resource.value as unknown as Bridge|null:null);
  const page=$derived(!detail?model.resource.value:null);
  const items=$derived(Array.isArray(page?.items)?page.items as Bridge[]:[]);
  const source=$derived(observation(item));
  function observation(bridge:Bridge|null){
    const value=bridge?.source;
    const current=value&&typeof value==='object'?value as Record<string,unknown>:{};
    return {freshness:typeof current.freshness==='string'?current.freshness:'unknown',provider:typeof current.provider_id==='string'?current.provider_id:null,time:typeof current.observed_at==='string'?current.observed_at:null};
  }
  const keys=['mcast-snooping-aging-time','mcast-snooping-table-size','mcast-snooping-disable-flood-unregistered'] as const;
  let initialized=$state('');
  let enabled=$state('enabled');
  let values=$state<Record<string,string|number|undefined>>({});
  $effect(()=>{
    if(item&&item.management_id!==initialized){
      initialized=item.management_id;
      enabled=item.multicast_config?.enabled?'enabled':'disabled';
      values=Object.fromEntries(keys.map(key=>[key,item.multicast_config?.parameters[key]??'']));
    }
  });
  const candidate=$derived(model.workspace.value?.candidate);
  const conflict=$derived(!!candidate?.intents.length&&(candidate.intents.length!==1||candidate.intents[0].operation!=='bridge.multicast.configure'||candidate.intents[0].object.management_id!==item?.management_id));
  const unavailable=$derived(!desktop||model.busy||!!model.pending||!model.sessionReady||!candidate||!!candidate.consumed_by||conflict);
  function status(bridge:Bridge){return bridge.multicast_config ? (bridge.multicast_config.enabled ? t('Enabled', '已启用') : t('Disabled', '已禁用')) : t('Unavailable or withheld', '不可用或未获授权');}
  function reportedRestriction(value: string | null): string {
    if (value === 'true') return t('true', '是');
    if (value === 'false') return t('false', '否');
    return value ?? t('Native default (unset)', '原生默认值（未设置）');
  }
  function stage(event:SubmitEvent){
    event.preventDefault();if(!item?.multicast_execution?.available||unavailable)return;
    const existing=candidate?.intents.find(i=>i.operation==='bridge.multicast.configure'&&i.object.management_id===item.management_id);
    void controller.stageNativeIntent({intent_id:existing?.intent_id??crypto.randomUUID(),operation:'bridge.multicast.configure',object:{management_id:item.management_id,ovs_uuid:item.ovs_uuid,instance_generation:item.instance_generation,table:'Bridge'},multicast:{enabled:enabled==='enabled',parameters:Object.fromEntries(keys.map(key=>[key,String(values[key]??'').trim()||null]))}});
  }
  function next(cursor:string){const query=new URLSearchParams(model.query);query.set('cursor',cursor);return '/switching/multicast?'+query;}
</script>

<section aria-label={t('Native multicast snooping', '原生组播侦听')}>
  <p class="eyebrow">{t('Switching', '交换')}</p><h1>{t('Multicast snooping', '组播侦听')}</h1>
  <p>{t('Review native Bridge IGMP / MLD snooping configuration and its connected Ports. Configuration does not prove group membership or packet delivery.', '查看网桥的原生 IGMP / MLD 侦听配置及相连端口。组成员关系和数据包投递需分别验证。')}</p>
  <ObservationNotice load={model.resource} {locale} />
  {#if !detail}
    <div class="table-scroll"><table><caption>{t('Observed Bridges in this page', '本页观测到的网桥')}</caption><thead><tr><th>{t('Bridge', '网桥')}</th><th>{t('Snooping', '侦听')}</th><th>{t('Observation', '观测')}</th><th>{t('Configuration', '配置')}</th></tr></thead><tbody>
      {#each items as bridge(bridge.management_id)}<tr><th scope="row"><Link href={`/switching/multicast/${bridge.management_id}`}>{bridge.name}</Link></th><td>{status(bridge)}</td><td>{observationStatus('observation', observation(bridge).freshness, locale)}</td><td>{bridge.multicast_execution?.available ? t('Review available', '可供审阅') : multicastMessage(bridge.multicast_execution?.reason, locale)}</td></tr>{/each}
    </tbody></table></div>
    {#if page&&items.length===0}<p>{t('No Bridges in this observation.', '此观测中没有网桥。')}</p>{/if}
    {#if typeof page?.next_cursor==='string'}<Link href={next(page.next_cursor)}>{t('Next page →', '下一页 →')}</Link>{/if}
  {:else if item}
    <Link href="/switching/multicast">{t('← Multicast snooping', '← 组播侦听')}</Link><h2>{item.name}</h2>
    <p>{t('Observed configuration:', '观测到的配置')} <strong>{status(item)}</strong></p>
    <p>{t('Observation:', '观测')} {observationStatus('observation', source.freshness, locale)} · {source.provider ?? t('Unknown provider', '提供方未知')} · {#if source.time}<time datetime={source.time}>{formatTime(locale, source.time) ?? t('Unknown time', '时间未知')}</time>{:else}{t('Unknown time', '时间未知')}{/if}</p>
    {#if source.freshness!=='fresh'}<p class="notice warning" role="status">{t('This observation is not current. Values are last observed; configuration changes are unavailable.', '此观测已过期。当前显示上次观测值，配置变更不可用。')}</p>{/if}
    <p><Link href={`/bridges/${item.management_id}`}>{t('Review Bridge and Ports', '查看网桥和端口')}</Link> · <Link href={`/operations/events?object_id=${item.management_id}`}>{t('Bridge events', '网桥事件')}</Link> · <Link href={`/operations/audit?object_id=${item.management_id}`}>{t('Bridge audit', '网桥审计')}</Link></p>
    {#if item.multicast_config}
      <dl>
        <dt>{t('Entry aging time', '条目老化时间')}</dt>
        <dd>{item.multicast_config.parameters['mcast-snooping-aging-time'] ?? t('Native default (unset)', '原生默认值（未设置）')} {t('seconds', '秒')}</dd>
        <dt>{t('Group table capacity', '组表容量')}</dt>
        <dd>{item.multicast_config.parameters['mcast-snooping-table-size'] ?? t('Native default (unset)', '原生默认值（未设置）')}</dd>
        <dt>{t('Restrict unregistered multicast to router ports', '将未注册组播限制在路由器端口')}</dt>
        <dd>{reportedRestriction(item.multicast_config.parameters['mcast-snooping-disable-flood-unregistered'])}</dd>
      </dl>
    {/if}
    <section class="panel" aria-label={t('Multicast group observations', '组播组观测')}><h3>{t('Observed groups', '观测到的组')}</h3>
      <p>{t('Group membership is a separate native observation. It does not prove that packets are currently delivered.', '组成员关系来自单独的原生观测。请另行验证当前数据包投递。')}</p>
      {#if item.multicast_groups?.availability==='known' && item.multicast_groups.items}
        <p>{t('Group observation:', '组观测')} {observationStatus('observation', item.multicast_groups.source.freshness, locale)} · {#if item.multicast_groups.source.observed_at}<time datetime={item.multicast_groups.source.observed_at}>{formatTime(locale, item.multicast_groups.source.observed_at) ?? t('Unknown time', '时间未知')}</time>{:else}{t('Unknown time', '时间未知')}{/if}</p>
        {#if item.multicast_groups.items.length===0}<p>{t('No groups in this native observation.', '此原生观测中没有组。')}</p>
        {:else}<div class="table-scroll"><table><caption>{t('Native group and router Port observations', '原生组及路由器端口观测')}</caption><thead><tr><th>{t('Group', '组')}</th><th>{t('Protocol', '协议')}</th><th>{t('VLAN', 'VLAN')}</th><th>{t('Port', '端口')}</th><th>{t('Age', '条目时长')}</th></tr></thead><tbody>
          {#each item.multicast_groups.items as group}<tr><td>{group.router ? t('Router / querier', '路由器 / 查询器') : group.address}</td><td>{group.router ? t('Native router entry', '原生路由器条目') : group.protocol === 'UNKNOWN' ? t('UNKNOWN', '未知') : group.protocol}</td><td>{group.vlan}</td><td><Link href={`/ports/${group.port_ref.id}`}>{group.port_name}</Link>{#if expert}<span class="mono"> · ofport {group.ofport}</span>{/if}</td><td>{observationNumber(group.age_seconds, locale)} {t('seconds', '秒')}</td></tr>{/each}
        </tbody></table></div>{/if}
      {:else}<p role="status">{multicastMessage(item.multicast_groups?.reason ?? 'MULTICAST_GROUP_SOURCE_UNAVAILABLE', locale)}</p>{#if expert&&item.multicast_groups?.reason}<code>{item.multicast_groups.reason}</code>{/if}{/if}
    </section>
    {#if !desktop}<p>{t('Review mode. Use a desktop to prepare a change.', '当前为查阅模式。请使用桌面端准备变更。')}</p>
    {:else if item.multicast_execution?.available}
      <form onsubmit={stage} aria-label={t('Prepare multicast change', '准备组播变更')}><fieldset disabled={unavailable}><legend>{t('Native snooping configuration', '原生侦听配置')}</legend>
        {#if conflict}<p>{t('Review or remove the existing Candidate intent before preparing this change.', '请先审阅或移除候选配置中的现有变更，再准备这项变更。')}</p>{/if}
        <label for="mcast-enabled">{t('Desired snooping', '目标侦听状态')}</label><select id="mcast-enabled" bind:value={enabled}><option value="disabled">{t('Disabled', '禁用')}</option><option value="enabled">{t('Enabled', '启用')}</option></select>
        <label for="mcast-aging">{t('Entry aging time (seconds)', '条目老化时间（秒）')}</label><input id="mcast-aging" type="number" min="15" max="3600" step="1" placeholder={t('Native default (unset)', '原生默认值（未设置）')} bind:value={values[keys[0]]}/>
        <label for="mcast-size">{t('Group table capacity', '组表容量')}</label><input id="mcast-size" type="number" min="10" max="1000000" step="1" placeholder={t('Native default (unset)', '原生默认值（未设置）')} bind:value={values[keys[1]]}/>
        <label for="mcast-flood">{t('Restrict unregistered multicast to router ports', '将未注册组播限制在路由器端口')}</label><select id="mcast-flood" bind:value={values[keys[2]]}><option value="">{t('Native default (unset)', '原生默认值（未设置）')}</option><option value="true">{t('Yes', '是')}</option><option value="false">{t('No · flood to all eligible Ports', '否 · 泛洪到符合条件的所有端口')}</option></select>
        <p>{t('Leaving a numeric field empty removes that native setting. Review listener and router connectivity in shared Diff / Validation before Safe Apply.', '数值留空会移除相应的原生配置。执行安全应用前，在共享差异和校验中审阅监听器及路由器连通性。')}</p>
        <button class="primary">{t('Stage multicast change', '暂存组播变更')}</button>
      </fieldset></form>
    {:else}<p role="status">{t('Configuration unavailable:', '配置变更不可用')} {multicastMessage(item.multicast_execution?.reason, locale)}</p>{#if expert&&item.multicast_execution?.reason}<code>{item.multicast_execution.reason}</code>{/if}{/if}
    {#if expert}<dl><dt>{t('Ownership', '归属')}</dt><dd>{item.multicast_execution?.authority ?? t('Unknown', '未知')}</dd><dt>{t('Native field', '原生字段')}</dt><dd>{t('Bridge.mcast_snooping_enable and three basic other_config keys', 'Bridge.mcast_snooping_enable 和三个基本 other_config 键')}</dd><dt>{t('Management ID', '管理 ID')}</dt><dd class="mono">{item.management_id}</dd></dl>{/if}
  {/if}
</section>
