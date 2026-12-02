<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { CertificatePage, Session } from '../../clients/typescript/public-v1.generated';
  import { canReadSecurity, tlsRoute } from './administration';
  import { APIError } from './api';
  import Link from './Link.svelte';
  import { controller, type Model } from './model';
  import { has } from './policy';
  import { formatTime, label, type Locale } from './preferences';
  import { tlsEnrollment, tlsEnrollmentAuthority } from './tls-enrollment';
  import {
    checkedTLSActivationJob, checkedTLSCertificate, tlsActionAllowed, tlsCertificatePath,
    tlsLifecycleTarget, type TLSCertificate,
  } from './tls-lifecycle';

  let { model, locale, page, elevated }: {
    model: Model; locale: Locale; page: CertificatePage | null; elevated: boolean;
  } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let width = $state(window.innerWidth);
  const desktop = $derived(width >= 1100);
  const secure = window.isSecureContext && window.location.protocol === 'https:';
  const managed = $derived(tlsEnrollment(page) === 'managed');
  const outstanding = $derived(tlsLifecycleTarget(model.pending?.path ?? ''));
  const writeAuthority = $derived(tlsEnrollmentAuthority(model.session));
  let selected = $state('');
  let reviewed = $state<TLSCertificate | null>(null);
  let activationJob = $state('');
  let jobResult = $state('');
  let confirmed = $state(false);
  let busy = $state(false);
  let failure = $state('');
  let message = $state('');
  let mounted = true;
  let serial = 0;
  const action = $derived(reviewed?.state === 'awaiting-confirmation' ? 'confirm' : 'activate');
  const eligible = $derived(!!reviewed && tlsActionAllowed(reviewed, action, model.session));
  const writeBlocked = $derived(!managed || !desktop || !secure || !elevated || !writeAuthority ||
    busy || model.busy || !!model.pending);

  function discard() {
    serial += 1;
    reviewed = null;
    confirmed = false;
    activationJob = '';
    jobResult = '';
  }
  onDestroy(() => { mounted = false; discard(); });
  function actor(session: Session | null) {
    return canReadSecurity(session, 'certificates') && session
      ? JSON.stringify([session.principal_id, session.csrf_token, session.request_epochs.management]) : '';
  }
  let lastActor = '';
  $effect(() => {
    const id = actor(model.session);
    if (!model.sessionReady || lastActor && id !== lastActor) discard();
    lastActor = id;
  });

  function stillCurrent(write: boolean) {
    const start = controller.state;
    const expected = actor(start.session);
    const request = serial;
    return () => {
      const current = controller.state;
      const enrollment = current.security.value;
      return mounted && serial === request && secure && document.visibilityState === 'visible' &&
        current.sessionReady && !!expected && actor(current.session) === expected &&
        current.path === tlsRoute && current.query === start.query &&
        (!write || window.innerWidth >= 1100 && !!tlsEnrollmentAuthority(current.session) &&
          current.security.status === 'ready' && enrollment?.kind === 'certificates' &&
          tlsEnrollment(enrollment.data) === 'managed');
    };
  }

  function report(error: unknown) {
    const code = error instanceof APIError ? error.problem.code : error instanceof Error ? error.message : '';
    if (code === 'TLS_FRESH_CONNECTION_REQUIRED') {
      failure = t('Confirmation requires a connection serving this certificate. Reconnect at the trusted HTTPS address and review again.',
        '确认需要使用当前候选证书的连接，请通过受信任的 HTTPS 地址重新连接后审阅。');
    } else if (code === 'PRECONDITION_FAILED' || code === 'TLS_REVIEW_CHANGED') {
      failure = t('The certificate review or access changed. Review current evidence before submitting again.',
        '证书审阅内容或授权已变更，请核对当前证据后重新提交。');
    } else if (code === 'TLS_ACTIVATION_CONFLICT' || code === 'MANAGEMENT_RESTART_IN_PROGRESS' || code === 'TLS_CANDIDATE_EXPIRED') {
      failure = t('The service declined this trial. Review the active trial, certificate lifetime and service state.',
        '服务拒绝开启试用，请核对当前试用、证书有效期和服务状态。');
    } else {
      failure = t('The result could not be verified. Use the original receipt when a request is pending.',
        '无法核实结果。若存在待处理请求，请查询原回执。');
    }
  }
  async function readReview(id: string, active: () => boolean) {
    const path = tlsCertificatePath(id);
    if (!path) return;
    const item = checkedTLSCertificate(await controller.api.read(path), id);
    if (!active()) return;
    if (!item) throw new Error('TLS_REVIEW_CHANGED');
    reviewed = item;
    confirmed = false;
    activationJob = item.trialJob ?? activationJob;
    jobResult = '';
    const job = activationJob;
    if (!job) return;
    if (!has(controller.state.session, 'jobs.read')) {
      jobResult = 'withheld';
      return;
    }
    try {
      const evidence = checkedTLSActivationJob(await controller.api.read('/jobs/' + job), job, id);
      if (active() && has(controller.state.session, 'jobs.read')) jobResult = evidence ?? 'unavailable';
    } catch {
      if (active()) jobResult = 'unavailable';
    }
  }
  async function review() {
    const id = selected;
    const active = stillCurrent(false);
    if (!id || !active() || busy || model.busy) return;
    busy = true;
    reviewed = null;
    confirmed = false;
    failure = '';
    message = '';
    try {
      await readReview(id, active);
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
    }
  }
  async function submit(event: SubmitEvent) {
    event.preventDefault();
    const active = stillCurrent(true);
    const target = reviewed;
    const operation = action;
    if (!target || !confirmed || !eligible || writeBlocked || !active()) return;
    busy = true;
    confirmed = false;
    failure = '';
    message = '';
    reviewed = null;
    try {
      const result = await controller.api.changeTLSCertificate(target, operation, active);
      if (!active()) return;
      if (operation === 'activate') activationJob = result.job_id;
      message = operation === 'activate'
        ? t('Trial request recorded. Review the current connection and deadline.', '已记录试用请求，请审阅当前连接和截止时间。')
        : t('Confirmation request recorded. Read the certificate and activation Job for the current result.',
          '已记录确认请求，请读取证书和激活任务核实结果。');
      await readReview(target.id, active);
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      await controller.refresh();
    }
  }
  async function recover() {
    const pending = model.pending;
    const target = outstanding;
    const active = stillCurrent(false);
    if (!pending || !target || !active() || !writeAuthority || busy || model.busy) return;
    busy = true;
    failure = '';
    message = '';
    selected = target.id;
    reviewed = null;
    confirmed = false;
    activationJob = '';
    jobResult = '';
    try {
      const receipt = await controller.api.recoverTLSCandidate(pending, active);
      if (!active()) return;
      if (receipt.state === 'completed' || target.action === 'activate' && receipt.state === 'accepted') {
        if (target.action === 'activate' && receipt.job_ref) activationJob = receipt.job_ref.id;
        message = t('Recovered the original certificate request.', '已恢复原证书请求。');
        await readReview(target.id, active);
      } else report(null);
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      await controller.refresh();
    }
  }
