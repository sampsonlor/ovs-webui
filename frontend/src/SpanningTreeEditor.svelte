<script lang="ts">
  import { untrack } from 'svelte';
  import type { SpanningTree } from '../../clients/typescript/public-v1.generated';
  import type { Model } from './model';
  import { controller } from './model';
  import { label, type Locale } from './preferences';
  let { model, item, desktop, expert, locale }: {model:Model;item:SpanningTree;desktop:boolean;expert:boolean;locale:Locale}=$props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let protocol=$state<'disabled'|'stp'|'rstp'|''>('');
  let values=$state<Record<string,string>>({});
  let scope='';
  let invalid=$state(false);
  let expanded=$state(false);
  const names: Record<string, string> = $derived({
    'stp-priority': t('STP priority', 'STP 优先级'),
    'stp-hello-time': t('STP hello time (seconds)', 'STP Hello 间隔（秒）'),
    'stp-max-age': t('STP max age (seconds)', 'STP 最大老化时间（秒）'),
    'stp-forward-delay': t('STP forward delay (seconds)', 'STP 转发延迟（秒）'),
    'rstp-priority': t('RSTP priority', 'RSTP 优先级'),
    'rstp-max-age': t('RSTP max age (seconds)', 'RSTP 最大老化时间（秒）'),
    'rstp-forward-delay': t('RSTP forward delay (seconds)', 'RSTP 转发延迟（秒）'),
  });
  const preparation=$derived(item.preparation);
  const executable=$derived(item.execution?.available === true);
  const operation=$derived(executable?'bridge.spanning-tree.configure':'bridge.spanning-tree.prepare');
  const c=$derived(model.workspace.value?.candidate);
  const workspaceConflict=$derived(!!c?.intents.length && (c.intents.length!==1 || c.intents[0].operation!==operation || c.intents[0].object.management_id!==item.management_id));
  const unavailable=$derived(!desktop || !(preparation?.available||executable) || !c || workspaceConflict || c.consumed_by!==null || model.busy || !!model.pending || !model.sessionReady);
  $effect(()=>{
    const id=item.management_id+'/'+item.instance_generation;
    if(scope!==id){
      scope=id;
      expanded=false;
      untrack(()=>{
        const p=item.spanning_tree.protocol;
        protocol=p==='disabled'||p==='stp'||p==='rstp'?p:'';
        values=Object.fromEntries(Object.keys(names).map(k=>[k,String(item.spanning_tree.configuration[k]?.value??'')]));
        invalid=false;
      });
    }
  });
  function reason(code:string|undefined){
    if(code==='CAPABILITY_DENIED')return t('Your permissions allow observation. Preparing a draft requires separate permission.', '当前权限允许观测。准备草案需要单独的权限。');
    if(code==='CONFIGURATION_WITHHELD')return t('Configuration and draft authorization are withheld with current permissions.', '当前权限无法查看配置和草案授权。');
    if(code==='SPANNING_TREE_OBSERVATION_STALE')return t('Wait for a fresh Bridge observation before preparing a draft.', '等待网桥的最新观测后再准备草案。');
    if(code==='SPANNING_TREE_BRIDGE_AUTHORITY_REQUIRED')return t('This Bridge needs an independent authorization before a draft can be prepared.', '准备草案前，需要对该网桥单独授权。');
    return t('This Bridge configuration or its connected objects need additional verification before draft preparation is available.', '准备草案前，需要进一步验证该网桥的配置或其连接对象。');
  }
  async function save(event:SubmitEvent){
    event.preventDefault();invalid=false;
    if(unavailable||!protocol)return;
    const parameters:Record<string,string|null>={};
    for(const k of Object.keys(names).filter(k=>k.startsWith(protocol+'-'))){
      const value=values[k]??'';
      if(value!==''&&!/^[0-9]{1,128}$/.test(value)){invalid=true;return;}
      parameters[k]=value===''?null:value;
    }
    await controller.stageSpanningTree(item,{protocol,parameters},executable);
  }
</script>

