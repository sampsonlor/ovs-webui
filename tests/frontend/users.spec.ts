import { expect, request as requestContext, test, type APIRequestContext, type Locator, type Page } from '@playwright/test';
import { randomBytes, randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import type { Accepted, Problem, RolePage, Session, TokenCreated, User } from '../../clients/typescript/public-v1.generated';
import { requestID } from '../../frontend/src/api';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires actual isolated Go/OVS services.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));

async function privateStep<T>(step: string, run: () => Promise<T>): Promise<T> {
  try {
    return await run();
  } catch {
    // Playwright exceptions can contain API headers or typed input values.
    throw new Error(step + ' failed.');
  }
}

function fillPassword(field: Locator, value: string) {
  return privateStep('Enter fixture password', () => field.fill(value));
}

async function signIn(page: Page, account: string) {
  await page.getByLabel('Username', { exact: true }).fill(account);
  await fillPassword(page.getByLabel('Password', { exact: true }), fixture.accounts[account]);
  const login = page.waitForResponse((response) =>
    response.request().method() === 'POST' && response.url().endsWith('/api/v1/sessions'));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await login).status()).toBe(201);
}

test.use({ screenshot: 'off', trace: 'off', video: 'off' });

test('creates a local Reader and reviews each concrete revision to disable and enable the same account', async ({ page }) => {
  const account = 'browser-page-admin';
  const username = 'user-ui-' + randomUUID().slice(0, 8);
  const route = fixture.origin + '/admin/access/users?filter=' + username;
  const apiPath = '/api/v1/users';
  const when = (path: string, method: string) => page.waitForResponse((response) =>
    new URL(response.url()).pathname === path && response.request().method() === method);
  const actions = page.getByRole('region', { name: 'User administration', exact: true });
  const password = actions.getByLabel('Initial password', { exact: true });
  const create = actions.getByRole('button', { name: 'Create user', exact: true });

  expect((await page.goto(route))?.status()).toBe(200);
  await signIn(page, account);
  await expect(create).toBeDisabled();
  const elevation = when('/api/v1/session/reauthentication', 'POST');
  await fillPassword(actions.getByLabel('Password for reauthentication', { exact: true }), fixture.accounts[account]);
  await actions.getByRole('button', { name: 'Verify identity', exact: true }).click();
  expect((await elevation).status()).toBe(200);
  await expect(password).toBeEnabled();

  await actions.getByText(/^Initial roles · 0$/).click();
  await actions.getByLabel('Find assignable roles', { exact: true }).fill('Reader');
  const roles = when('/api/v1/roles', 'GET');
  await actions.getByRole('button', { name: 'Find roles', exact: true }).click();
  const roleReply = await roles;
  expect(roleReply.status()).toBe(200);
  const rolePage: RolePage = await roleReply.json();
  const reader = rolePage.items.find((role) => role.name === 'Reader');
  expect(reader?.id).toBeTruthy();
  await actions.getByRole('checkbox', { name: 'Reader', exact: true }).check();

  await actions.getByLabel('New username', { exact: true }).fill(username);
  await fillPassword(password, randomBytes(24).toString('base64url'));
  const creation = when(apiPath, 'POST');
  await create.click();
  const created = await creation;
  expect(created.status()).toBe(202);
  const receipt: Accepted = await created.json();
  expect(receipt.resource_ref?.kind).toBe('user');
  const id = receipt.resource_ref?.id ?? '';
  expect(id).toMatch(/^[0-9a-f-]{36}$/);
  await expect.poll(() => password.evaluate((input: HTMLInputElement) => input.value === '')).toBe(true);
  await expect(actions.getByText('User ' + id + ' created. Refreshing user records.', { exact: true })).toBeVisible();
  const row = page.getByRole('row').filter({ has: page.getByRole('rowheader', { name: username, exact: true }) });
  await expect(row.getByRole('cell', { name: 'Enabled', exact: true })).toBeVisible();
  await actions.getByLabel('Account to review', { exact: true }).selectOption(id);

  const resource = apiPath + '/' + id;
  let previousRevision = '';
  for (const disabled of [true, false]) {
    const review = when(resource, 'GET');
    await actions.getByRole('button', { name: 'Review current account', exact: true }).click();
    const reviewed = await review;
    expect(reviewed.status()).toBe(200);
    const original: User = await reviewed.json();
    expect(original.disabled).toBe(!disabled);
    expect(original.role_ids).toEqual([reader?.id]);
    expect(original.revision).not.toBe(previousRevision);
    previousRevision = original.revision;

    const label = disabled ? 'Disable account' : 'Enable account';
    const submit = actions.getByRole('button', { name: label, exact: true });
    await expect(submit).toBeDisabled();
    const confirmation = disabled
      ? 'Confirm disabling this account and invalidating its sessions and tokens.'
      : 'Confirm enabling this account.';
    await actions.getByRole('checkbox', { name: confirmation, exact: true }).check();
    const change = when(resource, 'PATCH');
    await submit.click();
    const changed = await change;
    expect(changed.status()).toBe(202);
    expect(changed.request().headers()['if-match']).toBe('"' + original.revision + '"');
    const accepted: Accepted = await changed.json();
    expect(accepted.resource_ref).toMatchObject({ kind: 'user', id });
    await expect(row.getByRole('cell', { name: disabled ? 'Disabled' : 'Enabled', exact: true })).toBeVisible();
    const current = await page.request.get(fixture.origin + resource);
    expect(current.status()).toBe(200);
    const updated: User = await current.json();
    expect(updated.disabled).toBe(disabled);
    expect(updated.role_ids).toEqual(original.role_ids);
    expect(updated.revision).not.toBe(original.revision);
  }

  await page.setViewportSize({ width: 390, height: 844 });
  await expect(row.getByRole('cell', { name: 'Enabled', exact: true })).toBeVisible();
  await expect(actions.getByText('Use the desktop view to create users or change account status.', { exact: true })).toBeVisible();
  await expect(create).toHaveCount(0);
});

