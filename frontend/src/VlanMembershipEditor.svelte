<script lang="ts">
  import Link from './Link.svelte';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';
  import { isReviewedEmptyCandidate } from './profile-port-draft';
  import { explicitVlanRanges, vlanNumber, type VlanPort } from './vlan-overview';
  import {
    currentMembershipReview, maxVLANMembershipPorts, membershipList,
    type VLANMembershipAction, type VLANMembershipReview,
  } from './vlan-membership';

  let { ports, model, locale, desktop }: { ports: VlanPort[]; model: Model; locale: Locale; desktop: boolean } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let vlanInput = $state('');
  let action = $state<VLANMembershipAction>('add');
  let selected = $state<string[]>([]);
  let review = $state<VLANMembershipReview | null>(null);
  let loading = $state(false);
  let error = $state('');
  const candidate = $derived(model.workspace.value?.candidate);
  const vlan = $derived(vlanNumber(vlanInput) ?? 0);
  const validVlan = $derived(vlan > 0 && vlan < 4095);
  const options = $derived(validVlan ? ports.filter((port) => membershipList(port, vlan, action) !== null) : []);
  const reviewed = $derived(review && currentMembershipReview(review, candidate, model.session, model.query) ? review : null);
  const disabled = $derived(loading || model.busy || !!model.pending || !isReviewedEmptyCandidate(candidate));

  function resetSelection() {
    selected = [];
    review = null;
    error = '';
  }

  async function reviewSelection(event: SubmitEvent) {
    event.preventDefault();
    if (disabled || !validVlan || selected.length === 0 || selected.length > maxVLANMembershipPorts) return;
    loading = true;
    review = null;
    error = '';
    try {
      review = await controller.reviewVLANMembership(selected, vlan, action, desktop);
      if (!review) throw new Error('VLAN_MEMBERSHIP_TARGET_CHANGED');
    } catch {
      error = t('The selected Ports could not be reviewed together. Refresh the Port list and review the selection again.', '无法一起审阅所选端口。请刷新端口清单并重新审阅。');
    } finally {
      loading = false;
    }
  }

  async function stage() {
    if (!reviewed || disabled) return;
    const confirmed = reviewed;
    review = null;
    await controller.stageVLANMembership(confirmed, desktop);
  }
</script>

<details class="panel">
  <summary>{t('Edit trunk VLAN membership across Ports', '跨端口编辑 Trunk VLAN 成员关系')}</summary>
  <p>{t('Select up to eight Ports on this page. Eligible Ports have an explicit trunk list. Implicit all-VLAN sets, the last VLAN in a list, native tags and Advanced settings are preserved.', '可从本页最多选择八个端口。仅可编辑显式 Trunk 清单。隐式全量 VLAN、清单中的最后一个 VLAN、原生标签和高级设置均保留。')}</p>
  {#if !isReviewedEmptyCandidate(candidate)}
    <p role="status">{t('An empty Candidate is required for this change.', '此变更需要空的候选配置。')} <Link href="/changes/candidate">{t('Open Candidate', '打开候选配置')}</Link></p>
  {/if}
  <form onsubmit={reviewSelection}>
    <fieldset {disabled}>
      <legend>{t('Membership change', '成员关系变更')}</legend>
      <label>{t('VLAN ID', 'VLAN 编号')}<input bind:value={vlanInput} oninput={resetSelection} inputmode="numeric" maxlength="4" placeholder="1–4094" required /></label>
      <label>{t('Trunk list change', 'Trunk 清单变更')}
        <select bind:value={action} onchange={resetSelection}>
          <option value="add">{t('Add VLAN', '添加 VLAN')}</option>
          <option value="remove">{t('Remove VLAN', '移除 VLAN')}</option>
        </select>
      </label>
      {#if vlanInput && !validVlan}
        <p role="status">{t('Enter a VLAN ID from 1 to 4094.', '请输入 1 到 4094 的 VLAN 编号。')}</p>
      {:else if validVlan && !options.length}
        <p role="status">{t('No Ports on this page have an eligible explicit trunk list for this change.', '本页没有可执行此变更的显式 Trunk 清单。')}</p>
      {:else if options.length}
        <fieldset>
          <legend>{t('Ports on this page', '本页端口')}</legend>
          {#each options as port (port.id)}
            <div class="port-choice">
              <label><input type="checkbox" bind:group={selected} value={port.id}
                disabled={selected.length >= maxVLANMembershipPorts && !selected.includes(port.id)}
                onchange={() => { review = null; error = ''; }} />{port.name}</label>
              <Link href={`/switching/bridges/${port.bridge.id}`}>{typeof port.bridge.name === 'string' ? port.bridge.name : port.bridge.id.slice(0, 8)}</Link>
            </div>
          {/each}
        </fieldset>
      {/if}
      <button type="submit" disabled={!validVlan || selected.length === 0}>{t('Review selected Ports', '审阅所选端口')}</button>
    </fieldset>
  </form>
  {#if loading}<p role="status">{t('Reading current Port details…', '正在读取当前端口详情…')}</p>{/if}
  {#if model.message === 'VLAN_MEMBERSHIP_TARGET_CHANGED'}
    <p class="notice warning" role="alert">{t('The selected Port configuration changed. Review the selected Ports again.', '所选端口的配置已变化，请重新审阅所选端口。')}</p>
  {/if}
  {#if error}<p class="notice warning" role="alert">{error}</p>{/if}
  {#if reviewed}
    <section aria-label={t('Reviewed Port impact', '已审阅的端口影响')}>
      <h3>{reviewed.command.action === 'add'
        ? t(`Add VLAN ${reviewed.command.vlan} to the trunk list`, `向 Trunk 清单添加 VLAN ${reviewed.command.vlan}`)
        : t(`Remove VLAN ${reviewed.command.vlan} from the trunk list`, `从 Trunk 清单移除 VLAN ${reviewed.command.vlan}`)}</h3>
      <ul>
        {#each reviewed.rows as row (row.target.object.management_id)}
          {@const before = explicitVlanRanges(row.before)}
          {@const after = explicitVlanRanges(row.after)}
          <li><Link href={`/switching/ports/${row.target.object.management_id}`}>{row.name}</Link>
            <span>{before.text}{before.summarized ? ' …' : ''} → {after.text}{after.summarized ? ' …' : ''}</span>
          </li>
        {/each}
      </ul>
      <p>{t('Stage the reviewed changes together, then use Candidate validation and Safe Apply.', '将已审阅的变更一起暂存，再通过候选配置进行校验与安全应用。')}</p>
      <button type="button" class="primary" onclick={stage} {disabled}>{t('Stage reviewed VLAN memberships', '暂存已审阅的 VLAN 成员关系')}</button>
    </section>
  {/if}
</details>

<style>
  fieldset { display: grid; gap: 0.75rem; margin-block: 0.75rem; }
  fieldset > button { justify-self: start; }
  .port-choice { display: flex; gap: 0.75rem; flex-wrap: wrap; align-items: baseline; }
  .port-choice label { display: inline-flex; gap: 0.5rem; align-items: baseline; }
  li span { margin-inline-start: 0.5rem; }
</style>
