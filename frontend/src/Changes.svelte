<script lang="ts">
  import type { Model } from './model';
  import { controller, refPath } from './model';
  import { applyReady, decisionReady, has, remaining } from './policy';
  import Diff from './Diff.svelte';
  import Status from './Status.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Link from './Link.svelte';
  import { treeGateMessage } from './spanning-tree';
  import { isolationMessage } from './isolation';
 import { multicastMessage } from './multicast';
  import { isTunnelOperation, tunnelMessage } from './tunnel';
  import { isMirrorOperation, mirrorMessage } from './mirror';
  import { isQoSOperation, qosMessage } from './qos';
  import { isTelemetryOperation, telemetryMessage } from './telemetry';
  import type { Locale } from './preferences';
  let {
    model,
    expert,
    desktop,
    mobile,
    tick,
    locale,
  }: { model: Model; expert: boolean; desktop: boolean; mobile: boolean; tick: number; locale: Locale } =
    $props();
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
    <p class="eyebrow">Shared Change Control</p>
    <h1>
      {page === 'validations'
        ? 'Diff & Validation'
        : page === 'transactions'
          ? 'Safe Apply'
          : 'Candidate Workspace'}
    </h1>
    <p>Candidate → Diff / Validation → Safe Apply → Event / Audit</p>
  </div>
