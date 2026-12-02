<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { CertificatePage } from '../../clients/typescript/public-v1.generated';
  import { securityURL, tlsRoute } from './administration';
  import { APIError } from './api';
  import Link from './Link.svelte';
  import TLSLifecycle from './TLSLifecycle.svelte';
  import { controller, type Model } from './model';
  import { label, type Locale } from './preferences';
  import { tokenElevationRemaining } from './token-actions';
  import { tlsEnrollment, tlsEnrollmentAuthority, tlsEnrollmentPath, validPEMSize } from './tls-enrollment';

  let { model, locale, page }: { model: Model; locale: Locale; page: CertificatePage | null } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let width = $state(window.innerWidth);
  const desktop = $derived(width >= 1100);
  const secure = window.isSecureContext && window.location.protocol === 'https:';
  const mode = $derived(tlsEnrollment(page));
  const authority = $derived(model.sessionReady ? tlsEnrollmentAuthority(model.session) : null);
  let mounted = true;
  let generation = 0;
  let lastAuthority: string | null = null;
  let elevated = $state(false);
  let busy = $state(false);
  let approved = $state(false);
  let filesSelected = $state(false);
  let failure = $state('');
  let resultID = $state('');
  let password = $state('');
  let chainInput: HTMLInputElement | undefined = $state();
  let keyInput: HTMLInputElement | undefined = $state();
  let passwordInput: HTMLInputElement | undefined = $state();
  const outstanding = $derived(model.pending?.path === tlsEnrollmentPath);

  function clearFiles() {
    if (chainInput) chainInput.value = '';
    if (keyInput) keyInput.value = '';
    filesSelected = false;
    approved = false;
  }
  function clearPassword() {
    if (passwordInput) passwordInput.value = '';
    password = '';
  }
  function invalidateForm() {
    generation += 1;
    clearPassword();
    clearFiles();
  }
  onDestroy(() => { mounted = false; invalidateForm(); });
  $effect(() => {
    if (!authority || !desktop || !secure || page && mode !== 'managed' || lastAuthority && lastAuthority !== authority)
      invalidateForm();
    lastAuthority = authority;
  });
  $effect(() => {
    const remaining = tokenElevationRemaining(model.session);
    elevated = remaining > 0;
    if (remaining <= 0) return;
    const timer = window.setTimeout(() => { elevated = false; invalidateForm(); }, remaining);
    return () => window.clearTimeout(timer);
  });

  function currentReview(write: boolean) {
    const start = controller.state;
    const identity = tlsEnrollmentAuthority(start.session);
    const stamp = generation;
    return () => {
      const current = controller.state;
      return mounted && secure && stamp === generation && !!identity &&
        document.visibilityState === 'visible' && current.sessionReady &&
        current.path === tlsRoute && current.query === start.query &&
        tlsEnrollmentAuthority(current.session) === identity &&
        (!write || window.innerWidth >= 1100 && current.security.value?.kind === 'certificates' &&
          current.security.status === 'ready' && tlsEnrollment(current.security.value.data) === 'managed');
    };
  }
  function selectedFiles() {
    const chain = chainInput?.files?.[0];
    const key = keyInput?.files?.[0];
    return chain && key && validPEMSize(chain.size) && validPEMSize(key.size) ? { chain, key } : null;
  }
  function fileChanged() {
    approved = false;
    filesSelected = !!selectedFiles();
  }
  function report(error: unknown) {
    const code = error instanceof APIError ? error.problem.code : undefined;
    failure = code === 'TLS_CANDIDATE_INVALID'
      ? t('Certificate validation failed. Review the chain, hostname, trust and matching private key.',
          '证书验证失败，请核对证书链、主机名、信任链和匹配的私钥。')
      : t('The request could not be verified. Recover its original receipt if one is pending.',
          '无法核实请求。如果有待处理请求，请恢复其原回执。');
  }
  async function authenticate(event: SubmitEvent) {
    event.preventDefault();
    if (busy || model.busy || model.pending || !currentReview(true)()) return;
    const secret = password;
    clearPassword();
    await controller.elevate(secret);
  }
  async function enroll(event: SubmitEvent) {
    event.preventDefault();
    const active = currentReview(true);
    const selected = selectedFiles();
    if (!active() || !selected || !approved || !elevated || busy || model.busy || model.pending) return;
    busy = true;
    failure = '';
    resultID = '';
    clearFiles();
    try {
      const decoder = new TextDecoder('utf-8', { fatal: true });
      const [certificate, key] = await Promise.all([selected.chain.arrayBuffer(), selected.key.arrayBuffer()]);
      if (!active()) return;
      const result = await controller.api.createTLSCandidate({
        certificate_pem: decoder.decode(certificate), private_key_pem: decoder.decode(key),
      }, active);
      if (active()) resultID = result.resource_ref.id;
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      await controller.refresh();
    }
  }
  async function recover() {
    const active = currentReview(false);
    const pending = model.pending;
    if (!outstanding || !pending || !active() || busy || model.busy) return;
    busy = true;
    failure = '';
    resultID = '';
    try {
      const receipt = await controller.api.recoverTLSCandidate(pending, active);
      if (!active()) return;
      if (receipt.state === 'completed' && receipt.resource_ref?.kind === 'certificate') resultID = receipt.resource_ref.id;
      else report(null);
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      await controller.refresh();
    }
  }
