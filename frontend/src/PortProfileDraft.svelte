<script lang="ts">
  import { currentAccessVLANProfiles, currentPortProfileDraft, controller, type Model } from './model';
  import { canDraftPortProfile, portProfileTarget, type ProfilePortDraftReview } from './profile-port-draft';
  import { label, type Locale } from './preferences';
  import Link from './Link.svelte';
  import ProfileBindingPanel from './ProfileBindingPanel.svelte';

  let { model, desktop, expert, locale }: { model: Model; desktop: boolean; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const secure = typeof window !== 'undefined' && window.isSecureContext && window.location.protocol === 'https:';
  const eligible = $derived(secure && desktop && model.sessionReady && canDraftPortProfile(model.session));
  const profiles = $derived(currentAccessVLANProfiles(model)?.items ?? []);
  const portID = $derived(model.path.split('/')[2]);
  const target = $derived(model.port.status === 'ready' ? portProfileTarget(model.port.value, portID) : null);
  let selected = $state('');
  let requested = $state(false);
  let review = $state<ProfilePortDraftReview | null>(null);
  let reviewKey = $state('');
  let problem = $state('');
  const profile = $derived(profiles.find((entry) => entry.id === selected));
  const current = $derived(currentPortProfileDraft(model, profile));
  const key = $derived(eligible && current && model.session ? JSON.stringify([
    model.session.principal_id, model.session.csrf_token, model.session.request_epochs.workspace,
    current.profile, current.target.object, current.target.current_vlan_tag, current.target.target_revision,
    current.candidate_id, current.candidate_revision,
  ]) : '');
  const activeReview = $derived(review && key && key === reviewKey ? review : null);
  const busy = $derived(requested || model.busy || !!model.pending);
  const reasons: Record<string, [string, string]> = {
    PROFILE_REVIEW_CHANGED: ['The review changed. Request it again.', '审阅内容已变化，请重新审阅。'],
    PROFILE_TARGET_UNAVAILABLE: ['Current Port evidence is unavailable.', '暂时无法核实当前端口。'],
    PROFILE_TARGET_NOT_ELIGIBLE: ['This Port is outside the access VLAN profile scope.', '此端口不在接入 VLAN 模板的支持范围内。'],
    PROFILE_TARGET_CHANGED: ['The reviewed Port changed. Review the current VLAN again.', '端口状态已变化，请重新核对当前 VLAN。'],
    PROFILE_REVISION_CHANGED: ['The profile has a newer revision. Review it again.', '模板已有新版本，请重新审阅。'],
    PROFILE_CANDIDATE_NOT_EMPTY: ['Finish or clear the current Candidate before drafting a profile.', '请先处理或清空当前候选配置。'],
    PROFILE_ALREADY_MATCHES: ['The current VLAN tag already equals the profile value.', '当前 VLAN 标签已等于模板值。'],
  };

  $effect(() => {
    if (review && reviewKey !== key) {
      review = null;
      problem = 'PROFILE_REVIEW_CHANGED';
    }
  });

  async function loadReview() {
    if (!profile || !key || busy || current?.target.current_vlan_tag === profile.vlan_tag) return;
    const requestedKey = key;
    problem = '';
    review = null;
    requested = true;
    try {
      const fresh = await controller.reviewPortProfile(profile, desktop);
      if (requestedKey !== key) return;
      if (!fresh) { problem = 'PROFILE_REVIEW_CHANGED'; return; }
      review = fresh;
      reviewKey = requestedKey;
    } catch (error) {
      if (requestedKey === key) problem = error instanceof Error && /^[A-Z0-9_]+$/.test(error.message)
        ? error.message : 'PROFILE_TARGET_UNAVAILABLE';
    } finally {
      requested = false;
    }
  }
</script>

{#if eligible}
  <section class="panel" aria-labelledby="port-profile-draft-heading">
    <h2 id="port-profile-draft-heading">{t('Access VLAN profile draft', '接入 VLAN 模板草稿')}</h2>
    {#if !target}
      <p>{t('A fresh, locally managed access Port is required for a profile draft.', '使用模板草稿需要可确认的本地托管接入端口。')}</p>
    {:else if model.accessVLANProfiles.status === 'loading'}
      <p role="status">{t('Loading profiles…', '正在读取模板…')}</p>
    {:else if model.accessVLANProfiles.status !== 'ready'}
      <p role="status">{t('Profiles are unavailable.', '暂时无法读取模板。')}</p>
    {:else if !profiles.length}
      <p><Link href="/changes/drift">{t('Create an access VLAN profile', '创建接入 VLAN 模板')}</Link></p>
    {:else}
      <label for="port-profile-selection">{t('Profile', '模板')}</label>
      <select id="port-profile-selection" value={selected} disabled={busy}
        onchange={(event) => { selected = event.currentTarget.value; review = null; problem = ''; }}>
        <option value="">{t('Choose a profile', '选择模板')}</option>
        {#each profiles as entry (entry.id)}
          <option value={entry.id}>{entry.name} · VLAN {entry.vlan_tag} · {t('Version', '版本')} {entry.version}</option>
        {/each}
      </select>
      {#if profile && !key}
        <p role="status">{t('An empty, current Candidate is required.', '需要一份当前有效的空候选配置。')}</p>
        <Link href="/changes/candidate">{t('Open Candidate Workspace', '打开候选配置工作区')}</Link>
      {:else if profile && target.current_vlan_tag === profile.vlan_tag}
        <p role="status">{t('The current VLAN tag already equals the profile value.', '当前 VLAN 标签已等于模板值。')}</p>
      {:else}
        <button type="button" onclick={loadReview} disabled={!key || busy}>
          {requested ? t('Reading review…', '正在读取审阅内容…') : t('Review profile', '审阅模板')}
        </button>
      {/if}
      {#if problem}
        <p role="status">{Object.hasOwn(reasons, problem) ? t(...reasons[problem]) : t('Profile review is unavailable.', '暂时无法审阅模板。')}</p>
        {#if expert}<code>{problem}</code>{/if}
      {/if}
      {#if activeReview}
        <dl>
          <dt>{t('Current VLAN tag', '当前 VLAN 标签')}</dt><dd>{activeReview.target.current_vlan_tag}</dd>
          <dt>{t('Proposed VLAN tag', '拟变更的 VLAN 标签')}</dt><dd>{activeReview.profile.vlan_tag}</dd>
          <dt>{t('Profile version', '模板版本')}</dt><dd>{activeReview.profile.version}</dd>
          {#if expert}<dt>{t('Profile revision', '模板修订标识')}</dt><dd><code>{activeReview.profile.revision}</code></dd>{/if}
        </dl>
        <p>{t('Stage the VLAN intent, then review the Candidate, validate it and use Safe Apply.',
          '先暂存 VLAN 变更意图，再审阅候选配置、验证并执行安全应用。')}</p>
        <button type="button" class="primary" disabled={busy}
          onclick={() => controller.stagePortProfile(activeReview, desktop)}>
          {t('Stage profile draft', '暂存模板草稿')}
        </button>
      {/if}
    {/if}
  </section>
{/if}

<ProfileBindingPanel {model} {locale} {expert} />

<style>
  select { margin-inline: 0.5rem; max-width: 100%; }
  code { overflow-wrap: anywhere; }
</style>
