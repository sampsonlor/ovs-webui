import { expect, test, type Page, type Route } from '@playwright/test';
import { mkdirSync, readFileSync } from 'node:fs';
import type { Port, PortsPage, Resource } from '../../clients/typescript/public-v1.generated';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires actual isolated Go/OVS services.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));
const evidence = 'test-results/frontend-evidence';

async function signIn(page: Page, account: string) {
  await page.getByLabel('Username', { exact: true }).fill(account);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[account]);
  const login = page.waitForResponse((response) =>
    response.request().method() === 'POST' && response.url().endsWith('/api/v1/sessions'));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await login).status()).toBe(201);
}

test('approved administration views preserve account permissions, locale and depth across reload', async ({ page }) => {
  const users = fixture.origin + '/admin/access/users';
  const projectURL = 'https://github.com/sampsonlor/ovs-webui';
  const guideRoot = projectURL + '/blob/main/docs/implementation/';
  expect((await page.goto(users))?.status()).toBe(200);
  await page.getByLabel('Language', { exact: true }).selectOption('zh-CN');
  await expect(page.getByLabel('身份验证来源', { exact: true })).toHaveValue('local');
  await expect(page.getByLabel('用户名', { exact: true })).toBeVisible();
  await expect(page.getByLabel('密码', { exact: true })).toBeVisible();
  await page.getByLabel('语言', { exact: true }).selectOption('en-US');
  await signIn(page, 'browser-page-admin');
  await expect(page.getByRole('heading', { name: 'Users & Roles', exact: true })).toBeVisible();
  const response = page.waitForResponse((reply) => reply.url().includes('/api/v1/users?filter=browser-page-admin&'));
  await page.getByLabel('Filter by name', { exact: true }).fill('browser-page-admin');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  expect((await response).status()).toBe(200);
  await expect(page.getByRole('rowheader', { name: 'browser-page-admin', exact: true })).toBeVisible();
  await page.getByRole('link', { name: 'Roles', exact: true }).click();
  await expect(page.getByRole('rowheader', { name: 'Administrator', exact: true })).toBeVisible();
  const buildRead = page.waitForResponse((reply) => reply.url() === fixture.origin + '/api/v1/about');
  await page.getByRole('link', { name: 'About & Support', exact: true }).click();
  const buildResponse = await buildRead;
  expect(buildResponse.status()).toBe(200);
  const about: Resource = await buildResponse.json();
  expect(about).toMatchObject({
    resource_kind: 'about',
    state: 'ready',
    source: { provider_id: 'ovs-webd', authority: 'matched-ipc-build', freshness: 'fresh', confidence: 'proven' },
    runtime_build: { version: expect.stringMatching(/^[0-9]/u), source_revision: expect.stringMatching(/^[0-9a-f]{40}$/u) },
  });
  await expect(page.getByRole('heading', { name: 'Running Manager and Web build', exact: true })).toBeVisible();
  await expect(page.getByText(about.runtime_build!.source_revision, { exact: true })).toBeVisible();
  await expect(page.getByText('Contract endpoint version', { exact: true })).toBeVisible();
  await expect(page.getByText('Unbound', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Administrator and API guide', exact: true }))
    .toHaveAttribute('href', guideRoot + 'PHASE1_OPERATOR_GUIDE_v0.1.md');
  await expect(page.getByRole('link', { name: 'Support matrix and release checks', exact: true }))
    .toHaveAttribute('href', guideRoot + 'PHASE1_RELEASE_GATE_v0.1.md');
  await expect(page.getByRole('link', { name: 'Project license status', exact: true }))
    .toHaveAttribute('href', projectURL + '/blob/main/README.md#license');
  await expect(page.getByRole('link', { name: 'Project issues', exact: true }))
    .toHaveAttribute('href', projectURL + '/issues');
  await page.getByRole('link', { name: 'System Settings', exact: true }).click();
  await page.getByLabel('Color theme', { exact: true }).selectOption('dark');
  await page.getByLabel('View depth', { exact: true }).selectOption('expert');
  await page.getByLabel('Language', { exact: true }).selectOption('zh-CN');
  await expect(page.getByRole('heading', { name: '系统设置', exact: true })).toBeVisible();
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(page.locator('html')).toHaveClass(/\bdark\b/);
  await expect(page.getByLabel('语言', { exact: true })).toHaveValue('zh-CN');
  await expect(page.getByLabel('配色主题', { exact: true })).toHaveValue('dark');
  await expect(page.getByLabel('详情级别', { exact: true })).toHaveValue('expert');
  mkdirSync(evidence, { recursive: true });
  await page.screenshot({ path: evidence + '/approved-settings-zh-expert.png', fullPage: true });
  await page.getByRole('link', { name: '关于与支持', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Manager 与 Web 运行构建', exact: true })).toBeVisible();
  await expect(page.getByText(about.runtime_build!.source_revision, { exact: true })).toBeVisible();
  await expect(page.getByText('未绑定', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: '管理员与 API 手册', exact: true }))
    .toHaveAttribute('href', guideRoot + 'PHASE1_OPERATOR_GUIDE_v0.1.md');
  await expect(page.getByRole('link', { name: '项目议题', exact: true }))
    .toHaveAttribute('href', projectURL + '/issues');
  await page.getByRole('button', { name: '退出登录', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  let attempted = false;
  page.on('request', (request) => {
    if (new URL(request.url()).pathname === '/api/v1/users') attempted = true;
  });
  expect((await page.goto(users))?.status()).toBe(200);
  await signIn(page, 'browser-page-reader');
  await expect(page.getByText('Permission denied', { exact: true })).toBeVisible();
  await expect(page.getByRole('table')).toHaveCount(0);
  expect(attempted).toBe(false);
  await expect(page.locator('html')).toHaveAttribute('lang', 'en-US');
  await expect(page.getByRole('button', { name: 'Standard', exact: true })).toBeVisible();

  const accountEntry = page.getByRole('link', { name: 'Account & Help', exact: true });
  await expect(accountEntry).toHaveAttribute('href', '/administration');
  await accountEntry.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Account & access', exact: true })).toBeVisible();
  const current = page.getByRole('region', { name: 'Current session', exact: true });
  await expect(current.getByRole('heading', { name: 'browser-page-reader', exact: true })).toBeVisible();
  await expect(current.getByText('Verified', { exact: true })).toBeVisible();
  await expect(current.getByRole('list', { name: 'Assigned roles', exact: true })).toHaveText('Reader');
  await expect(current.getByRole('list', { name: 'Effective capabilities', exact: true })).toContainText('inventory.read');
  await expect(current.getByText('access.users.manage', { exact: true })).toHaveCount(0);
  await expect(current.locator('time')).toHaveAttribute('datetime', /T/);
  const help = page.getByRole('navigation', { name: 'Account help', exact: true });
  await expect(help.getByRole('link', { name: 'About & Support', exact: true })).toHaveAttribute('href', '/admin/about');
  const sessionPattern = '**/api/v1/session';
  const unavailable = (route: Route) => route.fulfill({
    status: 503, json: { code: 'AUTH_UNAVAILABLE' },
  });
  await page.route(sessionPattern, unavailable);
  try {
    await expect(page.getByText('The current session could not be verified.', { exact: true })).toBeVisible();
    await expect(current).toHaveCount(0);
    await expect(help).toBeVisible();
  } finally {
    await page.unroute(sessionPattern, unavailable);
  }
  await page.reload();
  await expect(current.getByRole('list', { name: 'Assigned roles', exact: true })).toHaveText('Reader');
  const signedOut = page.waitForResponse(reply => reply.request().method() === 'DELETE' &&
    new URL(reply.url()).pathname === '/api/v1/session');
  await page.getByRole('button', { name: 'Sign out', exact: true }).click();
  expect((await signedOut).status()).toBe(204);
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  expect((await page.request.get(fixture.origin + '/api/v1/session')).status()).toBe(401);
});

test('the approved Dashboard opens at the root and preserves existing Overview links', async ({ page }) => {
  const runtime = page.waitForResponse(reply => reply.request().method() === 'GET' &&
    new URL(reply.url()).pathname === '/api/v1/runtime');
  expect((await page.goto(fixture.origin + '/'))?.status()).toBe(200);
  await signIn(page, 'browser-profile-confirmation');
  expect((await runtime).status()).toBe(200);
  const overview = page.getByRole('heading', { name: 'Management overview', exact: true });
  await expect(overview).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Service readiness', exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Open Ports →', exact: true })).toHaveAttribute('href', '/ports');
  await expect(page.getByText('Staged changes', { exact: true })).toBeVisible();
  await expect(page.getByText('No transaction recorded', { exact: true })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Product domains', exact: true })
    .getByRole('link', { name: 'Overview', exact: true })).toHaveAttribute('aria-current', 'page');

  await page.setViewportSize({ width: 390, height: 844 });
  const aliasRuntime = page.waitForResponse(reply => reply.request().method() === 'GET' &&
    new URL(reply.url()).pathname === '/api/v1/runtime');
  expect((await page.goto(fixture.origin + '/overview'))?.status()).toBe(200);
  expect((await aliasRuntime).status()).toBe(200);
  await expect(page).toHaveURL(fixture.origin + '/overview');
  await expect(overview).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Service readiness', exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Start Safe Apply', exact: true })).toHaveCount(0);
  const candidate = page.getByRole('link', { name: 'Open Candidate →', exact: true });
  await candidate.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('heading', { name: 'Candidate Workspace', exact: true })).toBeVisible();
});