<section class="panel" aria-label={executable?t('Spanning tree change preparation', '准备生成树变更'):t('Spanning tree draft preparation', '准备生成树草案')}>
  <h2>{executable?t('Prepare a spanning tree change', '准备生成树变更'):t('Prepare a configuration draft', '准备配置草案')}</h2>
  <p>{t('Spanning tree changes can interrupt traffic and management connectivity.', '生成树变更可能中断流量和管理连接。')} {executable
    ? t('Review the captured configuration and Validation before Safe Apply. A separate management reachability check and confirmation window protect each change. Protocol switches can interrupt traffic; installation does not prove network convergence.', '安全应用前，请审阅已采集的配置和校验结果。每次变更都有独立的管理连通性检查和确认窗口。切换协议可能中断流量，网络是否收敛需要另行验证。')
    : t('This Bridge supports preparing and reviewing a draft; execution and safe timer recovery need further verification.', '此网桥支持准备和审阅草案。实际执行和定时器的安全恢复仍需验证。')}</p>
  {#if !(preparation?.available||executable)}<p class="notice" role="status">{reason(preparation?.reason)}</p>
  {:else if !desktop}<p class="notice" role="status">{t('Review this Bridge here. Use a desktop to prepare a new spanning tree draft.', '可在当前设备审阅此网桥。请使用桌面端准备生成树草案。')}</p>
  {:else}
    <details bind:open={expanded}><summary>{executable?t('Prepare spanning tree change', '准备生成树变更'):t('Prepare spanning tree draft', '准备生成树草案')}</summary>
      {#if workspaceConflict}<p class="notice warning">{t('Review or remove the existing Candidate intent before preparing a draft for this Bridge.', '请先审阅或移除候选配置中的现有变更，再为此网桥准备草案。')}</p>{/if}
      <form onsubmit={save}>
        <fieldset disabled={unavailable}>
          <legend>{t('Bridge protocol and basic parameters', '网桥协议和基本参数')}</legend>
          <label for="tree-protocol">{t('Spanning tree protocol', '生成树协议')}</label><select id="tree-protocol" bind:value={protocol} required><option value="" disabled>{t('Choose protocol', '选择协议')}</option><option value="disabled">{t('Disabled', '禁用')}</option><option value="stp">STP</option><option value="rstp">RSTP</option></select>
          <p>{t('Blank parameters remove an explicit value and retain the native default. Inactive protocol settings are preserved and also checked during Validation.', '参数留空会移除显式值并保留原生默认值。未启用协议的配置会保留，也将纳入校验。')}</p>
          {#each Object.keys(names).filter(k=>protocol!==''&&k.startsWith(protocol+'-')) as key}
            <label for={'draft-'+key}>{names[key]}</label><input id={'draft-'+key} inputmode="numeric" maxlength="128" placeholder={t('Native default (unset)', '原生默认值（未设置）')} bind:value={values[key]} />
          {/each}
          {#if protocol==='rstp'}<p>{t('RSTP hello time is fixed by the native protocol and has no editable Bridge parameter. Priority must be a multiple of 4096.', 'RSTP Hello 间隔由协议固定，网桥没有对应的可编辑参数。优先级必须是 4096 的倍数。')}</p>{/if}
          {#if protocol==='stp'}<p class="notice warning">{t('Explicit STP hello time values of 2–10 seconds need independent runtime verification. Configured values alone do not prove installed timers.', '显式设置 2–10 秒的 STP Hello 间隔时，需独立核验运行态定时器。')}</p>{/if}
          {#if protocol==='disabled'}<p>{t('Disabling preserves all captured basic parameter values. This draft does not disable the live Bridge.', '禁用生成树时会保留已采集的基本参数。草案阶段只记录变更意图。')}</p>{/if}
          <button type="submit" class="primary" disabled={!protocol}>{executable?t('Stage spanning tree change', '暂存生成树变更'):t('Stage spanning tree draft', '暂存生成树草案')}</button>
        </fieldset>
        {#if invalid}<p class="notice warning" role="alert">{t('Enter decimal digits, or leave a parameter blank to use the native default.', '请输入十进制数字，或留空以使用原生默认值。')}</p>{/if}
      </form>
    </details>
  {/if}
  {#if expert&&preparation}<p class="muted">{executable?t('Change authority', '变更授权'):t('Draft authority', '草案授权')}: {preparation.authority} · {executable?t('Safe Apply required', '需要安全应用'):preparation.mode}{preparation.reason&&!executable?' · '+preparation.reason:''}</p>{/if}
</section>
