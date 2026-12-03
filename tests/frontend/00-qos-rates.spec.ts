import { test, expect, type Page } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import type { Resource } from '../../clients/typescript/public-v1.generated';

const path = process.env.OVS_FRONTEND_FIXTURE;
if (!path) throw new Error('Requires actual isolated Go/OVS services.');
const fixture: {
  origin: string;
  dbSocket: string;
  ovsDirectory: string;
  accounts: Record<string, string>;
  qosEdit: {
    id: string;
    port: string;
    bridge: string;
    uuid: string;
    queue: string;
  };
  qosAttach: {
    id: string;
    port: string;
    uuid: string;
    queue: string;
  };
  qosCreateName: string;
} = JSON.parse(readFileSync(path, 'utf8'));
const href = fixture.origin + '/switching/qos';
const vsctl = (...args: string[]) =>
  execFileSync(
    'ovs-vsctl',
    ['--timeout=5', `--db=unix:${fixture.dbSocket}`, ...args],
    {
      encoding: 'utf8',
    },
  ).trim();
// Read the root header since some tc releases emit malformed HFSC options JSON.
const qdiscs = (port: string) =>
  execFileSync('tc', ['qdisc', 'show', 'dev', port], { encoding: 'utf8' });

async function login(page: Page, user: string) {
  expect((await page.goto(href))?.status()).toBe(200);
  await page.getByLabel('Username', { exact: true }).fill(user);
  await page
    .getByLabel('Password', { exact: true })
    .fill(fixture.accounts[user]);
  const response = page.waitForResponse(
    (reply) =>
      reply.request().method() === 'POST' &&
      reply.url().endsWith('/api/v1/sessions'),
  );
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await response).status()).toBe(201);
  await page.goto(href);
}

async function applyQoS(page: Page, user: string, reason: string) {
  await page
    .getByRole('button', { name: 'Validate Candidate', exact: true })
    .click();
  await expect(
    page.getByText('Usable for this revision', { exact: true }),
  ).toBeVisible();
  await page.getByLabel('Verify your password').fill(fixture.accounts[user]);
  await page
    .getByRole('button', { name: 'Verify identity', exact: true })
    .click();
  await page.getByLabel('Change reason').fill(reason);
  await page.getByRole('checkbox', { name: /^I reviewed this Diff/ }).check();
  await page
    .getByRole('button', { name: 'Start Safe Apply', exact: true })
    .click();
  await expect(page.getByTestId('safe-state')).toHaveText(
    'awaiting-confirmation',
  );
}

async function rollbackQoS(page: Page) {
  await page
    .getByRole('button', { name: 'Request rollback', exact: true })
    .click();
  await expect(page.getByTestId('safe-state')).toHaveText('rolled-back');
}

