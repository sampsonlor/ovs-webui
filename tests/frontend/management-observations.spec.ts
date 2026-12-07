import { expect, test, type Page } from '@playwright/test';
import { expectObservationTime } from './observation-time';
import { mkdirSync, readFileSync } from 'node:fs';
import type {
  ManagementNetworkObservation,
  Resource,
  ResourcePage,
  Session,
} from '../../clients/typescript/public-v1.generated';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires actual isolated Go/OVS services.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));
const health = '/operations/health';
const capabilities = '/admin/capabilities';
const managementPlane = '/admin/management-plane';

async function login(page: Page, account: string, path: string) {
  expect((await page.goto(fixture.origin + path))?.status()).toBe(200);
  await page.getByLabel('Username', { exact: true }).fill(account);
  await page
    .getByLabel('Password', { exact: true })
    .fill(fixture.accounts[account]);
  const reply = page.waitForResponse(
    (response) =>
      response.request().method() === 'POST' &&
      response.url().endsWith('/api/v1/sessions'),
  );
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await reply).status()).toBe(201);
}

async function screenshot(page: Page, file: string) {
  mkdirSync('test-results/frontend-evidence', { recursive: true });
  await page.screenshot({
    path: 'test-results/frontend-evidence/management-' + file + '.png',
    fullPage: true,
  });
}

