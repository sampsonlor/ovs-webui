<script lang="ts">
  import type { LinkLACPDiagnosticResult, ResourceRef } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { refPath, type Load } from './model';
  import { diagnosticsRoute, terminalDiagnosticJob } from './diagnostics';
  import { formatTime, label, type Locale } from './preferences';

  let { state, load, expert, locale }: {
    state?: unknown; load: Load<LinkLACPDiagnosticResult>; expert: boolean; locale: Locale;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const result = $derived(load.status === 'ready' ? load.value : null);
  const terminal = $derived(state === undefined || terminalDiagnosticJob(state));
  const messages: Record<LinkLACPDiagnosticResult['state'], [string, string]> = {
    complete: ['The selected scope was observed.', '已完成所选范围的观测。'],
    partial: ['Some link or LACP evidence was unavailable or withheld.', '部分链路或 LACP 证据不可用，或因权限限制而未显示。'],
    truncated: ['The result reached its output limit. More ports or interfaces may exist.', '结果已达到输出上限，可能还有其他端口或接口。'],
    'no-data': ['The observed Bridge had no ports in scope.', '所观测网桥在此范围内没有端口。'],
    'provider-unavailable': ['The OVSDB provider could not supply a current observation.', 'OVSDB 提供方无法提供当前观测。'],
    'evidence-unavailable': ['The selected identity or its observation could not be verified.', '无法核实所选对象的标识或观测数据。'],
    'operation-failed': ['The Job could not complete the observation.', '作业未能完成观测。'],
    cancelled: ['The observation was cancelled.', '观测已取消。'],
    'timed-out': ['The observation exceeded its selected time budget.', '观测超出所选时限。'],
  };
  const resourceKinds: Record<string, string> = { bridge: '网桥', port: '端口', interface: '接口' };
  function referenceLabel(ref: ResourceRef) {
    const kind = `${ref.kind[0]?.toUpperCase() ?? ''}${ref.kind.slice(1)}`;
    const name = Object.hasOwn(resourceKinds, ref.kind) ? t(kind, resourceKinds[ref.kind]) : kind;
    return `${name} · ${expert ? ref.id : ref.id.slice(0, 8)}`;
  }
</script>

{#snippet reference(ref: ResourceRef)}
  {@const href = refPath(ref)}
  {#if href}<Link {href}>{referenceLabel(ref)}</Link>{:else}{referenceLabel(ref)}{/if}
{/snippet}

<section class="panel" aria-labelledby="link-lacp-result-heading">
  <h2 id="link-lacp-result-heading">{t('Link and LACP result', '链路与 LACP 结果')}</h2>
  {#if !terminal}
    <p role="status">{t('The Job has not published a final observation yet.', '作业尚未发布最终观测。')}</p>
  {:else if result}
    {@const message = Object.hasOwn(messages, result.state) ? messages[result.state] : null}
    {@const observed = formatTime(locale, result.observed_at)}
    <div class="actions"><Status value={result.state} /><span>{message ? t(...message) : ''}</span></div>
    {#if result.truncated && result.partial}<p>{t('Some retained evidence was also incomplete or withheld.', '部分已保留的证据也不完整，或因权限限制而未显示。')}</p>{/if}
    <dl>
      <dt>{t('Observed target', '观测目标')}</dt><dd>{@render reference(result.target_ref)}</dd>
      <dt>{t('Observed at', '观测时间')}</dt>
      <dd>
        {#if observed && result.observed_at}
          <time datetime={result.observed_at}>{observed}</time>
        {:else}
          {t('Not sampled', '尚未采样')}
        {/if}
      </dd>
      {#if expert}
        <dt>{t('Observation authority', '观测依据')}</dt><dd>{result.authority ?? t('Unknown', '未知')}</dd>
        {#if result.reason_code}<dt>{t('Reason code', '原因代码')}</dt><dd class="mono">{result.reason_code}</dd>{/if}
      {/if}
    </dl>
    {#each result.ports as port (port.port_ref.id)}
      <h3>{@render reference(port.port_ref)}</h3>
      <p>{t('Configured LACP', 'LACP 配置')} <Status value={port.configured_lacp} /></p>
      {#if port.members.length}
        <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll member observations.) -->
        <div class="table-scroll" role="region"
          aria-label={t(`Member observations for ${referenceLabel(port.port_ref)}`, `${referenceLabel(port.port_ref)}的成员观测`)} tabindex="0">
          <table>
            <thead><tr><th scope="col">{t('Interface', '接口')}</th><th scope="col">{t('Link', '链路')}</th><th scope="col">{t('LACP current', '当前 LACP 状态')}</th></tr></thead>
            <tbody>
              {#each port.members as member (member.interface_ref.id)}
                <tr><th scope="row">{@render reference(member.interface_ref)}</th><td><Status value={member.link} /></td><td><Status value={member.lacp_current} /></td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      {:else}
        <p>{t('No member observations were available for this Port.', '此端口暂无成员观测数据。')}</p>
      {/if}
    {/each}
  {:else if load.error === 'DIAGNOSTIC_RESULT_UNAVAILABLE' || load.error === 'NOT_FOUND'}
    <p class="notice warning" role="status">{t('The observation is unavailable or expired.', '观测不可用或已过期。')}{state !== undefined
      ? t(' The Job record remains available above.', '仍可在上方查看作业记录。') : ''}</p>
  {:else if load.error === 'DIAGNOSTIC_RESULT_PENDING'}
    <p role="status">{t('Waiting for the Job observation.', '正在等待作业观测结果。')}</p>
  {:else}
    <LoadNotice {load} {locale} />
  {/if}
  <p><Link href={diagnosticsRoute}>{t('Back to Diagnostics', '返回诊断')}</Link></p>
</section>
