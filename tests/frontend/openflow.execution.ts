import { expect, test, type Page, type Response } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { OpenFlowReadPage } from '../../clients/typescript/public-v1.generated';

const fixturePath = process.env.OVS_OPENFLOW_FRONTEND_FIXTURE;
if (!fixturePath)
  throw new Error('Requires the isolated qualified OpenFlow fixture.');
const fixture: {
  origin: string;
  accounts: Record<string, string>;
  bridge: string;
  bridgeId: string;
  cookie: string;
} = JSON.parse(readFileSync(fixturePath, 'utf8'));

const viewer = '/switching/openflow';
const groupsViewer = `${viewer}/groups-meters`;
const api = '/api/v1';
const observations = `/openflow/bridges/${fixture.bridgeId}/snapshots`;
const observer = 'browser-fdb-observer';
const denied = 'browser-fdb-inventory-only';

async function login(page: Page, name: string) {
  await page.goto(fixture.origin + viewer);
  await page.getByLabel('Username', { exact: true }).fill(name);
  await page
    .getByLabel('Password', { exact: true })
    .fill(fixture.accounts[name]);
  const reply = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === `${api}/sessions` &&
      response.request().method() === 'POST',
  );
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await reply).status()).toBe(201);
  await expect(
    page.getByRole('heading', { name: 'OpenFlow Viewer', exact: true }),
  ).toBeVisible();
}

async function readPage(response: Response): Promise<OpenFlowReadPage> {
  const problem = response.ok()
    ? undefined
    : (await response.json().catch(() => null))?.code;
  expect(
    response.status(),
    `Qualified OpenFlow read${typeof problem === 'string' && /^[A-Z_]+$/.test(problem) ? ` (${problem})` : ''}`,
  ).toBe(200);
  return response.json();
}

