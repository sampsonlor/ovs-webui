<script lang="ts">
  import type {
    InterfaceCounterDiagnosticMember,
    InterfaceCounterDiagnosticResult,
    ResourceRef,
  } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { refPath, type Load } from './model';
  import { diagnosticsRoute, terminalDiagnosticJob } from './diagnostics';
  import { label as localLabel, type Locale } from './preferences';

  let { state, load, expert, locale = 'en-US', cancel, cancellationDisabled = false }: {
    state?: unknown;
    load: Load<InterfaceCounterDiagnosticResult>;
    expert: boolean;
    locale?: Locale;
    cancel?: () => void;
    cancellationDisabled?: boolean;
  } = $props();
  const t = (en: string, zh: string) => localLabel(locale, en, zh);
  const result = $derived(load.status === 'ready' ? load.value : null);
  const terminal = $derived(state === undefined || terminalDiagnosticJob(state));
  const messages: Record<InterfaceCounterDiagnosticResult['state'], [string, string]> = {
    complete: ['The two samples covered the requested Interfaces.', '两次采样均覆盖了请求观测的接口。'],
    partial: ['Some Interface counters could not be compared.', '部分接口计数器无法比较。'],
    truncated: ['The observation reached its Interface limit. Some members may be omitted.', '观测已达到接口数量上限，可能还有成员未列出。'],
    'no-data': ['The Job could not produce a comparable pair of samples.', '作业未能取得两份可比较的样本。'],
    'provider-unavailable': ['Current OVSDB statistics were unavailable.', '当前 OVSDB 统计数据不可用。'],
    'evidence-unavailable': ['The original Port or the samples could not be verified.', '无法核实原始端口或采样数据。'],
    'operation-failed': ['The Job could not complete the observation.', '作业未能完成观测。'],
    cancelled: ['The observation was cancelled.', '观测已取消。'],
    'timed-out': ['The observation exceeded the selected sample budget.', '观测超出所选采样时限。'],
  };
  const gaps: Record<string, [string, string]> = {
    DIAGNOSTIC_COUNTER_SAMPLE_GAP: ['Comparable samples were missing.', '缺少可比较的样本。'],
    DIAGNOSTIC_COUNTER_RESET: ['A counter changed discontinuously.', '有计数器出现不连续变化。'],
    DIAGNOSTIC_COUNTER_FIELDS_UNKNOWN: ['Some counters were not reported in both samples.', '部分计数器未在两次采样中同时报告。'],
  };
  const columns: Array<[keyof InterfaceCounterDiagnosticMember['deltas'], string, string]> = [
    ['rx_bytes', 'RX bytes', '接收字节数'],
    ['tx_bytes', 'TX bytes', '发送字节数'],
    ['rx_packets', 'RX packets', '接收包数'],
    ['tx_packets', 'TX packets', '发送包数'],
    ['rx_errors', 'RX errors', '接收错误数'],
    ['tx_errors', 'TX errors', '发送错误数'],
    ['rx_dropped', 'RX drops', '接收丢包数'],
    ['tx_dropped', 'TX drops', '发送丢包数'],
  ];

  function label(ref: ResourceRef) {
    return `${ref.kind === 'port' ? t('Port', '端口') : t('Interface', '接口')} · ${expert ? ref.id : ref.id.slice(0, 8)}`;
  }

  function decimal(value: unknown) {
    return typeof value === 'string' && /^[0-9]{1,20}$/.test(value)
      ? value
      : t('Unknown', '未知');
  }
</script>