</header>
{#if page === 'candidates' || page === 'candidate'}
  <LoadNotice load={model.workspace} />
  {#if c && resourceID && c.id !== resourceID}
    <div class="notice warning">
      <strong>This Candidate is no longer current.</strong>
      <p>
        Historical execution remains in its transaction and evidence. Your current
        workspace has a separate identity.
      </p>
      <Link href={`/changes/candidates/${c.id}`}>Open current Candidate</Link>
    </div>
  {:else if c}
    <div class="summary">
      <Status value={c.state} /><span>{c.intents.length} staged intents</span><span
        class="mono">{c.id}</span
      >
    </div>
    {#if expert}<p class="mono">
        Revision {c.revision} · generation {c.instance_generation ?? 'Unknown'}
      </p>{/if}
    {#each c.checks ?? [] as gate}<div class="notice warning">
        <strong>{telemetry ? telemetryMessage(gate.code, gate.reason || gate.code) : qos ? qosMessage(gate.code) : mirror ? mirrorMessage(gate.code) : tunnel ? tunnelMessage(gate.code) : multicast ? multicastMessage(gate.code) : isolation ? isolationMessage(gate.code) : spanningTree ? treeGateMessage(gate.code) : gate.code}</strong>
        {#if telemetry || qos || mirror || tunnel || spanningTree || isolation || multicast}{#if expert}<code>{gate.code}</code>{/if}{:else}<p>{gate.reason}</p>{/if}
      </div>{/each}
    {#if c.diff_truncated}<p class="notice warning">
        Review is incomplete. Applying this Candidate is blocked.
      </p>{/if}
    <Diff fields={c.diff ?? []} {expert} {locale} />
    {#if qos && c.state === 'reconciliation-required'}
      <p class="notice warning">{qosCreate ? 'Discard the QoS intent and check the currently available profile names before staging again.' : 'Discard the QoS intent and review the current Port and Queues before staging again.'}</p>
    {/if}
    {#if telemetry && (c.state === 'conflict' || c.state === 'reconciliation-required')}
      <div class="notice warning">
        <strong>Review and restage the exporter change</strong>
        <p>Discard this intent and review the Bridge exporter before staging it again.</p>
      </div>
    {/if}
    {#if spanningTree}<section class="notice warning" aria-label="Spanning tree draft boundary"><strong>Spanning tree draft only</strong><p>Review the captured configuration and native parameter checks. Execution and safe timer recovery are not available yet. Apply remains blocked.</p>{#if c.state === 'reconciliation-required'}<p>Configuration, attachment or authority changed. Discard this intent, review the Bridge and prepare a new draft. Rebase cannot replace its captured original.</p>{/if}</section>{/if}
    {#if spanningTreeExecution}<section class="notice warning" aria-label="Spanning tree change boundary"><strong>Spanning tree Safe Apply</strong><p>Changing or switching protocols can interrupt traffic and management connectivity. Execution checks the current native runtime, preserves the original for guarded compensation and requires management reachability and confirmation. Installed protocol state does not prove network convergence.</p>{#if c.state === 'reconciliation-required'}<p>Discard this intent and review the current Bridge. Rebase cannot replace its captured original.</p>{/if}</section>{/if}
    {#if multicast && (c.state==='conflict'||c.state==='reconciliation-required')}<section class="notice warning" aria-label="Multicast change needs review"><strong>Review and restage this multicast change</strong><p>Discard this intent and review the current Bridge and Ports before preparing a new change. Rebase cannot replace the captured original or connected graph.</p></section>{/if}
 {#if isolation && (c.state === 'conflict' || c.state === 'reconciliation-required')}<section class="notice warning" aria-label="Isolation change needs review"><strong>Review and restage this isolation change</strong><p>Discard this intent and review the current Port and Bridge before preparing a new change. Rebase cannot replace the captured original or connected graph.</p></section>{/if}
    {#if topology && c.state === 'reconciliation-required'}<section class="panel"><h2>Review and restage this topology change</h2><p>Native configuration, references or ownership changed. Discard this intent, review the current topology and stage a new request. Rebase cannot replace captured identities or the original recovery image.</p></section>{/if}
    {#if c.state === 'reconciliation-required' && c.intents.some((i) => i.operation === 'interface.mtu.set' || i.operation === 'interface.mtu.clear' || i.operation === 'interface.policing.set')}
      <section class="panel">
        <h2>{c.intents.some((i) => i.operation === 'interface.policing.set') ? 'Review and restage this policing request' : 'Review and restage this MTU request'}</h2>
        <p>Live configuration or attachment changed. Discard this intent, review the current Interface and stage a new request with its current binding.</p>
      </section>
    {/if}
    {#if c.state === 'conflict' && !telemetry}
      <section class="panel">
        <h2>Resolve against this snapshot</h2>
        <p>
          Choose explicitly for every intent. Keep current removes your intent; keep mine
          rebases it onto the current native value.
        </p>
        {#each c.intents as intent}<label
            >Port {intent.object.management_id.slice(0, 8)}<select
              bind:value={resolutions[intent.intent_id]}
              disabled={!desktop || blocked || !has(model.session, 'workspace.write')}
              ><option value="">Choose resolution</option><option value="keep-current"
                >Keep current</option
              ><option value="keep-mine">Keep mine</option></select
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
          >Rebase reviewed choices</button
        >
        {#if c.intents.some((i) => i.operation === 'interface.mtu.set' || i.operation === 'interface.mtu.clear')}<p>MTU configuration or attachment changed. Discard this intent, review the current Interface and stage a new request. Rebase cannot change its captured binding.</p>{/if}
        {#if c.intents.some((i) => i.operation === 'interface.policing.set')}<p>Policing configuration, authority or attachment changed. Discard this intent and review the current Interface before restaging. Rebase cannot replace its captured original.</p>{/if}
      </section>
    {/if}
    {#if !desktop}<p class="notice">
        This device supports review. Prepare and validate new changes on a desktop.
      </p>{/if}
    <div class="actions">
      <button
        class="primary"
        onclick={() => controller.validate()}
        disabled={!desktop ||
          blocked ||
          !has(model.session, 'configuration.validate') ||
          c.state !== 'dirty' ||
          !!c.consumed_by}>Validate Candidate</button
      >
      <button
        onclick={() => {
          discard = !discard;
        }}
        disabled={!desktop ||
          blocked ||
          !has(model.session, 'workspace.write') ||
          !c.intents.length ||
          !!c.consumed_by}>Discard intents…</button
      >
    </div>
    {#if discard}<div class="notice warning">
        <p>
          Discard every staged intent in this revision? Live OVS configuration is
          unchanged.
        </p>
        <button
          onclick={() => {
            discard = false;
            void controller.candidateCommand({ operation: 'discard' });
          }}
          disabled={blocked ||
            !desktop ||
            !has(model.session, 'workspace.write') ||
            !!c.consumed_by ||
            !c.intents.length}>Confirm discard</button
        ><button
          onclick={() => {
            discard = false;
          }}>Cancel discard</button
        >
      </div>{/if}
    {#if model.workspace.value?.latest_validation}<p>
        <Link href={refPath(model.workspace.value.latest_validation)!}
          >Open latest validation</Link
        >
      </p>{/if}
  {/if}
{:else if page === 'validations'}
  <LoadNotice load={model.validation} />
  {#if v}
    <div class="summary">
      <Status value={v.state} /><span
        >{v.usable ? 'Usable for this revision' : 'Not usable for execution'}</span
      ><Link href={`/changes/candidates/${v.candidate_id}`}>Candidate</Link><Link
        href={`/operations/jobs/${v.job_ref.id}`}>Validation Job</Link
      >
    </div>
    <p>
      Expires at {v.expires_at}. Validation success and Job completion do not mean that
      configuration has been applied.
    </p>
    {#each validationGates as gate}<div
        class="notice"
        class:warning={gate.state !== 'allowed'}
      >
        <Status value={gate.state} /> <strong>{telemetryValidation ? telemetryMessage(gate.code, gate.reason || gate.code) : qosValidation ? qosMessage(gate.code) : mirrorValidation ? mirrorMessage(gate.code) : tunnelValidation ? tunnelMessage(gate.code) : multicastValidation ? multicastMessage(gate.code) : isolationValidation ? isolationMessage(gate.code) : treeValidation ? treeGateMessage(gate.code) : gate.code}</strong>
        {#if telemetryValidation || qosValidation || mirrorValidation || tunnelValidation || treeValidation || isolationValidation || multicastValidation}{#if expert}<code>{gate.code}</code>{/if}{:else}<p>{gate.reason}</p>{/if}
      </div>{/each}
    <Diff fields={v.diff} {expert} {locale} />
    {#if expert}<details>
        <summary>Validation identity and policy</summary>
        <dl>
          <dt>Validation</dt>
          <dd class="mono">{v.id}</dd>
          <dt>Candidate revision</dt>
          <dd class="mono">{v.candidate_revision}</dd>
          <dt>Policy revision</dt>
          <dd class="mono">{v.policy_revision}</dd>
          <dt>Risk</dt>
          <dd>{v.risk ?? 'Unknown'}</dd>
        </dl>
      </details>{/if}
    <section class="panel">
      <h2>Safe Apply</h2>
      <p>
        The server starts its confirmation window only after Applied and reachability
        evidence. If you do not confirm in time, the server attempts protected recovery.
      </p>
      <form onsubmit={reauthenticate} class="actions">
        <label
          >Verify your password<input
            type="password"
            autocomplete="current-password"
            bind:value={password}
            required
          /></label
        ><button disabled={blocked || !desktop}>Verify identity</button>
      </form>
      <form
        onsubmit={(event) => {
          event.preventDefault();
          if (reviewed && applyReady(c, v, model.session, desktop) && !blocked)
            void controller.apply(reason.trim());
        }}
      >
        <label
          >Change reason<input
            bind:value={reason}
            required
            minlength="3"
            maxlength="500"
          /></label
        >
        <label class="check"
          ><input type="checkbox" bind:checked={reviewed} />I reviewed this Diff,
          including the affected objects, native semantics and recovery constraints.</label
        >
        <button
          type="submit"
          class="primary"
          disabled={blocked ||
            !reviewed ||
            reason.trim().length < 3 ||
            !applyReady(c, v, model.session, desktop)}>Start Safe Apply</button
        >
      </form>
      {#if !applyReady(c, v, model.session, desktop)}<p class="notice warning">
          Execution is blocked by device responsibility, current permissions, Candidate
          revision, validation or server Safe Apply capability. Refresh and review the
          server checks.
        </p>{/if}
    </section>
  {:else if !resourceID && model.validation.status === 'ready'}
    <p class="notice" role="status">
      {locale === 'zh-CN' ? '当前工作区暂无校验记录。' : 'No validation recorded for this workspace.'}
    </p>
  {/if}
{:else if page === 'transactions' && resourceID}
  <LoadNotice load={model.transaction} />
  {#if t}
    <div class="summary">
      <Status value={t.safe_apply} /><span class="mono">{t.id}</span><Link
        href={`/operations/jobs/${t.job_ref.id}`}>Execution Job</Link
      >
    </div>
    <section class="panel">
      <h2>Authoritative transaction state</h2>
      {#if !transactionFresh}<p class="notice warning">
          This observation is stale. Decisions require fresh server evidence.
        </p>{/if}
      <dl class="state-grid">
        <dt>Knowledge</dt>
        <dd><Status value={t.knowledge} /></dd>
        <dt>OVSDB commit</dt>
        <dd><Status value={t.commit_outcome} /></dd>
        <dt>Applied</dt>
        <dd><Status value={t.applied_outcome} /></dd>
        <dt>Health</dt>
        <dd><Status value={t.health} /></dd>
        <dt>Safe Apply</dt>
        <dd data-testid="safe-state"><Status value={t.safe_apply} /></dd>
        <dt>Server sequence</dt>
        <dd>{t.sequence}</dd>
      </dl>
      {#if t.confirmation_deadline}<div class="notice">
          <strong>Server confirmation deadline</strong>
          <p>
            {t.confirmation_deadline} · {left ?? 'Unknown'} seconds estimated remaining
          </p>
          <p>
            The countdown is informational. Expiry does not imply rollback completion.
          </p>
        </div>{/if}
      {#if ['recovery-required', 'rollback-conflict'].includes(t.safe_apply) || t.knowledge !== 'known'}<div
          class="notice warning"
        >
          <strong>Recovery requires evidence</strong>
          <p>
            Outcome may be unknown or conflict with another writer. Keep the original
            transaction and request identity; do not submit a replacement.
          </p>
        </div>{/if}
      {#if mobile}<p class="notice">
          Mobile incident view: inspect evidence and request rollback of an existing
          transaction. Confirm the configuration from a desktop or tablet.
        </p>{/if}
      <div class="actions">
        <button
          class="primary"
          onclick={() => controller.decide('confirm')}
          disabled={blocked ||
            mobile ||
            left === null ||
            left <= 0 ||
            !transactionFresh ||
            !decisionReady(t, model.session, 'confirm')}>Confirm configuration</button
        ><button
          onclick={() => controller.decide('rollback')}
          disabled={blocked ||
            !transactionFresh ||
            !decisionReady(t, model.session, 'rollback')}>Request rollback</button
        ><button onclick={() => controller.refresh()} disabled={model.busy}
          >Refresh evidence</button
        >
      </div>
    </section>
    <section class="panel">
      <h2>Applied evidence</h2>
      <dl>
        <dt>Source / observation</dt>
        <dd>
          {t.applied_evidence.provider_id} · {t.applied_evidence.observed_at ?? 'Unknown'}
        </dd>
        <dt>Reason</dt>
        <dd>{t.applied_evidence.reason ?? 'No additional reason reported'}</dd>
        {#if expert}<dt>next_cfg target / cur_cfg</dt>
          <dd>
            {t.applied_evidence.next_cfg_target ?? 'Unknown'} / {t.applied_evidence
              .cur_cfg ?? 'Unknown'}
          </dd>
          <dt>Generation</dt>
          <dd class="mono">{t.instance_generation}</dd>{/if}
      </dl>
    </section>
    {#if t.identity_replacements?.length}
      <section class="panel" data-testid="identity-replacements">
        <h2>Recovery object identities</h2>
        <p>Rollback recreates with new identities. A reserved identity is not proof of recovery. Old object links never redirect to a replacement.</p>
        {#each t.identity_replacements as replacement}
          <p>
            {replacement.previous.table} · <Status value={replacement.state} />
            {#if replacement.state === 'restored' && replacement.replacement.table === 'Bridge'}
              <Link href={'/bridges/' + replacement.replacement.management_id}>Open restored Bridge</Link>
            {:else if replacement.state === 'restored' && replacement.replacement.table === 'Port'}
              <Link href={'/ports/' + replacement.replacement.management_id}>Open restored Port</Link>
            {/if}
          </p>
          {#if expert}
            <dl>
              <dt>Previous management ID / OVS UUID</dt>
              <dd class="mono">{replacement.previous.management_id} / {replacement.previous.ovs_uuid}</dd>
              <dt>Replacement management ID / OVS UUID</dt>
              <dd class="mono">{replacement.replacement.management_id} / {replacement.replacement.ovs_uuid}</dd>
            </dl>
          {/if}
        {/each}
      </section>
    {/if}
    <p class="actions">
      <Link href="/operations/events">Events</Link><Link href="/operations/audit"
        >Audit</Link
      ><Link href="/changes/candidate">Current Candidate</Link>
    </p>
    <p class="mono">Correlation {t.correlation_id}</p>
  {/if}
{/if}
