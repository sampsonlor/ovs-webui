<script lang="ts">
  import { treeParameterMessages as messages } from './spanning-tree';
  import { label, type Locale } from './preferences';
  import type { SpanningTreeParameterValidation } from '../../clients/typescript/public-v1.generated';
  let { validation, expert, locale, draftAvailable = false, executionAvailable = false }: { validation?: SpanningTreeParameterValidation; expert: boolean; locale: Locale; draftAvailable?: boolean; executionAvailable?:boolean } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const states: Record<string, [string, string]> = {
    valid: ['Basic parameter checks passed.', '基本参数检查通过。'],
    invalid: ['Basic parameters need review.', '需要审阅基本参数。'],
    withheld: ['Parameter checks are withheld with current permissions.', '当前权限无法查看参数检查。'],
    stale: ['Parameter checks are unavailable for stale observations.', '观测已过期，参数检查不可用。'],
    unsupported: ['Parameter checks are unavailable for this native schema.', '此原生架构不支持参数检查。'],
    unknown: ['Parameter checks need complete native configuration.', '参数检查需要完整的原生配置。'],
    'runtime-unverified': ['Basic values need runtime verification.', '基本参数值需要运行态验证。'],
  };
  const checksZh: Record<string, string> = {
    STP_RSTP_MUTUALLY_EXCLUSIVE: 'STP 和 RSTP 不能同时启用。',
    SPANNING_TREE_INTEGER_REQUIRED: '请输入十进制整数。',
    SPANNING_TREE_PARAMETER_RANGE: '此参数超出原生范围。',
    STP_MAX_AGE_HELLO_RELATION: 'STP 最大老化时间至少为 Hello 间隔的两倍加两秒。',
    STP_FORWARD_DELAY_MAX_AGE_RELATION: 'STP 最大老化时间不得超过转发延迟的两倍减两秒。',
    RSTP_PRIORITY_MULTIPLE_4096: 'RSTP 优先级必须是 4096 的倍数。OVS 会向下取整其他值。',
    RSTP_FORWARD_DELAY_MAX_AGE_RELATION: 'RSTP 最大老化时间不得超过转发延迟的两倍减两秒。',
    STP_HELLO_TIME_NATIVE_UNIT_CAVEAT: '显式设置 STP Hello 间隔需要运行态验证。测试中的 OVS 会将配置为 2 至 10 秒的值实际设置为 1 秒。',
  };
  function checkLabel(code: string) {
    return Object.hasOwn(messages, code) ? t(messages[code], checksZh[code] ?? messages[code]) :
      t('This parameter needs review.', '此参数需要审阅。');
  }
  function stateLabel(state: string) {
    return Object.hasOwn(states, state) ? t(...states[state]) : t('Parameter checks are unavailable.', '参数检查不可用。');
  }
</script>

<section class="panel" aria-label={t('Spanning tree parameter checks', '生成树参数检查')}>
  <h2>{t('Basic parameter checks', '基本参数检查')}</h2>
  <p class:warning={validation?.state === 'invalid' || validation?.state === 'runtime-unverified'} role="status">{stateLabel(validation?.state ?? 'unknown')}</p>
  {#if validation?.state === 'valid' || validation?.state === 'invalid' || validation?.state === 'runtime-unverified'}
    <p>{t('Checks cover both protocols, including inactive basic settings. Advanced Bridge and Port parameters need separate review. Unset keys use native defaults for these checks; their observed values remain unset.', '检查涵盖两种协议，包括未启用协议的基本设置。网桥及端口的高级参数需另行审阅。检查使用未设置项的原生默认值，观测仍标记为未设置。')}</p>
    {#if validation.checks.length}
      <ul>{#each validation.checks as check}<li>{checkLabel(check.code)} <span class="muted">{check.fields.join(', ')}</span>{#if expert}<code>{check.code}</code>{/if}</li>{/each}</ul>
    {/if}
  {/if}
  <p>{t('Passing these checks does not prove installed timers, forwarding or convergence.', '通过检查后，请另行验证实际安装的计时器、转发行为及网络收敛。')} {executionAvailable ? t('Prepare a separate change below. Execution requires verified native state and Safe Apply.', '可在下方准备单独的变更。执行需要验证原生状态并使用安全应用。'):draftAvailable ? t('Prepare a separate draft below. Execution remains unavailable.', '可在下方准备单独的草稿，执行当前不可用。') : t('Configuration editing remains unavailable.', '配置编辑当前不可用。')}</p>
  {#if expert && validation}<p class="muted">{t('Rule set:', '规则集')} {validation.version} · {t('Scope:', '范围')} {validation.scope}</p>{/if}
</section>

<style>
  code { display: block; overflow-wrap: anywhere; }
  li { margin-block: .5rem; }
  .warning { color: var(--warn-fg); }
</style>