{#snippet reference(ref: ResourceRef)}
  {@const href = refPath(ref)}
  {#if href}<Link {href}>{label(ref)}</Link>{:else}{label(ref)}{/if}
{/snippet}

{#snippet sampledTime(value: string | undefined)}
  {#if value}<time datetime={value}>{value}</time>{:else}{t('Unavailable', '不可用')}{/if}
{/snippet}

<section class="panel" aria-labelledby="interface-counter-result-heading">
  <h2 id="interface-counter-result-heading">{t('Interface counter result', '接口计数器结果')}</h2>
  {#if cancel}
    <button type="button" onclick={cancel} disabled={cancellationDisabled}>{t('Cancel counter observation', '取消计数器观测')}</button>
  {/if}
  {#if state === 'cancel-requested'}
    <p role="status">{t('Cancellation requested. Waiting for the job result.', '已请求取消，正在等待任务结果。')}</p>
  {:else if !terminal}
    <p role="status">{t('The Job has not published its counter observation yet.', '作业尚未发布计数器观测结果。')}</p>
  {:else if result}
    {@const message = Object.hasOwn(messages, result.state) ? messages[result.state] : null}
    <div class="actions"><Status value={result.state} /><span>{message
      ? t(...message) : t('The result state is unknown.', '结果状态未知。')}</span></div>
    <dl>
      <dt>{t('Observed Port', '观测端口')}</dt><dd>{@render reference(result.target_ref)}</dd>
      <dt>{t('First sample', '首次采样')}</dt><dd>{@render sampledTime(result.first_sampled_at)}</dd>
      <dt>{t('Second sample', '第二次采样')}</dt><dd>{@render sampledTime(result.second_sampled_at)}</dd>
      {#if expert}
        <dt>{t('Source', '来源')}</dt><dd>{result.source}</dd>
        <dt>{t('Freshness', '时效')}</dt><dd><Status value={result.freshness} /></dd>
        {#if result.instance_generation}<dt>{t('Instance generation', '实例代际')}</dt><dd class="mono">{result.instance_generation}</dd>{/if}
        {#if result.reason_code}<dt>{t('Reason code', '原因代码')}</dt><dd class="mono">{result.reason_code}</dd>{/if}
      {/if}
    </dl>
    {#if result.members.length}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll the counter table.) -->
      <div class="table-scroll" role="region" aria-label={t('Interface counter deltas', '接口计数器增量')} tabindex="0">
        <table>
          <thead><tr><th scope="col">{t('Interface', '接口')}</th><th scope="col">{t('Evidence', '证据')}</th>{#each columns as [key, en, zh] (key)}<th scope="col">{t(en, zh)}</th>{/each}</tr></thead>
          <tbody>
            {#each result.members as member (member.interface_ref.id)}
              <tr>
                <th scope="row">{@render reference(member.interface_ref)}</th>
                <td><Status value={member.state} />
                  {#if member.reason_code}
                    <small>{Object.hasOwn(gaps, member.reason_code)
                      ? t(...gaps[member.reason_code]) : t('The counter comparison was limited.', '计数器比较范围受限。')}</small>
                    {#if expert}<small class="mono">{member.reason_code}</small>{/if}
                  {/if}
                </td>
                {#each columns as [key] (key)}<td class="mono">{decimal(member.deltas[key])}</td>{/each}
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  {:else if load.error === 'DIAGNOSTIC_RESULT_UNAVAILABLE' || load.error === 'NOT_FOUND'}
    <p class="notice warning" role="status">{t('The result is unavailable or expired.', '结果不可用或已过期。')}{state !== undefined
      ? t(' The Job record remains available above.', '仍可在上方查看作业记录。') : ''}</p>
  {:else if load.error === 'DIAGNOSTIC_RESULT_TARGET_UNKNOWN' || load.error === 'DIAGNOSTIC_RESULT_IDENTITY_MISMATCH'}
    <p class="notice warning" role="status">{t('The result could not be verified for the original Port.', '无法核实此结果是否对应原始端口。')}</p>
  {:else if load.error === 'DIAGNOSTIC_RESULT_PENDING'}
    <p role="status">{t('Waiting for the Job observation.', '正在等待作业观测结果。')}</p>
  {:else}
    <LoadNotice {load} {locale} />
  {/if}
  <p><Link href={`${diagnosticsRoute}?template=interface-counters`}>{t('Back to Diagnostics', '返回诊断')}</Link></p>
</section>
