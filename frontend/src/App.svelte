<script lang="ts">
  import { onMount } from 'svelte';
  import { start, refPath } from './model';
  import { editReason, has, vlanText } from './policy';
  import BridgeInventory from './BridgeInventory.svelte';
  import { observationNumber, observationStatus } from './visibility-observation';
  import type { OVSLifecyclePreflightEvidence, ResourceRef } from '../../clients/typescript/public-v1.generated';
  import Link from './Link.svelte';
  import Status from './Status.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Dashboard from './Dashboard.svelte';
  import VlanEditor from './VlanEditor.svelte';
  import PortFavorites from './PortFavorites.svelte';
  import UserPortLabel from './UserPortLabel.svelte';
  import PortProfileDraft from './PortProfileDraft.svelte';
  import PortLabelFilter from './PortLabelFilter.svelte';
  import PortProfileFilter from './PortProfileFilter.svelte';
  import Changes from './Changes.svelte';
  import Checkpoints from './Checkpoints.svelte';
  import WorkspaceDrift from './WorkspaceDrift.svelte';
  import { canReadWorkspaceDrift, workspaceDriftRoute } from './workspace-drift';
  import Interfaces from './Interfaces.svelte';
  import InterfaceDetail from './InterfaceDetail.svelte';
  import Evidence from './Evidence.svelte';
  import Jobs from './Jobs.svelte';
  import { jobsRoute } from './jobs-page';
  import MTUEditor from './MTUEditor.svelte';
  import PolicingEditor from './PolicingEditor.svelte';
  import TopologyEditor from './TopologyEditor.svelte';
  import SpanningTree from './SpanningTree.svelte';
  import Isolation from './Isolation.svelte';
 import Multicast from './Multicast.svelte';
  import Tunnels from './Tunnels.svelte';
  import Mirrors from './Mirrors.svelte';
  import QoS from './QoS.svelte';
  import Telemetry from './Telemetry.svelte';
  import Statistics from './Statistics.svelte';
  import Acceleration from './Acceleration.svelte';
  import { accelerationKind, canReadAcceleration, dpdkRoute, offloadRoute } from './acceleration';
  import { canReadOpenFlow, isOpenFlowRoute, openFlowRoute } from './openflow';
  import { openFlowControllersRoute } from './openflow-controllers';
  import OpenFlowControllers from './OpenFlowControllers.svelte';
  import { canUseVlanTransfer, vlanTransferRoute } from './vlan-transfer';
  import { canReadOVSLifecycle, canRecordOVSLifecycle, canSampleLifecyclePreflight, lifecycleComparisonReason, lifecycleElevationActive, lifecyclePackagePlanReason, lifecyclePreflightLabels, lifecycleReason, ovsLifecycleRecheckPath, ovsLifecycleRoute } from './ovs-lifecycle';
  import OVSLifecyclePreflightAction from './OVSLifecyclePreflightAction.svelte';
  import {
    statisticDetailID,
    watchStatisticNotifications,
  } from './statistic-notifications';
  import Neighbors from './Neighbors.svelte';
  import Lldp from './Lldp.svelte';
  import Fdb from './Fdb.svelte';
  import Endpoints from './Endpoints.svelte';
  import Health from './Health.svelte';
  import Diagnostics from './Diagnostics.svelte';
  import InterfaceCounterResult from './InterfaceCounterResult.svelte';
  import LinkLACPResult from './LinkLACPResult.svelte';
  import SupportBundles from './SupportBundles.svelte';
  import PacketCapture from './PacketCapture.svelte';
  import CaptureResult from './CaptureResult.svelte';
  import Capabilities from './Capabilities.svelte';
  import { capabilitiesRoute, healthRoute, isManagementHealthRoute, managementPlaneRoute } from './management-observation';
  import { canReadCheckpoints, checkpointLocation, checkpointsRoute } from './checkpoints';
  import { backupRestoreRoute, canReadBackupRestore } from './backup-restore';
  import BackupRestore from './BackupRestore.svelte';
  import {
    canObserveDiagnostics,
    canCancelInterfaceCounter,
    canSampleInterfaceCounters,
    diagnosticsRoute,
    interfaceCounterJobPortID,
    isLinkLACPJob,
  } from './diagnostics';
  import { supportBundleOperation, supportBundleResultRoute, supportBundleRoute } from './support-bundles';
  import { capturePermission, captureRoute, isCaptureJob } from './packet-capture';
  import AccessDirectory from './AccessDirectory.svelte';
  import LocalAAA from './LocalAAA.svelte';
  import ManagementNetwork from './ManagementNetwork.svelte';
  import { canObserveManagementNetwork, managementNetworkRoute } from './management-network';
  import AccountSession from './AccountSession.svelte';
  import SystemSettings from './SystemSettings.svelte';
  import About from './About.svelte';
  import NavigationEvidence from './NavigationEvidence.svelte';
  import SwitchingRead from './SwitchingRead.svelte';
  import { bondsRoute, switchingRoute } from './switching-read';
  import VlanOverview from './VlanOverview.svelte';
  import { canBrowseVlanPorts, vlanOverviewRoute } from './vlan-overview';
  import {
    aaaCapability, aaaRoute, aboutRoute, accountRoute, canReadSecurity, securityKind, securityURL, settingsRoute, tlsRoute, tokensRoute, userAccessRoute,
  } from './administration';
  import {
    browserPreferenceStorage, changeStateLabel, formatTime, intentCount, label, preferenceKeyChanged, readPreferences, savePreferences, type Preferences,
  } from './preferences';
  import { canOpenSearch, canOpenTopology, localTopologyRoute, searchRoute, topologyAnchor, topologyURL } from './navigation-query';

  const controller = start();
  const model = controller.store;
  const preferenceStorage = browserPreferenceStorage();
  let preferences = $state(readPreferences(preferenceStorage, null));
  let preferencesSaved = $state(true);
  const locale = $derived(preferences.locale);
  const expert = $derived(preferences.depth === 'expert');
  const dark = $derived(preferences.theme === 'dark');
  const principal = $derived($model.session?.principal_id ?? null);
  const t = (en: string, zh: string) => label(locale, en, zh);
  let width = $state(window.innerWidth);
  let tick = $state(performance.now());
  let visible = $state(document.visibilityState === 'visible');
  let statisticFeedReady = $state(false);
  let username = $state('');
  let password = $state('');
  let provider = $state<'local' | 'tacacs'>('local');
  let search = $state('');
  const desktop = $derived(width >= 1100);
  const mobile = $derived(width < 700);
  const path = $derived($model.path);
  const jobDetail = $derived(path.startsWith(jobsRoute + '/'));
  const access = $derived(securityKind(path, $model.query));
  const accelerationView = $derived(accelerationKind(path));
  const statisticView = $derived.by(() => {
    const id = statisticDetailID(path);
    const { session, sessionReady, query, resource } = $model;
    return id && sessionReady && resource.status === 'ready' && resource.value?.id === id &&
      has(session, 'inventory.read') && has(session, 'state.read')
      ? path + query
      : null;
  });
  const statisticSession = $derived($model.session?.csrf_token);
  const statisticPrincipal = $derived($model.session?.principal_id);
  const statisticEpoch = $derived($model.session?.request_epochs.management);
  const statisticWorkspaceEpoch = $derived($model.session?.request_epochs.workspace);
  const port = $derived($model.port.value);
  const localAnchor = $derived.by(() => {
    if (!$model.sessionReady || !canOpenTopology($model.session)) return null;
    const [, collection, id, extra] = path.split('/');
    if (!id || extra) return null;
    if (collection === 'ports' && $model.port.status === 'ready' && port?.management_id === id)
      return topologyAnchor({ kind: 'port', id });
    if (collection === 'interfaces' && $model.interface.status === 'ready' && $model.interface.value?.management_id === id)
      return topologyAnchor({ kind: 'interface', id });
    if (collection === 'bridges' && $model.resource.status === 'ready' && $model.resource.value?.id === id)
      return topologyAnchor({ kind: 'bridge', id });
    return null;
  });
  const candidate = $derived($model.workspace.value?.candidate);
  const transaction = $derived($model.transaction.value);
  const records = $derived(
    Array.isArray($model.resource.value?.items)
      ? ($model.resource.value.items as Record<string, unknown>[])
      : [],
  );
  const domains = [
    { name: 'Overview', zh: '概览', href: '/', icon: '◈' },
    { name: 'Switching', zh: '交换配置', href: switchingRoute, icon: '⑂' },
    { name: 'Visibility', zh: '可观测性', href: '/visibility', icon: '◎' },
    { name: 'Operations', zh: '运维', href: '/operations/jobs', icon: '↗' },
    { name: 'Administration', zh: '系统管理', href: accountRoute, icon: '⚙' },
  ];
  function updatePreferences(change: Partial<Preferences>) {
    preferences = { ...preferences, ...change };
    preferencesSaved = savePreferences(preferenceStorage, principal, preferences);
  }
  function text(value: unknown) {
    return value === null || value === undefined
      ? jobDetail ? t('Unknown', '未知') : 'Unknown'
      : typeof value === 'object'
        ? JSON.stringify(value)
        : String(value);
  }
  const jobFieldNames: Record<string, string> = {
    id: '标识', sequence: '序列号', state: '状态', operation: '操作',
    resource_kind: '资源类型', owner_id: '所有者标识', capability: '能力',
    resource_ref: '资源引用', job_ref: '作业引用', port_ref: '端口引用',
    correlation_id: '关联标识', request_id: '请求标识', request_domain: '请求域',
    request_epoch: '请求代际', credential_id: '凭证标识', changeset_id: '变更集标识',
    transaction_id: '事务标识', cancellable: '可取消', cancel_requested: '已请求取消',
    dispatch_state: '调度状态', business_outcome: '操作结果', commit_outcome: '提交结果',
    applied_outcome: '应用结果', confirmation_state: '确认状态', reason_code: '原因代码',
    recovery_handler: '恢复处理程序', created_at: '创建时间', updated_at: '更新时间',
    completed_at: '完成时间',
  };
  function resourceFieldName(key: string) {
    const english = key.replaceAll('_', ' ');
    return jobDetail && Object.hasOwn(jobFieldNames, key) ? t(english, jobFieldNames[key]) : english;
  }
  function relationship(ref: ResourceRef) {
    return typeof ref.name === 'string' ? ref.name : ref.id;
  }
  function itemPath(record: Record<string, unknown>): string | null {
    const id = String(record.id ?? '');
    if (!/^[0-9a-f-]{36}$/.test(id)) return null;
    return `${path}/${id}`;
  }
  async function login(event: SubmitEvent) {
    event.preventDefault();
    const secret = password;
    password = '';
    await controller.login({ username, password: secret, provider });
  }
  $effect(() => {
    const view = statisticView;
    const csrf = statisticSession;
    const principal = statisticPrincipal;
    const epoch = statisticEpoch;
    const workspaceEpoch = statisticWorkspaceEpoch;
    if (!visible || !view || !csrf || !principal || !epoch || !workspaceEpoch) return;
    const id = statisticDetailID(path);
    if (!id) return;
    const active = () => {
      const { path, query, session, sessionReady, resource } = controller.state;
      return (
        document.visibilityState === 'visible' &&
        path + query === view &&
        resource.status === 'ready' &&
        resource.value?.id === id &&
        sessionReady &&
        session?.principal_id === principal &&
        session.csrf_token === csrf &&
        session.request_epochs.management === epoch &&
        session.request_epochs.workspace === workspaceEpoch &&
        has(session, 'inventory.read') &&
        has(session, 'state.read')
      );
    };
    return watchStatisticNotifications(
      id,
      active,
      () => {
        if (!controller.state.busy) void controller.refresh();
      },
      (ready) => {
        statisticFeedReady = ready;
      },
    );
  });

  onMount(() => {
    void controller.refresh();
    const timer = window.setInterval(() => {
      tick = performance.now();
      if (document.visibilityState === 'visible' && !$model.busy && !statisticFeedReady)
        void controller.refresh();
    }, 2000);
    return () => clearInterval(timer);
  });
  $effect(() => {
    preferences = readPreferences(preferenceStorage, principal);
    preferencesSaved = true;
  });
  $effect(() => {
    document.documentElement.classList.toggle('dark', dark);
    document.documentElement.lang = locale;
  });
