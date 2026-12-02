<script lang="ts">
  import { onDestroy } from 'svelte';
  import { label, type Locale } from './preferences';
  import type { VLANConfigurationExport, VLANMigrationTarget } from '../../clients/typescript/public-v1.generated';
  import { saveVerifiedArtifact } from './artifact-download';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import { controller, errorText, navigate, refPath, type Model } from './model';
  import {
    canExportVlans, canStageVlans, currentVlanTransferInventory, hasExactVlanFields, readVlanTransferFile, verifyVlanExport,
    vlanExportURL, vlanMigrationTargetPath, vlanTransferError, vlanTransferMappings, vlanTransferMaxBytes, vlanTransferMaxPorts,
    vlanTransferQuery, vlanTransferRoute, vlanTransferTarget, vlanTransferURL,
    type LoadedVlanTransfer, type TransferTarget, type VlanTransferMode,
  } from './vlan-transfer';

  let { model, desktop, expert, locale }: { model: Model; desktop: boolean; expert: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let filter = $state('');
  let exported = $state<Record<string, TransferTarget>>({});
  let destinations = $state<Record<string, TransferTarget>>({});
  let migrationReviews = $state<Record<string, VLANMigrationTarget>>({});
  let migrationErrors = $state<Record<string, string>>({});
  let migrationReads = $state<Record<string, number>>({});
  let source = $state<LoadedVlanTransfer | null>(null);
  let filename = $state('');
  let remap = $state(false);
  let mode = $state<VlanTransferMode>('merge');
  let reviewed = $state('');
  let exportError = $state('');
  let importError = $state('');
  let downloading = $state(false);
  let readingFile = $state(false);
  let previousGeneration = '';
  let previousSession = '';
  let previousQuery: string | undefined;
  let fileSequence = 0;
  let reviewSequence = 0;
  let mounted = true;
  onDestroy(() => (mounted = false));

  const canExport = $derived(model.sessionReady && canExportVlans(model.session));
  const hasStagePermission = $derived(model.sessionReady && canStageVlans(model.session));
  const canStage = $derived(desktop && hasStagePermission);
  const inventory = $derived(model.vlanTransferPorts.status === 'ready' ? currentVlanTransferInventory(model.vlanTransferPorts.value) : null);
  const generation = $derived(inventory?.instance_generation ?? '');
  const targets = $derived(inventory?.items.flatMap((port) => {
    const target = vlanTransferTarget(port, generation);
    return target ? [target] : [];
  }) ?? []);
  const scope = $derived(vlanTransferQuery(model.query));
  const chosen = $derived(Object.values(exported));
  const candidate = $derived(model.workspace.status === 'ready' ? model.workspace.value?.candidate : null);
  const sameGeneration = $derived(!!source && source.document.instance_generation === generation);
  const exact = $derived(mode === 'exact-restore');
  const manual = $derived(exact || !sameGeneration || remap);
  const mappings = $derived(source && inventory ? vlanTransferMappings(source.document, generation, manual, destinations, mode, migrationReviews) : null);
  const reviewKey = $derived(candidate && mappings ? `${candidate.revision}|${generation}|${mode}|${JSON.stringify(mappings)}` : '');
  const blocked = $derived(model.busy || !!model.pending);

  $effect(() => {
    if (model.query === previousQuery) return;
    previousQuery = model.query;
    filter = scope.filter;
  });
  $effect(() => {
    if (!generation) return;
    if (previousGeneration && previousGeneration !== generation) {
      exported = {};
      destinations = {};
      resetMigrationReviews();
      reviewed = '';
    }
    previousGeneration = generation;
  });
  $effect(() => {
    const active = model.session;
    const identity = active ? `${active.principal_id}|${active.csrf_token}|${active.request_epochs.workspace}` : '';
    if (previousSession && previousSession !== identity) {
      fileSequence++;
      readingFile = false;
      source = null;
      filename = '';
      exported = {};
      destinations = {};
      resetMigrationReviews();
      reviewed = '';
      remap = false;
      mode = 'merge';
    }
    previousSession = identity;
  });

  function stillCurrent(permission: typeof canExportVlans, pinQuery = false): () => boolean {
    const start = controller.state;
    const session = start.session;
    return () => {
      const current = controller.state;
      return mounted && current.path === vlanTransferRoute && current.sessionReady && (!pinQuery || current.query === start.query) &&
        current.session?.principal_id === session?.principal_id && current.session?.csrf_token === session?.csrf_token &&
        current.session?.request_epochs.workspace === session?.request_epochs.workspace && permission(current.session) &&
        (permission !== canStageVlans || desktop);
    };
  }

  function search(event: SubmitEvent) {
    event.preventDefault();
    navigate(vlanTransferURL(filter.trim()));
  }

  function toggleExport(target: TransferTarget, checked: boolean) {
    if (!checked) delete exported[target.id];
    else if (chosen.length < vlanTransferMaxPorts) exported[target.id] = target;
  }

  async function download() {
    if (!canExport || !inventory || downloading || chosen.some((port) => port.generation !== generation)) return;
    const ids = chosen.map((port) => port.id);
    const path = vlanExportURL(ids);
    if (!path) return;
    const expected = generation;
    const active = stillCurrent(canExportVlans, true);
    downloading = true;
    exportError = '';
    try {
      const envelope = await controller.api.read<VLANConfigurationExport>(path);
      const contents = await verifyVlanExport(envelope.document_base64, envelope.sha256, ids, expected);
      if (!active() || generation !== expected) return;
      saveVerifiedArtifact(contents, 'ovs-webui-port-vlan.json', 'application/json');
    } catch (error) {
      if (active()) exportError = errorText(error);
    } finally {
      downloading = false;
    }
  }

  async function chooseFile(event: Event) {
    const input = event.currentTarget as HTMLInputElement;
    const file = input.files?.[0];
    const sequence = ++fileSequence;
    input.value = '';
    source = null;
    filename = '';
    destinations = {};
    resetMigrationReviews();
    remap = false;
    reviewed = '';
    importError = '';
    readingFile = false;
    if (!file || !canStage) return;
    if (!file.size || file.size > vlanTransferMaxBytes) {
      importError = 'CONFIG_DOCUMENT_LIMIT';
      return;
    }
    const active = stillCurrent(canStageVlans);
    readingFile = true;
    try {
      const loaded = readVlanTransferFile(new Uint8Array(await file.arrayBuffer()));
      if (!active() || sequence !== fileSequence) return;
      source = loaded;
      filename = file.name;
    } catch (error) {
      if (active() && sequence === fileSequence) importError = errorText(error);
    } finally {
      if (sequence === fileSequence) readingFile = false;
    }
  }

  function selectDestination(sourceID: string, targetID: string) {
    const target = targets.find((port) => port.id === targetID);
    if (target) destinations[sourceID] = target;
    else delete destinations[sourceID];
    delete migrationReviews[sourceID];
    delete migrationErrors[sourceID];
    delete migrationReads[sourceID];
    reviewed = '';
    if (target && !sameGeneration) void loadMigrationReview(sourceID, target);
  }

  function resetMigrationReviews() {
    migrationReviews = {};
    migrationErrors = {};
    migrationReads = {};
  }

  async function loadMigrationReview(sourceID: string, target: TransferTarget) {
    const entry = source?.document.ports.find((port) => port.binding.management_id === sourceID);
    if (!entry || !generation || sameGeneration) return;
    delete migrationReviews[sourceID];
    delete migrationErrors[sourceID];
    reviewed = '';
    const sequence = ++reviewSequence;
    migrationReads[sourceID] = sequence;
    const active = stillCurrent(canStageVlans);
    const current = () => active() && generation === target.generation && migrationReads[sourceID] === sequence;
    try {
      const evidence = await controller.api.read<VLANMigrationTarget>(`${vlanMigrationTargetPath}/${target.id}`);
      if (!current()) return;
      if (evidence.port_id !== target.id || evidence.member_id !== target.member ||
          evidence.instance_generation !== target.generation || evidence.shape !== entry.shape) {
        migrationErrors[sourceID] = 'CONFIG_MIGRATION_TARGET_CHANGED';
        return;
      }
      migrationReviews[sourceID] = evidence;
    } catch (error) {
      if (current()) migrationErrors[sourceID] = errorText(error);
    } finally {
      if (migrationReads[sourceID] === sequence) delete migrationReads[sourceID];
    }
  }

  function changeMode(event: Event) {
    mode = (event.currentTarget as HTMLSelectElement).value === 'exact-restore' ? 'exact-restore' : 'merge';
    destinations = {};
    resetMigrationReviews();
    reviewed = '';
  }

  function stage(event: SubmitEvent) {
    event.preventDefault();
    if (!canStage || !candidate || !source || !mappings || !reviewKey || reviewed !== reviewKey || blocked) return;
    void controller.stageVlanTransfer({ document_base64: source.encoded, expected_generation: generation, mappings,
      ...(exact ? { mode } : {}) }, candidate.revision);
    reviewed = '';
  }
</script>

<header class="page-heading">
  <div>
    <p class="eyebrow">{t('Administration', '系统管理')}</p>
    <h1>{t('Configuration Transfer', '配置导入导出')}</h1>
    <p>{t('Export managed Port VLAN settings or stage a reviewed transfer in Candidate.', '导出受管端口的 VLAN 设置，或将审阅过的配置暂存到候选工作区。')}</p>
  </div>
</header>

{#if canExport || canStage}
  <section class="panel" aria-labelledby="transfer-ports-heading">
    <h2 id="transfer-ports-heading">{t('Current Port inventory', '当前端口清单')}</h2>
    <p>{t('Select standalone Ports with a system or internal Interface. The server verifies the current Port and member scope.', '选择带有 system 或 internal 接口的独立端口。服务端会核验端口及其成员接口。')}</p>
    <form class="actions" onsubmit={search}>
      <label>{t('Port name ', '端口名称 ')}<input type="search" maxlength="128" bind:value={filter} /></label>
      <button>{t('Find Ports', '查找端口')}</button>
    </form>
    <LoadNotice load={model.vlanTransferPorts} {locale} />
    {#if model.vlanTransferPorts.status === 'ready' && !inventory}<p role="status">{t('Current Port inventory evidence is unavailable.', '暂时无法取得当前端口清单。')}</p>{/if}
    {#if inventory && !targets.length}<p role="status">{t('No standalone Ports match this page.', '本页没有符合条件的独立端口。')}</p>{/if}
    {#if scope.cursor || inventory?.next_cursor}
      <nav class="actions" aria-label={t('Port inventory pages', '端口清单分页')}>
        {#if scope.cursor}<Link href={vlanTransferURL(scope.filter)}>{t('First Port page', '端口清单首页')}</Link>{/if}
        {#if inventory?.next_cursor}<Link href={vlanTransferURL(scope.filter, inventory.next_cursor)}>{t('Next Port page', '端口清单下一页')}</Link>{/if}
      </nav>
    {/if}
    {#if expert && inventory}<p>{t('Current generation ', '当前实例代际 ')}<code>{generation}</code></p>{/if}
  </section>
{:else if !hasStagePermission}
  <p class="notice warning" role="status">{t('Current permissions or connection do not allow configuration transfer.', '当前权限或连接状态不允许导入导出配置。')}</p>
{/if}

{#if hasStagePermission && !desktop}
  <p class="notice" role="status">{t('Open this page on a desktop to stage a VLAN transfer.', '请在桌面设备上打开此页面，暂存 VLAN 配置。')}</p>
{/if}

{#if canExport}
  <section class="panel" aria-labelledby="vlan-export-heading">
    <h2 id="vlan-export-heading">{t('Export Port VLAN settings', '导出端口 VLAN 设置')}</h2>
    <fieldset>
      <legend>{t(`Choose up to ${vlanTransferMaxPorts} Ports`, `最多选择 ${vlanTransferMaxPorts} 个端口`)}</legend>
      {#each targets as target (target.id)}
        <label><input type="checkbox" checked={!!exported[target.id]} disabled={downloading || (!exported[target.id] && chosen.length >= vlanTransferMaxPorts)}
          onchange={(event) => toggleExport(target, event.currentTarget.checked)} /> {target.name}</label>
        {#if expert}<small><code>{target.id}</code></small>{/if}
      {/each}
    </fieldset>
    {#if chosen.length}
      <ul aria-label={t('Selected export Ports', '已选导出端口')}>
        {#each chosen as target (target.id)}<li>{target.name} <code>{target.id}</code> <button disabled={downloading} onclick={() => toggleExport(target, false)}>{t(`Remove ${target.name}`, `移除 ${target.name}`)}</button></li>{/each}
      </ul>
    {/if}
    <button class="primary" disabled={!inventory || !chosen.length || downloading} onclick={download}>{downloading ? t('Verifying export…', '正在核对导出…') : t('Download VLAN JSON', '下载 VLAN JSON')}</button>
    {#if exportError}<p class="notice warning" role="alert">{vlanTransferError(exportError, locale)}</p>{#if expert}<p><code>{exportError}</code></p>{/if}{/if}
  </section>
{/if}

{#if canStage}
  <section class="panel" aria-labelledby="vlan-import-heading">
    <h2 id="vlan-import-heading">{exact ? t('Stage Port VLAN Exact Restore', '暂存端口 VLAN 精确恢复') : t('Stage Port VLAN merge', '暂存端口 VLAN 合并')}</h2>
    <div class="import-mode">
      <label for="vlan-transfer-mode">{t('Import mode', '导入模式')}</label>
      <select id="vlan-transfer-mode" value={mode} disabled={blocked} onchange={changeMode}>
        <option value="merge">{t('Merge', '合并')}</option>
        <option value="exact-restore">{t('Exact Restore', '精确恢复')}</option>
      </select>
    </div>
    <label for="vlan-transfer-file">{t('Port VLAN JSON file (up to 24 KiB)', '端口 VLAN JSON 文件（最多 24 KiB）')}</label>
    <input id="vlan-transfer-file" type="file" accept=".json,application/json" disabled={readingFile || blocked} onchange={chooseFile} />
    {#if importError}<p class="notice warning" role="alert">{vlanTransferError(importError, locale)}</p>{/if}
    {#if source}
      <h3>{t('Loaded configuration', '已读取的配置')}</h3>
      <p>{filename} · {t(`${source.document.ports.length} ${source.document.ports.length === 1 ? 'Port' : 'Ports'}`, `${source.document.ports.length} 个端口`)} · {t(`${source.bytes.toLocaleString(locale)} bytes`, `${source.bytes.toLocaleString(locale)} 字节`)}</p>
      {#if exact}
        <p>{t('Exact Restore sets the explicit VLAN mode, tag and trunks for each reviewed destination. Review the resulting Diff and Validation in Candidate.', '精确恢复会在每个已审阅的目标端口设置明确的 VLAN 模式、标签和 Trunk 列表。请在候选工作区查看差异和校验。')}</p>
        {#if !hasExactVlanFields(source.document)}<p role="status">{t('Exact Restore requires a valid explicit VLAN mode, tag and trunk list for every source Port.', '精确恢复要求每个源端口都有有效且明确的 VLAN 模式、标签和 Trunk 列表。')}</p>{/if}
      {:else}
        <p>{t('Only fields listed in the file are staged. Review the resulting Diff and Validation in Candidate.', '只有文件列出的字段会暂存。请在候选工作区查看差异和校验。')}</p>
      {/if}
      <dl>
        <dt>{t('Source generation', '源实例代际')}</dt><dd><code>{source.document.instance_generation}</code></dd>
        {#if expert}<dt>{t('Schema digest', '架构摘要')}</dt><dd><code>{source.document.schema_digest}</code></dd>{/if}
      </dl>
      {#if !sameGeneration && generation}
        <p>{t('Choose a destination Port on the current hardware and review its Bridge and Interface.', '在当前设备选择目标端口，并审阅所属网桥和接口。')}</p>
        <p>{t('VLAN changes can interrupt traffic. Review the Candidate Diff, Validation and Safe Apply recovery before applying.', 'VLAN 变更可能中断流量。应用前请审阅候选差异、校验和安全应用恢复方案。')}</p>
      {:else if exact}
        <p>{t('Choose a current destination Port and review its member for each source Port.', '为每个源端口选择当前目标端口，并审阅其成员接口。')}</p>
      {:else if sameGeneration}
        <label><input type="checkbox" bind:checked={remap} onchange={() => (reviewed = '')} /> {t('Review explicit destination mappings', '审阅明确的目标映射')}</label>
        {#if !remap}<p>{t('The merge uses the original Port IDs in this generation.', '合并使用当前实例代际中的原端口 ID。')}</p>{/if}
      {/if}

      <form onsubmit={stage}>
        {#each source.document.ports as entry (entry.binding.management_id)}
          {@const sourceID = entry.binding.management_id}
          {@const picked = destinations[sourceID]}
          <fieldset>
            <legend>{t('Source Port ', '源端口 ')}<code>{sourceID}</code></legend>
            <dl>
              <dt>{t('Source member', '源成员接口')}</dt><dd><code>{entry.member.management_id}</code></dd>
              <dt>{t('Port shape', '端口类型')}</dt><dd>{entry.shape === 'standalone-system' ? t('Standalone system', '独立 system 端口') : t('Standalone internal', '独立 internal 端口')}</dd>
              <dt>{t('VLAN mode', 'VLAN 模式')}</dt><dd>{entry.vlan.vlan_mode ?? t('Unchanged', '保持原值')}</dd>
              <dt>{t('Tag', '标签')}</dt><dd>{entry.vlan.tag === undefined ? t('Unchanged', '保持原值') : entry.vlan.tag[0] ?? t('Clear tag', '清除标签')}</dd>
              <dt>{t('Trunks', 'Trunk 列表')}</dt><dd>{entry.vlan.trunks === undefined ? t('Unchanged', '保持原值') : entry.vlan.trunks.length ? entry.vlan.trunks.join(', ') : t('Empty trunk set (all VLANs in trunk mode)', '空 Trunk 列表（Trunk 模式允许所有 VLAN）')}</dd>
            </dl>
            {#if manual}
              <label for={`destination-${sourceID}`}>{t(`Destination Port for ${sourceID}`, `为 ${sourceID} 选择目标端口`)}</label>
              <select id={`destination-${sourceID}`} value={picked?.id ?? ''} disabled={!inventory || blocked}
                onchange={(event) => selectDestination(sourceID, event.currentTarget.value)}>
                <option value="">{t('Select current Port', '选择当前端口')}</option>
                {#if picked && !targets.some((port) => port.id === picked.id)}<option value={picked.id}>{picked.name} · {picked.id}</option>{/if}
                {#each targets as port (port.id)}<option value={port.id}>{port.name} · {port.id}</option>{/each}
              </select>
              {#if picked && !sameGeneration}
                {@const migration = migrationReviews[sourceID]}
                {#if migration}
                  <dl aria-label={t('Reviewed destination', '已审阅的目标')}>
                    <dt>{t('Destination Bridge', '目标网桥')}</dt><dd>{migration.bridge_name} <code>{migration.bridge_id}</code></dd>
                    <dt>{t('Destination Interface', '目标接口')}</dt><dd>{migration.member_name} <code>{migration.member_id}</code></dd>
                    {#if migration.ifindex}
                      <dt>{t('Observed Linux interface index', '观测到的 Linux 接口索引')}</dt><dd>{migration.ifindex}</dd>
                      {#if migration.pci_address}<dt>{t('Observed PCI address', '观测到的 PCI 地址')}</dt><dd><code>{migration.pci_address}</code></dd>{/if}
                    {:else}
                      <dt>{t('Interface type', '接口类型')}</dt><dd>OVS internal</dd>
                    {/if}
                  </dl>
                {:else if migrationReads[sourceID]}
                  <p role="status">{t('Reading the current destination…', '正在读取当前目标…')}</p>
                {:else if migrationErrors[sourceID]}
                  <p role="alert">{vlanTransferError(migrationErrors[sourceID], locale)}</p>
                {/if}
                <button type="button" disabled={!!migrationReads[sourceID] || blocked} onclick={() => loadMigrationReview(sourceID, picked)}>{t('Refresh destination evidence', '刷新目标观测')}</button>
              {:else if picked}
                <p>{t('Destination member ', '目标成员接口 ')}<code>{picked.member}</code></p>
              {/if}
            {:else}
              <p>{t('Destination Port ', '目标端口 ')}<code>{sourceID}</code></p>
            {/if}
          </fieldset>
        {/each}
        {#if !candidate}
          <p>{t('Open a current Candidate before staging this merge. ', '请先打开当前候选工作区，再暂存合并。')}<Link href="/changes/candidate">{t('Review Candidate', '查看候选工作区')}</Link></p>
        {:else}
          {@const candidateLink = refPath({ kind: 'candidate', id: candidate.id })}
          {#if candidateLink}<p>{t('Destination ', '目标 ')}<Link href={candidateLink}>{t('current Candidate', '当前候选工作区')}</Link>{#if expert}{t(' · Revision ', ' · 修订 ')}<code>{candidate.revision}</code>{/if}</p>{/if}
        {/if}
        {#if manual && inventory && !mappings && (!exact || hasExactVlanFields(source.document))}<p>{t('Choose one distinct destination Port for every source Port.', '为每个源端口选一个不同的目标端口。')}</p>{/if}
        {#if model.message?.startsWith('CONFIG_')}<p class="notice warning">{vlanTransferError(model.message, locale)}</p>{/if}
        <label><input type="checkbox" checked={!!reviewKey && reviewed === reviewKey} disabled={!reviewKey || blocked}
          onchange={(event) => (reviewed = event.currentTarget.checked ? reviewKey : '')} /> {!sameGeneration ? t('I reviewed the VLAN fields and the mapped destination Bridges, Ports and Interfaces.', '我已审阅 VLAN 字段及映射的目标网桥、端口和接口。') : exact ? t('I reviewed the VLAN fields, destination Ports and members.', '我已审阅 VLAN 字段、目标端口和成员接口。') : t('I reviewed the VLAN fields and destination Ports.', '我已审阅 VLAN 字段和目标端口。')}</label>
        <button class="primary" disabled={!reviewKey || reviewed !== reviewKey || blocked}>{exact ? t('Stage VLAN Exact Restore', '暂存 VLAN 精确恢复') : t('Stage VLAN Merge', '暂存 VLAN 合并')}</button>
      </form>
    {/if}
  </section>
{/if}

<style>
  .import-mode {
    margin: 16px 0;
  }

  .import-mode label {
    margin: 0;
  }
</style>
