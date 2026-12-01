<script lang="ts">
  import { onDestroy } from 'svelte';
  import type { Session, Token } from '../../clients/typescript/public-v1.generated';
  import { APIError } from './api';
  import { controller, type Model } from './model';
  import { formatTime, label, type Locale } from './preferences';
  import {
    canOperateTokens, canRevokeToken, tokenElevationRemaining, tokenIssueDate,
    tokenIssuePath, tokenRevocationID, tokenScopes, validTokenIssue,
  } from './token-actions';

  let { model, tokens, locale }: { model: Model; tokens: readonly Token[]; locale: Locale } = $props();
  const t = (en: string, zh: string) => label(locale, en, zh);
  let width = $state(window.innerWidth);
  let password = $state('');
  let name = $state('');
  let expiry = $state('');
  let scopes = $state<string[]>([]);
  let selected = $state('');
  let confirmed = $state(false);
  let elevated = $state(false);
  let busy = $state(false);
  let outcome = $state('');
  let failure = $state('');
  let reveal = $state<{ value: string; id: string; identity: string } | null>(null);
  let secretInput: HTMLInputElement | undefined = $state();
  let mounted = true;
  const desktop = $derived(width >= 1100);
  const permitted = $derived(model.sessionReady && canOperateTokens(model.session));
  const locked = $derived(!permitted || !desktop || !elevated || busy || model.busy || !!model.pending || !!reveal);
  const scopeOptions = $derived(tokenScopes(model.session));
  const revocable = $derived(tokens.filter((token) => canRevokeToken(model.session, token)));
  const target = $derived(revocable.find((token) => token.id === selected));
  const identity = $derived(sessionIdentity(model.session));
  const tokenPending = $derived(model.pending?.path === tokenIssuePath || !!model.pending && !!tokenRevocationID(model.pending.path));
  const issuing = $derived({ name: name.trim(), scopes: [...scopes], expires_at: tokenIssueDate(expiry) });
  const issueReady = $derived(validTokenIssue(issuing, model.session));

  function sessionIdentity(session: Session | null) {
    return session ? JSON.stringify([
      session.principal_id, session.csrf_token, session.request_epochs.management, session.effective_capabilities,
    ]) : '';
  }
  function clearSecret() {
    if (secretInput) secretInput.value = '';
    reveal = null;
  }
  onDestroy(() => { mounted = false; clearSecret(); });
  $effect(() => {
    const remaining = tokenElevationRemaining(model.session);
    elevated = remaining > 0;
    if (remaining <= 0) return;
    const timer = window.setTimeout(() => { elevated = false; }, remaining);
    return () => window.clearTimeout(timer);
  });
  $effect(() => {
    if (reveal && (!permitted || !desktop || reveal.identity !== identity)) clearSecret();
  });

  function review(requireDesktop = true) {
    const current = controller.state;
    const expected = sessionIdentity(current.session);
    return () => {
      const state = controller.state;
      return mounted && (!requireDesktop || window.innerWidth >= 1100) && document.visibilityState === 'visible' &&
        state.sessionReady && canOperateTokens(state.session) && state.path === current.path &&
        state.query === current.query && sessionIdentity(state.session) === expected;
    };
  }
  function report(error: unknown) {
    const code = error instanceof APIError ? error.problem.code : undefined;
    failure = typeof code === 'string' && /^[A-Z0-9_]{1,100}$/.test(code) ? code
      : 'TOKEN_OUTCOME_REVIEW_REQUIRED';
  }
  function recoveredIssuance(id: string) {
    selected = id;
    confirmed = false;
    outcome = t(`Token ${id} was issued. Its one-time secret is unavailable.`, `令牌 ${id} 已签发，一次性密钥不可用。`);
  }
  async function recoverToken() {
    if (!permitted || !tokenPending || busy || model.busy) return;
    const active = review(false);
    const issuance = model.pending?.path === tokenIssuePath;
    busy = true;
    outcome = '';
    failure = '';
    try {
      const receipt = await controller.api.recover();
      if (!active()) return;
      if (!['accepted', 'completed'].includes(receipt.state)) failure = 'TOKEN_OUTCOME_REVIEW_REQUIRED';
      else if (receipt.resource_ref?.kind === 'token' && issuance) recoveredIssuance(receipt.resource_ref.id);
      else outcome = t('The original revocation receipt was recovered.', '已恢复原撤销请求回执。');
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      await controller.refresh();
    }
  }
  async function reauthenticate(event: SubmitEvent) {
    event.preventDefault();
    if (!permitted || !desktop || busy || model.busy || model.pending) return;
    const value = password;
    password = '';
    await controller.elevate(value);
  }
  async function issue(event: SubmitEvent) {
    event.preventDefault();
    if (locked || !issueReady) return;
    const active = review();
    const expected = identity;
    const command = issuing;
    busy = true;
    outcome = '';
    failure = '';
    try {
      const token = await controller.api.issueToken(command, active);
      if (!active()) return;
      if (token.secret) reveal = { value: token.secret, id: token.id, identity: expected };
      else recoveredIssuance(token.id);
      name = '';
      expiry = '';
      scopes = [];
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      await controller.refresh();
    }
  }
  async function revoke(event: SubmitEvent) {
    event.preventDefault();
    if (locked || !target || !confirmed) return;
    const active = review();
    const original = target;
    const eligible = () => {
      const state = controller.state;
      const page = state.security.value;
      const row = page?.kind === 'tokens' && page.data.items.find((token) => token.id === original.id);
      return active() && state.security.status === 'ready' && !!row && row.principal_id === original.principal_id &&
        canRevokeToken(state.session, row);
    };
    busy = true;
    outcome = '';
    failure = '';
    try {
      await controller.api.revokeToken(original, eligible);
      if (!active()) return;
      outcome = t('Revocation acknowledged. Refreshing token records.', '撤销请求已确认，正在刷新令牌记录。');
      selected = '';
      confirmed = false;
    } catch (error) {
      if (active()) report(error);
    } finally {
      busy = false;
      await controller.refresh();
    }
  }
  async function copy() {
    const visible = reveal;
    if (!visible || !review()() || sessionIdentity(controller.state.session) !== visible.identity) return;
    try {
      await navigator.clipboard.writeText(visible.value);
      if (reveal === visible) outcome = t('Token copied.', '已复制令牌。');
    } catch {
      if (reveal === visible) outcome = t('Select the token field to copy it manually.', '请选择令牌字段并手动复制。');
    }
  }
