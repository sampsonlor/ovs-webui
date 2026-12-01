import { expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { Accepted, Role } from '../../clients/typescript/public-v1.generated';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires the isolated native Go/OVS frontend fixture.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));

test.use({ trace: 'off', video: 'off', screenshot: 'off' });

test('role administration creates a scoped role and edits its reviewed revision', async ({ page }) => {
  const account = 'browser-role-admin';
  const name = 'Synthetic Browser Reader Role';
  const renamed = 'Synthetic Browser Inventory Role';
  const response = (method: string, path: string) => page.waitForResponse((reply) =>
    reply.request().method() === method && new URL(reply.url()).pathname === '/api/v1' + path);

  expect((await page.goto(fixture.origin + '/admin/access/users?view=roles'))?.status()).toBe(200);
  await page.getByLabel('Username', { exact: true }).fill(account);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[account]);
  const authenticated = response('POST', '/sessions');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await authenticated).status()).toBe(201);

  const panel = page.getByRole('region', { name: 'Role administration', exact: true });
  await panel.getByLabel('Password for reauthentication', { exact: true }).fill(fixture.accounts[account]);
  const elevated = response('POST', '/session/reauthentication');
  await panel.getByRole('button', { name: 'Verify identity', exact: true }).click();
  expect((await elevated).status()).toBe(200);
  await panel.getByLabel('Role name', { exact: true }).fill(name);
  await panel.locator('summary').click();
  await panel.getByRole('checkbox', { name: 'state.read', exact: true }).check();
  const creation = response('POST', '/roles');
  await panel.getByRole('button', { name: 'Create role', exact: true }).click();
  const created = await creation;
  expect(created.status()).toBe(202);
  const accepted: Accepted = await created.json();
  const id = accepted.resource_ref?.id;
  if (accepted.resource_ref?.kind !== 'role' || !id) throw new Error('Expected the accepted role reference.');
  await expect(page.getByRole('rowheader', { name, exact: true })).toBeVisible();

  await panel.getByLabel('Action', { exact: true }).selectOption('edit');
  await panel.getByLabel('Role to review', { exact: true }).selectOption(id);
  const read = response('GET', '/roles/' + id);
  await panel.getByRole('button', { name: 'Review current role', exact: true }).click();
  const reviewed = await read;
  expect(reviewed.status()).toBe(200);
  const original: Role = await reviewed.json();
  expect(original.capabilities).toEqual(['state.read']);
  await panel.getByLabel('Role name', { exact: true }).fill(renamed);
  await panel.locator('summary').click();
  await panel.getByRole('checkbox', { name: 'state.read', exact: true }).uncheck();
  await panel.getByRole('checkbox', { name: 'inventory.read', exact: true }).check();
  await expect(panel.getByText('Removed capabilities · state.read', { exact: true })).toBeVisible();
  await expect(panel.getByText('Added capabilities · inventory.read', { exact: true })).toBeVisible();
  const save = panel.getByRole('button', { name: 'Save role changes', exact: true });
  await expect(save).toBeDisabled();
  await panel.getByRole('checkbox', { name: /^Apply these changes to every account assigned this role/ }).check();
  const change = response('PATCH', '/roles/' + id);
  await save.click();
  const changed = await change;
  expect(changed.status()).toBe(202);
  expect(changed.request().headers()['if-match']).toBe('"' + original.revision + '"');
  await expect(page.getByRole('rowheader', { name: renamed, exact: true })).toBeVisible();
  const check = await page.request.get(fixture.origin + '/api/v1/roles/' + id);
  expect(check.status()).toBe(200);
  const updated: Role = await check.json();
  expect(updated.id).toBe(id);
  expect(updated.capabilities).toEqual(['inventory.read']);
  expect(updated.revision).not.toBe(original.revision);
});