test('qualified OpenFlow observes exact native scope, exports its original snapshot and enforces browser authority', async ({
  page,
  browser,
}) => {
  const decimal = BigInt(fixture.cookie).toString(10);
  const deniedContext = await browser.newContext({
    ignoreHTTPSErrors: true,
    serviceWorkers: 'block',
  });
  try {
    const deniedPage = await deniedContext.newPage();
    const deniedReads: string[] = [];
    deniedPage.on('request', (request) => {
      const path = new URL(request.url()).pathname;
      if (path.startsWith(`${api}/openflow/`)) deniedReads.push(path);
    });
    await Promise.all([login(page, observer), login(deniedPage, denied)]);
    await expect(
      deniedPage.getByText(
        'Current permissions or connection do not allow OpenFlow observations.',
      ),
    ).toBeVisible();
    await expect(
      deniedPage.getByRole('button', { name: 'Observe OpenFlow', exact: true }),
    ).toHaveCount(0);
    const deniedCapture = await deniedContext.request.get(
      `${fixture.origin}${api}${observations}?table=7`,
    );
    expect(deniedCapture.status()).toBe(403);
    expect(await deniedCapture.json()).toMatchObject({
      code: 'CAPABILITY_DENIED',
    });

    // Prepare the same-session Settings tab before taking the 30-second snapshot.
    const settings = await page.context().newPage();
    await settings.goto(`${fixture.origin}/admin/settings`);
    await expect(settings.locator('#settings-language')).toHaveValue('en-US');

    const captures: string[] = [];
    const mutations: string[] = [];
    page.on('request', (request) => {
      const path = new URL(request.url());
      if (
        path.origin !== fixture.origin ||
        !path.pathname.startsWith(`${api}/`)
      )
        return;
      if (!['GET', 'HEAD'].includes(request.method()))
        mutations.push(path.pathname);
      if (path.pathname === `${api}${observations}`) captures.push(path.search);
    });
    const scope = page.getByRole('region', {
      name: 'Observation scope',
      exact: true,
    });
    await scope.getByLabel('Bridge name', { exact: true }).fill(fixture.bridge);
    await scope
      .getByRole('button', { name: 'Find Bridges', exact: true })
      .click();
    const bridge = scope.getByLabel('Bridge', { exact: true });
    await expect(
      bridge.locator(`option[value="${fixture.bridgeId}"]`),
    ).toHaveText(fixture.bridge);
    await expect(
      scope.getByRole('checkbox', { name: 'Include raw Flow fields', exact: true }),
    ).toHaveCount(0);
    await bridge.selectOption(fixture.bridgeId);
    await scope.getByLabel('Table', { exact: true }).fill('7');
    await scope
      .getByLabel('Cookie (optional decimal)', { exact: true })
      .fill(decimal);
    await scope.getByLabel('Maximum flow rows', { exact: true }).fill('5');
    await scope
      .getByRole('checkbox', {
        name: 'Include Group and Meter configuration',
        exact: true,
      })
      .check();
    expect(captures).toEqual([]);

    const pageReply = page.waitForResponse((reply) => {
      const url = new URL(reply.url());
      return (
        url.pathname.startsWith(`${api}/openflow/snapshots/`) &&
        url.searchParams.get('offset') === '0' &&
        url.searchParams.get('page_size') === '25' &&
        reply.request().method() === 'GET'
      );
    });
    const [response] = await Promise.all([
      page.waitForResponse(
        (reply) =>
          new URL(reply.url()).pathname === `${api}${observations}` &&
          reply.request().method() === 'GET',
      ),
      scope
        .getByRole('button', { name: 'Observe OpenFlow', exact: true })
        .click(),
    ]);
    expect(Object.fromEntries(new URL(response.url()).searchParams)).toEqual({
      table: '7',
      row_limit: '5',
      cookie: decimal,
      groups_meters: 'true',
    });
    const observed = await readPage(response);
    const { id } = observed.snapshot;
    expect(observed.snapshot).toMatchObject({
      bridge_id: fixture.bridgeId,
      retained_rows: 1,
      truncated: false,
    });
    expect(observed.evidence).toMatchObject({
      bridge_id: fixture.bridgeId,
      instance_generation: observed.snapshot.instance_generation,
      ownership: 'unknown',
      field_coverage: 'metadata-only',
      source: 'openflow-1.3-unix',
      query: {
        table: 7,
        limit: 5,
        cookie: fixture.cookie,
        include_groups_meters: true,
      },
      group_meter_statistics: 'unknown',
      groups: 'observed',
      group_rows: [{ group_id: 17 }],
      rows: [{ table: 7, priority: 405, cookie: fixture.cookie }],
    });
    const original = page.getByRole('region', {
      name: 'Original snapshot',
      exact: true,
    });
    const snapshotPath = `${api}/openflow/snapshots/${id}`;
    const retainedPage = await pageReply;
    expect(new URL(retainedPage.url()).pathname).toBe(snapshotPath);
    expect(await readPage(retainedPage)).toEqual(observed);
    await expect(page).toHaveURL(
      `${fixture.origin}${viewer}?snapshot=${id}&offset=0`,
    );
    await expect(
      original.getByText(
        'Match values, action arguments and rule ownership are unavailable in this observation.',
        { exact: false },
      ),
    ).toBeVisible();
    await expect(
      original.getByText(fixture.cookie, { exact: true }),
    ).toBeVisible();
    const rows = page.getByRole('region', {
      name: 'Retained OpenFlow rows',
      exact: true,
    });
    await expect(
      rows.getByRole('cell', { name: '405', exact: true }),
    ).toBeVisible();
    await expect(
      rows.getByRole('cell', { name: '406', exact: true }),
    ).toHaveCount(0);
    await expect(
      page.getByText('Group 17 · Type 0', { exact: true }),
    ).toBeVisible();

    const downloadButton = page.getByRole('button', {
      name: 'Download original snapshot as JSON',
      exact: true,
    });
    const [exportResponse, download] = await Promise.all([
      page.waitForResponse((reply) => {
        const url = new URL(reply.url());
        return (
          url.pathname === snapshotPath &&
          url.searchParams.get('export') === 'true' &&
          reply.request().method() === 'GET'
        );
      }),
      page.waitForEvent('download', { timeout: 15_000 }),
      downloadButton.click(),
    ]);
    expect(await readPage(exportResponse)).toEqual(observed);
    expect(download.suggestedFilename()).toBe(`ovs-webui-openflow-${id}.json`);
    expect(JSON.parse(readFileSync((await download.path())!, 'utf8'))).toEqual(
      observed,
    );

    await settings.locator('#settings-language').selectOption('zh-CN');
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
    const localized = page.getByRole('region', { name: '原始快照', exact: true });
    await expect(localized.getByText('仅元数据', { exact: true })).toBeVisible();
    await expect(localized.getByText(fixture.cookie, { exact: true })).toBeVisible();
    const time = localized.locator('time');
    await expect(time.first()).toHaveAttribute('datetime', observed.snapshot.observed_at);
    await expect(time.nth(1)).toHaveAttribute('datetime', observed.snapshot.expires_at);
    const localizedTime = await time.first().evaluate((element) => ({
      text: element.textContent?.trim(),
      expected: new Intl.DateTimeFormat('zh-CN', {
        year: 'numeric', month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit',
        second: '2-digit', timeZoneName: 'short',
      }).format(new Date(element.getAttribute('datetime')!)),
    }));
    expect(localizedTime.text).toBe(localizedTime.expected);
    await expect(page.getByText('组 17 · 类型 0', { exact: true })).toBeVisible();
    await settings.locator('#settings-language').selectOption('en-US');
    await expect(page.locator('html')).toHaveAttribute('lang', 'en-US');
    await settings.close();

    const flows = `/switching/openflow/flows?snapshot=${id}&offset=0`;
    const flowsLink = page.getByRole('navigation', { name: 'OpenFlow views', exact: true })
      .getByRole('link', { name: 'Flows', exact: true });
    await expect(flowsLink).toHaveAttribute('href', flows);
    await flowsLink.click();
    await expect(page).toHaveURL(`${fixture.origin}${flows}`);
    await expect(page.getByRole('heading', { name: 'Flows', exact: true })).toBeVisible();
    await expect(rows.getByRole('cell', { name: '405', exact: true })).toBeVisible();
    await expect(original.locator('time').first()).toHaveAttribute('datetime', observed.snapshot.observed_at);
    await expect(page.getByRole('region', { name: 'Group and Meter configuration', exact: true })).toHaveCount(0);

    await deniedPage.goto(`${fixture.origin}${viewer}?snapshot=${id}&offset=0`);
    await expect(
      deniedPage.getByText(
        'Current permissions or connection do not allow OpenFlow observations.',
      ),
    ).toBeVisible();
    await expect(
      deniedPage.getByRole('button', {
        name: 'Download original snapshot as JSON',
        exact: true,
      }),
    ).toHaveCount(0);
    const deniedExport = await deniedContext.request.get(
      `${fixture.origin}${snapshotPath}?export=true`,
    );
    expect(deniedExport.status()).toBe(403);
    expect(await deniedExport.json()).toMatchObject({
      code: 'CAPABILITY_DENIED',
    });
    const controllerAPI = `${api}/openflow/controllers`;
    const controllerPage = '/switching/openflow/controllers';
    const controllerRead = page.waitForResponse((reply) => {
      const url = new URL(reply.url());
      return url.pathname === controllerAPI && url.searchParams.get('limit') === '25' &&
        reply.request().method() === 'GET';
    });
    await page.getByRole('link', { name: 'Controllers', exact: true }).click();
    const controllerResponse = await controllerRead;
    expect(controllerResponse.status()).toBe(200);
    const currentControllers = await controllerResponse.json() as {
      items: { id: string; ownership: string; runtime_association: string }[];
      truncated: boolean; next_cursor: string | null;
    };
    await expect(page).toHaveURL(`${fixture.origin}${controllerPage}`);
    await expect(page.getByRole('heading', { name: 'Controllers', exact: true })).toBeVisible();
    const controllerRows = page.getByRole('region', { name: 'Controller observations', exact: true });
    if (!currentControllers.items.length && !currentControllers.truncated && !currentControllers.next_cursor) {
      await expect(controllerRows.getByText('The current OVS instance reports no controllers.', { exact: true })).toBeVisible();
    }
    for (const item of currentControllers.items) {
      expect(item.ownership).toBe('unknown');
      expect(item.runtime_association).toBe('endpoint-unverified');
      await expect(controllerRows.getByText(item.id.slice(0, 8), { exact: true })).toBeVisible();
    }
    await deniedPage.goto(`${fixture.origin}${controllerPage}`);
    await expect(deniedPage.getByText('Current permissions do not allow controller observations.', { exact: true })).toBeVisible();
    const deniedList = await deniedContext.request.get(`${fixture.origin}${controllerAPI}?limit=25`);
    expect(deniedList.status()).toBe(403);
    expect(await deniedList.json()).toMatchObject({ code: 'CAPABILITY_DENIED' });
    expect(deniedReads).toEqual([]);
    expect(captures).toHaveLength(1);
    expect(mutations).toEqual([]);
  } finally {
    await deniedContext.close();
  }
});

