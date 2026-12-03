<script lang="ts">
  import type { Interface } from '../../clients/typescript/public-v1.generated';
  import { policingReady, policingSummary, policingRate } from './interface-policing';
  import { formatTime, label, type Locale } from './preferences';
  import { observationNumber, observationStatus } from './visibility-observation';
  import Status from './Status.svelte';
  let { item, expert, locale }: { item: Interface; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const value = $derived(item.linux_ingress_policing);
  const ready = $derived(policingReady(item));
  const state = $derived(value?.availability ?? 'unavailable');
  const at = $derived(ready ? value?.source.observed_at : undefined);
</script>

<section class="panel" aria-labelledby="interface-policing-heading">
  <h2 id="interface-policing-heading">{t('Linux ingress policing', 'Linux 入站限速')}</h2>
  <p>{t('Installed kernel rules are separate from the requested OVS rates above. This view does not measure traffic effectiveness or establish who installed a rule.', '此处展示已安装的内核规则。流量效果和规则安装者需要其他证据。')}</p>
  <div class="summary">
    <Status value={state} text={observationStatus('observation', state, locale)} />
    <span>
      {#if at}{t('Sampled', '采样时间')} <time datetime={at}>{formatTime(locale, at) ?? at}</time>
      {:else}{t('Not sampled', '未采样')}{/if}
    </span>
  </div>
  <p class:notice={!ready || value?.availability === 'partial'} class:warning={!ready || value?.availability === 'partial'} role="status">{policingSummary(item, locale)}</p>
  {#if ready}
    {@const count = observationNumber(value?.filter_count, locale)}
    <p>{t(`${count} ingress filter records observed. Kernel rate units are bytes/s and packets/s; configured OVS units remain kbit/s and kpps.`,
      `观测到 ${count} 条入站过滤记录。内核速率使用字节/秒和包/秒，OVS 配置使用 kbit/s 和 kpps。`)}</p>
    {#if value?.actions.length}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users must be able to scroll rule values.) -->
      <div class="table-scroll" tabindex="0" role="region" aria-label={t('Linux ingress police actions', 'Linux 入站限速动作')}>
        <table>
          <thead><tr>
            <th scope="col">{t('Action', '动作')}</th><th scope="col">{t('Byte rate', '字节速率')}</th>
            <th scope="col">{t('Packet rate', '包速率')}</th><th scope="col">{t('Exceed / conform', '超限 / 合规')}</th>
            {#if expert}<th scope="col">{t('Filter evidence', '过滤证据')}</th>{/if}
          </tr></thead>
          <tbody>
            {#each value.actions as action, i}
              <tr>
                <th scope="row">{t(`Police ${i + 1}`, `限速 ${i + 1}`)}</th>
                <td>{policingRate(action, 'bytes_per_second', locale)}</td>
                <td>{policingRate(action, 'packets_per_second', locale)}</td>
                <td>{action.exceed_action} / {action.conform_action}</td>
                {#if expert}
                  <td>{action.filter_kind}
                    <small>{t('Priority', '优先级')} {action.priority} / {t('Handle', '句柄')} {action.handle}</small>
                    <small>{t('Police index', '限速索引')} {action.index}</small>
                  </td>
                {/if}
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  {/if}
  <p class="muted">{t('Coverage: Linux tc ingress only. Burst conversion, egress, XDP, userspace / DPDK and hardware enforcement are not established. Rule collection is a diagnostic observation, not an atomic snapshot or Apply proof.',
    '覆盖 Linux tc 入站路径。突发量换算、出站、XDP、用户态 / DPDK 和硬件执行仍需独立核对。规则采集用于诊断，原子快照和已应用证据需另行获取。')}</p>
  {#if expert}
    <details>
      <summary>{t('Ingress rule observation evidence', '入站规则观测证据')}</summary>
      <dl>
        <dt>{t('Matched ifindex', '匹配的接口索引')}</dt><dd>{ready ? value?.ifindex : t('Not proven', '未证实')}</dd>
        <dt>{t('Authority', '证据来源')}</dt><dd>{value?.source.authority ?? t('Unknown', '未知')}</dd>
        <dt>{t('Freshness', '时效')}</dt><dd>{value?.source.freshness ?? t('unavailable', '不可用')}</dd>
        <dt>{t('Confidence', '置信度')}</dt><dd>{value?.source.confidence ?? t('unknown', '未知')}</dd>
      </dl>
      <pre>{JSON.stringify(value, null, 2)}</pre>
    </details>
  {/if}
</section>
