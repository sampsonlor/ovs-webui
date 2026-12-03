<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { AccessVLANProfileApplication } from '../../clients/typescript/public-v1.generated';
  import { APIError } from './api';
  import Link from './Link.svelte';
  import { controller, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import { profileApplicationEvidence, profileApplicationScope } from './profile-application-evidence';

  let { model, locale, expert }: { model: Model; locale: Locale; expert: boolean } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const enabled = typeof window !== 'undefined' && window.isSecureContext && window.location.protocol === 'https:';
  const transaction = $derived(model.transaction.value);
  const scope = $derived(enabled && model.sessionReady && model.transaction.status === 'ready'
    ? profileApplicationScope(model.path, model.session, transaction) : '');
  let previous = $state<{ scope: string; evidence: AccessVLANProfileApplication | null; status: 'ready' | 'absent' | 'failed' } | null>(null);
  const result = $derived(scope && previous?.scope === scope ? previous : null);
  let checking = $state(false);
  let mounted = true;
  onDestroy(() => (mounted = false));
  $effect(() => {
    if (previous && previous.scope !== scope) previous = null;
  });

  const descriptions = {
    matches: ['The live tag matched the tag recorded at confirmation.', '读取时，当前 VLAN 标签与确认时记录的标签一致。'],
    drifted: ['The live tag differed from the tag recorded at confirmation.', '读取时，当前 VLAN 标签与确认时记录的标签不同。'],
    unknown: ['The live tag could not be verified for this Port identity.', '无法核实该原生端口当前的 VLAN 标签。'],
    unsupported: ['The current Port configuration is outside the access VLAN comparison scope.', '当前端口配置超出接入 VLAN 的比较范围。'],
  } as const;

  async function check() {
    if (!scope || !transaction || checking) return;
    const requested = transaction;
    const key = scope;
    function current() {
      const live = controller.state;
      return mounted && live.sessionReady && live.transaction.status === 'ready' &&
        profileApplicationScope(live.path, live.session, live.transaction.value) === key;
    }
    checking = true;
    previous = null;
    try {
      const value = await controller.api.read<unknown>('/transactions/' + requested.id + '/access-vlan-profile-evidence');
      if (!current()) return;
      const evidence = profileApplicationEvidence(value, requested);
      previous = { scope: key, evidence, status: evidence ? 'ready' : 'failed' };
    } catch (error) {
      if (current()) previous = { scope: key, evidence: null, status: error instanceof APIError && error.status === 404 ? 'absent' : 'failed' };
    } finally {
      checking = false;
    }
  }
</script>

{#if scope}
  <section class="panel" aria-labelledby="profile-application-heading">
    <h2 id="profile-application-heading">{t('Applied access VLAN profile', '已应用的接入 VLAN 模板')}</h2>
    <button disabled={checking} onclick={check}>{checking
      ? t('Checking profile evidence…', '正在读取模板证据…') : t('Check profile evidence', '查看模板证据')}</button>
    {#if result?.evidence}
      {@const { proof, comparison } = result.evidence}
      {@const message = descriptions[comparison.state]}
      <p role="status">{t(message[0], message[1])}</p>
      <dl>
        <dt>{t('Confirmed VLAN tag', '确认时的 VLAN 标签')}</dt><dd>{proof.applied_vlan_tag}</dd>
        <dt>{t('Observed VLAN tag', '观测到的 VLAN 标签')}</dt>
        <dd>{comparison.observed_vlan_tag ?? t('Unknown', '未知')}</dd>
        <dt>{t('Confirmed at', '确认时间')}</dt>
        <dd><time datetime={proof.confirmed_at}>{formatTime(locale, proof.confirmed_at)}</time></dd>
        {#if expert}
          <dt>{t('Original Port ID', '原端口标识')}</dt><dd><code>{proof.port.management_id}</code></dd>
          <dt>{t('Profile ID', '模板标识')}</dt><dd><code>{proof.origin.profile_id}</code></dd>
          <dt>{t('Profile revision', '模板修订标识')}</dt><dd><code>{proof.origin.profile_revision}</code></dd>
          <dt>{t('Comparison code', '比较结果代码')}</dt><dd><code>{comparison.reason}</code></dd>
        {/if}
      </dl>
      <button onclick={() => { void controller.setConfirmedProfileFilter({ id: proof.origin.profile_id, revision: proof.origin.profile_revision }, true); }}>
        {t('Find Ports confirmed with this revision', '查找用此修订版本确认的端口')}
      </button>
      {#if comparison.state === 'matches' || comparison.state === 'drifted'}
        <Link href={'/ports/' + proof.port.management_id}>{t('Open the Port', '打开端口')}</Link>
      {/if}
    {:else if result?.status === 'absent'}
      <p role="status">{t('No applied profile evidence is available for this transaction.', '此事务没有当前会话可读取的模板应用证据。')}</p>
    {:else if result?.status === 'failed'}
      <p class="notice warning" role="status">{t('Profile evidence could not be verified.', '无法核实模板应用证据。')}</p>
    {/if}
  </section>
{/if}