function userResponse(page: Page, method: string, path: string) {
  return page.waitForResponse((response) =>
    response.request().method() === method && new URL(response.url()).pathname === path);
}

async function reviewAccount(page: Page, actor: string, username: string) {
  const route = fixture.origin + '/admin/access/users?filter=' + encodeURIComponent(username);
  expect((await page.goto(route))?.status()).toBe(200);
  await signIn(page, actor);
  const actions = page.getByRole('region', { name: 'User administration', exact: true });
  await fillPassword(actions.getByLabel('Password for reauthentication', { exact: true }), fixture.accounts[actor]);
  const elevation = userResponse(page, 'POST', '/api/v1/session/reauthentication');
  await actions.getByRole('button', { name: 'Verify identity', exact: true }).click();
  expect((await elevation).status()).toBe(200);
  await actions.getByLabel('Account to review', { exact: true }).selectOption({ label: username });
  const pending = page.waitForResponse((response) =>
    response.request().method() === 'GET' && /^\/api\/v1\/users\/[^/]+$/.test(new URL(response.url()).pathname));
  await actions.getByRole('button', { name: 'Review current account', exact: true }).click();
  const reviewed = await pending;
  expect(reviewed.status()).toBe(200);
  const original: User = await reviewed.json();
  expect(original.username).toBe(username);
  return { actions, original, resource: '/api/v1/users/' + original.id };
}

async function fixtureRequest() {
  const origin = new URL(fixture.origin);
  if (origin.protocol !== 'https:' || origin.hostname !== '127.0.0.1')
    throw new Error('Expected a private HTTPS loopback fixture.');
  return requestContext.newContext({ baseURL: origin.origin, ignoreHTTPSErrors: true });
}

function fixtureLogin(ctx: APIRequestContext, username: string, password: string) {
  return privateStep('Authenticate isolated target account', () => ctx.post('/api/v1/sessions', {
    headers: { Origin: fixture.origin }, data: { provider: 'local', username, password },
  }));
}

async function currentFixtureSession(ctx: APIRequestContext): Promise<Session> {
  const response = await privateStep('Read target session', () => ctx.get('/api/v1/session'));
  expect(response.status()).toBe(200);
  return privateStep('Decode target session', () => response.json());
}

