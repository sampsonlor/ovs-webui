<script lang="ts">
  import type { Model } from './model';
  import { controller, refPath } from './model';
  import { applyReady, decisionReady, has, remaining } from './policy';
  import Diff from './Diff.svelte';
  import Status from './Status.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import ProfileApplicationEvidence from './ProfileApplicationEvidence.svelte';
  import Link from './Link.svelte';
  import { treeGateMessage } from './spanning-tree';
  import { isolationMessage } from './isolation';
 import { multicastMessage } from './multicast';
  import { isTunnelOperation, tunnelMessage } from './tunnel';
  import { isMirrorOperation, mirrorMessage } from './mirror';
  import { isQoSOperation, qosMessage } from './qos';
  import { isTelemetryOperation, telemetryMessage } from './telemetry';
  import { changeStateLabel, formatTime, label, type Locale } from './preferences';
  let {
    model,
    expert,
    desktop,
    mobile,
    tick,
    locale,
  }: { model: Model; expert: boolean; desktop: boolean; mobile: boolean; tick: number; locale: Locale } =
    $props();
  const copy = (en: string, zh: string) => label(locale, en, zh);
  const c = $derived(model.workspace.value?.candidate ?? null);
  const mirror = $derived(c?.intents.some(i => isMirrorOperation(i.operation)) ?? false);
  const tunnel = $derived(c?.intents.some(i => isTunnelOperation(i.operation)) ?? false);
  const topology = $derived(mirror || tunnel || (c?.intents.some(i => ['port.create','bond.create','port.delete','bridge.delete-tree','port.move','bond.members.set','interface.ofport.set','interface.ofport.clear','interface.patch.connect','interface.patch.disconnect'].includes(i.operation)) ?? false));
  const spanningTree = $derived(c?.intents.some(i=>i.operation==='bridge.spanning-tree.prepare')??false);
  const spanningTreeExecution = $derived(c?.intents.some(i=>i.operation==='bridge.spanning-tree.configure')??false);
  const multicast=$derived(c?.intents.some(i=>i.operation==='bridge.multicast.configure')??false);
  const qos = $derived(c?.intents.some(i => isQoSOperation(i.operation)) ?? false);
  const qosCreate = $derived(c?.intents.some(i => i.operation === 'qos.create') ?? false);
  const telemetry = $derived(c?.intents.some(i => isTelemetryOperation(i.operation)) ?? false);
 const isolation = $derived(c?.intents.some(i=>i.operation==='port.isolation.set')??false);
  const v = $derived(model.validation.value);
  const mirrorValidation = $derived(v?.diff.some(f=>isMirrorOperation(f.operation))??false);
  const tunnelValidation = $derived(v?.diff.some(f=>isTunnelOperation(f.operation))??false);
  const treeValidation = $derived(v?.diff.some(f => f.operation === 'bridge.spanning-tree.prepare' || f.operation === 'bridge.spanning-tree.configure') ?? false);
  const multicastValidation=$derived(v?.diff.some(f=>f.operation==='bridge.multicast.configure')??false);
  const qosValidation = $derived(v?.diff.some(f => isQoSOperation(f.operation)) ?? false);
  const telemetryValidation = $derived(v?.diff.some(f => isTelemetryOperation(f.operation)) ?? false);
 const isolationValidation = $derived(v?.diff.some(f=>f.operation==='port.isolation.set')??false);
  const validationGates = $derived([...v?.checks ?? [], ...v?.invalidations ?? []].filter((g, i, all) => !(mirrorValidation || tunnelValidation || treeValidation || isolationValidation || multicastValidation || telemetryValidation) || all.findIndex(other => other.code === g.code && other.intent_id === g.intent_id) === i));
  const t = $derived(model.transaction.value);
  const blocked = $derived(model.busy || !!model.pending || !model.sessionReady);
  const page = $derived(model.path.split('/')[2]);
  const resourceID = $derived(model.path.split('/')[3]);
  const left = $derived(t ? remaining(t, model.transaction.received, tick) : null);
  const transactionFresh = $derived(
    model.transaction.status === 'ready' && tick - model.transaction.received <= 5000,
  );
  let reason = $state('');
  let reviewed = $state(false);
  let discard = $state(false);
  let password = $state('');
  let resolutions = $state<Record<string, 'keep-current' | 'keep-mine' | ''>>({});
  const reviewSnapshot = $derived(`${c?.id}/${c?.revision}/${c?.conflict_snapshot_id}`);
  $effect(() => {
    void reviewSnapshot;
    resolutions = {};
    discard = false;
  });
  async function reauthenticate(event: SubmitEvent) {
    event.preventDefault();
    const value = password;
    password = '';
    await controller.elevate(value);
  }
  function rebase() {
    if (!c) return;
    void controller.candidateCommand({
      operation: 'rebase',
      instance_generation: c.current_instance_generation,
      current_config_revision: c.current_config_revision,
      conflict_snapshot_id: c.conflict_snapshot_id,
      resolutions: c.intents.map((i) => ({
        intent_id: i.intent_id,
        choice: resolutions[i.intent_id],
      })),
    });
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{copy('Shared Change Control', '统一变更控制')}</p>
    <h1>
      {page === 'validations'
        ? copy('Diff & Validation', '差异与校验')
        : page === 'transactions'
          ? copy('Safe Apply', '安全应用')
          : copy('Candidate Workspace', '候选变更工作区')}
    </h1>
    <p>{copy('Candidate → Diff / Validation → Safe Apply → Event / Audit', '候选变更 → 差异与校验 → 安全应用 → 事件与审计')}</p>
  </div>
</header>
{#if page === 'candidates' || page === 'candidate'}
  <LoadNotice load={model.workspace} {locale} />
  {#if c && resourceID && c.id !== resourceID}
    <div class="notice warning">
      <strong>{copy('This Candidate is no longer current.', '该候选变更已失效。')}</strong>
      <p>{copy('Historical execution remains in its transaction and evidence. Your current workspace has a separate identity.', '历史执行记录保存在原事务及其证据中。当前工作区拥有独立的标识。')}</p>
      <Link href={`/changes/candidates/${c.id}`}>{copy('Open current Candidate', '打开当前候选变更')}</Link>
    </div>
  {:else if c}
    <div class="summary">
      <Status value={c.state} /><span>{locale === 'zh-CN' ? `已暂存 ${c.intents.length} 项变更意图` : `${c.intents.length} staged intents`}</span><span
        class="mono">{c.id}</span
      >
    </div>
    {#if expert}<p class="mono">
        {copy('Revision', '版本')} {c.revision} · {copy('generation', '实例世代')} {c.instance_generation ?? copy('Unknown', '未知')}
      </p>{/if}
    {#each c.checks ?? [] as gate}<div class="notice warning">
        <strong>{telemetry ? telemetryMessage(gate.code, gate.reason || gate.code, locale) : qos ? qosMessage(gate.code, gate.code, locale) : mirror ? mirrorMessage(gate.code, locale) : tunnel ? tunnelMessage(gate.code, locale) : multicast ? multicastMessage(gate.code) : isolation ? isolationMessage(gate.code) : spanningTree ? treeGateMessage(gate.code) : gate.code}</strong>
        {#if telemetry || qos || mirror || tunnel || spanningTree || isolation || multicast}{#if expert}<code>{gate.code}</code>{/if}{:else}<p>{gate.reason}</p>{/if}
      </div>{/each}
    {#if c.diff_truncated}<p class="notice warning">{copy('Review is incomplete. Applying this Candidate is blocked.', '审阅尚未完成，当前候选变更无法应用。')}</p>{/if}
    <Diff fields={c.diff ?? []} {expert} {locale} />
    {#if qos && c.state === 'reconciliation-required'}
      <p class="notice warning">{qosCreate ? copy('Discard the QoS intent and check the currently available profile names before staging again.', '请丢弃该 QoS 意图，查看当前可用的配置名称后重新暂存。') : copy('Discard the QoS intent and review the current Port and Queues before staging again.', '请丢弃该 QoS 意图，审阅当前端口及队列后重新暂存。')}</p>
    {/if}
    {#if telemetry && (c.state === 'conflict' || c.state === 'reconciliation-required')}
      <div class="notice warning">
        <strong>{copy('Review and restage the exporter change', '审阅并重新暂存导出器变更')}</strong>
        <p>{copy('Discard this intent and review the Bridge exporter before staging it again.', '请丢弃该意图，审阅网桥的导出器后重新暂存。')}</p>
      </div>
    {/if}
    {#if spanningTree}<section class="notice warning" aria-label={copy('Spanning tree draft boundary', '生成树草稿限制')}><strong>{copy('Spanning tree draft only', '仅生成树草稿')}</strong><p>{copy('Review the captured configuration and native parameter checks. Execution and safe timer recovery are not available yet. Apply remains blocked.', '请审阅已记录的配置及原生参数校验。执行与定时保护恢复尚不可用，当前无法应用。')}</p>{#if c.state === 'reconciliation-required'}<p>{copy('Configuration, attachment or authority changed. Discard this intent, review the Bridge and prepare a new draft. Rebase cannot replace its captured original.', '配置、连接关系或权限已变化。请丢弃该意图并审阅网桥，随后新建草稿。变基会保留原始记录。')}</p>{/if}</section>{/if}
    {#if spanningTreeExecution}<section class="notice warning" aria-label={copy('Spanning tree change boundary', '生成树变更风险')}><strong>{copy('Spanning tree Safe Apply', '生成树安全应用')}</strong><p>{copy('Changing or switching protocols can interrupt traffic and management connectivity. Execution checks the current native runtime, preserves the original for guarded compensation and requires management reachability and confirmation. Installed protocol state does not prove network convergence.', '修改或切换协议可能中断流量和管理连接。执行时会检查当前的原生运行状态，保留原始记录以支持保护性补偿，并要求验证管理连通性和确认。请另行核对网络是否收敛。')}</p>{#if c.state === 'reconciliation-required'}<p>{copy('Discard this intent and review the current Bridge. Rebase cannot replace its captured original.', '请丢弃该意图并审阅当前网桥。变基会保留原始记录。')}</p>{/if}</section>{/if}
    {#if multicast && (c.state==='conflict'||c.state==='reconciliation-required')}<section class="notice warning" aria-label={copy('Multicast change needs review', '组播变更需要审阅')}><strong>{copy('Review and restage this multicast change', '审阅并重新暂存此组播变更')}</strong><p>{copy('Discard this intent and review the current Bridge and Ports before preparing a new change. Rebase cannot replace the captured original or connected graph.', '请丢弃该意图并审阅当前网桥和端口，然后准备新变更。变基会保留已记录的原始状态和关联拓扑。')}</p></section>{/if}
 {#if isolation && (c.state === 'conflict' || c.state === 'reconciliation-required')}<section class="notice warning" aria-label={copy('Isolation change needs review', '隔离变更需要审阅')}><strong>{copy('Review and restage this isolation change', '审阅并重新暂存此隔离变更')}</strong><p>{copy('Discard this intent and review the current Port and Bridge before preparing a new change. Rebase cannot replace the captured original or connected graph.', '请丢弃该意图并审阅当前端口和网桥，然后准备新变更。变基会保留已记录的原始状态和关联拓扑。')}</p></section>{/if}
    {#if topology && c.state === 'reconciliation-required'}<section class="panel"><h2>{copy('Review and restage this topology change', '审阅并重新暂存此拓扑变更')}</h2><p>{copy('Native configuration, references or ownership changed. Discard this intent, review the current topology and stage a new request. Rebase cannot replace captured identities or the original recovery image.', '原生配置、引用或归属已变化。请丢弃该意图，审阅当前拓扑后暂存新请求。变基会保留已记录的对象标识和原始恢复快照。')}</p></section>{/if}
    {#if c.state === 'reconciliation-required' && c.intents.some((i) => i.operation === 'interface.mtu.set' || i.operation === 'interface.mtu.clear' || i.operation === 'interface.policing.set')}
      <section class="panel">
        <h2>{c.intents.some((i) => i.operation === 'interface.policing.set') ? copy('Review and restage this policing request', '审阅并重新暂存此限速请求') : copy('Review and restage this MTU request', '审阅并重新暂存此 MTU 请求')}</h2>
        <p>{copy('Live configuration or attachment changed. Discard this intent, review the current Interface and stage a new request with its current binding.', '运行中的配置或连接关系已变化。请丢弃该意图并审阅当前接口，然后使用最新绑定暂存新请求。')}</p>
      </section>
    {/if}
    {#if c.state === 'conflict' && !telemetry}
      <section class="panel">
        <h2>{copy('Resolve against this snapshot', '按此快照解决冲突')}</h2>
        <p>{copy('Choose explicitly for every intent. Keep current removes your intent; keep mine rebases it onto the current native value.', '请逐项选择处理方式。保留当前值会移除该意图。保留我的值会使用当前原生值重新建立此意图的基准。')}</p>
        {#each c.intents as intent}<label
            >{copy('Port', '端口')} {intent.object.management_id.slice(0, 8)}<select
              bind:value={resolutions[intent.intent_id]}
              disabled={!desktop || blocked || !has(model.session, 'workspace.write')}
              ><option value="">{copy('Choose resolution', '选择冲突处理方式')}</option><option value="keep-current"
                >{copy('Keep current', '保留当前值')}</option
              ><option value="keep-mine">{copy('Keep mine', '保留我的值')}</option></select
            ></label
          >{/each}
        <button
          onclick={rebase}
          disabled={!desktop ||
            topology || spanningTree || spanningTreeExecution || isolation || multicast || c.intents.some((i) => i.operation === 'interface.mtu.set' || i.operation === 'interface.mtu.clear' || i.operation === 'interface.policing.set') ||
            blocked ||
            !has(model.session, 'workspace.write') ||
            !c.conflict_snapshot_id ||
            c.intents.some((i) => !resolutions[i.intent_id])}
          >{copy('Rebase reviewed choices', '按已审阅的选项更新基准')}</button
        >
        {#if c.intents.some((i) => i.operation === 'interface.mtu.set' || i.operation === 'interface.mtu.clear')}<p>{copy('MTU configuration or attachment changed. Discard this intent, review the current Interface and stage a new request. Rebase cannot change its captured binding.', 'MTU 配置或连接关系已变化。请丢弃该意图，审阅当前接口并暂存新请求。变基会保留原绑定。')}</p>{/if}
        {#if c.intents.some((i) => i.operation === 'interface.policing.set')}<p>{copy('Policing configuration, authority or attachment changed. Discard this intent and review the current Interface before restaging. Rebase cannot replace its captured original.', '限速配置、权限或连接关系已变化。请丢弃该意图，审阅当前接口后重新暂存。变基会保留原始记录。')}</p>{/if}
      </section>
    {/if}
    {#if !desktop}<p class="notice">{copy('This device supports review. Prepare and validate new changes on a desktop.', '此设备用于审阅。请在桌面端准备并校验新变更。')}</p>{/if}
    <div class="actions">
      <button
        class="primary"
        onclick={() => controller.validate()}
        disabled={!desktop ||
          blocked ||
          !has(model.session, 'configuration.validate') ||
          c.state !== 'dirty' ||
          !!c.consumed_by}>{copy('Validate Candidate', '校验候选变更')}</button
      >
      <button
        onclick={() => {
          discard = !discard;
        }}
        disabled={!desktop ||
          blocked ||
          !has(model.session, 'workspace.write') ||
          !c.intents.length ||
          !!c.consumed_by}>{copy('Discard intents…', '丢弃暂存意图…')}</button
      >
    </div>
    {#if discard}<div class="notice warning">
        <p>{copy('Discard every staged intent in this revision? Live OVS configuration is unchanged.', '丢弃此版本中的所有暂存意图？此操作只清除暂存记录。')}</p>
        <button
          onclick={() => {
            discard = false;
            void controller.candidateCommand({ operation: 'discard' });
          }}
          disabled={blocked ||
            !desktop ||
            !has(model.session, 'workspace.write') ||
            !!c.consumed_by ||
            !c.intents.length}>{copy('Confirm discard', '确认丢弃')}</button
        ><button
          onclick={() => {
            discard = false;
          }}>{copy('Cancel discard', '取消丢弃')}</button
        >
      </div>{/if}
    {#if model.workspace.value?.latest_validation}<p>
        <Link href={refPath(model.workspace.value.latest_validation)!}
          >{copy('Open latest validation', '打开最近一次校验')}</Link
        >
      </p>{/if}
  {/if}
{:else if page === 'validations'}
  <LoadNotice load={model.validation} {locale} />
  {#if v}
    {@const expiry = formatTime(locale, v.expires_at)}
    <div class="summary">
      <Status value={v.state} /><span
        >{v.usable ? copy('Usable for this revision', '可用于当前版本') : copy('Not usable for execution', '无法用于执行')}</span
      ><Link href={`/changes/candidates/${v.candidate_id}`}>{copy('Candidate', '候选变更')}</Link><Link
        href={`/operations/jobs/${v.job_ref.id}`}>{copy('Validation Job', '校验作业')}</Link
      >
    </div>
    <p>
      {#if expiry}
        {copy('Expires at', '有效期至')} <time datetime={v.expires_at}>{expiry}</time>{copy('.', '。')}
      {:else}
        {copy('Validation expiry is unknown.', '校验有效期未知。')}
      {/if}
      {copy('Validation success and Job completion do not mean that configuration has been applied.',
        '请查看事务证据，确认配置是否已应用。')}
    </p>
    {#each validationGates as gate}<div
        class="notice"
        class:warning={gate.state !== 'allowed'}
      >
        <Status value={gate.state} /> <strong>{telemetryValidation ? telemetryMessage(gate.code, gate.reason || gate.code, locale) : qosValidation ? qosMessage(gate.code, gate.code, locale) : mirrorValidation ? mirrorMessage(gate.code, locale) : tunnelValidation ? tunnelMessage(gate.code, locale) : multicastValidation ? multicastMessage(gate.code) : isolationValidation ? isolationMessage(gate.code) : treeValidation ? treeGateMessage(gate.code) : gate.code}</strong>
        {#if telemetryValidation || qosValidation || mirrorValidation || tunnelValidation || treeValidation || isolationValidation || multicastValidation}{#if expert}<code>{gate.code}</code>{/if}{:else}<p>{gate.reason}</p>{/if}
      </div>{/each}
    <Diff fields={v.diff} {expert} {locale} />
    {#if expert}<details>
        <summary>{copy('Validation identity and policy', '校验标识与策略')}</summary>
        <dl>
          <dt>{copy('Validation', '校验')}</dt>
          <dd class="mono">{v.id}</dd>
          <dt>{copy('Candidate revision', '候选变更版本')}</dt>
          <dd class="mono">{v.candidate_revision}</dd>
          <dt>{copy('Policy revision', '策略版本')}</dt>
          <dd class="mono">{v.policy_revision}</dd>
          <dt>{copy('Risk', '风险')}</dt>
          <dd>{v.risk ?? copy('Unknown', '未知')}</dd>
        </dl>
      </details>{/if}
    <section class="panel">
      <h2>{copy('Safe Apply', '安全应用')}</h2>
      <p>{copy('The server starts its confirmation window only after Applied and reachability evidence. If you do not confirm in time, the server attempts protected recovery.', '服务端取得配置已应用及连通性证据后才开始计时。超时未确认时，服务端会尝试保护性恢复。')}</p>
      <form onsubmit={reauthenticate} class="actions">
        <label
          >{copy('Verify your password', '输入密码以验证身份')}<input
            type="password"
            autocomplete="current-password"
            bind:value={password}
            required
          /></label
        ><button disabled={blocked || !desktop}>{copy('Verify identity', '验证身份')}</button>
      </form>
      <form
        onsubmit={(event) => {
          event.preventDefault();
          if (reviewed && applyReady(c, v, model.session, desktop) && !blocked)
            void controller.apply(reason.trim());
        }}
      >
        <label
          >{copy('Change reason', '变更原因')}<input
            bind:value={reason}
            required
            minlength="3"
            maxlength="500"
          /></label
        >
        <label class="check"
          ><input type="checkbox" bind:checked={reviewed} />{copy('I reviewed this Diff, including the affected objects, native semantics and recovery constraints.', '我已审阅此差异，包括受影响的对象、原生行为及恢复限制。')}</label
        >
        <button
          type="submit"
          class="primary"
          disabled={blocked ||
            !reviewed ||
            reason.trim().length < 3 ||
            !applyReady(c, v, model.session, desktop)}>{copy('Start Safe Apply', '启动安全应用')}</button
        >
      </form>
      {#if !applyReady(c, v, model.session, desktop)}<p class="notice warning">{copy('Execution is blocked by device responsibility, current permissions, Candidate revision, validation or server Safe Apply capability. Refresh and review the server checks.', '设备职责、当前权限、候选变更版本、校验或服务端安全应用能力限制了执行。请刷新并审阅服务端检查结果。')}</p>{/if}
    </section>
  {:else if !resourceID && model.validation.status === 'ready'}
    <p class="notice" role="status">
      {copy('No validation recorded for this workspace.', '当前工作区暂无校验记录。')}
    </p>
  {/if}
{:else if page === 'transactions' && resourceID}
  <LoadNotice load={model.transaction} {locale} />
  {#if t}
    <div class="summary">
      <Status value={t.safe_apply} text={changeStateLabel(locale, t.safe_apply)} /><span class="mono">{t.id}</span><Link
        href={`/operations/jobs/${t.job_ref.id}`}>{copy('Execution Job', '执行作业')}</Link
      >
    </div>
    <section class="panel">
      <h2>{copy('Authoritative transaction state', '服务端事务状态')}</h2>
      {#if !transactionFresh}<p class="notice warning">{copy('This observation is stale. Decisions require fresh server evidence.', '当前观测已过期。请取得最新服务端证据后再决定。')}</p>{/if}
      <dl class="state-grid">
        <dt>{copy('Knowledge', '结果是否已知')}</dt>
        <dd><Status value={t.knowledge} text={changeStateLabel(locale, t.knowledge)} /></dd>
        <dt>{copy('OVSDB commit', 'OVSDB 提交')}</dt>
        <dd><Status value={t.commit_outcome} text={changeStateLabel(locale, t.commit_outcome)} /></dd>
        <dt>{copy('Applied', '应用结果')}</dt>
        <dd><Status value={t.applied_outcome} text={changeStateLabel(locale, t.applied_outcome)} /></dd>
        <dt>{copy('Health', '健康状态')}</dt>
        <dd><Status value={t.health} text={changeStateLabel(locale, t.health)} /></dd>
        <dt>{copy('Safe Apply', '安全应用')}</dt>
        <dd data-testid="safe-state"><Status value={t.safe_apply} text={changeStateLabel(locale, t.safe_apply)} /></dd>
        <dt>{copy('Server sequence', '服务端序号')}</dt>
        <dd>{t.sequence}</dd>
      </dl>
      {#if t.safe_apply === 'awaiting-confirmation' && t.confirmation_deadline}<div class="notice">
          <strong>{copy('Server confirmation deadline', '服务端确认截止时间')}</strong>
          <p>
            <time datetime={t.confirmation_deadline}>{formatTime(locale, t.confirmation_deadline) ?? t.confirmation_deadline}</time>
            · {left === null ? copy('Remaining time unknown', '剩余时间未知')
              : copy(`${left} seconds estimated remaining`, `预计剩余 ${left} 秒`)}
          </p>
          <p>{copy('The countdown is informational. Expiry does not imply rollback completion.', '倒计时仅供参考。是否已完成回滚，请查看服务端证据。')}</p>
        </div>{/if}
      {#if ['recovery-required', 'rollback-conflict'].includes(t.safe_apply) || t.knowledge !== 'known'}<div
          class="notice warning"
        >
          <strong>{copy('Recovery requires evidence', '恢复操作需要证据')}</strong>
          <p>{copy('Outcome may be unknown or conflict with another writer. Keep the original transaction and request identity; do not submit a replacement.', '结果可能未知，也可能与其他写入冲突。请保留原事务与请求标识，避免再次提交。')}</p>
        </div>{/if}
      {#if mobile}<p class="notice">{copy('Mobile incident view: inspect evidence and request rollback of an existing transaction. Confirm the configuration from a desktop or tablet.', '移动应急视图支持查看证据并请求回滚现有事务。请在桌面端或平板端确认配置。')}</p>{/if}
      <div class="actions">
        <button
          class="primary"
          onclick={() => controller.decide('confirm')}
          disabled={blocked ||
            mobile ||
            left === null ||
            left <= 0 ||
            !transactionFresh ||
            !decisionReady(t, model.session, 'confirm')}>{copy('Confirm configuration', '确认配置')}</button
        ><button
          onclick={() => controller.decide('rollback')}
          disabled={blocked ||
            !transactionFresh ||
            !decisionReady(t, model.session, 'rollback')}>{copy('Request rollback', '请求回滚')}</button
        ><button onclick={() => controller.refresh()} disabled={model.busy}
          >{copy('Refresh evidence', '刷新证据')}</button
        >
      </div>
    </section>
    <section class="panel">
      <h2>{copy('Applied evidence', '应用证据')}</h2>
      <dl>
        <dt>{copy('Source / observation', '来源 / 观测时间')}</dt>
        <dd>
          {t.applied_evidence.provider_id} · {t.applied_evidence.observed_at ?? copy('Unknown', '未知')}
        </dd>
        <dt>{copy('Reason', '原因')}</dt>
        <dd>{t.applied_evidence.reason ?? copy('No additional reason reported', '没有补充原因')}</dd>
        {#if expert}<dt>{copy('next_cfg target / cur_cfg', 'next_cfg 目标值 / cur_cfg')}</dt>
          <dd>
            {t.applied_evidence.next_cfg_target ?? copy('Unknown', '未知')} / {t.applied_evidence
              .cur_cfg ?? copy('Unknown', '未知')}
          </dd>
          <dt>{copy('Generation', '实例世代')}</dt>
          <dd class="mono">{t.instance_generation}</dd>{/if}
      </dl>
    </section>
    <ProfileApplicationEvidence {model} {locale} {expert} />
    {#if t.identity_replacements?.length}
      <section class="panel" data-testid="identity-replacements">
        <h2>{copy('Recovery object identities', '恢复对象标识')}</h2>
        <p>{copy('Rollback recreates with new identities. A reserved identity is not proof of recovery. Old object links never redirect to a replacement.', '回滚会以新标识重新创建对象。请核对恢复证据以确认保留标识是否生效。旧链接继续指向原对象。')}</p>
        {#each t.identity_replacements as replacement}
          <p>
            {replacement.previous.table} · <Status value={replacement.state} />
            {#if replacement.state === 'restored' && replacement.replacement.table === 'Bridge'}
              <Link href={'/bridges/' + replacement.replacement.management_id}>{copy('Open restored Bridge', '打开已恢复的网桥')}</Link>
            {:else if replacement.state === 'restored' && replacement.replacement.table === 'Port'}
              <Link href={'/ports/' + replacement.replacement.management_id}>{copy('Open restored Port', '打开已恢复的端口')}</Link>
            {/if}
          </p>
          {#if expert}
            <dl>
              <dt>{copy('Previous management ID / OVS UUID', '原管理 ID / OVS UUID')}</dt>
              <dd class="mono">{replacement.previous.management_id} / {replacement.previous.ovs_uuid}</dd>
              <dt>{copy('Replacement management ID / OVS UUID', '替换对象管理 ID / OVS UUID')}</dt>
              <dd class="mono">{replacement.replacement.management_id} / {replacement.replacement.ovs_uuid}</dd>
            </dl>
          {/if}
        {/each}
      </section>
    {/if}
    <p class="actions">
      <Link href="/operations/events">{copy('Events', '事件')}</Link><Link href="/operations/audit"
        >{copy('Audit', '审计')}</Link
      ><Link href="/changes/candidate">{copy('Current Candidate', '当前候选变更')}</Link>
    </p>
    <p class="mono">{copy('Correlation', '关联标识')} {t.correlation_id}</p>
  {/if}
{/if}
