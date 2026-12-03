<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { AccessVLANProfileApplication, AccessVLANProfileBinding, AccessVLANProfileOverride } from '../../clients/typescript/public-v1.generated';
  import { APIError } from './api';
  import Link from './Link.svelte';
  import { controller, currentAccessVLANProfiles, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import {
    canChangeProfileBinding, profileBindingNativeState, profileBindingAuthority, profileBindingPort, type InspectedProfileBinding, type ProfileBindingReview,
  } from './profile-binding';
  import type { ProfilePortDraftReview } from './profile-port-draft';
  import { confirmedProfileRevisionStatus } from './profile-application-evidence';
  import ProfileOverrideControls from './ProfileOverrideControls.svelte';

  let { model, locale, expert, proof = null }: {
    model: Model;
    locale: Locale;
    expert: boolean;
    proof?: AccessVLANProfileApplication['proof'] | null;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const secure = typeof window !== 'undefined' && window.isSecureContext && window.location.protocol === 'https:';
  let width = $state(typeof window === 'undefined' ? 0 : window.innerWidth);
  const desktop = $derived(width >= 1100);
  const port = $derived(model.port.status === 'ready' ? model.port.value : null);
  const object = $derived(proof?.port ?? profileBindingPort(port, model.path.split('/')[2]));
  const authority = $derived(model.sessionReady ? profileBindingAuthority(model.session) : '');
  const scope = $derived(secure && authority && object ? JSON.stringify([
    authority, model.path, object, proof?.transaction_id, proof?.origin.profile_revision, port?.config_revision,
  ]) : '');
  const write = $derived(desktop && canChangeProfileBinding(model.session));

  let working = $state<'inspect' | 'submit' | null>(null);
  const busy = $derived(working !== null || model.busy || !!model.pending);
  let mounted = true;
  let view = $state<{ scope: string; binding: InspectedProfileBinding | null; override: AccessVLANProfileOverride | null } | null>(null);
  let review = $state<{ scope: string; value: ProfileBindingReview |
    { action: 'reapply'; binding: AccessVLANProfileBinding; draft: ProfilePortDraftReview } } | null>(null);
  let message = $state<{ scope: string; code: string } | null>(null);
  const activeView = $derived(view && view.scope === scope ? view : null);
  const activeReview = $derived(write && review && review.scope === scope ? review.value : null);
  const activeMessage = $derived(message?.scope === scope ? message.code : '');
  const alignment: Record<ReturnType<typeof profileBindingNativeState>['state'], [string, string]> = {
    'in-sync': ['In Sync', '一致'],
    drifted: ['Drifted', '已漂移'],
    unsupported: ['Unsupported', '不支持'],
    unknown: ['Unknown', '未知'],
  };
  const revisions: Record<ReturnType<typeof confirmedProfileRevisionStatus>, [string, string]> = {
    current: ['Current revision', '当前修订'],
    outdated: ['Outdated Revision', '修订已过期'],
    unknown: ['Unknown', '未知'],
  };

  onDestroy(() => { mounted = false; });
  $effect(() => {
    if (view && view.scope !== scope) view = null;
    if (review && (!write || review.scope !== scope)) review = null;
    if (message && message.scope !== scope) message = null;
  });

  function isCurrent(key: string) { return mounted && key !== '' && key === scope; }

  async function inspect() {
    if (!scope || busy || (proof && !write)) return;
    const key = scope;
    const requested = proof;
    working = 'inspect';
    view = null;
    review = null;
    message = null;
    try {
      if (requested) {
        const checked = await controller.reviewProfileBindingAttachment(requested, desktop);
        if (!isCurrent(key) || !write) return;
        if (checked?.action === 'attach') review = { scope: key, value: checked };
        else message = { scope: key, code: 'review-changed' };
      } else {
        const binding = await controller.readProfileBinding();
        if (!isCurrent(key) || binding === undefined) return;
        view = { scope: key, binding, override: null };
        if (binding) {
          const override = await controller.readProfileOverride(binding);
          if (isCurrent(key)) view = { scope: key, binding, override };
        }
      }
    } catch (error) {
      if (!isCurrent(key)) return;
      if (error instanceof APIError && (error.status === 401 || error.status === 403)) void controller.refresh();
      message = { scope: key, code: 'read-failed' };
    } finally {
      working = null;
    }
  }

  function reviewDetach() {
    if (!scope || !write || busy || !activeView?.binding) return;
    review = { scope, value: { action: 'detach', binding: activeView.binding } };
    message = null;
  }

  async function reviewReapply() {
    const binding = activeView?.binding;
    const key = scope;
    if (!key || !binding || activeView?.override?.override_vlan_tag !== null ||
      !write || busy || profileBindingNativeState(binding).state !== 'drifted') return;
    working = 'inspect';
    review = null;
    message = null;
    try {
      const draft = await controller.reviewBoundProfile(binding, desktop);
      if (!isCurrent(key) || !write) return;
      if (draft) review = { scope: key, value: { action: 'reapply', binding, draft } };
      else message = { scope: key, code: 'reapply-unavailable' };
    } catch (error) {
      if (!isCurrent(key)) return;
      if (error instanceof APIError && (error.status === 401 || error.status === 403)) void controller.refresh();
      message = { scope: key, code: 'reapply-unavailable' };
    } finally {
      working = null;
    }
  }

  async function submit() {
    const requested = activeReview;
    const key = scope;
    if (!requested || busy) return;
    working = 'submit';
    message = null;
    try {
      const stillReviewed = () => isCurrent(key) && activeReview === requested;
      const acknowledged = await (requested.action === 'reapply'
        ? controller.stageBoundProfile(requested.binding, requested.draft, desktop, stillReviewed)
        : controller.changeProfileBinding(requested, desktop, stillReviewed));
      if (!isCurrent(key)) return;
      review = null;
      if (requested.action === 'detach') view = acknowledged ? { scope: key, binding: null, override: null } : null;
      if (acknowledged && requested.action === 'detach') message = { scope: key, code: 'detached' };
      else if (!controller.state.pending) message = { scope: key, code: 'not-acknowledged' };
    } finally {
      working = null;
    }
  }
</script>

<svelte:window bind:innerWidth={width} />

{#if scope && (!proof || write)}
  <section class="panel" aria-label={t('Access VLAN profile binding', '接入 VLAN 模板绑定')}>
    <h2>{t('Access VLAN profile binding', '接入 VLAN 模板绑定')}</h2>
    <button type="button" disabled={busy} onclick={inspect}>{working === 'submit'
      ? t('Checking the request receipt…', '正在核对请求回执…') : working === 'inspect'
      ? t('Reading binding…', '正在读取绑定…')
      : proof ? t('Review binding from this confirmation', '审阅此确认记录的绑定') : t('Check active binding', '查看当前绑定')}</button>
    {#if activeView}
      {#if activeView.binding}
        {@const binding = activeView.binding}
        {@const native = profileBindingNativeState(binding)}
        {@const effective = activeView.override?.override_vlan_tag}
        {@const alignmentState = activeView.override === null ? 'unknown' : effective == null || native.tag === undefined
          ? native.state : native.tag === effective ? 'in-sync' : 'drifted'}
        {@const alignmentLabel = alignment[alignmentState]}
        {@const revisionLabel = revisions[confirmedProfileRevisionStatus(binding, currentAccessVLANProfiles(model))]}
        {#if effective == null}
          <p>{native.state === 'unsupported'
            ? t('The current VLAN configuration is outside the supported access profile scope.', '当前 VLAN 配置超出接入模板的支持范围。')
            : native.tag === undefined
              ? t('The current access VLAN tag is unavailable.', '无法读取当前接入 VLAN 标签。')
              : native.state === 'in-sync' ? t('The current VLAN tag matches the binding.', '当前 VLAN 标签与绑定一致。')
                : t('The current VLAN tag differs from the binding.', '当前 VLAN 标签与绑定不同。')}</p>
        {/if}
        <dl>
          <dt>{t('Bound VLAN tag', '已绑定的 VLAN 标签')}</dt><dd>{binding.vlan_tag}</dd>
          <dt>{t('Current VLAN tag', '当前 VLAN 标签')}</dt><dd>{native.tag ?? t('Unknown', '未知')}</dd>
          <dt>{t('Native alignment', '原生配置一致性')}</dt><dd>{t(alignmentLabel[0], alignmentLabel[1])}</dd>
          <dt>{t('Saved profile revision', '当前保存的模板修订')}</dt><dd>{t(revisionLabel[0], revisionLabel[1])}</dd>
          <dt>{t('Bound at', '绑定时间')}</dt><dd><time datetime={binding.bound_at}>{formatTime(locale, binding.bound_at)}</time></dd>
          {#if expert}
            <dt>{t('Profile revision', '模板修订标识')}</dt><dd><code>{binding.profile_revision}</code></dd>
            <dt>{t('Binding revision', '绑定修订标识')}</dt><dd><code>{binding.revision}</code></dd>
          {/if}
        </dl>
        <Link href={'/changes/transactions/' + binding.transaction_id}>{t('Open original confirmation', '打开原始确认记录')}</Link>
        {#if write && !activeReview}
          {#if activeView.override?.override_vlan_tag === null && native.state === 'drifted'}
            <button type="button" disabled={busy} onclick={reviewReapply}>{t('Review reapply', '审阅重新应用')}</button>
          {/if}
          <button type="button" disabled={busy} onclick={reviewDetach}>{t('Review detachment', '审阅解绑')}</button>
        {/if}
        {#if activeView.override && !activeReview}
          <ProfileOverrideControls {binding} value={activeView.override} {model} {locale} {expert} {desktop} {write} observed={native.tag} onChanged={inspect} />
        {/if}
      {:else if activeMessage !== 'detached'}
        <p role="status">{t('You have no active profile binding on this Port.', '你在此端口上没有有效的模板绑定。')}</p>
      {/if}
    {/if}
    {#if activeReview}
      {#if activeReview.action === 'attach'}
        <dl>
          <dt>{t('Port', '端口')}</dt><dd>{activeReview.portName}</dd>
          <dt>{t('Confirmed VLAN tag', '已确认的 VLAN 标签')}</dt><dd>{activeReview.target.current_vlan_tag}</dd>
          <dt>{t('Confirmed profile revision', '已确认的模板修订')}</dt><dd><code>{activeReview.proof.origin.profile_revision}</code></dd>
        </dl>
        <p>{t('This sets the Port’s profile reference to the confirmed revision.',
          '此操作将已确认的修订设为端口的绑定参考。')}</p>
      {:else if activeReview.action === 'reapply'}
        <dl>
          <dt>{t('Current VLAN tag', '当前 VLAN 标签')}</dt><dd>{activeReview.draft.target.current_vlan_tag}</dd>
          <dt>{t('Pinned VLAN tag', '固定修订的 VLAN 标签')}</dt><dd>{activeReview.draft.profile.vlan_tag}</dd>
          <dt>{t('Pinned profile revision', '固定的模板修订')}</dt><dd><code>{activeReview.draft.profile.revision}</code></dd>
        </dl>
        <p>{t('Stage this exact revision, review the Candidate, then validate and use Safe Apply.',
          '暂存此修订后，审阅候选配置、验证并执行安全应用。')}</p>
      {:else}
        <p>{t('This removes the active profile association. The original application record is in transaction history.',
          '此操作解除当前模板关联。原始应用记录可在事务历史中查看。')}</p>
      {/if}
      <button type="button" class="primary" disabled={busy} onclick={submit}>{activeReview.action === 'attach'
        ? t('Attach confirmed profile', '绑定已确认的模板') : activeReview.action === 'reapply'
          ? t('Stage pinned profile', '暂存固定修订') : t('Detach profile', '解除模板绑定')}</button>
      <button type="button" disabled={busy} onclick={() => { review = null; }}>{t('Cancel', '取消')}</button>
    {/if}
    {#if activeMessage === 'detached'}
      <p role="status">{t('The profile was detached.', '模板已解绑。')}</p>
    {:else if activeMessage === 'review-changed'}
      <p role="status">{t('The confirmed Port or VLAN tag could not be verified. Review the current evidence again.',
        '无法核实确认记录中的端口或 VLAN 标签，请重新审阅当前证据。')}</p>
    {:else if activeMessage === 'not-acknowledged'}
      <p role="status">{t('The binding change was refused. Review the current evidence again.', '绑定变更未获准，请重新审阅当前证据。')}</p>
    {:else if activeMessage === 'read-failed'}
      <p role="status">{t('The current binding evidence is unavailable.', '暂时无法读取当前绑定证据。')}</p>
    {:else if activeMessage === 'reapply-unavailable'}
      <p role="status">{t('Reapply requires an active binding, a fresh access VLAN target, and an empty Candidate.',
        '重新应用需要有效绑定、可核实的当前接入 VLAN 和一份空候选配置。')}</p>
    {/if}
  </section>
{/if}

<style>
  code { overflow-wrap: anywhere; }
</style>