test('Management pages render live readiness and read-only capability evidence', async ({
  page,
}) => {
  await login(page, 'browser-interfaces', health);
  const writes: string[] = [];
  page.on('request', (request) => {
    if (
      request.method() !== 'GET' &&
      /\/api\/v1\/(health|capabilities)(?:[/?]|$)/.test(request.url())
    )
      writes.push(request.method());
  });

  await expect(
    page.getByRole('heading', { name: 'System Health', exact: true }),
  ).toBeVisible();
  const response = await page.request.get(fixture.origin + '/api/v1/health');
  expect(response.status()).toBe(200);
  const observed: Resource = await response.json();
  expect(observed.allowed_actions).toEqual([]);
  expect(observed.components?.map((component) => component.key)).toEqual(
    expect.arrayContaining([
      'webd',
      'web-db',
      'manager',
      'manager-db',
      'ovsdb',
    ]),
  );
  const provider = observed.components?.find(
    (component) => component.key === 'ovsdb',
  );
  if (!provider) throw new Error('Missing current OVSDB health evidence');
  const components = page.getByRole('region', {
    name: 'Management components',
    exact: true,
  });
  const ovsdb = components.getByRole('row', { name: /OVSDB provider/ });
  await expect(ovsdb).toBeVisible();
  const observationTime = page.getByRole('region', {
    name: 'Management readiness',
    exact: true,
  }).locator('time');
  await expect(observationTime).toHaveCount(0);
  await expect(
    components.getByRole('columnheader', { name: 'Source', exact: true }),
  ).toHaveCount(0);
  const evidence = page.getByRole('navigation', {
    name: 'Related operational evidence',
  });
  await expect(evidence.getByRole('link', { name: 'Events' })).toHaveAttribute(
    'href',
    '/operations/events',
  );
  await screenshot(page, 'health-standard');

  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await expect(
    components.getByRole('columnheader', { name: 'Source', exact: true }),
  ).toBeVisible();
  await expect(
    ovsdb.getByText(provider.source.authority, { exact: true }),
  ).toBeVisible();
  await expectObservationTime(observationTime, 'en-US');
  await screenshot(page, 'health-expert');
  await page.getByRole('button', { name: 'Expert', exact: true }).click();

  await evidence
    .getByRole('link', { name: 'Capabilities', exact: true })
    .click();
  await expect(
    page.getByRole('heading', { name: 'Capabilities', exact: true }),
  ).toBeVisible();
  const list = await page.request.get(fixture.origin + '/api/v1/capabilities');
  expect(list.status()).toBe(200);
  const registry: ResourcePage = await list.json();
  const openflow = page.getByRole('row', { name: /OpenFlow observation/ });
  await expect(
    openflow.getByText('unavailable', { exact: true }),
  ).toBeVisible();
  const entry = registry.items.find(
    (item) => item.capability_evidence?.required_capabilities.length,
  );
  if (!entry?.capability_evidence)
    throw new Error('Missing capability permission evidence');
  expect(entry.allowed_actions).toEqual([]);
  const capabilityLink = page
    .getByRole('region', { name: 'Capability registry', exact: true })
    .getByRole('link', { name: entry.capability_evidence.label, exact: true });
  const capabilityPath = capabilities + '/' + entry.id;
  await expect(capabilityLink).toHaveAttribute('href', capabilityPath);
  await capabilityLink.focus();
  await expect(capabilityLink).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(fixture.origin + capabilityPath);
  expect((await page.reload())?.status()).toBe(200);
  await expect(
    page.getByRole('heading', {
      name: entry.capability_evidence.label,
      exact: true,
    }),
  ).toBeVisible();
  await expect(page.getByText('Current grant', { exact: true })).toBeVisible();
  await expect(page.getByText('Recovery', { exact: true })).toBeVisible();
  await expect(
    page.getByRole('heading', { name: 'Capability evidence', exact: true }),
  ).toHaveCount(0);
  await screenshot(page, 'capability-standard');

  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  const native = page.getByRole('region', {
    name: 'Capability evidence',
    exact: true,
  });
  await expect(
    native.getByText(entry.capability_evidence.key, { exact: true }),
  ).toBeVisible();
  for (const permission of entry.capability_evidence.required_capabilities)
    await expect(native.getByText(permission, { exact: true })).toBeVisible();
  await screenshot(page, 'capability-expert');
  await page.getByRole('button', { name: 'Expert', exact: true }).click();
  await page.setViewportSize({ width: 390, height: 844 });
  expect(
    await page.evaluate(() => document.documentElement.scrollWidth),
  ).toBeLessThanOrEqual(391);
  await expect(
    page.getByRole('heading', {
      name: entry.capability_evidence.label,
      exact: true,
    }),
  ).toBeVisible();
  await screenshot(page, 'capability-mobile');
  await expect(
    page
      .getByRole('main')
      .getByRole('button', { name: /restart|enable|apply|confirm/i }),
  ).toHaveCount(0);

  await page.goto(fixture.origin + '/admin/settings');
  await page.locator('#settings-language').selectOption('zh-CN');
  await page.goto(fixture.origin + capabilities);
  const localizedRegistry = page.getByRole('region', { name: '能力注册表', exact: true });
  const localizedOpenFlow = localizedRegistry.getByRole('row', { name: /OpenFlow 观测/ });
  await expect(localizedOpenFlow.getByText('不可用', { exact: true })).toBeVisible();
  await expect(localizedOpenFlow.getByText('OpenFlow 观测不可用。', { exact: true })).toBeVisible();
  await expect(localizedRegistry.getByRole('link', { name: 'DPDK 观测', exact: true })).toBeVisible();
  await expect(localizedRegistry.getByRole('link', { name: '卸载配置观测', exact: true })).toBeVisible();
  await localizedOpenFlow.getByRole('link', { name: 'OpenFlow 观测', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'OpenFlow 观测', exact: true })).toBeVisible();
  await expect(page.getByText('当前授权', { exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: '能力证据', exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: '标准', exact: true }).click();
  const localizedEvidence = page.getByRole('region', { name: '能力证据', exact: true });
  await expect(localizedEvidence.getByText('OPENFLOW_PROVIDER_UNAVAILABLE', { exact: true })).toBeVisible();
  await expect(localizedEvidence.getByText('capability-registry', { exact: true })).toBeVisible();
  await expect(localizedEvidence.getByText('inventory.read', { exact: true })).toBeVisible();
  await expect(localizedEvidence.getByText('尚未采样', { exact: true })).toBeVisible();
  await expect(localizedEvidence.locator('time')).toHaveCount(0);
  await page.getByRole('button', { name: '专家', exact: true }).click();

  const healthEndpoint = fixture.origin + '/api/v1/health';
  const observedAt = '2026-09-20T13:14:15.000Z';
  await page.route(healthEndpoint, route => route.fulfill({ json: {
    ...observed, state: 'degraded', configuration_ready: false,
    source: { ...observed.source, freshness: 'stale', observed_at: observedAt },
    components: observed.components?.map(component => component.key === 'ovsdb' ? {
      ...component,
      source: { ...component.source, observed_at: observedAt },
    } : component.key === 'ipc-read' ? {
      ...component, active: 0, capacity: 12_345,
      source: { ...component.source, observed_at: null },
    } : component),
  } }));
  try {
    await page.goto(fixture.origin + health);
    const readiness = page.getByRole('region', { name: '管理服务就绪情况', exact: true });
    await expect(readiness.getByText('已降级', { exact: true })).toBeVisible();
    await expect(readiness.getByText('已过期', { exact: true })).toBeVisible();
    await expect(readiness.getByText('尚未确认就绪', { exact: true }).last()).toBeVisible();
    await expect(page.getByRole('region', { name: '管理服务控制', exact: true })).toHaveCount(0);
    const localizedComponents = page.getByRole('region', { name: '管理组件', exact: true });
    const readQueue = localizedComponents.getByRole('row', { name: /读取队列/ });
    await expect(readQueue.getByText('活动请求 0', { exact: true })).toBeVisible();
    await expect(readQueue.getByText('容量 12,345', { exact: true })).toBeVisible();
    await page.getByRole('button', { name: '标准', exact: true }).click();
    await expectObservationTime(readiness.locator('time'), 'zh-CN', observedAt);
    await expectObservationTime(localizedComponents.getByRole('row', {
      name: /OVSDB 提供方/,
    }).locator('time'), 'zh-CN', observedAt);
    await expect(readQueue.getByText('尚未采样', { exact: true })).toBeVisible();
    await expect(readQueue.locator('time')).toHaveCount(0);
  } finally {
    await page.unroute(healthEndpoint);
  }
  expect(writes).toEqual([]);
});

