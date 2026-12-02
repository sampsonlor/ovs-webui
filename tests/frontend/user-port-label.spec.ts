import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { Port, PortsPage, UserPortLabel } from '../../clients/typescript/public-v1.generated';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires the isolated native Go/OVS frontend fixture.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));

test.use({ screenshot: 'off', trace: 'off', video: 'off' });

async function login(page: Page, name: string) {
  try {
    await page.getByLabel('Authentication provider', { exact: true }).selectOption('local');
    await page.getByLabel('Username', { exact: true }).fill(name);
    await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[name]);
    const response = page.waitForResponse((reply) =>
      reply.request().method() === 'POST' && new URL(reply.url()).pathname === '/api/v1/sessions');
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    expect((await response).status()).toBe(201);
  } catch {
    throw new Error('Fixture Local sign-in failed.');
  }
}

test('saves a private label for one real Port without changing its native configuration', async ({ browser, page }) => {
  await page.goto(fixture.origin + '/switching/ports');
  await login(page, 'browser-port-label-owner');
  const ports = await page.request.get(fixture.origin + '/api/v1/ports');
  expect(ports.status()).toBe(200);
  const items = (await ports.json() as PortsPage).items;
  expect(items.length).toBeGreaterThan(0);
  const selected = items[0];
  const portPath = '/ports/' + selected.management_id;
  const endpoint = '/api/v1' + portPath + '/user-label';
  const nativeBefore = await page.request.get(fixture.origin + '/api/v1' + portPath);
  expect(nativeBefore.status()).toBe(200);
  const before = await nativeBefore.json() as Port;
  await page.goto(fixture.origin + '/switching' + portPath);
  const label = page.getByRole('region', { name: 'My label', exact: true });
  await expect(label.getByText('No label assigned.', { exact: true })).toBeVisible();
  await label.getByRole('button', { name: 'Edit my label', exact: true }).click();
  const input = label.getByRole('textbox', { name: 'Label', exact: true });
  await expect(input).toBeFocused();
  await input.fill('机房南区');
  const write = page.waitForResponse((reply) =>
    reply.request().method() === 'PATCH' && new URL(reply.url()).pathname === endpoint);
  await label.getByRole('button', { name: 'Save my label', exact: true }).click();
  const changed = await write;
  expect(changed.status()).toBe(200);
  expect((await changed.json() as UserPortLabel).instance_generation).toBe(before.instance_generation);
  await expect(label.getByText('机房南区', { exact: true })).toBeVisible();
  await page.reload();
  await expect(label.getByText('机房南区', { exact: true })).toBeVisible();

  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const reader = await context.newPage();
    await reader.goto(fixture.origin + '/switching' + portPath);
    await login(reader, 'browser-port-label-reader');
    const readonly = reader.getByRole('region', { name: 'My label', exact: true });
    await expect(readonly.getByText('No label assigned.', { exact: true })).toBeVisible();
    await expect(readonly.getByText('机房南区', { exact: true })).toHaveCount(0);
    await expect(readonly.getByRole('button', { name: 'Edit my label', exact: true })).toHaveCount(0);
  } finally {
    await context.close();
  }

  const nativeAfter = await page.request.get(fixture.origin + '/api/v1' + portPath);
  expect(nativeAfter.status()).toBe(200);
  const after = await nativeAfter.json() as Port;
  expect(after.ovs_uuid).toBe(before.ovs_uuid);
  expect(after.config_revision).toBe(before.config_revision);
  expect(after.vlan.native).toEqual(before.vlan.native);
});