test('rejects a stale role review and applies a fresh review while preserving the account and Operator authorization', async ({ page }) => {
  const username = 'browser-user-role-target';
  const { actions, original, resource } = await reviewAccount(page, 'browser-user-roles-admin', username);
  expect(original.disabled).toBe(false);
  const capabilities = actions.locator('details').filter({
    hasText: 'Capabilities for new sessions',
  });
  await capabilities.getByText('Capabilities for new sessions', { exact: true }).click();
  await expect(capabilities.getByText('inventory.read', { exact: true })).toBeVisible();
  await expect(capabilities.getByText('diagnostics.active', { exact: true })).toHaveCount(0);
  const save = actions.getByRole('button', { name: 'Save role assignments', exact: true });
  async function prepareRoleReplacement() {
    await actions.getByRole('button', { name: 'Edit role assignments', exact: true }).click();
    const catalog = userResponse(page, 'GET', '/api/v1/roles');
    await actions.getByRole('button', { name: 'Find roles for account', exact: true }).click();
    const catalogReply = await catalog;
    expect(catalogReply.status()).toBe(200);
    const roles: RolePage = await catalogReply.json();
    const reader = roles.items.find((role) => role.name === 'Reader');
    const operator = roles.items.find((role) => role.name === 'Operator');
    if (!reader || !operator) throw new Error('Fixture did not return the Reader and Operator roles.');
    expect(original.role_ids).toEqual([reader.id]);
    const previous = actions.getByRole('checkbox', { name: 'Reader', exact: true });
    await expect(previous).toBeChecked();
    await previous.uncheck();
    await actions.getByRole('checkbox', { name: 'Operator', exact: true }).check();
    await expect(save).toBeDisabled();
    await actions.getByRole('checkbox', { name: 'Confirm replacing these role assignments.', exact: true }).check();
    return { reader, operator };
  }
  await prepareRoleReplacement();

  // Independently advance only this synthetic user's revision through the public
  // API. Its reviewed role IDs and enabled status are intentionally preserved.
  const actor = await privateStep('Read elevated fixture administrator', () =>
    page.request.get(fixture.origin + '/api/v1/session'));
  expect(actor.status()).toBe(200);
  const session: Session = await privateStep('Decode fixture administrator session', () => actor.json());
  const bumpID = requestID();
  const advanced = await privateStep('Advance the reviewed fixture revision', () =>
    page.request.patch(fixture.origin + resource, {
      headers: {
        Origin: fixture.origin, 'X-OVS-CSRF-Token': session.csrf_token,
        'Idempotency-Key': bumpID, 'X-OVS-Request-Epoch': session.request_epochs.management,
        'If-Match': '"' + original.revision + '"',
      },
      data: { request_id: bumpID, disabled: original.disabled, role_ids: original.role_ids },
    }));
  expect(advanced.status()).toBe(202);
  const prevented = userResponse(page, 'PATCH', resource);
  await save.click();
  const stale = await prevented;
  expect(stale.status()).toBe(412);
  expect(stale.headers()['content-type']).toContain('application/problem+json');
  const staleHeaders = stale.request().headers();
  const staleID = stale.request().postDataJSON().request_id;
  expect(staleID).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
  expect(staleID).not.toBe(bumpID);
  expect(staleHeaders['if-match']).toBe('"' + original.revision + '"');
  expect(staleHeaders['idempotency-key']).toBe(staleID);
  const problem: Problem = await stale.json();
  expect(problem).toMatchObject({
    code: 'PRECONDITION_FAILED', command_effect: 'not-started',
    request_id: staleID, request_domain: 'management',
  });
  await expect(actions.getByRole('alert')).toContainText('The account changed. Review its current record before submitting again.');
  await expect(save).toHaveCount(0);
  await expect(actions.getByRole('button', { name: 'Recover user request', exact: true })).toHaveCount(0);

  const review = userResponse(page, 'GET', resource);
  await actions.getByRole('button', { name: 'Review current account', exact: true }).click();
  const reread = await review;
  expect(reread.status()).toBe(200);
  const current: User = await reread.json();
  expect(current).toMatchObject({ id: original.id, disabled: original.disabled, role_ids: original.role_ids });
  expect(current.revision).not.toBe(original.revision);

  const { reader, operator } = await prepareRoleReplacement();
  const change = userResponse(page, 'PATCH', resource);
  await save.click();
  const changed = await change;
  expect(changed.status()).toBe(202);
  expect(changed.request().headers()['if-match']).toBe('"' + current.revision + '"');
  const accepted: Accepted = await changed.json();
  expect(accepted.resource_ref).toEqual({ kind: 'user', id: original.id });
  await expect(actions.getByText('Role assignments updated. Refreshing user records.', { exact: true })).toBeVisible();
  const persisted = await page.request.get(fixture.origin + resource);
  expect(persisted.status()).toBe(200);
  const updated: User = await persisted.json();
  expect(updated.id).toBe(original.id);
  expect(updated.disabled).toBe(original.disabled);
  expect(updated.role_ids).toEqual([operator.id]);
  expect(updated.revision).not.toBe(current.revision);
  expect(updated.new_session_capabilities).toContain('diagnostics.active');

  const target = await fixtureRequest();
  try {
    expect((await fixtureLogin(target, username, fixture.accounts[username])).status()).toBe(201);
    const targetSession = await currentFixtureSession(target);
    expect(targetSession.principal_id).toBe(original.id);
    expect(targetSession.effective_capabilities).toContain('diagnostics.active');
    expect(targetSession.effective_capabilities).toEqual(updated.new_session_capabilities);
    expect(reader.capabilities).not.toContain('diagnostics.active');
  } finally {
    await target.dispose();
  }
});

