<script lang="ts">
  import { onDestroy } from 'svelte';
  import type {
    AccessVLANProfileBinding, AccessVLANProfileOverride, AccessVLANProfileOverrideEvent,
  } from '../../clients/typescript/public-v1.generated';
  import { APIError } from './api';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import { profileBindingAuthority } from './profile-binding';
  import { validProfileOverrideReview, type OverrideAction, type ProfileOverrideReview } from './profile-override';

  let { binding, value, model, locale, expert, desktop, write, observed, onChanged }: {
    binding: AccessVLANProfileBinding;
    value: AccessVLANProfileOverride;
    model: Model;
    locale: Locale;
    expert: boolean;
    desktop: boolean;
    write: boolean;
    observed: number | undefined;
    onChanged: () => Promise<void>;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const scope = $derived(model.sessionReady ? JSON.stringify([
    profileBindingAuthority(model.session), model.path, binding.object, binding.revision, value.revision,
  ]) : '');
  let reviewed = $state<{ scope: string; review: ProfileOverrideReview } | null>(null);
  let eventState = $state<{ scope: string; event: AccessVLANProfileOverrideEvent } | null>(null);
  let problem = $state<{ scope: string; audit: boolean } | null>(null);
  let working = $state(false);
  let mounted = true;
  const busy = $derived(working || model.busy || !!model.pending);
  const canAudit = $derived(has(model.session, 'audit.read'));
  const review = $derived(write && reviewed?.scope === scope ? reviewed.review : null);
  const auditEvent = $derived(canAudit && eventState?.scope === scope ? eventState.event : null);
  const canAccept = $derived(write && !!value.target && observed === value.target.current_vlan_tag &&
    validProfileOverrideReview({ binding, view: value, action: 'accept-current' }));

  onDestroy(() => { mounted = false; });
  $effect(() => {
    if (reviewed && (!write || reviewed.scope !== scope)) reviewed = null;
    if (eventState && (!canAudit || eventState.scope !== scope)) eventState = null;
    if (problem && problem.scope !== scope) problem = null;
  });

  function current(key: string) { return mounted && !!key && key === scope; }

  function openReview(action: OverrideAction) {
    if (!scope || busy || !write || action === 'accept-current' && !canAccept) return;
    const plan = { binding, view: value, action };
    if (!validProfileOverrideReview(plan)) return;
    problem = null;
    reviewed = { scope, review: plan };
  }

  async function submit() {
    const plan = review;
    const key = scope;
    if (!plan || busy) return;
    working = true;
    problem = null;
    try {
      const changed = await controller.changeProfileOverride(plan, desktop, () => current(key) && review === plan);
      if (!current(key)) return;
      reviewed = null;
      eventState = null;
      if (changed) await onChanged();
      else if (!controller.state.pending) problem = { scope: key, audit: false };
    } finally {
      working = false;
    }
  }

  async function readEvent() {
    const id = value.event_id;
    const key = scope;
    if (!key || !id || !canAudit || working) return;
    working = true;
    problem = null;
    eventState = null;
    try {
      const result = await controller.readProfileOverrideEvent(binding, id);
      if (current(key) && canAudit && result) eventState = { scope: key, event: result };
    } catch (error) {
      if (!current(key)) return;
      if (error instanceof APIError && (error.status === 401 || error.status === 403)) void controller.refresh();
      problem = { scope: key, audit: true };
    } finally {
      working = false;
    }
  }
</script>

<section aria-label={t('Profile override', '模板覆盖')}>
  {#if value.override_vlan_tag !== null}
    <p>{t('Accepted VLAN tag', '已接受的 VLAN 标签')} {value.override_vlan_tag}</p>
    <p>{observed === undefined ? t('The current tag could not be compared with the override.', '无法比较当前标签与覆盖值。')
      : observed === value.override_vlan_tag ? t('The current tag matches the override.', '当前标签与覆盖值一致。')
        : t('The current tag differs from the override.', '当前标签与覆盖值不同。')}</p>
    <p>{t('Clear the override before reapplying the pinned revision.', '请先清除覆盖，再重新应用固定修订。')}</p>
  {/if}
  {#if write && !review}
    {#if canAccept}
      <button type="button" disabled={busy} onclick={() => openReview('accept-current')}>{t('Review Accept Current', '审阅接受当前值')}</button>
    {/if}
    {#if value.override_vlan_tag !== null}
      <button type="button" disabled={busy} onclick={() => openReview('clear')}>{t('Review clearing override', '审阅清除覆盖')}</button>
    {/if}
  {/if}
  {#if review}
    <p>{review.action === 'accept-current'
      ? t('Record the reviewed current VLAN tag as the override for this binding.', '将审阅的当前 VLAN 标签记录为此绑定的覆盖值。')
      : t('Use the pinned revision as the comparison target after clearing this override.', '清除覆盖后，以固定修订作为比较目标。')}</p>
    {#if review.action === 'accept-current' && review.view.target}
      <dl>
        <dt>{t('Reviewed current VLAN tag', '审阅的当前 VLAN 标签')}</dt><dd>{review.view.target.current_vlan_tag}</dd>
      </dl>
    {/if}
    <button class="primary" type="button" disabled={busy} onclick={submit}>{review.action === 'accept-current'
      ? t('Accept current VLAN tag', '接受当前 VLAN 标签') : t('Clear profile override', '清除模板覆盖')}</button>
    <button type="button" disabled={busy} onclick={() => { reviewed = null; }}>{t('Cancel', '取消')}</button>
  {/if}
  {#if canAudit && value.event_id}
    <button type="button" disabled={working} onclick={readEvent}>{t('View last override event', '查看最近的覆盖事件')}</button>
  {/if}
  {#if auditEvent}
    <dl>
      <dt>{t('Workspace event', '工作区事件')}</dt><dd>{auditEvent.action === 'clear'
        ? t('Override cleared', '已清除覆盖') : t('Current tag accepted', '已接受当前标签')}</dd>
      <dt>{t('Recorded at', '记录时间')}</dt><dd><time datetime={auditEvent.created_at}>{formatTime(locale, auditEvent.created_at)}</time></dd>
      <dt>{t('Prior override', '原覆盖值')}</dt><dd>{auditEvent.prior_vlan_tag ?? t('None', '无')}</dd>
      <dt>{t('Recorded override', '记录的覆盖值')}</dt><dd>{auditEvent.override_vlan_tag ?? t('None', '无')}</dd>
      {#if expert}
        <dt>{t('Request ID', '请求标识')}</dt><dd><code>{auditEvent.request_id}</code></dd>
      {/if}
    </dl>
  {/if}
  {#if problem?.scope === scope}
    <p role="status">{problem.audit ? t('The workspace event is unavailable.', '无法读取工作区事件。')
      : t('Check the active binding and reload its reviewed override.', '请核对当前绑定并重新读取覆盖审阅。')}</p>
  {/if}
</section>