test('Authorized QoS rate editing stages, validates, applies and restores the installed rates', async ({
  page,
  browser,
}) => {
  const detail = href + '/' + fixture.qosEdit.id;
  const read = async () => {
    const response = await page.request.get(
      fixture.origin + '/api/v1/qos/' + fixture.qosEdit.id,
    );
    expect(response.status()).toBe(200);
    return (await response.json()) as Resource;
  };
  const seeRate = async (maximum: string) => {
    await expect
      .poll(async () => {
        const qos = await read();
        return [
          qos.native_qos?.max_rate.bps,
          qos.linux_qos?.installed_rates?.maximum_bps,
        ];
      })
      .toEqual([maximum, maximum]);
  };
  const restricted = await browser.newPage({ ignoreHTTPSErrors: true });
  try {
    await login(restricted, 'browser-qos-runtime');
    await restricted.goto(detail);
    await expect(
      restricted.getByRole('heading', { name: 'Native configuration' }),
    ).toBeVisible();
    await expect(
      restricted.getByRole('button', { name: 'Edit QoS rates' }),
    ).toHaveCount(0);
    await expect(
      restricted.getByRole('button', { name: 'Review QoS detachment' }),
    ).toHaveCount(0);
  } finally {
    await restricted.close();
  }
  await login(page, 'browser-qos-edit');
  await page.goto(detail);
  await seeRate('8000000');
  const edit = page.getByRole('button', {
    name: 'Edit QoS rates',
    exact: true,
  });
  await page.setViewportSize({ width: 820, height: 960 });
  await expect(edit).toHaveCount(0);
  await expect(
    page.getByText('Use a desktop to stage QoS rate changes.'),
  ).toBeVisible();
  await page.setViewportSize({ width: 1440, height: 1000 });
  await edit.click();
  await page
    .getByLabel('QoS maximum rate (bit/s)', { exact: true })
    .fill('12000000');
  await page.getByLabel('Queue 7 minimum rate (bit/s)').fill('2000000');
  const maximum = page.getByLabel('Queue 7 maximum rate (bit/s)');
  await maximum.fill('16000000');
  const stage = page.getByRole('button', {
    name: 'Stage in Candidate',
    exact: true,
  });
  await stage.click();
  await expect(page.getByRole('alert')).toContainText('Each Queue minimum');
  await maximum.fill('4000000');
  await expect(
    page.getByRole('alert').filter({ hasText: 'Each Queue minimum' }),
  ).toHaveCount(0);
  const observedAt = page
    .getByText('Observed at', { exact: true })
    .locator('xpath=following-sibling::dd[1]');
  const initialObservation = await observedAt.textContent();
  await expect(observedAt).not.toHaveText(initialObservation ?? '');
  await expect(maximum).toHaveValue('4000000');
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-rate-editor.png',
    fullPage: true,
  });
  await stage.click();
  await expect(
    page.getByRole('heading', { name: 'Candidate Workspace' }),
  ).toBeVisible();
  const diff = page.getByRole('region', { name: 'Configuration Diff' });
  await expect(
    diff
      .getByRole('row', { name: /Queue 7 maximum rate/ })
      .getByRole('cell')
      .last(),
  ).toHaveText('4000000');
  await seeRate('8000000');
  await applyQoS(
    page,
    'browser-qos-edit',
    'Change rates on an isolated QoS test port',
  );
  await seeRate('12000000');
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-rate-applied.png',
    fullPage: true,
  });
  await rollbackQoS(page);
  await seeRate('8000000');
  expect(
    vsctl('get', 'Queue', fixture.qosEdit.queue, 'other_config:fixture-opaque'),
  ).toBe('keep');
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-rate-rolled-back.png',
    fullPage: true,
  });
});