</script>

<svelte:window bind:innerWidth={width} onpagehide={clearSecret} />
<svelte:document onvisibilitychange={() => { if (document.visibilityState !== 'visible') clearSecret(); }} />

<section class="panel" aria-labelledby="token-actions-heading">
  <h2 id="token-actions-heading">{t('Token actions', '令牌操作')}</h2>
  {#if permitted && tokenPending}
    <div class="notice">
      <p>{model.pending?.path === tokenIssuePath
        ? t('The original receipt identifies the issued token. A lost secret requires revocation and a new issuance.', '原回执会确认已签发的令牌。若密钥丢失，可撤销该令牌并重新签发。')
        : t('Recover the original revocation before submitting another request.', '请先恢复原撤销请求，再提交新操作。')}</p>
      <button type="button" onclick={recoverToken} disabled={busy || model.busy}>{t('Recover token request', '恢复令牌请求')}</button>
    </div>
  {/if}
  {#if !desktop}
    <p>{t('Use the desktop view to issue or revoke API tokens.', '请在桌面视图签发或撤销 API 令牌。')}</p>
  {:else if !permitted}
    <p>{t('Token actions require permission to recover the original request.', '令牌操作需要恢复原请求的权限。')}</p>
  {:else}
    {#if !elevated}
      <form onsubmit={reauthenticate}>
        <label for="token-password">{t('Password for reauthentication', '重新验证密码')}</label>
        <input id="token-password" type="password" autocomplete="current-password" bind:value={password} required />
        <button type="submit" disabled={busy || model.busy || !!model.pending}>{t('Verify identity', '验证身份')}</button>
      </form>
    {/if}
    {#if reveal}
      <section class="notice" aria-labelledby="token-secret-heading">
        <h3 id="token-secret-heading">{t('One-time token secret', '一次性令牌密钥')}</h3>
        <p>{t('Copy this value before leaving the page.', '离开页面前请复制此值。')}</p>
        <p class="mono">{reveal.id}</p>
        <label for="token-secret-value">{t('Token secret', '令牌密钥')}</label>
        <input id="token-secret-value" class="mono" bind:this={secretInput} value={reveal.value} readonly autocomplete="off" spellcheck="false" />
        <div class="actions">
          <button type="button" onclick={copy}>{t('Copy token', '复制令牌')}</button>
          <button type="button" onclick={clearSecret}>{t('Clear secret', '清除密钥')}</button>
        </div>
      </section>
    {/if}
    <div class="columns">
      <form onsubmit={issue}>
        <fieldset disabled={locked}>
          <legend>{t('Issue API token', '签发 API 令牌')}</legend>
          <label for="token-name">{t('Token name', '令牌名称')}</label>
          <input id="token-name" bind:value={name} maxlength="128" required />
          <label for="token-expiry">{t('Expires in local time', '过期时间（本地时间）')}</label>
          <input id="token-expiry" type="datetime-local" bind:value={expiry} required aria-describedby="token-expiry-range" />
          <small id="token-expiry-range">{t('Choose a future time within 365 days.', '请选择未来 365 天内的时间。')}</small>
          <details>
            <summary>{t('Scopes', '权限范围')} · {new Intl.NumberFormat(locale).format(scopes.length)}</summary>
            {#each scopeOptions as scope (scope)}
              <label class="check mono"><input type="checkbox" bind:group={scopes} value={scope} /> {scope}</label>
            {/each}
          </details>
          <button type="submit" class="primary" disabled={!issueReady}>{t('Issue token', '签发令牌')}</button>
        </fieldset>
      </form>
      <form onsubmit={revoke}>
        <fieldset disabled={locked}>
          <legend>{t('Revoke API token', '撤销 API 令牌')}</legend>
          {#if revocable.length === 0}
            <p>{t('No revocable tokens are visible on this page.', '本页没有可撤销的令牌。')}</p>
          {:else}
            <label for="token-revoke-target">{t('Token to revoke', '待撤销令牌')}</label>
            <select id="token-revoke-target" bind:value={selected} onchange={() => { confirmed = false; }} required>
              <option value="">{t('Choose a token', '选择令牌')}</option>
              {#each revocable as token (token.id)}
                <option value={token.id}>{token.name} · {token.id.slice(0, 8)}</option>
              {/each}
            </select>
            {#if target}
              <p class="muted">{formatTime(locale, target.expires_at)}</p>
              <label class="check"><input type="checkbox" bind:checked={confirmed} />
                {t('Confirm that services using this token will lose access.', '确认使用此令牌的服务将失去访问权限。')}
              </label>
            {/if}
            <button type="submit" disabled={!target || !confirmed}>{t('Revoke token', '撤销令牌')}</button>
          {/if}
        </fieldset>
      </form>
    </div>
  {/if}
  {#if failure}<p class="notice warning" role="alert"><span class="mono">{failure}</span></p>{/if}
  {#if outcome}<p class="notice" role="status">{outcome}</p>{/if}
</section>

<style>
  .columns form { min-width: 0; }
  .columns button, form > button { margin-block-start: 0.75rem; }
  .columns details { margin-block-start: 0.5rem; }
  .columns label { margin-block-end: 0; }
</style>
