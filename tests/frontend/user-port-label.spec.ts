import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { Port, PortsPage, UserPortLabel } from '../../clients/typescript/public-v1.generated';
import { requestID } from '../../frontend/src/api.ts';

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

test('filters all matching native Ports before paging and keeps the selection private', async ({ browser, page }) => {
  await page.goto(fixture.origin + '/switching/ports');
  await login(page, 'browser-port-label-filter');
  const effective = await page.request.get(fixture.origin + '/api/v1/session');
  expect(effective.status()).toBe(200);
  const session = await effective.json() as {csrf_token: string; request_epochs: {workspace: string}};
  const native = await page.request.get(fixture.origin + '/api/v1/ports');
  expect(native.status()).toBe(200);
  const ports = (await native.json() as PortsPage).items;
  expect(ports.length).toBeGreaterThan(2);
  // Exclude the first ordinary Port so page-local filtering would yield an
  // empty first result with limit 1 even though two scoped matches exist.
  const match = ports.slice(1, 3);
  const label = '机房南区';
  const assign = async (port: Port, value: string) => {
    const endpoint = fixture.origin + '/api/v1/ports/' + port.management_id + '/user-label';
    const prior = await page.request.get(endpoint);
    expect(prior.status()).toBe(200);
    const id = requestID();
    const response = await page.request.patch(endpoint, {
      headers: {Origin:fixture.origin, 'X-OVS-CSRF-Token':session.csrf_token,
        'Idempotency-Key':id, 'X-OVS-Request-Epoch':session.request_epochs.workspace,
        'If-Match':prior.headers()['etag']},
      data: {request_id:id, expected_generation:port.instance_generation, label:value},
    });
    expect(response.status()).toBe(200);
  };
  for (const port of match) await assign(port, label);
  const query = new URLSearchParams({limit:'1', user_label:label});
  const filteredURL = fixture.origin + '/api/v1/ports?' + query;
  const first = await page.request.get(filteredURL);
  expect(first.status()).toBe(200);
  const firstPage = await first.json() as PortsPage;
  expect(firstPage.items).toHaveLength(1);
  expect(firstPage.next_cursor).toBeTruthy();
  query.set('cursor', firstPage.next_cursor!);
  const next = await page.request.get(fixture.origin + '/api/v1/ports?' + query);
  expect(next.status()).toBe(200);
  const lastPage = await next.json() as PortsPage;
  expect(lastPage.next_cursor).toBeNull();
  expect([...firstPage.items, ...lastPage.items].map(port => port.management_id).sort())
    .toEqual(match.map(port => port.management_id).sort());

  const section = page.getByRole('region', {name:'Filter Ports by my label'});
  await section.getByRole('searchbox', {name:'Exact label', exact:true}).fill(label);
  await section.getByRole('button', {name:'Filter by my label', exact:true}).click();
  await expect(section.getByText(label, {exact:true})).toBeVisible();
  const inventory = page.getByRole('region', {name:'Ports inventory'});
  for (const port of match) await expect(inventory.getByRole('link', {name:port.name, exact:true})).toBeVisible();
  await expect(inventory.getByRole('link', {name:ports[0].name, exact:true})).toHaveCount(0);

  const context = await browser.newContext({ignoreHTTPSErrors:true});
  try {
    const reader = await context.newPage();
    await reader.goto(fixture.origin + '/switching/ports');
    await login(reader, 'browser-port-label-reader');
    const other = await reader.request.get(filteredURL);
    expect(other.status()).toBe(200);
    expect((await other.json() as PortsPage).items).toEqual([]);
  } finally {
    await context.close();
  }

  await assign(match[0], '另一个标签');
  const expired = await page.request.get(fixture.origin + '/api/v1/ports?' + query);
  expect(expired.status()).toBe(410);
  const unsafe = await page.request.get(fixture.origin + '/api/v1/ports?port_ids=' + encodeURIComponent(match[0].management_id));
  expect(unsafe.ok()).toBe(false);
});