test('administrator password reset preserves the target account and revokes its session and API token', async ({ page }) => {
  const username = 'browser-user-password-target';
  const originalPassword = fixture.accounts[username];
  const replacement = randomBytes(24).toString('base64url');
  const target = await fixtureRequest();
  const bearer = await fixtureRequest();
  const fresh = await fixtureRequest();
  try {
    expect((await fixtureLogin(target, username, originalPassword)).status()).toBe(201);
    const old = await currentFixtureSession(target);
    const security = { Origin: fixture.origin, 'X-OVS-CSRF-Token': old.csrf_token };
    const elevated = await privateStep('Elevate isolated target account', () => target.post('/api/v1/session/reauthentication', {
      headers: security, data: { password: originalPassword },
    }));
    expect(elevated.status()).toBe(200);
    const id = requestID();
    const issued = await privateStep('Issue isolated target token', () => target.post('/api/v1/tokens', {
      headers: { ...security, 'Idempotency-Key': id, 'X-OVS-Request-Epoch': old.request_epochs.management },
      data: { request_id: id, name: 'Synthetic password-reset token', scopes: ['state.read', 'inventory.read'],
        expires_at: new Date(Date.now() + 3600_000).toISOString() },
    }));
    expect(issued.status()).toBe(201);
    const token: TokenCreated = await privateStep('Decode issued target token', () => issued.json());
    expect(token.secret_available && !!token.secret).toBe(true);
    const useToken = () => privateStep('Read with isolated target token', () => bearer.get('/api/v1/ports?limit=1', {
      headers: { Authorization: 'Bearer ' + token.secret },
    }));
    expect((await useToken()).status()).toBe(200);

    const { actions, original, resource } = await reviewAccount(page, 'browser-user-password-admin', username);
    expect(original.id).toBe(old.principal_id);
    expect(original.disabled).toBe(false);
    await actions.getByRole('button', { name: 'Reset account password', exact: true }).click();
    const password = actions.getByLabel('New account password', { exact: true });
    await fillPassword(password, replacement);
    const submit = actions.getByRole('button', { name: 'Reset password', exact: true });
    await expect(submit).toBeDisabled();
    await actions.getByRole('checkbox', { name: 'Confirm resetting the password and invalidating sessions and tokens.', exact: true }).check();
    const reset = userResponse(page, 'POST', resource + '/password');
    await submit.click();
    const changed = await reset;
    expect(changed.status()).toBe(202);
    expect(changed.request().headers()['if-match']).toBe('"' + original.revision + '"');
    const accepted: Accepted = await privateStep('Decode password reset acknowledgement', () => changed.json());
    expect(JSON.stringify(accepted).includes(replacement)).toBe(false);
    expect(accepted.resource_ref).toEqual({ kind: 'user', id: original.id });
    await expect(actions.getByText('Password reset. Refreshing user records.', { exact: true })).toBeVisible();
    await expect.poll(async () => await password.count() === 0 ||
      password.evaluate((input: HTMLInputElement) => input.value === '')).toBe(true);

    const persisted = await page.request.get(fixture.origin + resource);
    expect(persisted.status()).toBe(200);
    const updated: User = await persisted.json();
    expect(updated.disabled).toBe(original.disabled);
    expect(updated.role_ids).toEqual(original.role_ids);
    expect(updated.revision).not.toBe(original.revision);
    const invalidated = await privateStep('Read revoked target session', () => target.get('/api/v1/session'));
    expect(invalidated.status()).toBe(401);
    expect((await useToken()).status()).toBe(401);
    expect((await fixtureLogin(fresh, username, originalPassword)).status()).toBe(401);
    expect((await fixtureLogin(fresh, username, replacement)).status()).toBe(201);
    const current = await currentFixtureSession(fresh);
    expect(current.principal_id).toBe(original.id);
    expect(current.effective_capabilities).toEqual(old.effective_capabilities);
  } finally {
    await Promise.all([target.dispose(), bearer.dispose(), fresh.dispose()]);
  }
});
