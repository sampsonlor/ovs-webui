<script lang="ts">
  import type { LinuxQoSObservation, QoSObservation, QoSRate, QosPage, Resource } from '../../clients/typescript/public-v1.generated';
  import type { Model } from './model';
  import Link from './Link.svelte';
  import LoadNotice from './LoadNotice.svelte';
  import Status from './Status.svelte';
  import QoSRateEditor from './QoSRateEditor.svelte';
  import QoSDetachEditor from './QoSDetachEditor.svelte';
  import QoSAttachEditor from './QoSAttachEditor.svelte';
  import QoSCreateEditor from './QoSCreateEditor.svelte';
  import { has } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import { observationStatus } from './visibility-observation';

  type Entry = Resource & { native_qos: QoSObservation; ovs_uuid?: string };
  let { model, expert, desktop, locale }: { model: Model; expert: boolean; desktop: boolean; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  const base = '/switching/qos';
  const bindingText: Record<QoSObservation['binding_state'], [string, string]> = {
    bound: ['One bound Port', '绑定一个端口'],
    shared: ['Shared across Ports', '多个端口共享'],
    unbound: ['Unbound', '未绑定'],
    unknown: ['Port binding unknown', '端口绑定未知'],
  };
  const rateState: Record<QoSRate['state'], [string, string]> = {
    configured: ['Unknown', '未知'],
    unset: ['Unset', '未设置'],
    unknown: ['Unknown', '未知'],
    'not-applicable': ['Not applicable', '不适用'],
  };
  let detail = $derived(model.path !== base);
  let entry = $derived(detail ? (model.resource.value as Entry | null) : null);
  let observation = $derived(entry?.native_qos);
  let runtime = $derived(entry?.linux_qos);
  let installed = $derived(runtime?.installed_rates);
  let items = $derived((model.resource.value?.items as Entry[] | undefined) ?? []);
  let cursor = $derived(model.resource.value?.next_cursor);
  let createStatus = $derived((model.resource.value as QosPage | null)?.qos_create);

  function rate(value: QoSRate) {
    return value.bps === null ? t(...rateState[value.state]) : `${value.bps} bit/s`;
  }
  function discipline(value: string | null) {
    return value === null ? t('Unknown', '未知') : value || t('No scheduler type configured', '未配置调度器类型');
  }
  function queueNumber(queueID: number) {
    return queueID === 0 ? t('0 (default)', '0（默认）') : String(queueID);
  }
  function profileLabel(item: Entry) {
    return item.native_qos.name ?? `QoS · ${item.id.slice(0, 8)}`;
  }
  function nextPage(token: string) {
    const query = new URLSearchParams(model.query);
    query.set('cursor', token);
    return `${base}?${query}`;
  }
  const runtimeMessages: Record<string, [string, string]> = {
    QOS_SHARED_PORT_BINDING: ['A single Port binding is required for scheduler and Queue observation.', '观测调度器和队列需要唯一的端口绑定。'],
    QOS_PORT_UNBOUND: ['This QoS configuration has no bound Port.', '此 QoS 配置未绑定端口。'],
    QOS_DEVICE_BINDING_UNPROVEN: ['The Port could not be associated with a single Linux interface.', '无法确认端口对应唯一的 Linux 接口。'],
    QOS_DISCIPLINE_UNSUPPORTED: ['Runtime observation supports Linux HTB and HFSC.', '运行态观测支持 Linux HTB 和 HFSC。'],
    QOS_QUEUE_MAPPING_UNKNOWN: ['The native Queue mapping could not be verified.', '无法核实原生队列映射。'],
    QOS_RUNTIME_QUEUE_LIMIT: ['The Queue mapping exceeds the runtime observation limit.', '队列映射超出运行态观测上限。'],
    QOS_QUEUE_ID_UNSUPPORTED: ['A configured Queue number is outside the Linux scheduler range.', '有队列编号超出 Linux 调度器支持的范围。'],
    QOS_PORT_BINDING_UNKNOWN: ['The Port bindings could not be verified.', '无法核实端口绑定。'],
    LINUX_QOS_CLASSES_INCOMPLETE: ['Some expected Queue classes were not observed.', '部分预期的队列类别未被观测到。'],
    LINUX_QOS_COUNTERS_INCOMPLETE: ['Some Queue counters were not reported by Linux.', 'Linux 未报告部分队列计数器。'],
    LINUX_QOS_ROOT_OFFLOADED: ['The kernel reports an offloaded scheduler.', '内核报告调度器已卸载。'],
    OVS_ASSOCIATION_STALE: ['Wait for a fresh OVS observation of the Port and Interface.', '请等待 OVS 更新端口和接口的观测结果。'],
    QOS_ASSOCIATION_CHANGED: ['The OVS association changed during the kernel read.', '读取内核状态期间，OVS 关联发生变化。'],
  };
  const schedulerLabels: Record<LinuxQoSObservation['scheduler'], [string, string]> = {
    observed: ['Observed', '已观测'],
    'not-observed': ['Root scheduler not observed', '未观测到根调度器'],
    different: ['Kernel scheduler differs from the supported layout', '内核调度器结构与支持的结构不同'],
    unavailable: ['Unavailable', '不可用'],
  };
</script>

<section aria-label={t('Native QoS and Queues', '原生 QoS 与队列')}>
  <p class="eyebrow">{t('Switching', '交换配置')}</p>
  <h1>{t('QoS & Queues', 'QoS 与队列')}</h1>
  <p>{t('Review egress QoS, Port bindings and native Queue configuration.', '审阅出口 QoS、端口绑定和原生队列配置。')}</p>
  {#if detail}<p><Link href={base}>{t('← QoS & Queues', '← QoS 与队列')}</Link></p>{/if}
  <LoadNotice load={model.resource} {locale} />
  {#if !detail}
    <QoSCreateEditor status={createStatus} {model} {desktop} {locale} />
  {/if}
  {#if model.resource.status === 'ready'}
    {#if !detail}
      {#if items.length > 0}
        <!-- svelte-ignore a11y_no_noninteractive_tabindex (The scroll container must be reachable by keyboard.) -->
        <div class="table-scroll" role="region" aria-label={t('Observed QoS configurations', '已观测的 QoS 配置')} tabindex="0">
          <table>
            <caption>{t('Observed QoS configurations', '已观测的 QoS 配置')}</caption>
            <thead><tr><th scope="col">QoS</th><th scope="col">{t('Discipline', '调度类型')}</th><th scope="col">{t('Port binding', '端口绑定')}</th><th scope="col">{t('Queues', '队列')}</th><th scope="col">{t('Observation', '观测状态')}</th></tr></thead>
            <tbody>
              {#each items as item (item.id)}
                <tr>
                  <th scope="row"><Link href={`${base}/${item.id}`}>{profileLabel(item)}</Link></th>
                  <td>{discipline(item.native_qos.discipline)}</td>
                  <td>{t(...bindingText[item.native_qos.binding_state])}</td>
                  <td>{item.native_qos.queue_count ?? t('Unknown', '未知')}</td>
                  <td><Status value={item.source.freshness} text={observationStatus('observation', item.source.freshness, locale)} /></td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {:else}
        <p>{new URLSearchParams(model.query).has('filter')
          ? t('No matching QoS configurations in this observation.', '此次观测中没有匹配的 QoS 配置。')
          : t('No QoS configurations in this observation.', '此次观测中没有 QoS 配置。')}</p>
      {/if}
      {#if typeof cursor === 'string'}<p><Link href={nextPage(cursor)}>{t('Next QoS page →', 'QoS 下一页 →')}</Link></p>{/if}
    {:else if entry && observation}
      <div class="page-heading">
        <h2>{profileLabel(entry)}</h2>
        <Status value={entry.source.freshness} text={observationStatus('observation', entry.source.freshness, locale)} />
      </div>
      <section class="panel">
        <h3>{t('Native configuration', '原生配置')}</h3>
        <dl>
          <dt>{t('Discipline', '调度类型')}</dt><dd>{discipline(observation.discipline)}</dd>
          <dt>{t('Configured maximum rate', '已配置的最大速率')}</dt><dd>{rate(observation.max_rate)}</dd>
          <dt>{t('Port binding', '端口绑定')}</dt><dd>{t(...bindingText[observation.binding_state])}</dd>
          <dt>{t('Observed at', '观测时间')}</dt>
          <dd>{#if entry.source.observed_at}
            <time datetime={entry.source.observed_at}>{formatTime(locale, entry.source.observed_at) ?? entry.source.observed_at}</time>
          {:else}{t('Unknown', '未知')}{/if}</dd>
          {#if expert}
            <dt>{t('Management ID', '管理 ID')}</dt><dd>{entry.id}</dd>
            <dt>{t('Native QoS UUID', '原生 QoS UUID')}</dt><dd>{entry.ovs_uuid ?? t('Unknown', '未知')}</dd>
          {/if}
        </dl>
        {#if observation.ports?.length}
          <ul>
            {#each observation.ports as port (port.port_ref.id)}
              <li><Link href={`/ports/${port.port_ref.id}`}>{port.name}</Link></li>
            {/each}
          </ul>
        {/if}
        {#if observation.ports_truncated}
          <p>{observation.port_count == null
            ? t('Showing the first 32 of an unknown number of bound Ports.', '仅显示前 32 个已绑定端口，总数未知。')
            : t(`Showing the first 32 of ${observation.port_count} bound Ports.`, `共绑定 ${observation.port_count} 个端口，此处显示前 32 个。`)}</p>
        {/if}
      </section>
      <section class="panel">
        <h3>{t('Queue mapping', '队列映射')}</h3>
        {#if observation.queues === null}
          <p>{t('Queue mapping is unavailable in this observation.', '此次观测未提供队列映射。')}</p>
        {:else if observation.queues.length === 0}
          <p>{t('No explicit Queue mappings. Queue 0 is the default for traffic without an explicit queue selection.',
            '没有显式队列映射。未指定队列的流量默认使用队列 0。')}</p>
        {:else}
          <!-- svelte-ignore a11y_no_noninteractive_tabindex (The scroll container must be reachable by keyboard.) -->
          <div class="table-scroll" role="region" aria-label={t('Queue numbers within this QoS configuration', '此 QoS 配置中的队列编号')} tabindex="0">
            <table>
              <caption>{t('Queue numbers within this QoS configuration', '此 QoS 配置中的队列编号')}</caption>
              <thead><tr><th scope="col">{t('Queue', '队列')}</th><th scope="col">{t('Minimum rate', '最小速率')}</th><th scope="col">{t('Maximum rate', '最大速率')}</th><th scope="col">DSCP</th>{#if expert}<th scope="col">{t('Management ID', '管理 ID')}</th>{/if}</tr></thead>
              <tbody>
                {#each observation.queues as queue (queue.queue_id)}
                  <tr>
                    <th scope="row">{queueNumber(queue.queue_id)}</th>
                    <td>{rate(queue.min_rate)}</td>
                    <td>{rate(queue.max_rate)}</td>
                    <td>{queue.dscp ?? (queue.dscp_state === 'unset' ? t('Unset', '未设置') : t('Unknown', '未知'))}</td>
                    {#if expert}<td>{queue.queue_ref.id}</td>{/if}
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {/if}
      </section>
    {/if}
  {/if}
  {#if detail}
    {#key model.path}
      <QoSRateEditor item={observation && model.resource.status === 'ready' ? entry : null} {model} {desktop} {locale} />
      <QoSDetachEditor item={observation && model.resource.status === 'ready' ? entry : null} {model} {desktop} {locale} />
      <QoSAttachEditor item={observation && model.resource.status === 'ready' ? entry : null} {model} {desktop} {locale} />
    {/key}
  {/if}
  {#if model.resource.status === 'ready' && entry && observation}
      {#if model.sessionReady && (has(model.session, 'events.read') || has(model.session, 'audit.read'))}
        <div class="actions" aria-label={t('QoS change evidence', 'QoS 变更证据')}>
          {#if has(model.session, 'events.read')}<Link href={`/operations/events?object_id=${entry.id}`}>{t('QoS Events', 'QoS 事件')}</Link>{/if}
          {#if has(model.session, 'audit.read')}<Link href={`/operations/audit?object_id=${entry.id}`}>{t('QoS Audit', 'QoS 审计')}</Link>{/if}
        </div>
      {/if}
      <section class="panel">
        <h3>{t('Linux egress scheduler', 'Linux 出口调度器')}</h3>
        {#if runtime}
          <p>{t(...schedulerLabels[runtime.scheduler])}{runtime.root_kind ? ` · ${runtime.root_kind}` : ''}</p>
          {#if runtimeMessages[runtime.reason]}
            <p>{t(...runtimeMessages[runtime.reason])}</p>
          {:else if runtime.scheduler === 'unavailable'}
            <p>{t('Current kernel evidence is unavailable.', '当前内核观测证据不可用。')}</p>
          {/if}
          {#if expert && runtime.source.observed_at}
            <p>{t('Sampled at', '采样时间')}
              <time datetime={runtime.source.observed_at}>{formatTime(locale, runtime.source.observed_at) ?? runtime.source.observed_at}</time>
            </p>
          {/if}
          {#if installed}
            <dl><dt>{t('Installed maximum rate', '已安装的最大速率')}</dt><dd>{installed.maximum_bps} bit/s</dd></dl>
            <!-- svelte-ignore a11y_no_noninteractive_tabindex (The scroll container must be reachable by keyboard.) -->
            <div class="table-scroll" role="region" aria-label={t('Installed Linux Queue rates', '已安装的 Linux 队列速率')} tabindex="0">
              <table>
                <caption>{t('Installed Linux Queue rates', '已安装的 Linux 队列速率')}</caption>
                <thead><tr><th scope="col">{t('Queue', '队列')}</th><th scope="col">{t('Minimum rate', '最小速率')}</th><th scope="col">{t('Maximum rate', '最大速率')}</th></tr></thead>
                <tbody>
                  {#each installed.queues as queue (queue.queue_id)}
                    <tr>
                      <th scope="row">{queueNumber(queue.queue_id)}</th>
                      <td>{queue.minimum_bps} bit/s</td>
                      <td>{queue.maximum_bps} bit/s</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          {:else if runtime.scheduler === 'observed'}
            <p>{t('Installed class rates are unavailable.', '无法读取已安装队列类别的速率。')}</p>
          {/if}
          {#if runtime.queues.length}
            <!-- svelte-ignore a11y_no_noninteractive_tabindex (The scroll container must be reachable by keyboard.) -->
            <div class="table-scroll" role="region" aria-label={t('Linux Queue counters', 'Linux 队列计数器')} tabindex="0">
              <table>
                <caption>{t('Cumulative Linux Queue counters', 'Linux 队列累计计数')}</caption>
                <thead><tr><th scope="col">{t('Queue', '队列')}</th><th scope="col">{t('Bytes', '字节数')}</th><th scope="col">{t('Packets', '包数')}</th><th scope="col">{t('Drops', '丢包数')}</th></tr></thead>
                <tbody>
                  {#each runtime.queues as queue (queue.queue_id)}
                    <tr>
                      <th scope="row">{queueNumber(queue.queue_id)}</th>
                      <td>{queue.bytes ?? t('Unreported', '未报告')}</td><td>{queue.packets ?? t('Unreported', '未报告')}</td><td>{queue.drops ?? t('Unreported', '未报告')}</td>
                    </tr>
                  {/each}
                </tbody>
              </table>
            </div>
          {/if}
        {:else}
          <p>{t('Current kernel evidence is unavailable.', '当前内核观测证据不可用。')}</p>
        {/if}
      </section>
  {/if}
</section>