test('Management Plane reads live service evidence and limits controls by role and device', async ({
  page,
  browser,
}) => {
  const healthURL = fixture.origin + '/api/v1/health';
  const healthReply = (view: Page) => view.waitForResponse(
    (response) => response.url() === healthURL &&
      response.request().method() === 'GET' && response.status() === 200,
  );
  const observe = healthReply(page);
  await login(page, 'browser-deadline', managementPlane);
  await expect(page).toHaveURL(fixture.origin + managementPlane);
  await expect(page.getByRole('heading', { name: 'Management Plane', exact: true })).toBeVisible();
  const healthEvidence: Resource = await (await observe).json();
  expect(healthEvidence.allowed_actions).toEqual([]);
  expect(healthEvidence.source.authority).toBe('management-plane-health');
  expect(healthEvidence.components?.map((component) => component.key)).toEqual(
    expect.arrayContaining([
      'webd', 'manager', 'web-db', 'manager-db',
      'ipc-auth', 'ipc-control', 'ipc-read', 'ipc-heavy', 'ipc-observation',
    ]),
  );
  expect(healthEvidence.components).toEqual(expect.arrayContaining([
    expect.objectContaining({
      key: 'management-restart',
      state: 'disabled',
      reason: 'MANAGEMENT_RESTART_POLICY_DISABLED',
    }),
  ]));

  const components = page.getByRole('region', { name: 'Management components', exact: true });
  const controls = page.getByRole('region', { name: 'Management service controls', exact: true });
  await expect(controls.getByRole('button', { name: 'Enable Debug', exact: true })).toBeDisabled();
  await expect(controls.getByText('Service restart is disabled by the manager policy.', { exact: true })).toBeVisible();
  await expect(controls.getByRole('button', { name: 'Request restart', exact: true })).toHaveCount(0);
  await expect(components.getByRole('columnheader', { name: 'Source', exact: true })).toHaveCount(0);
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await expect(components.getByRole('columnheader', { name: 'Source', exact: true })).toBeVisible();
  const restartPolicy = components.getByRole('row', { name: /Service restart policy/ });
  await expect(restartPolicy.getByText('manager-runtime-policy', { exact: true })).toBeVisible();
  await expect(page.getByRole('navigation', { name: 'Related operational evidence', exact: true })
    .getByRole('link', { name: 'Jobs', exact: true })).toHaveAttribute('href', '/operations/jobs');
  await screenshot(page, 'plane-expert');

  await page.getByRole('button', { name: 'Expert', exact: true }).click();
  expect((await page.goto(fixture.origin + '/admin/settings'))?.status()).toBe(200);
  await page.locator('#settings-language').selectOption('zh-CN');
  await page.getByRole('link', { name: '管理平面', exact: true }).click();
  await expect(page).toHaveURL(fixture.origin + managementPlane);
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(page.getByRole('heading', { name: '管理平面', exact: true })).toBeVisible();
  const localizedControls = page.getByRole('region', { name: '管理服务控制', exact: true });
  await expect(localizedControls.getByText('管理策略已禁用服务重启。', { exact: true })).toBeVisible();
  for (const width of [900, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await expect(localizedControls).toHaveCount(0);
    await expect(page.getByRole('region', { name: '管理组件', exact: true })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
  }
  await screenshot(page, 'plane-mobile-zh');

  const reader = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const readerPage = await reader.newPage();
    const readerHealth = healthReply(readerPage);
    await login(readerPage, 'browser-interfaces', managementPlane);
    await expect(readerPage.getByRole('heading', { name: 'Management Plane', exact: true })).toBeVisible();
    const readerEvidence: Resource = await (await readerHealth).json();
    expect(readerEvidence.allowed_actions).toEqual([]);
    const sessionReply = await reader.request.get(fixture.origin + '/api/v1/session');
    expect(sessionReply.status()).toBe(200);
    const session: Session = await sessionReply.json();
    expect(session.effective_capabilities).toContain('state.read');
    expect(session.effective_capabilities).not.toContain('management.debug.write');
    expect(session.effective_capabilities).not.toContain('management.services.control');
    await expect(readerPage.getByRole('region', { name: 'Management service controls', exact: true })).toHaveCount(0);
  } finally {
    await reader.close();
  }
});

test('Health access does not grant Capabilities access in Standard or Expert', async ({
  page,
}) => {
  await login(page, 'browser-interface-observer', health);
  await expect(
    page.getByRole('region', { name: 'Management components', exact: true }),
  ).toBeVisible();
  await expect(
    page
      .getByRole('navigation', { name: 'Management views' })
      .getByRole('link', { name: 'Capabilities', exact: true }),
  ).toHaveCount(0);
  expect(
    (await page.request.get(fixture.origin + '/api/v1/capabilities')).status(),
  ).toBe(403);
  expect((await page.goto(fixture.origin + capabilities))?.status()).toBe(200);
  await expect(
    page.getByText('Permission denied', { exact: true }),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await expect(
    page.getByText('Permission denied', { exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole('region', { name: 'Capability registry', exact: true }),
  ).toHaveCount(0);
  await screenshot(page, 'capabilities-withheld');
  await page.goto(fixture.origin + '/admin/settings');
  await page.locator('#settings-language').selectOption('zh-CN');
  await page.goto(fixture.origin + capabilities);
  await expect(page.getByText('权限不足', { exact: true })).toBeVisible();
  await expect(page.getByRole('region', { name: '能力注册表', exact: true })).toHaveCount(0);
});

test('Management Network reads the host-selected observation without accepting a browser selector', async ({ page }) => {
  const route = '/admin/management-network';
  await login(page, 'browser-management-network', route);
  await expect(page.getByRole('heading', { name: 'Management Network', exact: true })).toBeVisible();
  const read = await page.request.get(fixture.origin + '/api/v1/management-network');
  expect(read.status()).toBe(200);
  const observation: ManagementNetworkObservation = await read.json();
  expect(observation).toMatchObject({
    state: 'unconfigured', allowed_actions: [], instance_generation: null,
    linux_association: 'unavailable',
  });
  expect(observation).not.toHaveProperty('interface_ref');
  await expect(page.getByText('The host has no approved Interface for this view.', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'View Interface', exact: true })).toHaveCount(0);
  const requests: string[] = [];
  page.on('request', (request) => {
    if (request.url().includes('/api/v1/management-network')) requests.push(request.url());
  });
  expect((await page.goto(fixture.origin + route + '?interface=ignored'))?.status()).toBe(200);
  await expect(page.getByText('This view uses the Interface approved on the host.')).toBeVisible();
  expect(requests).toEqual([]);
  await page.getByRole('link', { name: 'Open Management Network', exact: true }).click();
  await expect(page.getByText('The host has no approved Interface for this view.', { exact: true })).toBeVisible();
  expect(requests.length).toBeGreaterThan(0);
  expect(requests.every((url) => url === fixture.origin + '/api/v1/management-network')).toBe(true);
});

test('Backup and Restore uses authenticated inventory and offers the offline procedure', async ({ page }) => {
  const route = '/admin/backup-restore';
  const guide = 'https://github.com/sampsonlor/ovs-webui/blob/main/docs/implementation/MANAGEMENT_BACKUP_v0.1.md';
  await login(page, 'browser-management-backup', route);
  await expect(page.getByRole('heading', { name: 'Backup & Restore', exact: true })).toBeVisible();
  const read = await page.request.get(fixture.origin + '/api/v1/inventory');
  expect(read.status()).toBe(200);
  const { instance_generation: generation } = await read.json() as { instance_generation?: string };
  expect(generation).toMatch(/^[a-f0-9-]{36}$/);
  await expect(page.getByText(generation ?? '', { exact: true }).first()).toBeVisible();
  await expectObservationTime(page.getByRole('region', { name: 'OVSDB reconciliation' }).locator('time'), 'en-US');
  await expect(page.getByText('This link opens the project’s current backup guide.', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'Management backup and restore guide', exact: true }))
    .toHaveAttribute('href', guide);
  await expect(page.getByRole('button', { name: /^(?:Backup|Restore|Validate)/ })).toHaveCount(0);

  await page.goto(fixture.origin + '/admin/settings');
  await page.getByLabel('Language', { exact: true }).selectOption('zh-CN');
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(fixture.origin + route);
  await expect(page.getByRole('heading', { name: '备份与恢复', exact: true })).toBeVisible();
  await expectObservationTime(page.getByRole('region', { name: 'OVSDB 核对' }).locator('time'), 'zh-CN');
  await expect(page.getByText('以下链接打开项目当前的备份手册。', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: '管理数据库备份与恢复手册', exact: true }))
    .toHaveAttribute('href', guide);
});
