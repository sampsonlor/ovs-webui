<script lang="ts">
  import type { Interface } from '../../clients/typescript/public-v1.generated';
  import { nativeTypeContext, patchPeerReason, currentPatchPeer } from './interface-native-types';
  import { refPath } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  import Link from './Link.svelte';
  import Status from './Status.svelte';
  let { item, expert, locale }: { item: Interface; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const context = $derived(nativeTypeContext(item, locale));
  const peer = $derived(item.patch_peer);
  const links = $derived(currentPatchPeer(item) && peer && refPath(peer.peer_ref) && refPath(peer.peer_port_ref) && refPath(peer.peer_bridge_ref));
</script>

<section class="panel" aria-label={t('Native type and associations', '原生类型和关联')}>
  <h2>{t('Native type and associations', '原生类型和关联')}</h2>
  <p><strong>{context.label}</strong></p><p>{context.detail}</p>
  {#if context.patch}
    {@const state = peer?.availability ?? 'unknown'}
    <h3>{t('Configured patch peer', '已配置的 Patch 对端')}</h3>
    <Status value={state} text={observationStatus('observation', state, locale)} />
    <p role="status">{patchPeerReason(item, locale)}</p>
    {#if links && peer}
      <div class="topology">
        <Link href={refPath(peer.peer_ref)!}>{t('Peer Interface →', '对端接口 →')}</Link>
        <Link href={refPath(peer.peer_port_ref)!}>{t('Peer Port →', '对端端口 →')}</Link>
        <Link href={refPath(peer.peer_bridge_ref)!}>{t('Peer Bridge →', '对端网桥 →')}</Link>
      </div>
    {/if}
    {#if expert && peer}
      <p class="muted">{peer.reason} · {peer.source.authority}<br />{peer.source.freshness} · {peer.source.confidence} ·
        {#if peer.source.observed_at}
          <time datetime={peer.source.observed_at}>{formatTime(locale, peer.source.observed_at) ?? peer.source.observed_at}</time>
        {:else}{t('Not observed', '未观测')}{/if}
      </p>
    {/if}
  {/if}
  <p class="muted">{t('Type and attachment changes require their own reviewed Candidate operation. Native names and references are preserved.', '类型和关联变更需要单独审阅候选操作。保留原生名称和引用。')}</p>
</section>
