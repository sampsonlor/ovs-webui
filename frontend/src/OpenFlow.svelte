<script lang="ts">
  import { onDestroy, untrack } from 'svelte';
  import type { OpenFlowReadPage, OpenFlowReadRow } from '../../clients/typescript/public-v1.generated';
  import { saveVerifiedArtifact } from './artifact-download';
  import { diagnosticTargets } from './diagnostics';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import { controller, errorText, navigate, refPath, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import {
    canReadOpenFlow, canReadOpenFlowRawFields, matchesOpenFlowExport, matchesOpenFlowObservation, openFlowInventoryRoute,
    openFlowLocation, openFlowMaxRows, openFlowObservationPath, openFlowPageSize, openFlowReason,
    isOpenFlowRoute, openFlowFlowsRoute, openFlowGroupsRoute, openFlowRoute,
    openFlowSnapshotAvailable, openFlowSnapshotPath, openFlowSnapshotRoute, type OpenFlowRoute,
  } from './openflow';
  import { openFlowControllersRoute } from './openflow-controllers';

  let { model, expert, locale }: { model: Model; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let filter = $state(untrack(() => {
    const location = openFlowLocation(model.query);
    return location.kind === 'inventory' ? location.filter : '';
  }));
  let bridge = $state('');
  let table = $state(0);
  let cookie = $state('');
  let limit = $state(50);
  let groups = $state(false);
  let rawFields = $state(false);
  let observing = $state(false);
  let exporting = $state(false);
  let expired = $state(false);
  let failure = $state('');
  let mounted = true;
  onDestroy(() => (mounted = false));

  const allowed = $derived(model.sessionReady && canReadOpenFlow(model.session));
  const rawAllowed = $derived(model.sessionReady && canReadOpenFlowRawFields(model.session));
  const view = $derived(isOpenFlowRoute(model.path) ? model.path : openFlowRoute);
  const groupsOnly = $derived(view === openFlowGroupsRoute);
  const location = $derived(openFlowLocation(model.query));
  const bridges = $derived(location.kind === 'inventory' && model.resource.status === 'ready' ? diagnosticTargets(model.resource.value, 'bridge') : null);
  const selectedBridge = $derived(bridges?.some(({ ref }) => ref.id === bridge) ?? false);
  const nextBridges = $derived(typeof model.resource.value?.next_cursor === 'string' ? model.resource.value.next_cursor : '');
  const page = $derived(location.kind === 'snapshot' && model.openFlowSnapshot.status === 'ready' ? model.openFlowSnapshot.value : null);
  const rawSnapshot = $derived(page?.evidence.query.raw_fields === true);
  const expiry = $derived(page ? Date.parse(page.snapshot.expires_at) : 0);

  $effect(() => {
    const timeLeft = expiry - Date.now();
    expired = !Number.isFinite(timeLeft) || timeLeft <= 0;
    if (!expired) {
      const timer = setTimeout(() => (expired = true), Math.min(timeLeft, 2_147_483_647));
      return () => clearTimeout(timer);
    }
  });

  $effect(() => { if (!rawAllowed) rawFields = false; });

  function requestContext(raw: boolean): () => boolean {
    const start = controller.state;
    const session = start.session;
    const permission = raw ? canReadOpenFlowRawFields : canReadOpenFlow;
    return () => {
      const current = controller.state;
      return mounted && current.sessionReady && current.path === start.path && current.query === start.query &&
        current.session?.principal_id === session?.principal_id && current.session?.csrf_token === session?.csrf_token &&
        current.session?.request_epochs.management === session?.request_epochs.management && permission(current.session);
    };
  }

  function filterBridges(event: SubmitEvent) {
    event.preventDefault();
    navigate(openFlowInventoryRoute(filter.trim(), '', view));
  }

  function viewURL(next: OpenFlowRoute) {
    if (location.kind === 'snapshot')
      return openFlowSnapshotRoute(location.id, next === openFlowGroupsRoute ? 0 : location.offset, next);
    return location.kind === 'inventory'
      ? openFlowInventoryRoute(location.filter, location.cursor, next) : next;
  }

  async function observe(event: SubmitEvent) {
    event.preventDefault();
    if (!allowed || (rawFields && !rawAllowed) || observing || location.kind !== 'inventory' || !selectedBridge) return;
    const scope = {
      bridge, table, cookie: groupsOnly ? '' : cookie.trim(), limit,
      groups: groupsOnly || view === openFlowRoute && groups,
      rawFields: !groupsOnly && rawFields,
    };
    const path = openFlowObservationPath(scope);
    if (!path) {
      failure = 'INVALID_OPENFLOW_FORM';
      return;
    }
    const active = requestContext(scope.rawFields);
    observing = true;
    failure = '';
    try {
      const observed = await controller.api.read<OpenFlowReadPage>(path);
      if (!active()) return;
      if (!matchesOpenFlowObservation(observed, scope)) throw new Error('OPENFLOW_VIEW_MISMATCH');
      if (!openFlowSnapshotAvailable(observed)) throw new Error('OPENFLOW_SNAPSHOT_UNAVAILABLE');
      navigate(openFlowSnapshotRoute(observed.snapshot.id, 0, view));
    } catch (error) {
      if (active()) failure = errorText(error);
    } finally {
      observing = false;
    }
  }

  async function exportSnapshot() {
    const original = page;
    if (!allowed || !original || (rawSnapshot && !rawAllowed) || exporting || !openFlowSnapshotAvailable(original)) return;
    const active = requestContext(rawSnapshot);
    const id = original.snapshot.id;
    exporting = true;
    failure = '';
    try {
      const exported = await controller.api.read<OpenFlowReadPage>(openFlowSnapshotPath(id, 'export'));
      if (!active()) return;
      const latest = controller.state.openFlowSnapshot.value;
      if (!latest || latest.snapshot.id !== id || latest.snapshot.instance_generation !== original.snapshot.instance_generation)
        throw new Error('OPENFLOW_SNAPSHOT_UNAVAILABLE');
      if (!matchesOpenFlowExport(exported, original) || (latest !== original && !matchesOpenFlowExport(exported, latest)))
        throw new Error('OPENFLOW_VIEW_MISMATCH');
      if (!openFlowSnapshotAvailable(exported)) throw new Error('OPENFLOW_SNAPSHOT_UNAVAILABLE');
      const bytes = new TextEncoder().encode(JSON.stringify(exported, null, 2) + '\n');
      saveVerifiedArtifact(bytes, `ovs-webui-openflow-${id}.json`, 'application/json');
    } catch (error) {
      if (active()) failure = errorText(error);
    } finally {
      exporting = false;
    }
  }

  const observationStates = new Map([
    ['metadata-only', '仅元数据'], ['bounded-raw-fields', '有限的原始字段'],
    ['observed', '已观测'], ['unknown', '未知'], ['unavailable', '不可用'],
    ['unsupported', '不支持'], ['not-requested', '未请求'], ['partial', '部分可用'],
  ]);
  function observationState(code: string) {
    return t(code, observationStates.get(code) ?? '未知');
  }

  function duration(row: OpenFlowReadRow): string {
    return `${row.duration_seconds}.${String(row.duration_nanoseconds).padStart(9, '0')}`;
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t("Switching", "交换")}</p>
    <h1>{groupsOnly ? t('Groups & Meters', '组与计量器') : view === openFlowFlowsRoute ? t('Flows', '流表项') : t('OpenFlow Viewer', 'OpenFlow 查看器')}</h1>
    <p>{t('Inspect bounded, read-only OpenFlow 1.3 snapshots for a Bridge.', '查看网桥的有界只读 OpenFlow 1.3 快照。')}</p>
  </div>
  {#if allowed && location.kind !== 'inventory'}<Link href={view}>{t('New observation', '新建观测')}</Link>{/if}
</header>

{#if allowed}
  <nav class="actions" aria-label={t('OpenFlow views', 'OpenFlow 页面')}>
    <Link href={viewURL(openFlowRoute)} current={view === openFlowRoute}>{t('OpenFlow overview', 'OpenFlow 概览')}</Link>
    <Link href={viewURL(openFlowFlowsRoute)} current={view === openFlowFlowsRoute}>{t('Flows', '流表项')}</Link>
    <Link href={viewURL(openFlowGroupsRoute)} current={groupsOnly}>{t('Groups & Meters', '组与计量器')}</Link>
    <Link href={openFlowControllersRoute}>{t('Controllers', '控制器')}</Link>
  </nav>
{/if}

{#if !allowed}
  <p class="notice warning" role="status">{t("Current permissions or connection do not allow OpenFlow observations.", "当前权限或连接状态无法进行 OpenFlow 观测。")}</p>
{:else if location.kind === 'invalid'}
  <p class="notice warning" role="alert">{t("This OpenFlow snapshot link is invalid.", "此 OpenFlow 快照链接无效。")}</p>
{:else if location.kind === 'inventory'}
  <section class="panel" aria-labelledby="openflow-scope-heading">
    <h2 id="openflow-scope-heading">{t("Observation scope", "观测范围")}</h2>
    <form class="actions" aria-label={t("Find an OpenFlow Bridge", "查找 OpenFlow 网桥")} onsubmit={filterBridges}>
      <label>{t("Bridge name", "网桥名称")} <input type="search" bind:value={filter} maxlength="128" /></label>
      <button disabled={observing}>{t("Find Bridges", "查找网桥")}</button>
    </form>
    <LoadNotice load={model.resource} {locale} />
    {#if model.resource.status === 'ready' && !bridges}<p role="status">{t("Current Bridge inventory is unavailable.", "当前网桥清单不可用。")}</p>{/if}
    {#if bridges && !bridges.length}<p role="status">{t("No authorized Bridges match this page.", "本页没有符合条件且可查看的网桥。")}</p>{/if}
    {#if location.cursor || nextBridges}
      <div class="actions">
        {#if location.cursor}<Link href={openFlowInventoryRoute(location.filter, '', view)}>{t("First Bridge page", "网桥首页")}</Link>{/if}
        {#if bridges && nextBridges}<Link href={openFlowInventoryRoute(location.filter, nextBridges, view)}>{t("Next Bridge page", "下一页网桥")}</Link>{/if}
      </div>
    {/if}
    {#if bridges?.length}
      <form aria-label={t("Start OpenFlow observation", "开始 OpenFlow 观测")} onsubmit={observe}>
        <fieldset disabled={observing}>
          <legend>{t("Capture one snapshot", "采集一个快照")}</legend>
          <label for="openflow-bridge">{t("Bridge", "网桥")}</label>
          <select id="openflow-bridge" bind:value={bridge} required>
            <option value="">{t("Select a Bridge", "选择网桥")}</option>
            {#each bridges as target (target.ref.id)}<option value={target.ref.id}>{target.name}</option>{/each}
          </select>
          {#if groupsOnly}
            <p>{t('Capture Group and Meter configuration for this Bridge.', '采集此网桥的组和计量器配置。')}</p>
          {:else}
            <label for="openflow-table">{t("Table", "表号")}</label>
            <input id="openflow-table" type="number" min="0" max="254" step="1" required bind:value={table} />
            <label for="openflow-cookie">{t("Cookie (optional decimal)", "Cookie（可选，十进制）")}</label>
            <input id="openflow-cookie" inputmode="numeric" maxlength="20" bind:value={cookie} />
            <label for="openflow-limit">{t("Maximum flow rows", "最多保留的流表项数")}</label>
            <input id="openflow-limit" type="number" min="1" max={openFlowMaxRows} step="1" required bind:value={limit} />
            {#if view === openFlowRoute}<label><input type="checkbox" bind:checked={groups} /> {t("Include Group and Meter configuration", "包含组和计量器配置")}</label>{/if}
            {#if rawAllowed}<label><input type="checkbox" bind:checked={rawFields} /> {t("Include raw Flow fields", "包含原始流表项字段")}</label>{/if}
          {/if}
          <button class="primary" disabled={!selectedBridge}>{observing ? t("Observing…", "正在观测…") : t("Observe OpenFlow", "观测 OpenFlow")}</button>
        </fieldset>
      </form>
    {/if}
  </section>
{:else if rawSnapshot && !rawAllowed}
  <p class="notice warning" role="status">{t("Current permissions do not allow raw fields from this OpenFlow snapshot.", "当前权限无权查看此 OpenFlow 快照中的原始字段。")}</p>
{:else if page && !expired}
  {@const meta = page.snapshot}
  {@const result = page.evidence}
  {@const query = result.query}
  {@const bridgeLink = refPath({ kind: 'bridge', id: meta.bridge_id })}
  <section class="panel" aria-labelledby="openflow-snapshot-heading">
    <h2 id="openflow-snapshot-heading">{t("Original snapshot", "原始快照")}</h2>
    <p><Status value={result.field_coverage} text={observationState(result.field_coverage)} />
      {rawSnapshot ? t("Retained match and instruction payloads appear as hexadecimal. Rule ownership is unknown.", "已保留的匹配和指令载荷以十六进制显示。规则归属未知。") :
        t("Match values, action arguments and rule ownership are unavailable in this observation.", "此观测不提供匹配值、动作参数和规则归属。")}
    </p>
    <dl>
      <dt>{t("Bridge", "网桥")}</dt><dd>{#if bridgeLink}<Link href={bridgeLink}>{meta.bridge_id}</Link>{:else}{meta.bridge_id}{/if}</dd>
      <dt>{t("Table", "表号")}</dt><dd>{query.table}</dd>
      <dt>{t("Cookie filter", "Cookie 筛选")}</dt><dd>{query.cookie ?? t("Any", "不限制")}</dd>
      <dt>{t("Requested row limit", "请求的记录上限")}</dt><dd>{query.limit}</dd>
      <dt>{t("Group and Meter configuration", "组和计量器配置")}</dt><dd>{query.include_groups_meters ? t("Requested", "已请求") : t("Not requested", "未请求")}</dd>
      <dt>{t("Observed", "观测时间")}</dt><dd><time datetime={meta.observed_at}>{formatTime(locale, meta.observed_at) ?? meta.observed_at}</time></dd>
      <dt>{t("Expires", "到期时间")}</dt><dd><time datetime={meta.expires_at}>{formatTime(locale, meta.expires_at) ?? meta.expires_at}</time></dd>
      <dt>{t("Rule ownership", "规则归属")}</dt><dd><Status value={result.ownership} text={observationState(result.ownership)} /></dd>
      {#if expert}
        <dt>{t("Source", "来源")}</dt><dd>{result.source}</dd>
        <dt>{t("Bridge generation", "网桥代次")}</dt><dd><code>{meta.instance_generation}</code></dd>
        <dt>{t("Snapshot ID", "快照标识")}</dt><dd><code>{meta.id}</code></dd>
      {/if}
    </dl>
    {#if meta.truncated}<p class="notice warning" role="status">{t("Some matching rows or metadata were outside this snapshot's limits.", "部分匹配记录或元数据超出此快照的收集上限。")}</p>{/if}
  </section>

  {#if !groupsOnly}
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Keyboard users can scroll retained flow metadata.) -->
  <div class="table-scroll" role="region" aria-label={t("Retained OpenFlow rows", "已保留的 OpenFlow 流表项")} tabindex="0">
    <table>
      <caption>{t(meta.retained_rows + " retained flow rows", "已保留 " + meta.retained_rows + " 条流表项")}</caption>
      <thead><tr><th scope="col">{t("Row", "记录")}</th><th scope="col">{t("Table", "表号")}</th><th scope="col">{t("Priority", "优先级")}</th><th scope="col">{t("Cookie", "Cookie")}</th><th scope="col">{t("Packets", "数据包")}</th><th scope="col">{t("Bytes", "字节")}</th><th scope="col">{t("Flow metadata", "流表项元数据")}</th></tr></thead>
      <tbody>
        {#each result.rows as row, index}
          <tr>
            <th scope="row">{page.offset + index + 1}</th><td>{row.table}</td><td>{row.priority}</td><td>{row.cookie}</td>
            <td>{row.packets ?? t("Unknown", "未知")}</td><td>{row.bytes ?? t("Unknown", "未知")}</td>
            <td>
              <details>
                <summary>{t("Flow " + (page.offset + index + 1) + " details", "流表项 " + (page.offset + index + 1) + " 详情")}</summary>
                <p>{t("Duration", "持续时间")} {duration(row)} {t("s", "秒")}</p>
                <h3>{rawSnapshot ? t("Match fields", "匹配字段") : t("Match field metadata", "匹配字段元数据")}</h3>
                <ul>{#each row.match_fields as field}
                  <li>{t("Class", "类别")} 0x{field.class.toString(16)}, {t("field", "字段")} {field.field}, {field.masked ? t("masked", "有掩码") : t("unmasked", "无掩码")}, {field.payload_bytes} {t("bytes", "字节")}
                    {#if rawSnapshot && field.raw_payload_hex}<div>{t("Raw payload (hex)", "原始载荷（十六进制）")} <code class="raw-payload">{field.raw_payload_hex}</code></div>{/if}
                  </li>
                {:else}<li>{t("No match field descriptors retained.", "未保留匹配字段描述。")}</li>{/each}</ul>
                <h3>{rawSnapshot ? t("Instructions", "指令") : t("Instruction metadata", "指令元数据")}</h3>
                <ul>{#each row.instructions as instruction}
                  <li>{t("Type", "类型")} {instruction.type}, {instruction.bytes} {t("bytes", "字节")}{#if instruction.action_types?.length} · {t("Action types", "动作类型")} {instruction.action_types.join(', ')}{/if}
                    {#if rawSnapshot && instruction.raw_payload_hex}<div>{t("Raw payload (hex)", "原始载荷（十六进制）")} <code class="raw-payload">{instruction.raw_payload_hex}</code></div>{/if}
                  </li>
                {:else}<li>{t("No instruction descriptors retained.", "未保留指令描述。")}</li>{/each}</ul>
                {#if row.metadata_truncated}<p>{rawSnapshot ? t("Some fields or payloads were omitted.", "部分字段或载荷未保留。") : t("Some metadata for this flow was omitted.", "此流表项的部分元数据未保留。")}</p>{/if}
              </details>
            </td>
          </tr>
        {:else}<tr><td colspan="7">{t("No flow rows are present on this page of the retained snapshot.", "此快照当前页没有已保留的流表项。")}</td></tr>{/each}
      </tbody>
    </table>
  </div>
  {/if}

  <nav class="actions" aria-label={groupsOnly ? t('OpenFlow snapshot actions', 'OpenFlow 快照操作') : t('OpenFlow snapshot pages', 'OpenFlow 快照分页')}>
    {#if !groupsOnly && page.offset > 0}<Link href={openFlowSnapshotRoute(meta.id, Math.max(0, page.offset - openFlowPageSize), view)}>{t("Previous page", "上一页")}</Link>{/if}
    {#if !groupsOnly && page.next_offset !== undefined}<Link href={openFlowSnapshotRoute(meta.id, page.next_offset, view)}>{t("Next page", "下一页")}</Link>{/if}
    <button disabled={exporting || expired} onclick={exportSnapshot}>{exporting ? t("Reading original snapshot…", "正在读取原始快照…") : t("Download original snapshot as JSON", "下载原始快照（JSON）")}</button>
  </nav>

  {#if view !== openFlowFlowsRoute && query.include_groups_meters}
    <section class="panel" aria-labelledby="openflow-aux-heading">
      <h2 id="openflow-aux-heading">{t("Group and Meter configuration", "组和计量器配置")}</h2>
      <p>{t("Statistics", "统计")} <Status value={result.group_meter_statistics ?? 'unknown'} text={observationState(result.group_meter_statistics ?? 'unknown')} /></p>
      <h3>{t("Groups", "组")} <Status value={result.groups} text={observationState(result.groups)} /></h3>
      {#if expert && result.group_reason}<p><code>{result.group_reason}</code></p>{/if}
      {#each result.group_rows ?? [] as group (group.group_id)}
        <details>
          <summary>{t("Group", "组")} {group.group_id} · {t("Type", "类型")} {group.type_code}</summary>
          <ul>{#each group.buckets as bucket}<li>{t("Bucket weight", "桶权重")} {bucket.weight}{#if bucket.action_types.length} · {t("Action types", "动作类型")} {bucket.action_types.join(', ')}{/if}</li>{:else}<li>{t("No bucket descriptors retained.", "未保留桶描述。")}</li>{/each}</ul>
          {#if group.metadata_truncated}<p>{t("Some group metadata was omitted.", "部分组元数据未保留。")}</p>{/if}
        </details>
      {:else}<p>{t('No Group descriptors retained in this snapshot.', '此快照未保留组描述。')}</p>{/each}
      <h3>{t("Meters", "计量器")} <Status value={result.meters} text={observationState(result.meters)} /></h3>
      {#if expert && result.meter_reason}<p><code>{result.meter_reason}</code></p>{/if}
      {#each result.meter_rows ?? [] as meter (meter.meter_id)}
        <details>
          <summary>{t("Meter", "计量器")} {meter.meter_id} · {t("Flags", "标志位")} 0x{meter.flags.toString(16)}</summary>
          <ul>{#each meter.bands as band}<li>{t("Band type", "计量段类型")} {band.type_code}, {t("rate", "速率")} {band.rate}, {t("burst", "突发量")} {band.burst}</li>{:else}<li>{t("No meter-band descriptors retained.", "未保留计量段描述。")}</li>{/each}</ul>
          {#if meter.metadata_truncated}<p>{t("Some meter metadata was omitted.", "部分计量器元数据未保留。")}</p>{/if}
        </details>
      {:else}<p>{t('No Meter descriptors retained in this snapshot.', '此快照未保留计量器描述。')}</p>{/each}
    </section>
  {:else if groupsOnly}
    <p class="notice" role="status">
      {t('This snapshot did not request Group and Meter configuration.', '此快照未请求组和计量器配置。')}
      <Link href={openFlowGroupsRoute}>{t('Observe Groups & Meters', '观测组与计量器')}</Link>
    </p>
  {/if}
{:else if page && expired}
  <p class="notice warning" role="status">{openFlowReason('OPENFLOW_SNAPSHOT_UNAVAILABLE', locale)}</p>
{:else}
  <LoadNotice load={{ ...model.openFlowSnapshot, error: model.openFlowSnapshot.error ? openFlowReason(model.openFlowSnapshot.error, locale) : '' }} {locale} />
  {#if expert && model.openFlowSnapshot.error}<p><code>{model.openFlowSnapshot.error}</code></p>{/if}
{/if}

{#if allowed && failure}
  <p class="notice warning" role="alert">{failure === 'INVALID_OPENFLOW_FORM'
    ? t("Enter a table from 0 to 254, a row limit from 1 to 128, and an optional unsigned 64-bit decimal cookie.", "表号须为 0 到 254，记录上限须为 1 到 128。Cookie 可留空，或填写无符号 64 位十进制数。")
    : openFlowReason(failure, locale)}</p>
  {#if expert}<p><code>{failure}</code></p>{/if}
{/if}

<style>
  .raw-payload {
    overflow-wrap: anywhere;
  }
</style>