</script>

<svelte:window
  bind:innerWidth={width}
  onpopstate={() => controller.go(location.pathname + location.search)}
  ononline={() => controller.refresh()}
  onstorage={(event) => {
    if (event.key?.startsWith('ovs.pending.v1.')) void controller.refresh();
    if (preferenceKeyChanged(event.key, principal)) preferences = readPreferences(preferenceStorage, principal);
  }}
/>
<svelte:document onvisibilitychange={() => {
  visible = document.visibilityState === 'visible';
  if (visible && statisticDetailID(controller.state.path) && !controller.state.busy)
    void controller.refresh();
}} />
<a class="skip-link" href="#main">{t('Skip to content', '跳至主要内容')}</a>
{#if !$model.session}
  <main id="main" class="login-layout">
    <section class="login-intro">
      <div class="brand-mark">OVS</div>
      <p class="eyebrow">{t('Single-node management', '单节点管理')}</p>
      <h1>OVS WebUI</h1>
      <p>{t('Inspect the switch.', '检查交换机。')}<br />{t('Review the intent.', '审阅变更意图。')}<br />{t('Apply with evidence.', '执行变更并保留证据。')}</p>
      <div class="login-flow">Bridge → Port → Interface</div>
    </section>
    <section class="panel login-panel">
      <h2>{t('Sign in', '登录')}</h2>
      <div class="login-field">
        <label for="login-language">{t('Language', '语言')}</label>
        <select id="login-language" value={locale} onchange={(event) => updatePreferences({ locale: event.currentTarget.value === 'zh-CN' ? 'zh-CN' : 'en-US' })}>
          <option lang="en" value="en-US">English</option>
          <option lang="zh-CN" value="zh-CN">简体中文</option>
        </select>
      </div>
      <p>{t('Use your management account to resume its Candidate and transaction history.', '使用管理账号登录后可继续处理候选配置并查看事务历史。')}</p>
      <form onsubmit={login}>
        <div class="login-field">
          <label for="login-provider">{t('Authentication provider', '身份验证来源')}</label>
          <select id="login-provider" bind:value={provider}>
            <option value="local">{t('Local', '本地')}</option>
            <option value="tacacs">TACACS+</option>
          </select>
        </div>
        <div class="login-field">
          <label for="login-username">{t('Username', '用户名')}</label>
          <input id="login-username"
            autocomplete="username"
            bind:value={username}
            required
            maxlength="128"
          />
        </div>
        <div class="login-field">
          <label for="login-password">{t('Password', '密码')}</label>
          <input id="login-password"
            type="password"
            autocomplete="current-password"
            bind:value={password}
            required
          />
        </div>
        <button class="primary" disabled={$model.busy || $model.booting}
          >{$model.busy ? t('Signing in…', '正在登录…') : t('Sign in', '登录')}</button
        >
      </form>
      {#if $model.message}<p class="notice" role="status">{$model.message}</p>{/if}
      <button
        class="text-button"
        onclick={() => controller.refresh()}
        disabled={$model.busy}>{t('Check existing session', '检查现有会话')}</button
      >
      <p class="muted">
        {t('Safe Apply recovery continues on the server when this browser is closed.', '关闭浏览器后，服务器仍会继续执行安全应用的恢复流程。')}
      </p>
    </section>
  </main>
{:else}
  <div class="shell">
    <aside class="sidebar">
      <Link href="/"
        ><span class="brand"
          ><span class="brand-mark">OVS</span><span
            >WebUI<small>{t('Single-node management', '单节点管理')}</small></span
          ></span
        ></Link
      >
      <nav aria-label={t('Product domains', '功能模块')}>
        {#each domains as domain}<Link
            href={domain.href}
            current={path === domain.href ||
              (domain.name === 'Visibility' && path.startsWith('/visibility/')) ||
              (domain.name === 'Operations' && path.startsWith('/operations/')) ||
              (domain.name === 'Administration' && path.startsWith('/admin/')) ||
              (domain.name === 'Switching' &&
                (path.startsWith('/switching/') || ['/ports', '/bridges', '/interfaces'].includes(path) || path.startsWith('/ports/') ||
                  path.startsWith('/bridges/') ||
                  path.startsWith('/interfaces/')))}
            ><span aria-hidden="true">{domain.icon}</span> {t(domain.name, domain.zh)}</Link
          >{/each}
      </nav>
      <div class="nav-section">
        <p class="eyebrow">{t('Switching', '交换配置')}</p>
        <Link href="/ports" current={path.startsWith('/ports')}>{t('Ports', '端口')}</Link>
        {#if $model.sessionReady && has($model.session, 'state.read') && has($model.session, 'inventory.read')}
          <Link href={bondsRoute} current={path === bondsRoute}>{t('Bonds & LACP', '聚合端口与 LACP')}</Link>
        {/if}
        {#if $model.sessionReady && canBrowseVlanPorts($model.session)}
          <Link href={vlanOverviewRoute} current={path === vlanOverviewRoute}>{t('VLANs', 'VLAN')}</Link>
        {/if}
        <Link href="/switching/spanning-tree" current={path.startsWith('/switching/spanning-tree')}>STP / RSTP</Link>
        <Link href="/switching/multicast" current={path.startsWith('/switching/multicast')}>{t('Multicast', '组播')}</Link>
        <Link href="/switching/tunnels" current={path.startsWith('/switching/tunnels')}>{t('Tunnels', '隧道')}</Link>
        <Link href="/switching/mirrors" current={path.startsWith('/switching/mirrors')}>{t('Mirrors', '镜像')}</Link>
        <Link href="/switching/qos" current={path.startsWith('/switching/qos')}>{t('QoS & Queues', 'QoS 与队列')}</Link>
        <Link href="/switching/isolation" current={path.startsWith('/switching/isolation')}>{t('Port isolation', '端口隔离')}</Link>
        {#if $model.sessionReady && canReadOpenFlow($model.session)}
          <Link href={openFlowRoute} current={isOpenFlowRoute(path) || path === openFlowControllersRoute}>OpenFlow</Link>
        {/if}
        {#if expert}<Link href="/interfaces" current={path.startsWith('/interfaces')}>{t('Interfaces', '接口')}</Link>{/if}
      </div>
      <nav aria-label={t('Visibility views', '观测页面')} class="nav-section">
        <p class="eyebrow">{t('Visibility', '可观测性')}</p>
        {#if $model.sessionReady && canReadAcceleration($model.session)}
          <Link href={dpdkRoute} current={path === dpdkRoute}>DPDK</Link>
          <Link href={offloadRoute} current={path === offloadRoute}>{t('Hardware Offload', '硬件卸载')}</Link>
        {/if}
        <Link href="/visibility/telemetry" current={path === '/visibility/telemetry' || path.startsWith('/visibility/telemetry/')}>{t('Telemetry', '遥测')}</Link>
        <Link href="/visibility/statistics" current={path === '/visibility/statistics' || path.startsWith('/visibility/statistics/')}>{t('Statistics', '统计')}</Link>
        <Link href="/visibility/neighbors" current={path === '/visibility/neighbors' || path.startsWith('/visibility/neighbors/')}>{t('Neighbors', '邻居')}</Link>
        <Link href="/visibility/lldp" current={path === '/visibility/lldp' || path.startsWith('/visibility/lldp/')}>LLDP</Link>
        <Link href="/visibility/endpoints" current={path === '/visibility/endpoints' || path.startsWith('/visibility/endpoints/')}>{t('Endpoints', '终端')}</Link>
        <Link href="/visibility/fdb" current={path === '/visibility/fdb' || path.startsWith('/visibility/fdb/')}>FDB</Link>
      </nav>
      {#if $model.sessionReady && has($model.session, 'state.read')}
        <nav aria-label={t('Management views', '管理页面')} class="nav-section">
          <p class="eyebrow">{t('Management', '管理')}</p>
          <Link href={healthRoute} current={path === healthRoute}>{t('System Health', '系统健康')}</Link>
          {#if has($model.session, 'capabilities.read')}
            <Link href={capabilitiesRoute} current={path === capabilitiesRoute || path.startsWith(capabilitiesRoute + '/')}>{t('Capabilities', '能力')}</Link>
          {/if}
        </nav>
      {/if}
      <nav class="nav-section" aria-label={t('Administration views', '系统管理页面')}>
        <p class="eyebrow">{t('Administration', '系统管理')}</p>
        <Link href={settingsRoute} current={path === settingsRoute}>{t('System Settings', '系统设置')}</Link>
        <Link href={aboutRoute} current={path === aboutRoute}>{t('About & Support', '关于与支持')}</Link>
        {#if $model.sessionReady}
          {#if has($model.session, 'state.read')}
            <Link href={managementPlaneRoute} current={path === managementPlaneRoute}>{t('Management Plane', '管理平面')}</Link>
          {/if}
          {#if canObserveManagementNetwork($model.session)}
            <Link href={managementNetworkRoute} current={path === managementNetworkRoute}>{t('Management Network', '管理网络')}</Link>
          {/if}
          {#if canReadSecurity($model.session, 'users') || canReadSecurity($model.session, 'roles')}
            <Link href={securityURL(canReadSecurity($model.session, 'users') ? 'users' : 'roles')} current={path === userAccessRoute}>
              {t('Users & Roles', '用户与角色')}
            </Link>
          {/if}
          {#if canReadSecurity($model.session, 'tokens')}<Link href={tokensRoute} current={path === tokensRoute}>{t('API Tokens', 'API 令牌')}</Link>{/if}
          {#if canReadSecurity($model.session, 'certificates')}<Link href={tlsRoute} current={path === tlsRoute}>{t('TLS & Certificates', 'TLS 与证书')}</Link>{/if}
          {#if has($model.session, aaaCapability)}<Link href={aaaRoute} current={path === aaaRoute}>{t('AAA', 'AAA 认证')}</Link>{/if}
          {#if canUseVlanTransfer($model.session)}
            <Link href={vlanTransferRoute} current={path === vlanTransferRoute}>{t('Configuration Transfer', '配置导入导出')}</Link>
          {/if}
          {#if canReadOVSLifecycle($model.session)}
            <Link href={ovsLifecycleRoute} current={path === ovsLifecycleRoute}>{t('OVS Lifecycle', 'OVS 生命周期')}</Link>
          {/if}
          {#if canReadBackupRestore($model.session)}
            <Link href={backupRestoreRoute} current={path === backupRestoreRoute}>{t('Backup & Restore', '备份与恢复')}</Link>
          {/if}
        {/if}
      </nav>
      <nav aria-label={t('Change Control', '变更控制')} class="nav-section">
        <p class="eyebrow">{t('Shared Change Control', '统一变更控制')}</p>
        <Link href="/changes/candidate" current={path.includes('/candidate')}
          >{t('Candidate Workspace', '候选配置工作区')}</Link
        >{#if $model.sessionReady && canReadWorkspaceDrift($model.session)}
          <Link href={workspaceDriftRoute} current={path === workspaceDriftRoute}>{t('Drift & Conflicts', '漂移与冲突')}</Link>
        {/if}<Link href="/changes/transactions" current={path.includes('/transactions')}
          >{t('Transactions', '事务')}</Link
        >{#if $model.sessionReady && canReadCheckpoints($model.session)}
          <Link href={checkpointsRoute} current={!!checkpointLocation(path)}>{t('Checkpoints', '检查点')}</Link>
        {/if}<Link href="/operations/jobs" current={path.includes('/jobs')}>{t('Jobs', '作业')}</Link><Link
          href="/operations/events"
          current={path.includes('/events')}>{t('Events', '事件')}</Link
        ><Link href="/operations/audit" current={path.includes('/audit')}>{t('Audit', '审计')}</Link>
        {#if $model.sessionReady && (canObserveDiagnostics($model.session) || canSampleInterfaceCounters($model.session))}
          <Link href={diagnosticsRoute} current={path === diagnosticsRoute}>{t('Diagnostics', '诊断')}</Link>
        {/if}
        {#if $model.sessionReady && has($model.session, 'support_bundle.create')}
          <Link href={supportBundleRoute} current={path === supportBundleRoute}>{t('Support Bundle', '支持包')}</Link>
        {/if}
        {#if $model.sessionReady && capturePermission($model.session)}
          <Link href={captureRoute} current={path === captureRoute}>{t('Packet Capture', '抓包')}</Link>
        {/if}
      </nav>
      <p class="sidebar-footer">
        {mobile
          ? t('Incident companion', '事件处理')
          : desktop
            ? t('Full review & configuration', '完整审阅与配置')
            : t('Review & existing Safe Apply', '审阅与处理现有安全应用')}
      </p>
    </aside>
    <div class="workspace">
      <header class="topbar">
        <span class="service-label"
          ><span class="dot" class:offline={!$model.sessionReady}></span>
          {$model.sessionReady
            ? t('Authenticated management', '管理会话已认证')
            : t('Connection / authorization unavailable', '连接或授权不可用')}</span
        >
        <div class="actions">
          {#if $model.sessionReady && canOpenSearch($model.session)}
            <Link href={searchRoute} current={path === searchRoute}>{t('Global search', '全局搜索')}</Link>
          {/if}
          <button
            aria-pressed={expert}
            onclick={() => updatePreferences({ depth: expert ? 'standard' : 'expert' })}>
            {expert ? t('Expert', '专家') : t('Standard', '标准')}</button
          ><button
            aria-label={t('Toggle color theme', '切换配色主题')}
            onclick={() => updatePreferences({ theme: dark ? 'light' : 'dark' })}>
            {dark ? t('Light theme', '浅色主题') : t('Dark theme', '深色主题')}</button
          ><Link href={accountRoute} current={path === accountRoute}>{t('Account & Help', '账号与帮助')}</Link>
          {#if path !== accountRoute}
            <button onclick={() => controller.logout()} disabled={$model.busy}>{t('Sign out', '退出登录')}</button>
          {/if}
        </div>
      </header>
      <div class="change-strip">
        <Link href="/switching/topology">{t('Topology operations', '拓扑操作')}</Link>
        {#if localAnchor}
          <Link href={topologyURL(localAnchor)}>{t('Local topology', '本地拓扑')}</Link>
        {/if}
        <Link
          href={candidate ? `/changes/candidates/${candidate.id}` : '/changes/candidate'}
          >{t('Candidate', '候选配置')} · {candidate
            ? intentCount(locale, candidate.intents.length)
            : t('unavailable', '不可用')}</Link
        >
        {#if candidate}<Status value={candidate.state} text={changeStateLabel(locale, candidate.state)} />{/if}
        {#if transaction}<Link href={`/changes/transactions/${transaction.id}`}
            >{t('Safe Apply', '安全应用')} · {changeStateLabel(locale, transaction.safe_apply)}</Link
          >{/if}
        <span class="muted"
          >{expert
            ? t('Expert · native details', '专家 · 原生详情')
            : t('Standard · task-focused review', '标准 · 按任务审阅')}</span
        >
      </div>
      <main id="main" tabindex="-1">
        {#if $model.message}<div class="notice" role="status">{$model.message}</div>{/if}
        {#if !$model.sessionReady}<div class="notice warning" role="alert">
            {t('Current authorization or connection could not be verified. Configuration actions are disabled.', '无法确认当前连接或授权，配置操作已禁用。')}<button onclick={() => controller.refresh()}
              >{t('Refresh session and state', '刷新会话与状态')}</button
            >
          </div>{/if}
        {#if $model.pending}<section class="notice warning" role="alert">
            <strong>{t('Request outcome needs recovery', '需要恢复原请求结果')}</strong>
            <p>
              {t('The original request is preserved. New commands are blocked until its receipt is recovered.', '已保留原请求。恢复回执后才能提交新命令。')}
            </p>
            <p class="mono">
              {$model.pending.request_id} · {$model.pending.request_domain}
            </p>
            <button
              onclick={() => controller.recover()}
              disabled={$model.busy || !$model.sessionReady}
              >{t('Recover original request', '恢复原请求')}</button
            >
          </section>{/if}
        {#if path === vlanOverviewRoute}
          <VlanOverview model={$model} {locale} {expert} {desktop} />
        {:else if path === switchingRoute || path === bondsRoute}
          <SwitchingRead model={$model} {locale} {expert} />
        {:else if path === searchRoute || path === localTopologyRoute}
          <NavigationEvidence model={$model} {locale} {expert} />
        {:else if path === openFlowControllersRoute}
          <OpenFlowControllers model={$model} {expert} {locale} {tick} />
        {:else if isOpenFlowRoute(path)}
          {#await import('./OpenFlow.svelte')}
            <p class="notice" role="status">{label(locale, 'Loading OpenFlow viewer…', '正在加载 OpenFlow 查看器…')}</p>
          {:then { default: OpenFlow }}
            {#key path + $model.query}<OpenFlow model={$model} {expert} {locale} />{/key}
          {:catch}
            <p class="notice warning" role="alert">{label(locale, 'The OpenFlow viewer could not load. Reload the page to try again.', '无法加载 OpenFlow 查看器。请重新加载页面。')}</p>
          {/await}
        {:else if path === '/switching/topology'}
          <TopologyEditor model={$model} {desktop} {expert} {locale}/>
        {:else if path === '/ports'}
          <header class="page-heading">
            <div>
              <p class="eyebrow">{t('Switching / Ports', '交换配置 / 端口')}</p>
              <h1>{t('Ports', '端口')}</h1>
              <p>{t('Inspect links, ownership and VLAN intent before preparing a change.', '准备变更前，请核对链路、管理权和 VLAN 配置。')}</p>
            </div>
            <button
              onclick={() => {
                search = '';
                controller.page();
              }}>{t('Refresh inventory', '刷新清单')}</button
            >
          </header>
          {#key $model.session?.principal_id}
            <PortLabelFilter model={$model} {locale} />
            <PortProfileFilter model={$model} {locale} />
          {/key}
          <LoadNotice load={$model.ports} {locale} />
          <PortFavorites model={$model} {tick} {locale} filter={search}>
            {#snippet children(favoriteAction)}
          {#if $model.ports.value}
            {@const page = $model.ports.value}
            {@const count = observationNumber(page.items.length, locale)}
            <div class="summary">
              <strong>{t(`${count} ${page.items.length === 1 ? 'port' : 'ports'} on this page`, `本页 ${count} 个端口`)}</strong>
              <Status value={page.source.freshness} text={observationStatus('observation', page.source.freshness, locale)} />
              <Status value={page.availability} text={observationStatus('observation', page.availability, locale)} />
              <span>{t('Observed', '观测时间')}
                {#if page.source.observed_at}
                  <time datetime={page.source.observed_at}>{formatTime(locale, page.source.observed_at) ?? page.source.observed_at}</time>
                {:else}{t('Unknown', '未知')}{/if}
              </span>
            </div>
            {#if page.source.freshness !== 'fresh'}<p class="notice warning">
                {t('Stale observation. No configuration action can rely on this snapshot.', '观测已过期，请刷新后再准备配置变更。')}
              </p>{/if}
            <label class="search"
              >{t('Find on this page', '在本页查找')}<input
                type="search"
                bind:value={search}
                placeholder={t('Port name or management ID', '端口名称或管理 ID')}
              /></label
            >
            <!-- svelte-ignore a11y_no_noninteractive_tabindex (Scrollable inventory must be keyboard accessible.) -->
            <div
              class="table-scroll"
              tabindex="0"
              role="region"
              aria-label={t('Ports inventory', '端口清单')}
            >
              <table>
                <thead
                  ><tr
                    ><th scope="col">{t('Port', '端口')}</th><th scope="col">{t('Bridge / Interfaces', '网桥 / 接口')}</th><th scope="col">{t('OVS link', 'OVS 链路')}</th><th scope="col"
                      >{t('Native VLAN', '原生 VLAN')}</th
                    ><th scope="col">{t('VLAN authority', 'VLAN 管理权')}</th>{#if expert}<th scope="col">{t('Identity / source', '标识 / 来源')}</th
                      >{/if}</tr
                  ></thead
                ><tbody>
                  {#each page.items.filter((p) => `${p.name} ${p.management_id}`
                      .toLowerCase()
                      .includes(search.toLowerCase())) as p (p.management_id)}
                    {@const favorite = favoriteAction(p)}
                    <tr
                      ><th scope="row"
                        ><Link href={`/ports/${p.management_id}`}>{p.name}</Link><small
                          >{p.kind === 'bond'
                            ? t(`Bond · ${p.interface_refs.length} member Interfaces`, `Bond · ${observationNumber(p.interface_refs.length, locale)} 个成员接口`)
                            : t('Port', '端口')}</small
                        >{#if favorite}
                          <button type="button" aria-pressed={favorite.saved} onclick={favorite.change}
                            aria-label={favorite.saved ? t('Remove ' + p.name + ' from favorites', '从收藏移除 ' + p.name) : t('Favorite ' + p.name, '收藏 ' + p.name)}>
                            {favorite.saved ? t('Favorited', '已收藏') : t('Favorite', '收藏')}
                          </button>
                        {/if}</th
                      ><td
                        ><Link href={`/bridges/${p.bridge_ref.id}`}
                          >{relationship(p.bridge_ref)}</Link
                        ><small
                          >{t(`${p.interface_refs.length} Interface${p.interface_refs.length === 1 ? '' : 's'}`,
                            `${observationNumber(p.interface_refs.length, locale)} 个接口`)}</small
                        ></td
                      ><td
                        ><Status value={p.ovs_link_state.value} /><small
                          >{t('Linux carrier:', 'Linux 载波：')} {p.linux_carrier.value ?? t('Unknown', '未知')}</small
                        ></td
                      ><td>{vlanText(p.vlan.native, locale)}</td><td
                        >{text(p.vlan_ownership ?? 'unknown')}</td
                      >{#if expert}<td class="mono"
                          >{p.management_id}<small
                            >{p.vlan.source.provider_id} · {p.vlan.availability}</small
                          ></td
                        >{/if}</tr
                    >
                  {:else}<tr
                      ><td colspan={expert ? 6 : 5}
                        >{t('No Ports match this page. Empty is distinct from an unavailable provider.', '当前页没有符合条件的端口。')}</td
                      ></tr
                    >{/each}
                </tbody>
              </table>
            </div>
            <div class="actions">
              <button onclick={() => controller.page()}>{t('First page', '第一页')}</button><button
                disabled={!page.next_cursor}
                onclick={() => controller.page(page.next_cursor!)}>{t('Next page', '下一页')}</button
              ><span
                >{page.truncated
                  ? t('More objects exist. Pages are bound to a server snapshot.', '此服务端快照还有更多端口。')
                  : t('End of this snapshot.', '已到此快照的末尾。')}</span
              >
            </div>
          {/if}
            {/snippet}
          </PortFavorites>
        {:else if path.startsWith('/ports/')}
          {#if !port}
            <header class="page-heading">
              <h1>{t('Port details', '端口详情')}</h1>
              <Link href="/ports">{t('Back to Ports', '返回端口清单')}</Link>
            </header>
          {/if}
          <LoadNotice load={$model.port} {locale} />
          {#if port}
            {#if path.endsWith('/vlan')}{#key port.management_id}<VlanEditor
                  {port}
                  model={$model}
                  {desktop}
                  {locale}
                />{/key}
            {:else}
              <div class="breadcrumbs">
                <Link href="/ports">{t('Ports', '端口')}</Link><span>› {port.name}</span>
              </div>
              <header class="page-heading">
                <div>
                  <p class="eyebrow">{t('Switching / Port detail', '交换配置 / 端口详情')}</p>
                  <h1>{port.name}</h1>
                  <p>
                    {port.kind === 'bond'
                      ? t('A Bond is a Port with member Interfaces.', '此 Bond 端口包含多个成员接口。')
                      : t('Native Port identity and current observations.', '端口原生标识和当前观测。')}
                  </p>
                </div>
                <Status value={port.vlan.source.freshness} text={observationStatus('observation', port.vlan.source.freshness, locale)} />
              </header>
              {#key JSON.stringify([$model.session?.principal_id, port.management_id, port.instance_generation])}
                <UserPortLabel model={$model} {desktop} {locale} />
              {/key}
              <PortProfileDraft model={$model} {desktop} {expert} {locale} />
              <p class="actions">
                <Link href={`/visibility/statistics?port_id=${encodeURIComponent(port.management_id)}`}>{t('Review member Interface statistics', '查看成员接口统计')}</Link>
                <Link href={`/visibility/fdb?port=${encodeURIComponent(port.management_id)}`}>{t('Review Port FDB', '查看端口转发表')}</Link>
                <Link href={`/visibility/endpoints?port=${encodeURIComponent(port.management_id)}`}>{t('Review Port endpoints', '查看端口上的端点')}</Link>
              </p>
              <section class="panel">
                <h2>{t('Bridge → Port → Interface', '网桥 → 端口 → 接口')}</h2>
                <div class="topology">
                  <Link href={`/bridges/${port.bridge_ref.id}`}
                    >{t('Bridge', '网桥')} · {relationship(port.bridge_ref)}</Link
                  ><span>→</span><strong>{t('Port', '端口')} · {port.name}</strong><span>→</span>
                  <div>
                    {#each port.interface_refs as ref}<p>
                        <Link href={`/interfaces/${ref.id}`}
                          >{t('Interface', '接口')} · {relationship(ref)}</Link
                        >
                      </p>{/each}
                  </div>
                </div>
                <p><Link href={`/switching/spanning-tree/${port.bridge_ref.id}`}>{t('Review Bridge STP / RSTP', '查看网桥 STP / RSTP')}</Link></p>
                {#if port.qos_binding?.qos_ref}
                  <p><Link href={`/switching/qos/${port.qos_binding.qos_ref.id}`}>{t('Review bound QoS', '查看绑定的 QoS')}</Link></p>
                {/if}
              </section>
              <div class="columns">
                <section class="panel">
                  <h2>VLAN</h2>
                  <p>{vlanText(port.vlan.native, locale)}</p>
                  <dl>
                    <dt>{t('Availability', '可用性')}</dt>
                    <dd>{locale === 'en-US' ? port.vlan.availability : observationStatus('observation', port.vlan.availability, locale)}</dd>
                    <dt>{t('VLAN ownership', 'VLAN 管理权')}</dt>
                    <dd>{text(port.vlan_ownership ?? t('unknown', '未知'))}</dd>
                    <dt>{t('Source', '来源')}</dt>
                    <dd>
                      {port.vlan.source.provider_id} ·
                      {#if port.vlan.source.observed_at}
                        <time datetime={port.vlan.source.observed_at}>{formatTime(locale, port.vlan.source.observed_at) ?? port.vlan.source.observed_at}</time>
                      {:else}{t('Unknown', '未知')}{/if}
                    </dd>
                  </dl>
                  {#if editReason(port, $model.session, desktop, locale)}<p class="notice">
                      {editReason(port, $model.session, desktop, locale)}
                    </p>{:else if $model.sessionReady && !$model.pending}<Link
                      href={`/ports/${port.management_id}/vlan`}>{t('Edit VLAN intent →', '编辑 VLAN 变更意图 →')}</Link
                    >{/if}
                </section>
                <section class="panel">
                  <h2>{t('Link observations', '链路观测')}</h2>
                  <dl>
                    <dt>{t('OVS link state', 'OVS 链路状态')}</dt>
                    <dd><Status value={port.ovs_link_state.value} /></dd>
                    <dt>{t('Linux carrier', 'Linux 载波')}</dt>
                    <dd><Status value={port.linux_carrier.value} /></dd>
                    <dt>{t('Port kind', '端口类型')}</dt>
                    <dd>{port.kind}</dd>
                  </dl>
                  <p class="muted">
                    {t('OVS link state and Linux carrier are independent provider observations.', 'OVS 链路状态和 Linux 载波来自各自的观测。')}
                  </p>
                </section>
              </div>
              {#if expert}<details open>
                  <summary>{t('Native identity & field permissions', '原生标识与字段权限')}</summary>
                  <dl>
                    <dt>{t('Management ID', '管理 ID')}</dt>
                    <dd class="mono">{port.management_id}</dd>
                    <dt>OVS UUID</dt>
                    <dd class="mono">{port.ovs_uuid}</dd>
                    <dt>{t('Generation', '代次')}</dt>
                    <dd class="mono">{port.instance_generation}</dd>
                  </dl>
                  <pre>{JSON.stringify(port.fields, null, 2)}</pre>
                </details>{/if}
            {/if}
          {/if}
        {:else if path === '/switching/spanning-tree' || path.startsWith('/switching/spanning-tree/')}
          <SpanningTree model={$model} {expert} {desktop} {locale} />
        {:else if path === '/switching/mirrors' || path.startsWith('/switching/mirrors/')}
          <Mirrors model={$model} {expert} {desktop} {locale} />
        {:else if path === '/switching/qos' || path.startsWith('/switching/qos/')}
          <QoS model={$model} {expert} {desktop} {locale} />
        {:else if accelerationView}
          <Acceleration kind={accelerationView} load={$model.acceleration} {expert} {locale} />
        {:else if path === '/visibility/telemetry' || path.startsWith('/visibility/telemetry/')}
          <Telemetry model={$model} {expert} {desktop} {locale} />
        {:else if path === '/visibility/statistics' || path.startsWith('/visibility/statistics/')}
          <Statistics model={$model} {expert} {locale} />
        {:else if path === '/visibility/neighbors' || path.startsWith('/visibility/neighbors/')}
          <Neighbors model={$model} {expert} {locale} />
        {:else if path === '/visibility/lldp' || path.startsWith('/visibility/lldp/')}
          <Lldp model={$model} {expert} {locale} />
        {:else if path === '/visibility/endpoints' || path.startsWith('/visibility/endpoints/')}
          <Endpoints model={$model} {expert} {locale} />
        {:else if path === '/visibility/fdb' || path.startsWith('/visibility/fdb/')}
          <Fdb model={$model} {expert} {locale} />
        {:else if path === '/switching/tunnels' || path.startsWith('/switching/tunnels/')}
          <Tunnels model={$model} {expert} {desktop} {locale} />
        {:else if path === '/switching/multicast' || path.startsWith('/switching/multicast/')}
 <Multicast model={$model} {expert} {desktop} {locale} />
 {:else if path === '/switching/isolation' || path.startsWith('/switching/isolation/')}
          <Isolation model={$model} {expert} {desktop} {locale} />
        {:else if path === '/interfaces'}
          <Interfaces model={$model} {expert} {locale} />
        {:else if path.startsWith('/interfaces/')}
          {#if path.endsWith('/mtu') && $model.interface.value}
            {#key path}<MTUEditor item={$model.interface.value} model={$model} {desktop} {locale} />{/key}
          {:else if path.endsWith('/policing') && $model.interface.value}
            {#key path}<PolicingEditor item={$model.interface.value} model={$model} {desktop} {locale} />{/key}
          {:else}<InterfaceDetail model={$model} {expert} {desktop} {locale} />{/if}
        {:else if path === workspaceDriftRoute}
          <WorkspaceDrift model={$model} {expert} {tick} {locale} {desktop} />
        {:else if checkpointLocation(path)}
          <Checkpoints model={$model} {expert} {desktop} {locale} />
        {:else if path.startsWith('/changes/') && path !== '/changes/transactions'}
          {#key path}<Changes model={$model} {expert} {desktop} {mobile} {tick} {locale} />{/key}
        {:else if isManagementHealthRoute(path)}
          <Health model={$model} {expert} {desktop} {locale} />
        {:else if path === diagnosticsRoute}
          {#key $model.query}<Diagnostics model={$model} {expert} {mobile} {locale} />{/key}
        {:else if path === supportBundleRoute}
          {#key $model.query}<SupportBundles model={$model} {expert} {locale} />{/key}
        {:else if path === captureRoute}
          {#key $model.query}<PacketCapture model={$model} {desktop} {expert} {locale} />{/key}
        {:else if path === capabilitiesRoute || path.startsWith(capabilitiesRoute + '/')}
          <Capabilities model={$model} {expert} {locale} />
        {:else if path === jobsRoute}
          <Jobs model={$model} {locale} {tick} />
        {:else if path.startsWith('/operations/events') || path.startsWith('/operations/audit')}
          <Evidence model={$model} {expert} {desktop} {locale} {tick} />
        {:else if path === '/bridges' || path.startsWith('/bridges/')}
          <BridgeInventory model={$model} {expert} {locale} />
        {:else if path.startsWith('/operations/') || path === '/changes/transactions'}
          <header class="page-heading">
            <div>
              <p class="eyebrow">{jobDetail
                ? t('Shared resources / authoritative evidence', '共享资源 / 权威证据')
                : 'Shared resources / authoritative evidence'}</p>
              <h1>
                {path.split('/')[2] === 'transactions'
                  ? 'Transactions'
                  : jobDetail ? t('Jobs', '作业详情') : path.startsWith('/operations/')
                    ? (
                        { jobs: 'Jobs', events: 'Events', audit: 'Audit' } as Record<
                          string,
                          string
                        >
                      )[path.split('/')[2]]
                    : 'Interface'}
              </h1>
            </div>
            <button onclick={() => controller.refresh()}>{jobDetail ? t('Refresh resource', '刷新资源') : 'Refresh resource'}</button>
          </header>
          <LoadNotice load={$model.resource} locale={jobDetail ? locale : 'en-US'} />
          {#if $model.resource.value}
            {@const resource = $model.resource.value}
            {#if Array.isArray(resource.items)}
              <!-- svelte-ignore a11y_no_noninteractive_tabindex (Scrollable evidence must be keyboard accessible.) -->
              <div
                class="table-scroll"
                tabindex="0"
                role="region"
                aria-label={t('Shared resource records', '共享资源记录')}
              >
                <table>
                  <thead
                    ><tr><th>{t('Resource', '资源')}</th><th>{t('State / code', '状态 / 代码')}</th><th>{t('Evidence', '证据')}</th></tr
                    ></thead
                  ><tbody
                    >{#each records as record}<tr
                        ><th scope="row"
                          >{#if itemPath(record)}<Link href={itemPath(record)!}
                              >{text(record.name ?? record.operation ?? record.kind ?? record.id)}</Link
                            >{:else}{text(record.id)}{/if}</th
                        ><td
                          ><Status
                            value={String(
                              record.safe_apply ??
                                record.state ??
                                record.code ??
                                'Unknown',
                            )}
                          /></td
                        ><td
                          >{text(record.summary ?? record.occurred_at ?? record.correlation_id)}</td></tr
                      >{:else}<tr><td colspan="3">{t('No authorized records in this result.', '此结果没有当前权限可读的记录。')}</td></tr>{/each}</tbody
                  >
                </table>
              </div>
              {#if resource.truncated || resource.next_cursor}<p class="notice warning">
                  {t('Results are truncated. Use the public API for additional records.', '结果已截断。可通过公共 API 获取更多记录。')}
                </p>{/if}
            {:else}
              <section class="panel">
                <h2>
                  {text(
                    resource.name ??
                      resource.operation ??
                      resource.code ??
                      resource.resource_kind,
                  )}
                </h2>
                <dl>
                  {#each Object.entries(resource).filter(([key, value]) => (expert || !['fields', 'config_revision', 'instance_generation', 'source'].includes(key)) && (typeof value !== 'object' || value === null)) as [key, value]}
                    {@const jobTime = jobDetail && (key === 'created_at' || key === 'updated_at') && typeof value === 'string'
                      ? formatTime(locale, value) : null}
                    <dt>{resourceFieldName(key)}</dt>
                    <dd class:mono={key.endsWith('id')}>
                      {#if jobTime && typeof value === 'string'}
                        <time datetime={value}>{jobTime}</time>
                      {:else}
                        {text(value)}
                      {/if}
                    </dd>
                  {/each}
                </dl>
                {#each ['resource_ref', 'job_ref', 'port_ref'] as key}{#if resource[key] && refPath(resource[key] as ResourceRef)}<p
                    >
                      <Link href={refPath(resource[key] as ResourceRef)!}
                        >{jobDetail ? t(`Open ${key.replaceAll('_', ' ')}`, `打开${resourceFieldName(key)}`) : `Open ${key.replaceAll('_', ' ')}`}</Link
                      >
                    </p>{/if}{/each}
                {#each ['port_refs', 'interface_refs', 'object_refs'] as key}{#if Array.isArray(resource[key])}{#each resource[key] as ref}{#if refPath(ref)}<p
                        >
                          <Link href={refPath(ref)!}>{relationship(ref)}</Link>
                        </p>{/if}{/each}{/if}{/each}
                {#if typeof resource.transaction_id === 'string'}<p>
                    <Link href={`/changes/transactions/${resource.transaction_id}`}
                      >{jobDetail ? t('Transaction', '事务') : 'Transaction'}</Link
                    >
                  </p>{/if}
                {#if path.startsWith('/operations/jobs/') && resource.operation === supportBundleOperation &&
                    resource.owner_id === $model.session?.principal_id && $model.sessionReady &&
                    has($model.session, 'support_bundle.create') && typeof resource.id === 'string'}
                  {@const bundle = supportBundleResultRoute(resource.id)}
                  {#if bundle}<p><Link href={bundle}>{t('Review Support Bundle', '审阅支持包')}</Link></p>{/if}
                {/if}
                {#if expert}<details>
                    <summary>{jobDetail ? t('Authorized native resource', '已授权的原生资源') : 'Authorized native resource'}</summary>
                    <pre>{JSON.stringify(resource, null, 2)}</pre>
                  </details>{/if}
              </section>
              {#if jobDetail && (resource.operation === 'preflightOVSLifecycle' || resource.operation === 'recheckOVSLifecyclePreflight') &&
                resource.lifecycle_preflight &&
                resource.owner_id === $model.session?.principal_id && $model.sessionReady &&
                canReadOVSLifecycle($model.session) && has($model.session, 'ovs.lifecycle.manage')}
                {@const assessment = resource.lifecycle_preflight as OVSLifecyclePreflightEvidence}
                {@const state = Object.hasOwn(lifecyclePreflightLabels, assessment.state) ? lifecyclePreflightLabels[assessment.state] : undefined}
                {@const reason = lifecycleReason(assessment.reason, locale)}
                <section class="panel" aria-labelledby="saved-lifecycle-preflight">
                  <h2 id="saved-lifecycle-preflight">{t('Recorded OVS preflight', '已记录的 OVS 预检')}</h2>
                  <dl>
                    <dt>{t('Assessment', '评估结果')}</dt>
                    <dd><Status value={assessment.state} text={state ? t(...state) : t('Unknown', '未知')} /></dd>
                    {#if assessment.observed_at}
                      <dt>{t('Observed at', '观测时间')}</dt>
                      <dd><time datetime={assessment.observed_at}>{formatTime(locale, assessment.observed_at) ?? assessment.observed_at}</time></dd>
                    {/if}
                  </dl>
                  {#if reason}<p>{reason}</p>{/if}
                  {#if assessment.reviewed_package_plan}
                    <h3>{t('Reviewed package resolver plan', '已审阅的软件包解析计划')}</h3>
                    <p>{lifecyclePackagePlanReason(assessment.reviewed_package_plan.reason, locale)}</p>
                  {/if}
                  {#if assessment.comparison}
                    <h3>{t('Comparison with the original preflight', '与原预检比较')}</h3>
                    <p role="status">{lifecycleComparisonReason(assessment.comparison.reason, locale)}</p>
                    {#if ovsLifecycleRecheckPath(assessment.comparison.original_job_id)}
                      <p><Link href={`/operations/jobs/${assessment.comparison.original_job_id}`}>{t('Open original preflight', '打开原预检')}</Link></p>
                    {/if}
                  {/if}
                  <p><Link href={ovsLifecycleRoute}>{t('Review current lifecycle evidence', '审阅当前生命周期证据')}</Link></p>
                  {#if desktop && canRecordOVSLifecycle($model.session) && resource.operation === 'preflightOVSLifecycle' &&
                    resource.request_epoch === $model.session?.request_epochs.management && typeof resource.id === 'string'}
                    {@const originalJobID = resource.id}
                    <OVSLifecyclePreflightAction {locale} recheck busy={$model.busy || !!$model.pending} elevated={lifecycleElevationActive($model.session, performance.timeOrigin + tick)}
                      verify={(password) => controller.elevate(password)}
                      run={() => controller.recordLifecyclePreflight(desktop, originalJobID)} />
                  {/if}
                </section>
              {/if}
              {#if $model.sessionReady && path.startsWith('/operations/jobs/') && canObserveDiagnostics($model.session) && isLinkLACPJob(resource, $model.session)}
                <LinkLACPResult state={resource.state} load={$model.linkLACPResult} {expert} {locale} />
              {/if}
              {#if $model.sessionReady && path.startsWith('/operations/jobs/') && canSampleInterfaceCounters($model.session) && interfaceCounterJobPortID(resource, $model.session)}
                {@const jobID = String(resource.id)}
                <InterfaceCounterResult state={resource.state} load={$model.interfaceCounterResult} {expert} {locale}
                  cancel={desktop && canCancelInterfaceCounter(resource, $model.session)
                    ? () => controller.cancelInterfaceCounter(jobID, () => desktop) : undefined}
                  cancellationDisabled={$model.busy || !!$model.pending} />
              {/if}
              {#if $model.sessionReady && path.startsWith('/operations/jobs/') && capturePermission($model.session) &&
                  isCaptureJob(resource, $model.session) && typeof resource.id === 'string'}
                <CaptureResult id={resource.id} model={$model} {expert} {locale} job={resource} />
              {/if}
            {/if}
          {/if}
        {:else if path === '/'}
          <Dashboard model={$model} {locale} />
        {:else if path === ovsLifecycleRoute}
          {#await import('./OVSLifecycle.svelte')}
            <p class="notice" role="status">{t('Loading OVS Lifecycle…', '正在加载 OVS 生命周期…')}</p>
          {:then { default: OVSLifecycle }}
            <OVSLifecycle load={$model.ovsLifecycle} {expert} {locale} refresh={() => controller.refresh()} />
            {#if desktop && $model.sessionReady && canRecordOVSLifecycle($model.session) && $model.ovsLifecycle.status === 'ready' &&
              canSampleLifecyclePreflight($model.ovsLifecycle.value)}
              <section class="panel" aria-labelledby="record-ovs-preflight">
                <h2 id="record-ovs-preflight">{t('Record reviewed inputs', '记录已审阅输入')}</h2>
                <OVSLifecyclePreflightAction {locale} busy={$model.busy || !!$model.pending} elevated={lifecycleElevationActive($model.session, performance.timeOrigin + tick)}
                  verify={(password) => controller.elevate(password)}
                  run={() => controller.recordLifecyclePreflight(desktop)} />
              </section>
            {/if}
          {:catch}
            <p class="notice warning" role="alert">{t('The OVS Lifecycle page could not load.', '无法加载 OVS 生命周期页面。')}</p>
          {/await}
        {:else if path === backupRestoreRoute}
          <BackupRestore model={$model} {locale} {tick} />
        {:else if path === vlanTransferRoute}
          {#await import('./VlanTransfer.svelte')}
            <p class="notice" role="status">{t('Loading configuration transfer…', '正在载入配置导入导出…')}</p>
          {:then { default: VlanTransfer }}
            <VlanTransfer model={$model} {desktop} {expert} {locale} />
          {:catch}
            <p class="notice warning" role="alert">{t('The transfer page could not load. Reload the page to try again.', '配置导入导出页面未能载入。请刷新页面后重试。')}</p>
          {/await}
        {:else if path === settingsRoute}
          <SystemSettings value={preferences} update={updatePreferences} saved={preferencesSaved} />
        {:else if path === aboutRoute}
          <About {locale} {expert} contract={$model.aboutContract} runtime={$model.aboutRuntime} build={$model.aboutBuild}
            showHealth={$model.sessionReady && has($model.session, 'state.read')}
            showDiagnostics={$model.sessionReady && (canObserveDiagnostics($model.session) || canSampleInterfaceCounters($model.session))} />
        {:else if path === managementNetworkRoute}
          <ManagementNetwork load={$model.managementNetwork} sessionReady={$model.sessionReady}
            permitted={canObserveManagementNetwork($model.session)} invalidLink={!!$model.query} {locale} {expert} {tick} />
        {:else if path === aaaRoute}
          <LocalAAA load={$model.aaa} sessionReady={$model.sessionReady}
            permitted={has($model.session, aaaCapability)} {locale} {expert} />
        {:else if access}
          <AccessDirectory model={$model} {locale} {expert} />
        {:else if path === accountRoute}
          <AccountSession session={$model.session} ready={$model.sessionReady} {expert} {locale}
            busy={$model.busy} signOut={() => controller.logout()} />
        {:else if path === '/visibility'}
          <header class="page-heading">
            <div>
              <p class="eyebrow">{t('Visibility', '观测')}</p>
              <h1>{t('Visibility', '观测')}</h1>
            </div>
          </header>
          <section class="panel">
            <h2>{t('Telemetry', '遥测')}</h2>
            <p>{t('Review sFlow, NetFlow and IPFIX exporter settings on each Bridge.', '查看各网桥的 sFlow、NetFlow 和 IPFIX 导出配置。')}</p>
            <Link href="/visibility/telemetry">{t('Open Telemetry', '打开遥测')}</Link>
          </section>
          <section class="panel">
            <h2>{t('Statistics', '统计')}</h2>
            <p>{t('Review Interface traffic counters and recent observations.', '查看接口流量计数及近期观测。')}</p>
            <Link href="/visibility/statistics">{t('Open Statistics', '打开统计')}</Link>
          </section>
          <section class="panel">
            <h2>{t('Neighbors', '邻居')}</h2>
            <p>{t('Review Linux ARP and NDP entries on managed Interfaces.', '查看受管接口中的 Linux ARP 和 NDP 条目。')}</p>
            <Link href="/visibility/neighbors">{t('Open Neighbors', '打开邻居')}</Link>
          </section>
          <section class="panel">
            <h2>LLDP</h2>
            <p>{t('Review advertisements received on opted-in managed Interfaces.', '查看已启用 LLDP 观测的受管接口收到的通告。')}</p>
            <Link href="/visibility/lldp">{t('Open LLDP', '打开 LLDP')}</Link>
          </section>
          <section class="panel">
            <h2>{t('Endpoints', '端点')}</h2>
            <p>{t('Review observations from FDB, ARP/NDP and LLDP by managed scope.', '按受管范围查看来自 FDB、ARP/NDP 和 LLDP 的观测。')}</p>
            <Link href="/visibility/endpoints">{t('Open Endpoints', '打开端点')}</Link>
          </section>
          <section class="panel">
            <h2>FDB</h2>
            <p>{t('Review native forwarding entries on managed Bridges.', '查看受管网桥的原生转发表条目。')}</p>
            <Link href="/visibility/fdb">{t('Open FDB', '打开 FDB')}</Link>
          </section>
          <Link href="/operations/events">{t('Inspect current Events →', '查看当前事件 →')}</Link>
        {:else}<h1>{t('Page unavailable', '页面不可用')}</h1>
          <Link href="/ports">{t('Return to Ports', '返回端口清单')}</Link>{/if}
      </main>
      <footer>
        OVS WebUI · {has($model.session, 'configuration.apply')
          ? t('Changes require Candidate, Validation and server admission', '变更需要经过候选配置、校验及服务端准入')
          : t('Current permissions do not allow applying configuration', '当前没有应用配置的权限')}
      </footer>
    </div>
  </div>
{/if}

<style>
  .login-field { margin-block: 1rem; }
  .login-field label { margin-block: 0; }
</style>