test('standalone Groups and Meters keeps its read-only scope on a retained native snapshot', async ({
  page,
  browser,
}) => {
  const deniedContext = await browser.newContext({
    ignoreHTTPSErrors: true,
    serviceWorkers: 'block',
  });
  try {
    const deniedPage = await deniedContext.newPage();
    await Promise.all([login(page, observer), login(deniedPage, denied)]);

    const groupInventory = new URL(groupsViewer, fixture.origin);
    groupInventory.searchParams.set('filter', fixture.bridge);
    expect((await page.goto(groupInventory.href))?.status()).toBe(200);
    await expect(page.getByRole('heading', { name: 'Groups & Meters', exact: true })).toBeVisible();
    const scope = page.getByRole('region', { name: 'Observation scope', exact: true });
    const bridge = scope.getByLabel('Bridge', { exact: true });
    await expect(bridge.locator(`option[value="${fixture.bridgeId}"]`)).toHaveText(fixture.bridge);
    await expect(scope.getByText('Capture Group and Meter configuration for this Bridge.', { exact: true })).toBeVisible();
    await expect(scope.getByLabel('Table', { exact: true })).toHaveCount(0);
    await expect(scope.getByLabel('Cookie (optional decimal)', { exact: true })).toHaveCount(0);
    await expect(scope.getByLabel('Include raw Flow fields', { exact: true })).toHaveCount(0);
    await bridge.selectOption(fixture.bridgeId);

    const captures: string[] = [];
    const mutations: string[] = [];
    page.on('request', (request) => {
      const url = new URL(request.url());
      if (!url.pathname.startsWith(`${api}/openflow/`)) return;
      if (url.pathname === `${api}${observations}`) captures.push(url.search);
      if (request.method() !== 'GET') mutations.push(url.pathname);
    });
    const observedResponse = page.waitForResponse((reply) =>
      new URL(reply.url()).pathname === `${api}${observations}`);
    await scope.getByRole('button', { name: 'Observe OpenFlow', exact: true }).click();
    const response = await observedResponse;
    expect(response.request().method()).toBe('GET');
    expect(Object.fromEntries(new URL(response.url()).searchParams)).toEqual({
      table: '0', row_limit: '50', groups_meters: 'true',
    });
    const observed = await readPage(response);
    expect(observed.snapshot.bridge_id).toBe(fixture.bridgeId);
    expect(observed.evidence).toMatchObject({
      ownership: 'unknown',
      field_coverage: 'metadata-only',
      groups: 'observed',
      group_rows: expect.arrayContaining([expect.objectContaining({ group_id: 17 })]),
      group_meter_statistics: 'unknown',
    });

    const retained = `${fixture.origin}${groupsViewer}?snapshot=${observed.snapshot.id}&offset=0`;
    const snapshotPath = `${api}/openflow/snapshots/${observed.snapshot.id}`;
    await expect(page).toHaveURL(retained);
    const metadata = page.getByRole('region', { name: 'Group and Meter configuration', exact: true });
    await expect(metadata.getByText('Group 17 · Type 0', { exact: true })).toBeVisible();
    await expect(metadata.getByText('No Meter descriptors retained in this snapshot.', { exact: true })).toBeVisible();
    await expect(page.getByRole('region', { name: 'Retained OpenFlow rows', exact: true })).toHaveCount(0);
    await expect(page.getByRole('link', { name: 'Next page', exact: true })).toHaveCount(0);

    const retainedResponse = page.waitForResponse((reply) => {
      const url = new URL(reply.url());
      return url.pathname === snapshotPath && url.searchParams.get('offset') === '0';
    });
    await page.reload();
    expect(await readPage(await retainedResponse)).toEqual(observed);
    await expect(page).toHaveURL(retained);
    await expect(metadata.getByText('Group 17 · Type 0', { exact: true })).toBeVisible();
    await expect(page.getByRole('region', { name: 'Original snapshot', exact: true }).locator('time').first())
      .toHaveAttribute('datetime', observed.snapshot.observed_at);

    const deniedReads: string[] = [];
    deniedPage.on('request', (request) => {
      const path = new URL(request.url()).pathname;
      if (path.startsWith(`${api}/openflow/`)) deniedReads.push(path);
    });
    await deniedPage.goto(retained);
    await expect(deniedPage.getByRole('heading', { name: 'Groups & Meters', exact: true })).toBeVisible();
    await expect(deniedPage.getByText('Current permissions or connection do not allow OpenFlow observations.')).toBeVisible();
    await expect(deniedPage.getByRole('region', { name: 'Group and Meter configuration', exact: true })).toHaveCount(0);
    await expect(deniedPage.getByRole('button', { name: 'Download original snapshot as JSON', exact: true })).toHaveCount(0);
    expect(deniedReads).toEqual([]);
    expect(captures).toHaveLength(1);
    expect(mutations).toEqual([]);
  } finally {
    await deniedContext.close();
  }
});