test('Authorized QoS creation saves a reviewed profile and two queues with guarded rollback', async ({
  page,
  browser,
}) => {
  const user = 'browser-qos-create';
  const name = fixture.qosCreateName;
  const alias = `external_ids:ovs-webui-qos-profile=${name}`;
  const create = (p: Page) =>
    p.getByRole('button', { name: 'Create QoS profile', exact: true });
  const rootIDs = (table: string, ...where: string[]) =>
    vsctl(
      '--data=bare',
      '--no-headings',
      '--columns=_uuid',
      'find',
      table,
      ...where,
    )
      .split(/\s+/)
      .filter(Boolean)
      .sort();
  const originalProfiles = rootIDs('QoS');
  const originalQueues = rootIDs('Queue');
  const reader = await browser.newPage({ ignoreHTTPSErrors: true });
  try {
    await login(reader, 'browser-qos-create-reader');
    await expect(
      reader.getByRole('heading', { name: 'QoS & Queues' }),
    ).toBeVisible();
    await expect(create(reader)).toHaveCount(0);
    const listing = await reader.request.get(fixture.origin + '/api/v1/qos');
    expect(listing.ok()).toBe(true);
    expect((await listing.json()).qos_create?.aliases ?? []).toEqual([]);
  } finally {
    await reader.close();
  }

  await login(page, user);
  for (const width of [820, 390]) {
    await page.setViewportSize({ width, height: 950 });
    await expect(
      page.getByText('Use a desktop to stage QoS creation.', { exact: true }),
    ).toBeVisible();
    await expect(create(page)).toHaveCount(0);
  }
  await page.setViewportSize({ width: 1440, height: 1000 });
  await expect(create(page)).toBeEnabled();
  const preferences = await page.context().newPage();
  try {
    await preferences.goto(fixture.origin + '/admin/settings');
    await preferences.locator('#settings-language').selectOption('zh-CN');
    await page.getByRole('button', { name: '创建 QoS 配置', exact: true }).click();
    await expect(page.getByLabel('配置名称', { exact: true })).toBeFocused();
    const queue = page.getByRole('group', { name: '队列 1', exact: true });
    await expect(queue.getByLabel('队列编号', { exact: true })).toBeVisible();
    await page.getByRole('button', { name: '取消', exact: true }).click();
    await preferences.locator('#settings-language').selectOption('en-US');
    await expect(create(page)).toBeEnabled();
  } finally {
    await preferences.close();
  }
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await expect(create(page)).toBeEnabled();
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-creation-expert.png',
    fullPage: true,
  });
  await page.getByRole('button', { name: 'Expert', exact: true }).click();
  await create(page).focus();
  await page.keyboard.press('Enter');
  const profile = page.getByLabel('Profile name', { exact: true });
  await expect(profile).toBeFocused();
  await profile.selectOption({ label: name });
  await page
    .getByLabel('QoS maximum rate (bit/s)', { exact: true })
    .fill('8000000');
  await page.getByRole('button', { name: 'Add Queue', exact: true }).click();
  for (const [i, number, minimum, maximum] of [
    [1, '7', '1000000', '3000000'],
    [2, '9', '2000000', '4000000'],
  ] as const) {
    const queue = page.getByRole('group', { name: `Queue ${i}`, exact: true });
    await queue.getByLabel('Queue number', { exact: true }).fill(number);
    await queue
      .getByLabel('Minimum rate (bit/s)', { exact: true })
      .fill(minimum);
    await queue
      .getByLabel('Maximum rate (bit/s)', { exact: true })
      .fill(maximum);
  }
  const stage = page.getByRole('button', {
    name: 'Stage QoS creation',
    exact: true,
  });
  const secondNumber = page
    .getByRole('group', { name: 'Queue 2', exact: true })
    .getByLabel('Queue number', { exact: true });
  await secondNumber.fill('7');
  await stage.click();
  await expect(page.getByRole('alert')).toContainText(
    'Enter a different Queue number',
  );
  await secondNumber.fill('9');
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-creation-review.png',
    fullPage: true,
  });
  await stage.click();
  const diff = page.getByRole('region', { name: 'Configuration Diff' });
  const proposed = (field: string) =>
    diff
      .getByRole('row', { name: new RegExp(field) })
      .getByRole('cell')
      .last();
  await expect(proposed('QoS profile')).toHaveText(name);
  await expect(proposed('Queue 9 maximum rate')).toHaveText('4000000');
  expect(rootIDs('QoS')).toEqual(originalProfiles);
  expect(rootIDs('Queue')).toEqual(originalQueues);
  await applyQoS(page, user, 'Save an unbound HFSC profile in isolated OVSDB');
  const matches = rootIDs('QoS', alias);
  expect(matches).toHaveLength(1);
  const [id] = matches;
  expect(rootIDs('Port', `qos=${id}`)).toEqual([]);
  const first = vsctl('get', 'QoS', id, 'queues:7');
  const second = vsctl('get', 'QoS', id, 'queues:9');
  expect(first).not.toEqual(second);
  expect(rootIDs('Queue')).toEqual([...originalQueues, first, second].sort());
  expect(vsctl('get', 'Queue', second, 'other_config:max-rate')).toBe(
    '"4000000"',
  );
  await expect
    .poll(async () => {
      const listing = await page.request.get(fixture.origin + '/api/v1/qos');
      if (!listing.ok()) return null;
      const items = (await listing.json()).items as Resource[];
      const profile = items.find((item) => item.ovs_uuid === id)?.native_qos;
      return profile && { name: profile.name, binding: profile.binding_state };
    })
    .toEqual({ name, binding: 'unbound' });
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-creation-applied.png',
    fullPage: true,
  });
  await rollbackQoS(page);
  expect(rootIDs('QoS')).toEqual(originalProfiles);
  expect(rootIDs('Queue')).toEqual(originalQueues);
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-creation-rolled-back.png',
    fullPage: true,
  });
});