</script>

<svelte:window bind:innerWidth={width} onpagehide={invalidateForm} />
<svelte:document onvisibilitychange={() => { if (document.visibilityState !== 'visible') invalidateForm(); }} />

<section class="panel" aria-labelledby="tls-enrollment-heading">
  <h2 id="tls-enrollment-heading">{t('Certificate enrollment', '证书登记')}</h2>
  {#if outstanding && authority && secure}
    <button type="button" onclick={recover} disabled={busy || model.busy}>
      {t('Recover original certificate request', '恢复原证书请求')}
    </button>
  {/if}
  {#if !secure}
    <p>{t('Certificate enrollment requires the trusted HTTPS management address.', '证书登记需要受信任的 HTTPS 管理地址。')}</p>
  {:else if !desktop}
    <p>{t('Use the desktop view to enroll a certificate candidate.', '请在桌面视图登记候选证书。')}</p>
  {:else if mode === 'static'}
    <p>{t('This service uses a certificate configured on the host.', '此服务使用在主机上配置的证书。')}</p>
  {:else if mode !== 'managed'}
    <p>{t('Managed certificate enrollment is unavailable.', '托管证书登记不可用。')}</p>
  {:else if !authority}
    <p>{t('Certificate enrollment requires permission to recover the original request.', '证书登记需要恢复原请求的权限。')}</p>
  {:else}
    <p>{t('The service validates the PEM chain and matching key and creates a candidate for review.',
          '服务会校验 PEM 证书链和匹配的私钥，并创建候选证书供审阅。')}</p>
    {#if !elevated}
      <form onsubmit={authenticate}>
        <label for="tls-enrollment-password">{t('Password for reauthentication', '重新验证密码')}</label>
        <input id="tls-enrollment-password" type="password" autocomplete="current-password"
          bind:this={passwordInput} bind:value={password} required />
        <button type="submit" disabled={busy || model.busy || !!model.pending}>{t('Verify identity', '验证身份')}</button>
      </form>
    {:else}
      <form onsubmit={enroll}>
        <fieldset disabled={busy || model.busy || !!model.pending}>
          <legend>{t('New certificate candidate', '新候选证书')}</legend>
          <p id="tls-file-limits">{t('Use PEM files up to 64 KiB each.', '请使用单个不超过 64 KiB 的 PEM 文件。')}</p>
          <label for="tls-enrollment-chain">{t('Certificate chain file', '证书链文件')}</label>
          <input id="tls-enrollment-chain" type="file" aria-describedby="tls-file-limits"
            bind:this={chainInput} onchange={fileChanged} required />
          <label for="tls-enrollment-key">{t('Private key file', '私钥文件')}</label>
          <input id="tls-enrollment-key" type="file" aria-describedby="tls-file-limits"
            bind:this={keyInput} onchange={fileChanged} required />
          <label class="check">
            <input type="checkbox" bind:checked={approved} />
            {t('Confirm sending these files to this management service.', '确认将这些文件发送到此管理服务。')}
          </label>
          <button class="primary" type="submit" disabled={!approved || !filesSelected}>
            {t('Validate and create candidate', '校验并创建候选证书')}
          </button>
        </fieldset>
      </form>
    {/if}
  {/if}
  {#if busy}<p role="status">{t('Waiting for the management service…', '正在等待管理服务…')}</p>{/if}
  {#if failure}<p class="notice warning" role="alert">{failure}</p>{/if}
  {#if resultID}
    <p class="notice" role="status">{t('Certificate candidate recorded.', '已记录候选证书。')}</p>
    <Link href={securityURL('certificates', resultID)}>{t('Review certificate record', '审阅证书记录')}</Link>
  {/if}
</section>

<TLSLifecycle {model} {locale} {page} {elevated} />
