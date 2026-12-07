<script lang="ts">
  import type { Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import { frontendSourceRevision, implementationDocsURL } from './project-documentation';
  import { backupRestoreEvidence, type BackupRestoreEvidence } from './backup-restore';

  let { model, locale, tick }: { model: Model; locale: Locale; tick: number } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const evidence = $derived(backupRestoreEvidence(model.resource, model.session, model.sessionReady, tick));
  const status: Record<BackupRestoreEvidence['state'], [string, string]> = {
    loading: ['Loading inventory evidence…', '正在读取库存证据…'],
    denied: ['Current permissions do not allow backup and restore observations.', '当前权限无权查看备份和恢复证据。'],
    unavailable: ['Current inventory evidence is unavailable.', '当前库存证据暂不可用。'],
    current: ['No pending management restore is reported for this observation.', '本次观测未报告待核对的管理数据库恢复。'],
    'restore-pending': ['Management database restore is awaiting OVSDB reconciliation.', '管理数据库恢复后，OVSDB 仍待核对。'],
    'other-reconciliation': ['OVSDB inventory is awaiting reconciliation for another reason.', 'OVSDB 库存因其他原因待核对。'],
    stale: ['Inventory evidence is stale. The retained generation is shown below.', '库存证据已过期，下方显示上次保留的代次。'],
  };
  const guide = implementationDocsURL + 'MANAGEMENT_BACKUP_v0.1.md';
</script>

<header class="page-heading">
  <div>
    <h1>{t('Backup & Restore', '备份与恢复')}</h1>
    <p>{t('Review current inventory evidence after a management database restore and find the offline recovery procedure.',
      '查看管理数据库恢复后的库存证据，并查阅离线恢复流程。')}</p>
  </div>
</header>

<section class="panel" aria-labelledby="restore-evidence-heading">
  <h2 id="restore-evidence-heading">{t('OVSDB reconciliation', 'OVSDB 核对')}</h2>
  <p class="notice" role="status">{t(...status[evidence.state])}</p>
  {#if 'scope' in evidence}
    {@const formatted = formatTime(locale, evidence.scope.observedAt)}
    <dl class="kv restore-scope">
      <dt>{evidence.state === 'current' ? t('Current generation', '当前实例代次') : t('Retained generation', '上次保留的实例代次')}</dt>
      <dd><code>{evidence.scope.generation}</code></dd>
      <dt>{t('Observed at', '观测时间')}</dt>
      <dd>{#if formatted}<time datetime={evidence.scope.observedAt}>{formatted}</time>{:else}{t('Unknown', '未知')}{/if}</dd>
    </dl>
  {/if}
</section>

{#if evidence.state !== 'denied' && evidence.state !== 'loading'}
  <section class="panel" aria-labelledby="offline-recovery-heading">
    <h2 id="offline-recovery-heading">{t('Offline operator procedure', '离线运维流程')}</h2>
    <p>{t('Use the local maintenance console to create and verify the sealed Manager and Web database pair. Keep each owner’s matching key material in its separate private storage.',
      '在本机维护控制台创建并校验 Manager 与 Web 的封存双库备份。两端匹配的密钥材料分别保存在各自的私有存储中。')}</p>
    <p>{t('For in-place restore, follow the guide for service isolation, staging, owner preparation and reviewed installation. Complete OVSDB reconciliation before reactivating the management services. Sign in again and verify inventory and forwarding.',
      '原位恢复应按手册完成服务隔离、封存备份暂存、各所有者准备及审阅安装。在重新启动管理服务前完成 OVSDB 核对，然后重新登录，检查当前库存与转发。')}</p>
    {#if !frontendSourceRevision}
      <p>{t('This link opens the project’s current backup guide.', '以下链接打开项目当前的备份手册。')}</p>
    {/if}
    <p><a href={guide} rel="noreferrer">{t('Management backup and restore guide', '管理数据库备份与恢复手册')}</a></p>
  </section>
{/if}

<style>
  .restore-scope dd {
    overflow-wrap: anywhere;
  }
</style>