test('Authorized QoS detachment preserves the configuration and restores its live binding on rollback', async ({
  page,
}) => {
  const user = 'browser-qos-detach';
  await login(page, user);
  await page.goto(href + '/' + fixture.qosEdit.id);
  const review = page.getByRole('button', {
    name: 'Review QoS detachment',
    exact: true,
  });
  for (const width of [820, 390]) {
    await page.setViewportSize({ width, height: 960 });
    await expect(
      page.getByText('Use a desktop to stage QoS detachment.', { exact: true }),
    ).toBeVisible();
    await expect(review).toHaveCount(0);
  }
  await page.setViewportSize({ width: 1440, height: 1000 });
  await expect(review).toBeEnabled();
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await expect(
    page.getByRole('columnheader', { name: 'Management ID' }),
  ).toBeVisible();
  await expect(review).toBeEnabled();
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-detachment-expert.png',
    fullPage: true,
  });
  await page.getByRole('button', { name: 'Expert', exact: true }).click();
  await expect(review).toBeEnabled();
  await review.focus();
  await page.keyboard.press('Enter');
  await expect(
    page.getByRole('region', { name: 'QoS detachment' }),
  ).toContainText('removes egress shaping');
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-detachment-review.png',
    fullPage: true,
  });
  await page
    .getByRole('button', { name: 'Stage QoS detachment', exact: true })
    .click();
  const change = page
    .getByRole('region', { name: 'Configuration Diff' })
    .getByRole('row', { name: /Port QoS binding/ });
  await expect(change.getByRole('cell').last()).toHaveText('Unbound');
  expect(vsctl('get', 'Port', fixture.qosEdit.port, 'qos')).toBe(
    fixture.qosEdit.uuid,
  );
  await applyQoS(page, user, 'Detach a reviewed QoS from an isolated Port');
  expect(vsctl('get', 'Port', fixture.qosEdit.port, 'qos')).toBe('[]');
  expect(vsctl('get', 'QoS', fixture.qosEdit.uuid, 'queues:7')).toBe(
    fixture.qosEdit.queue,
  );
  expect(qdiscs(fixture.qosEdit.port)).toMatch(
    /^qdisc noqueue 0: root(?:\s|$)/m,
  );
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-detachment-applied.png',
    fullPage: true,
  });
  await rollbackQoS(page);
  expect(vsctl('get', 'Port', fixture.qosEdit.port, 'qos')).toBe(
    fixture.qosEdit.uuid,
  );
  expect(qdiscs(fixture.qosEdit.port)).toMatch(/^qdisc hfsc 1: root(?:\s|$)/m);
  expect(
    vsctl('get', 'Queue', fixture.qosEdit.queue, 'other_config:fixture-opaque'),
  ).toBe('keep');
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-detachment-rolled-back.png',
    fullPage: true,
  });
});

