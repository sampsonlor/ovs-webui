<script lang="ts">
  import type { Interface } from '../../clients/typescript/public-v1.generated';
  import { configurationFields, configurationObservation } from './interface-configuration';
  import { field, availability } from './interface-observation';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';
  import Status from './Status.svelte';
  let { item, expert, locale }: { item: Interface; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
</script>

<section class="panel">
  <h2>{t('Native configuration requests', '原生配置请求')}</h2>
  <p>{t('Requested port numbers can differ from the actual allocation above. Policing values describe configured ingress limits, not measured traffic or proven enforcement.', '请求的端口号可能与实际分配不同。限速字段记录配置的入站限制，实际执行情况需要独立证据。')}</p>
  <p class="muted">{t('Bandwidth uses kbit/s and kbit. Packet limits use kpps and kpackets (1,000 packets). Zero disables a rate; zero burst retains the native default.', '带宽单位为 kbit/s 和 kbit，包速率使用 kpps 和 kpackets（千包）。速率为 0 表示停用，突发量为 0 表示沿用原生默认值。')}</p>
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll configuration observations.) -->
  <div class="table-scroll" tabindex="0" role="region" aria-label={t('Native configuration requests', '原生配置请求')}>
    <table>
      <thead><tr>
        <th scope="col">{t('Field', '字段')}</th><th scope="col">{t('Configured value', '配置值')}</th>
        <th scope="col">{t('Availability', '可用性')}</th>
        {#if expert}<th scope="col">{t('Source / observation', '来源 / 观测')}</th>{/if}
      </tr></thead>
      <tbody>
        {#each configurationFields as [name, en, zh]}
          {@const f = field(item, name)}
          {@const ready = availability(item, name)}
          <tr>
            <th scope="row">{t(en, zh)}{#if expert}<small>{name}</small>{/if}</th>
            <td>{configurationObservation(item, name, locale)}</td>
            <td><Status value={ready} text={observationStatus('observation', ready, locale)} /></td>
            {#if expert}
              <td>{f?.source?.provider_id ?? t('Unavailable', '不可用')} · {f?.source?.authority ?? t('Unknown', '未知')}
                <small>{f?.source?.freshness ?? t('Unavailable', '不可用')} · {f?.source?.confidence ?? t('Unknown', '未知')}</small>
                <small>
                  {#if f?.source?.observed_at}
                    <time datetime={f.source.observed_at}>{formatTime(locale, f.source.observed_at) ?? f.source.observed_at}</time>
                  {:else}{t('Not observed', '未观测')}{/if}
                </small>
                {#if f?.reason}<small>{f.reason}</small>{/if}
              </td>
            {/if}
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
</section>