test('global search links current Bridge results to a one-hop mobile view', async ({ page }) => {
  expect((await page.goto(fixture.origin + '/overview'))?.status()).toBe(200);
  await signIn(page, 'browser-page-search');
  let resume = () => {};
  const hold = new Promise<void>((resolve) => { resume = resolve; });
  await page.route('**/api/v1/session', async (route) => {
    await hold;
    await route.continue();
  }, { times: 1 });
  const search = page.getByLabel('Search management resources', { exact: true });
  try {
    const refresh = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/v1/session');
    await page.getByRole('link', { name: 'Global search', exact: true }).click();
    await search.fill('br-iso-ui');
    resume();
    expect((await refresh).status()).toBe(200);
    await expect(search).toHaveValue('br-iso-ui');
  } finally {
    resume();
  }
  const reply = page.waitForResponse((response) => {
    const url = new URL(response.url());
    return url.pathname === '/api/v1/search' && url.searchParams.get('q') === 'br-iso-ui';
  });
  await page.getByRole('button', { name: 'Search', exact: true }).click();
  expect((await reply).status()).toBe(200);
  const bridges = page.getByRole('region', { name: 'Bridges', exact: true });
  await expect(bridges.getByRole('link', { name: 'br-iso-ui', exact: true })).toBeVisible();
  const local = bridges.getByRole('link', { name: 'Local topology', exact: true }).first();
  const graph = page.waitForResponse((response) => response.url().includes('/api/v1/topology?kind=bridge&'));
  await local.click();
  expect((await graph).status()).toBe(200);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByRole('heading', { name: 'Local topology', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'br-iso-ui', exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'iso-ui-data', exact: true })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Interface observations', exact: true })).toHaveCount(0);
  mkdirSync(evidence, { recursive: true });
  await page.screenshot({ path: evidence + '/approved-local-topology-mobile.png', fullPage: true });

  await page.setViewportSize({ width: 1440, height: 1000 });
  const inventory = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/v1/inventory');
  await page.getByRole('navigation', { name: 'Product domains' }).getByRole('link', { name: 'Switching', exact: true }).click();
  expect((await inventory).status()).toBe(200);
  await expect(page.getByRole('heading', { name: 'Switching Overview', exact: true })).toBeVisible();
  const switching = page.getByRole('navigation', { name: 'Switching inventory views' });
  await expect(switching.getByRole('link', { name: 'Interfaces', exact: true })).toHaveAttribute('href', '/switching/interfaces');
  await switching.getByRole('link', { name: 'Bonds & LACP', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Bonds & LACP', exact: true })).toBeVisible();
  const emptyBonds = page.waitForResponse((response) => response.url().includes('/api/v1/bonds?filter=fixture-no-such-bond&'));
  await page.getByLabel('Filter Bond Ports by name', { exact: true }).fill('fixture-no-such-bond');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  expect((await emptyBonds).status()).toBe(200);
  await expect(page.getByText('No Bond Ports match this view.', { exact: true })).toBeVisible();
});

test('approved VLAN view reads paginated Ports and keeps exact filtering scoped to the page', async ({ page }) => {
  const name = 'iso-ui-data';
  const ports = page.waitForResponse((response) =>
    response.url().includes('/api/v1/ports?limit=25&filter=' + name));
  expect((await page.goto(fixture.origin + '/switching/vlans?filter=' + name))?.status()).toBe(200);
  await signIn(page, 'browser-page-search');
  expect((await ports).status()).toBe(200);
  await expect(page.getByRole('heading', { name: 'VLANs', exact: true })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  const table = page.getByRole('region', { name: 'Port VLAN membership table', exact: true });
  await expect(table.getByRole('link', { name, exact: true })).toBeVisible();
  await table.focus();
  await expect(table).toBeFocused();
  await page.keyboard.press('ArrowRight');
  await expect.poll(() => table.evaluate((region) => region.scrollLeft)).toBeGreaterThan(0);
  const field = page.getByLabel('Exact VLAN on this page', { exact: true });
  await field.fill('4096');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await expect(page.getByRole('alert')).toContainText('Enter a VLAN number from 0 to 4095.');
  await field.fill('4095');
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await expect(page.getByText('No explicit VLAN matches on this page.', { exact: true })).toBeVisible();
  const indexed = page.getByRole('link', { name: 'Search VLAN entries across inventory', exact: true });
  expect(new URL(await indexed.getAttribute('href') ?? '', fixture.origin).searchParams.get('kind')).toBe('vlan');
});

test('favorite Ports open only the exact current native identity', async ({ page }) => {
  const inventoryRead = page.waitForResponse((reply) =>
    reply.request().method() === 'GET' && reply.ok() &&
    new URL(reply.url()).pathname === '/api/v1/ports');
  expect((await page.goto(fixture.origin + '/ports'))?.status()).toBe(200);
  await signIn(page, 'browser-page-reader');
  const inventory: PortsPage = await (await inventoryRead).json();
  const pinned = inventory.items[0];
  expect(inventory.source.freshness).toBe('fresh');
  expect(pinned?.management_id).toBeTruthy();
  expect(pinned.instance_generation).toBe(inventory.instance_generation);
  await expect(page.getByRole('heading', { name: 'Ports', exact: true })).toBeVisible();

  const portURL = '/ports/' + pinned.management_id;
  const row = page.getByRole('row').filter({
    has: page.locator('a[href="' + portURL + '"]'),
  });
  await row.getByRole('button', { name: 'Favorite ' + pinned.name, exact: true }).click();
  const panel = page.getByRole('region', { name: 'Favorite Ports', exact: true });
  await expect(panel).toContainText('On this inventory page');
  await page.reload();
  await expect(panel).toContainText(pinned.name);

  const proof = page.waitForResponse((reply) =>
    reply.request().method() === 'GET' && reply.ok() &&
    new URL(reply.url()).pathname === '/api/v1' + portURL);
  await panel.getByRole('button', {
    name: 'Verify and open favorite Port ' + pinned.name, exact: true,
  }).click();
  const port: Port = await (await proof).json();
  expect(port.management_id).toBe(pinned.management_id);
  expect(port.instance_generation).toBe(pinned.instance_generation);
  await expect(page).toHaveURL(fixture.origin + portURL);
  await expect(page.getByRole('heading', { name: pinned.name, exact: true })).toBeVisible();
});