test('Authorized QoS attachment installs the saved profile and restores an unbound Port on rollback', async ({
  page,
  browser,
}) => {
  const user = 'browser-qos-attach';
  const { id, port, uuid, queue } = fixture.qosAttach;
  const detail = href + '/' + id;
  vsctl('clear', 'Port', port, 'qos');
  await expect
    .poll(() => qdiscs(port))
    .toMatch(/^qdisc noqueue 0: root(?:\s|$)/m);
  const review = (p: Page) =>
    p.getByRole('button', { name: 'Review QoS attachment', exact: true });
  const reader = await browser.newPage({ ignoreHTTPSErrors: true });
  try {
    await login(reader, 'browser-qos-runtime');
    await reader.goto(detail);
    await expect(
      reader.getByRole('heading', { name: 'Native configuration' }),
    ).toBeVisible();
    await expect(review(reader)).toHaveCount(0);
  } finally {
    await reader.close();
  }

  await login(page, user);
  await expect
    .poll(async () => {
      const r = await page.request.get(
        fixture.origin + '/api/v1/qos/' + fixture.qosEdit.id,
      );
      return r.ok() ? (await r.json()).native_qos?.binding_state : undefined;
    })
    .toBe('unbound');
  await page.goto(href + '/' + fixture.qosEdit.id);
  await expect(
    page.getByRole('heading', { name: 'Native configuration' }),
  ).toBeVisible();
  await expect(
    page.getByText(
      'Attachment requires a separate administrator grant for a target Port and this QoS.',
      { exact: true },
    ),
  ).toBeVisible();
  await expect(review(page)).toHaveCount(0);
  await page.goto(detail);
  for (const width of [820, 390]) {
    await page.setViewportSize({ width, height: 960 });
    await expect(
      page.getByText('Use a desktop to stage QoS attachment.', { exact: true }),
    ).toBeVisible();
    await expect(review(page)).toHaveCount(0);
  }
  await page.setViewportSize({ width: 1440, height: 1000 });
  await expect(review(page)).toBeEnabled();
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await expect(
    page.getByRole('columnheader', { name: 'Management ID' }),
  ).toBeVisible();
  await expect(review(page)).toBeEnabled();
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-attachment-expert.png',
    fullPage: true,
  });
  await page.getByRole('button', { name: 'Expert', exact: true }).click();
  await review(page).focus();
  await page.keyboard.press('Enter');
  const selection = page.getByRole('region', { name: 'QoS attachment' });
  await expect(selection).toContainText('egress shaping');
  const target = selection.getByRole('combobox', { name: 'Target Port' });
  await expect(target).toBeFocused();
  await target.selectOption({ label: port });
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-attachment-review.png',
    fullPage: true,
  });
  await selection
    .getByRole('button', { name: 'Stage QoS attachment', exact: true })
    .click();
  const change = page
    .getByRole('region', { name: 'Configuration Diff' })
    .getByRole('row', { name: /Port QoS binding/ });
  await expect(change).toContainText('Unbound');
  await expect(change.getByRole('cell').last()).toHaveText(
    `QoS · ${id.slice(0, 8)}`,
  );
  expect(vsctl('get', 'Port', port, 'qos')).toBe('[]');
  await applyQoS(page, user, 'Attach a reviewed QoS to an isolated Port');
  expect(vsctl('get', 'Port', port, 'qos')).toBe(uuid);
  expect(qdiscs(port)).toMatch(/^qdisc hfsc 1: root(?:\s|$)/m);
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-attachment-applied.png',
    fullPage: true,
  });
  await rollbackQoS(page);
  expect(vsctl('get', 'Port', port, 'qos')).toBe('[]');
  expect(qdiscs(port)).toMatch(/^qdisc noqueue 0: root(?:\s|$)/m);
  expect(vsctl('get', 'QoS', uuid, 'queues:7')).toBe(queue);
  expect(vsctl('get', 'Queue', queue, 'dscp')).toBe('0');
  expect(vsctl('get', 'Queue', queue, 'other_config:fixture-opaque')).toBe(
    'keep',
  );
  await page.screenshot({
    path: 'test-results/frontend-evidence/qos-attachment-rolled-back.png',
    fullPage: true,
  });

  // Return the shared topology to its original size before its browser cases.
  vsctl('--if-exists', 'del-br', fixture.qosEdit.bridge);
  vsctl('--if-exists', 'destroy', 'QoS', fixture.qosEdit.uuid);
  vsctl('--if-exists', 'destroy', 'Queue', fixture.qosEdit.queue);
  vsctl('--if-exists', 'destroy', 'QoS', uuid);
  vsctl('--if-exists', 'destroy', 'Queue', queue);
  await expect
    .poll(async () => {
      const response = await page.request.get(
        fixture.origin +
          '/api/v1/ports?filter=' +
          encodeURIComponent(fixture.qosEdit.port),
      );
      expect(response.status()).toBe(200);
      return (await response.json()).items.length;
    })
    .toBe(0);
});