</script>

<svelte:window bind:innerWidth={width} onpagehide={discard} />
<svelte:document onvisibilitychange={() => { if (document.visibilityState !== 'visible') discard(); }} />

{#if managed || outstanding}
  <section class="panel" aria-labelledby="tls-review-heading">
    <h2 id="tls-review-heading">{t('Certificate activation', '证书激活')}</h2>
    {#if outstanding && writeAuthority && secure}
      <button type="button" onclick={recover} disabled={busy || model.busy}>
        {t('Recover original activation or confirmation request', '恢复原激活或确认请求')}
      </button>
    {/if}
    {#if managed}
      <form onsubmit={submit}>
        <label for="tls-review-target">{t('Certificate to review', '待审阅证书')}</label>
        <select id="tls-review-target" bind:value={selected} disabled={busy}
          onchange={() => { discard(); message = ''; failure = ''; }}>
          <option value="">{t('Choose a certificate', '选择证书')}</option>
          {#each page?.items ?? [] as item (item.id)}
            <option value={item.id}>{item.hostname} · {item.id}</option>
          {/each}
        </select>
        <button type="button" onclick={review} disabled={!selected || busy || model.busy}>
          {t('Review current certificate', '审阅当前证书')}
        </button>
        {#if reviewed}
          <dl>
            <dt>{t('Hostname', '主机名')}</dt><dd>{reviewed.hostname}</dd>
            <dt>{t('Certificate state', '证书状态')}</dt><dd>{reviewed.state}</dd>
            <dt>{t('SHA-256 fingerprint', 'SHA-256 指纹')}</dt><dd class="mono">{reviewed.fingerprint}</dd>
            <dt>{t('Valid until', '有效期至')}</dt><dd>{formatTime(locale, reviewed.notAfter)}</dd>
            {#if reviewed.trialDeadline}
              <dt>{t('Confirmation deadline', '确认截止时间')}</dt><dd>{formatTime(locale, reviewed.trialDeadline)}</dd>
            {/if}
          </dl>
          {#if jobResult === 'withheld'}
            <p>{t('The current account cannot read the activation Job.', '当前账号无权查看激活任务。')}</p>
          {:else if jobResult === 'unavailable'}
            <p>{t('Activation Job evidence is unavailable for this account.', '当前账号无法获取激活任务证据。')}</p>
          {:else if jobResult && activationJob}
            <p><Link href={'/operations/jobs/' + activationJob}>{t('Activation Job', '激活任务')}</Link> · {jobResult}</p>
          {/if}
          {#if reviewed.state === 'awaiting-confirmation'}
            {#if reviewed.servedOnConnection === true}
              <p>{t('The service used this certificate on the review connection. Confirmation checks its own connection.',
                '审阅连接使用了此证书。确认时服务会核验确认请求自己的连接。')}</p>
            {:else}
              <p>{t('Reconnect at the trusted HTTPS address and review again to confirm this trial.',
                '请通过受信任的 HTTPS 地址重新连接并审阅，再确认本次试用。')}</p>
            {/if}
          {/if}
          {#if desktop && secure && writeAuthority && (eligible || reviewed.state === 'awaiting-confirmation')}
            <label class="check">
              <input type="checkbox" bind:checked={confirmed} disabled={writeBlocked || !eligible} />
              {action === 'confirm'
                ? t('Confirm this certificate for the management service.', '确认将此证书用于管理服务。')
                : t('Start the trial for this reviewed certificate.', '为此已审阅证书开启试用。')}
            </label>
            <button class="primary" type="submit" disabled={writeBlocked || !eligible || !confirmed}>
              {action === 'confirm' ? t('Confirm certificate', '确认证书') : t('Start certificate trial', '开启证书试用')}
            </button>
          {:else if !desktop}
            <p>{t('Certificate activation and confirmation require the desktop view.', '证书激活和确认需要使用桌面视图。')}</p>
          {:else if !writeAuthority}
            <p>{t('Certificate changes require permission to recover their original requests.', '证书变更需要恢复原请求的权限。')}</p>
          {/if}
        {/if}
      </form>
    {/if}
    {#if busy}<p role="status">{t('Waiting for certificate evidence…', '正在等待证书证据…')}</p>{/if}
    {#if failure}<p class="notice warning" role="alert">{failure}</p>{/if}
    {#if message}<p class="notice" role="status">{message}</p>{/if}
  </section>
{/if}
