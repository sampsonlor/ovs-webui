import { expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires actual isolated Go/OVS services.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));

// A failure during one-time display must not capture credential material.
test.use({ screenshot: 'off', trace: 'off', video: 'off' });

test('API tokens use desktop reauthentication, one-time issue evidence and exact revocation', async ({ page }) => {
  const account = 'browser-page-reader';
  const tokenName = 'browser-issued-' + Date.now();
  await page.goto(fixture.origin + '/admin/access/api-tokens');
  await page.getByLabel('Username', { exact: true }).fill(account);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[account]);
  const login = page.waitForResponse((reply) =>
    reply.request().method() === 'POST' && reply.url().endsWith('/api/v1/sessions'));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await login).status()).toBe(201);

  const actions = page.getByRole('region', { name: 'Token actions', exact: true });
  const issue = actions.getByRole('button', { name: 'Issue token', exact: true });
  await expect(issue).toBeDisabled();
  await actions.getByLabel('Password for reauthentication', { exact: true }).fill(fixture.accounts[account]);
  const reauthentication = page.waitForResponse((reply) => reply.url().endsWith('/api/v1/session/reauthentication'));
  await actions.getByRole('button', { name: 'Verify identity', exact: true }).click();
  const verified = await reauthentication;
  expect(verified.status()).toBe(200);
  const { server_time: serverTime } = await verified.json() as { server_time: string };
  const expiry = await page.evaluate((time) => {
    const date = new Date(Date.parse(time) + 600_000);
    return new Date(date.getTime() - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
  }, serverTime);
  await actions.getByLabel('Token name', { exact: true }).fill(tokenName);
  await actions.getByLabel('Expires in local time', { exact: true }).fill(expiry);
  await actions.locator('summary').filter({ hasText: 'Scopes' }).click();
  await actions.getByRole('checkbox', { name: 'state.read', exact: true }).check();
  await actions.getByRole('checkbox', { name: 'inventory.read', exact: true }).check();
  const issued = page.waitForResponse((reply) =>
    reply.request().method() === 'POST' && reply.url().endsWith('/api/v1/tokens'));
  await issue.click();
  // Check the status and UI without reading the secret into the runner.
  expect((await issued).status()).toBe(201);
  const secret = actions.getByLabel('Token secret', { exact: true });
  await expect(secret).toBeVisible();
  expect(await secret.evaluate((input: HTMLInputElement) => /^ovst_[A-Za-z0-9_-]{43}$/.test(input.value))).toBe(true);
  expect(await page.evaluate(() => JSON.stringify(localStorage).includes('ovst_'))).toBe(false);

  const row = page.getByRole('row').filter({ has: page.getByRole('rowheader', { name: tokenName, exact: true }) });
  await expect(row.getByRole('cell', { name: 'Current account', exact: true })).toBeVisible();
  await expect(row.getByRole('cell', { name: 'Never used', exact: true })).toBeVisible();
  expect(await secret.evaluate(async (input: HTMLInputElement) => {
    const response = await fetch('/api/v1/ports?limit=1', {
      credentials: 'omit', cache: 'no-store', headers: { Authorization: 'Bearer ' + input.value },
    });
    return response.status;
  })).toBe(200);
  await page.getByRole('button', { name: 'Refresh', exact: true }).click();
  await expect(row.locator('time')).toHaveCount(2);

  const records = await page.request.get(fixture.origin + '/api/v1/tokens?' + new URLSearchParams({ filter: tokenName }));
  expect(records.status()).toBe(200);
  const { items } = await records.json() as { items: { id: string; name: string }[] };
  const id = items.find((item) => item.name === tokenName)?.id;
  if (!id) throw new Error('Issued token metadata was not found.');
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(secret).toHaveCount(0);
  await expect(actions.getByText('Use the desktop view to issue or revoke API tokens.', { exact: true })).toBeVisible();
  await page.setViewportSize({ width: 1440, height: 1000 });
  await actions.getByLabel('Token to revoke', { exact: true }).selectOption(id);
  await actions.getByRole('checkbox', { name: 'Confirm that services using this token will lose access.', exact: true }).check();
  const revoked = page.waitForResponse((reply) => reply.url().endsWith('/api/v1/tokens/' + id + '/revocations'));
  await actions.getByRole('button', { name: 'Revoke token', exact: true }).click();
  expect((await revoked).status()).toBe(202);
  await expect(row.getByRole('cell', { name: 'Revoked', exact: true })).toBeVisible();
});
