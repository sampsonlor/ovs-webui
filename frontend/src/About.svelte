<script module lang="ts">
  declare const __OVS_WEBUI_SPA_SOURCE_REVISION__: string | null;
</script>

<script lang="ts">
  import type { ContractInfo, Runtime } from '../../clients/typescript/public-v1.generated';
  import type { Load } from './model';
  import Link from './Link.svelte';
  import { runtimeSchema } from './administration';
  import { healthRoute } from './management-observation';
  import { diagnosticsRoute } from './diagnostics';
  import { label, type Locale } from './preferences';

  let { locale, expert, contract, runtime, showHealth, showDiagnostics }: {
    locale: Locale; expert: boolean; contract: Load<ContractInfo>; runtime: Load<Runtime>;
    showHealth: boolean; showDiagnostics: boolean;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const project = 'https://github.com/sampsonlor/ovs-webui';
  const revision = __OVS_WEBUI_SPA_SOURCE_REVISION__;
  const source = project + '/blob/' + (revision ?? 'main');
  const docs = source + '/docs/implementation/';
</script>

<header class="page-heading">
  <div><h1>{t('About & Support', '关于与支持')}</h1><p>OVS WebUI</p></div>
</header>
<div class="columns">
  <section class="panel">
    <h2>{t('Public API', '公共 API')}</h2>
    {#if contract.status === 'ready' && contract.value}
      <dl>
        <dt>{t('API major version', 'API 主版本')}</dt><dd>{contract.value.major}</dd>
        <dt>{t('Contract endpoint version', '契约接口版本')}</dt><dd>{contract.value.version}</dd>
        {#if expert}
          <dt>{t('Request domains', '请求域')}</dt><dd>{contract.value.request_domains.join(', ')}</dd>
          <dt>{t('Service state', '服务状态')}</dt><dd class="mono">{contract.value.service_state}</dd>
        {/if}
      </dl>
    {:else}
      <p role="status">{contract.status === 'loading' ? t('Loading the API contract…', '正在加载 API 契约…') : t('API contract unavailable.', 'API 契约不可用。')}</p>
      {#if contract.error}<p class="mono">{contract.error}</p>{/if}
    {/if}
    <a href="/api/v1/openapi.json">{t('OpenAPI specification', 'OpenAPI 规范')}</a>
  </section>
  <section class="panel">
    <h2>{t('Management runtime', '管理运行状态')}</h2>
    {#if runtime.status === 'ready' && runtime.value}
      <dl>
        <dt>{t('Authentication', '身份验证')}</dt>
        <dd>{runtime.value.authentication_ready ? t('Ready', '就绪') : t('Unavailable', '不可用')}</dd>
        <dt>{t('Configuration admission', '配置准入')}</dt>
        <dd>{runtime.value.configuration_ready ? t('Available for validation', '可以进行校验') : t('Unavailable', '不可用')}</dd>
        {#if expert}
          <dt>{t('Management database schema', '管理数据库模式版本')}</dt><dd>{runtimeSchema(runtime.value, 'manager') ?? t('Unknown', '未知')}</dd>
          <dt>{t('Web database schema', 'Web 数据库模式版本')}</dt><dd>{runtimeSchema(runtime.value, 'web') ?? t('Unknown', '未知')}</dd>
        {/if}
      </dl>
    {:else}
      <p role="status">{runtime.status === 'loading' ? t('Loading runtime state…', '正在加载运行状态…') : t('Current runtime evidence is unavailable.', '当前运行证据不可用。')}</p>
      {#if runtime.error}<p class="mono">{runtime.error}</p>{/if}
    {/if}
    {#if showHealth}<p><Link href={healthRoute}>{t('System Health', '系统健康')}</Link></p>{/if}
    {#if showDiagnostics}<p><Link href={diagnosticsRoute}>{t('Diagnostics', '诊断')}</Link></p>{/if}
  </section>
</div>

<section class="panel">
  <h2>{t('Documentation', '文档')}</h2>
  <dl>
    <dt>{t('Frontend source revision', '前端源代码提交')}</dt>
    <dd>{#if revision}<code>{revision}</code>{:else}{t('Unbound', '未绑定')}{/if}</dd>
  </dl>
  {#if !revision}
    <p>{t('These links open the project’s current documentation.', '以下链接打开项目当前的文档。')}</p>
  {/if}
  <ul>
    <li><a href={docs + 'PHASE1_OPERATOR_GUIDE_v0.1.md'} rel="noreferrer">{t('Administrator and API guide', '管理员与 API 手册')}</a></li>
    <li><a href={docs + 'PHASE1_RELEASE_GATE_v0.1.md'} rel="noreferrer">{t('Support matrix and release checks', '支持矩阵与发布核对')}</a></li>
    <li><a href={source + '/README.md#license'} rel="noreferrer">{t('Project license status', '项目许可状态')}</a></li>
    <li><a href={project + '/issues'} rel="noreferrer">{t('Project issues', '项目议题')}</a></li>
  </ul>
</section>
