import { expect, test, type Page } from '@playwright/test';
import { randomBytes, randomUUID } from 'node:crypto';
import { readFileSync } from 'node:fs';
import type { Accepted, RolePage, User } from '../../clients/typescript/public-v1.generated';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires actual isolated Go/OVS services.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));

async function signIn(page: Page, account: string) {
  await page.getByLabel('Username', { exact: true }).fill(account);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[account]);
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
  await actions.getByLabel('Password for reauthentication', { exact: true }).fill(fixture.accounts[account]);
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
  await password.fill(randomBytes(24).toString('base64url'));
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
