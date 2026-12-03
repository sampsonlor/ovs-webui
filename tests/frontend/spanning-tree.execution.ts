import { test, expect, type BrowserContext, type Page } from '@playwright/test';
import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import type { Transaction } from '../../clients/typescript/public-v1.generated';

if (!process.env.OVS_SPANNING_TREE_FRONTEND_FIXTURE)
  throw new Error('Requires the qualified native OVS / production service fixture.');
const fixture = JSON.parse(readFileSync(process.env.OVS_SPANNING_TREE_FRONTEND_FIXTURE, 'utf8'));
const source = `/bridges/${fixture.bridge.management_id}/spanning-tree`;
const href = fixture.origin + `/switching/spanning-tree/${fixture.bridge.management_id}`;
const output = 'test-results/ovs-witness/frontend-evidence';
const native = () => execFileSync(fixture.nativeBinary,
  ['--timeout=5', `--db=unix:${fixture.dbSocket}`, 'get', 'Bridge', 'br-native-tree', 'stp_enable', 'rstp_enable', 'other_config'],
  { encoding: 'utf8' }).trim();
async function get(context: BrowserContext, path: string) {
  const r = await context.request.get(fixture.origin + '/api/v1' + path);
  expect(r.status(), path).toBe(200);
  return r.json();
}
async function waitForTransaction(context: BrowserContext, path: string, state: string) {
  let transaction: Transaction | undefined;
  await expect.poll(async () => {
    const response = await context.request.get(fixture.origin + '/api/v1' + path);
    if (response.status() === 503) return 'temporarily-unavailable';
    expect(response.status(), path).toBe(200);
    const current: Transaction = await response.json();
    expect(`/transactions/${current.id}`).toBe(path);
    if (current.safe_apply === state) transaction = current;
    return current.safe_apply;
  }).toBe(state);
  if (!transaction) throw new Error(`Missing transaction evidence for ${state}`);
  return transaction;
}
async function screen(page: Page, name: string) {
  mkdirSync(output, { recursive: true });
  await page.screenshot({ path: `${output}/${name}.png`, fullPage: true });
}
async function login(page: Page, name: string) {
  await page.goto(href);
  await page.getByLabel('Username', { exact: true }).fill(name);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[name]);
  const reply = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/api/v1/sessions'));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await reply).status()).toBe(201);
  await page.goto(href);
  await expect(page.getByRole('region', { name: 'Spanning tree change preparation', exact: true })).toBeVisible();
}
async function stage(page: Page, protocol: 'stp'|'rstp', priority: string) {
  await page.getByRole('region', { name: 'Spanning tree change preparation', exact: true }).locator('summary').click();
  await page.getByLabel('Spanning tree protocol', { exact: true }).selectOption(protocol);
  await page.getByLabel(protocol.toUpperCase() + ' priority', { exact: true }).fill(priority);
  await page.keyboard.press('Tab');
  const nextField=protocol==='stp'?'STP hello time (seconds)':'RSTP max age (seconds)';
  await expect(page.getByLabel(nextField, { exact: true })).toBeFocused();
  await screen(page, 'native-tree-editor-' + protocol);
  await page.getByRole('button', { name: 'Stage spanning tree change', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Candidate Workspace', exact: true })).toBeVisible();
  const c = await get(page.context(), '/candidate');
  expect(c.intents[0].operation).toBe('bridge.spanning-tree.configure');
  expect(c.diff).toHaveLength(9);
  await page.getByRole('button', { name: 'Validate Candidate', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Diff & Validation', exact: true })).toBeVisible();
  await expect(page.getByText('Usable for this revision', { exact: true })).toBeVisible();
  await page.getByLabel('Change reason', { exact: true }).fill('Synthetic native spanning-tree qualification');
  await page.getByRole('checkbox').check();
  await expect(page.getByRole('button', { name: 'Start Safe Apply', exact: true })).toBeEnabled();
}
async function apply(page: Page) {
  await page.getByRole('button', { name: 'Start Safe Apply', exact: true }).click();
  await expect(page).toHaveURL(/\/changes\/transactions\/[0-9a-f-]+$/);
  const path = new URL(page.url()).pathname.replace('/changes', '');
  const transaction = await waitForTransaction(page.context(), path, 'awaiting-confirmation');
  expect(transaction.applied_outcome).toBe('applied');
  expect(transaction.applied_evidence.next_cfg_target).not.toBeNull();
  await expect(page.getByTestId('safe-state')).toHaveText('awaiting-confirmation');
  await expect(page.getByRole('button', { name: 'Confirm configuration', exact: true })).toBeEnabled();
  return path;
}

async function confirm(page: Page) {
  // Match the formal browser suite's explicit review flow. A watchdog update
  // can invalidate the displayed sequence without executing this decision.
  for (let review = 0; review < 4; review++) {
    const reply = page.waitForResponse(r =>
      r.request().method() === 'POST' && r.url().endsWith('/decisions'));
    await page.getByRole('button', { name: 'Confirm configuration', exact: true }).click();
    const response = await reply;
    if (response.status() === 202) {
      await expect(page.getByTestId('safe-state')).toHaveText('confirmed');
      return;
    }
    const problem = await response.json();
    expect(response.status()).toBe(409);
    expect(problem.code).toBe('TRANSACTION_VERSION_CHANGED');
    expect(problem.command_effect).toBe('not-started');
    await expect(page.getByRole('button', { name: 'Recover original request' })).toHaveCount(0);
    await page.getByRole('button', { name: 'Refresh evidence', exact: true }).click();
    await expect(page.getByTestId('safe-state')).toHaveText('awaiting-confirmation');
    await expect(page.getByRole('button', { name: 'Confirm configuration', exact: true })).toBeEnabled();
  }
  throw new Error('Transaction did not stabilize for an explicitly reviewed confirmation');
}

test('default hardened service refuses unproven native source without changing OVS', async ({ page }) => {
  await login(page, 'native-tree-denied');
  const before = native();
  await stage(page, 'rstp', '4096');
  const reply = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith('/api/v1/transactions'));
  await page.getByRole('button', { name: 'Start Safe Apply', exact: true }).click();
  const denied = await reply;
  expect(denied.status()).toBe(409);
  expect((await denied.json()).code).toBe('SPANNING_TREE_EXECUTION_EVIDENCE_UNPROVEN');
  expect(native()).toBe(before);
  await screen(page, 'native-source-restricted');
});

test('qualified native execution reviews responsive UI and confirms actual installed RSTP', async ({ page }) => {
  // Explicit test-only profile transition. The shipped default unit is never
  // weakened and there is no automatic privilege or source fallback in mgrd.
  expect(fixture.unit).toMatch(/^ovs-mgrd-inventory-[0-9a-f]+\.service$/);
  expect(fixture.unitPath).toBe('/etc/systemd/system/' + fixture.unit);
  const unit = readFileSync(fixture.unitPath, 'utf8');
  expect(unit).toContain('CapabilityBoundingSet=CAP_CHOWN CAP_NET_RAW\n');
  execFileSync('systemctl', ['is-active', '--quiet', fixture.unit]);
  execFileSync('systemctl', ['stop', fixture.unit]);
  writeFileSync(fixture.unitPath, unit.replace('CapabilityBoundingSet=CAP_CHOWN CAP_NET_RAW\n',
    'CapabilityBoundingSet=CAP_CHOWN CAP_NET_RAW CAP_SYS_PTRACE\n'));
  execFileSync('systemctl', ['daemon-reload']);
  execFileSync('systemctl', ['reset-failed', fixture.unit]);
  execFileSync('systemctl', ['start', fixture.unit]);
  await login(page, 'native-tree-confirm');
  await expect.poll(async () => (await get(page.context(), source)).execution.available).toBe(true);
  const preferences = await page.context().newPage();
  try {
    await preferences.goto(fixture.origin + '/admin/settings');
    await preferences.locator('#settings-language').selectOption('zh-CN');
    const editor = page.getByRole('region', { name: '准备生成树变更', exact: true });
    await editor.locator('summary').click();
    const protocol = editor.getByLabel('生成树协议', { exact: true });
    await protocol.selectOption('rstp');
    await expect(editor.getByLabel('RSTP 优先级', { exact: true })).toBeVisible();
    await expect(protocol).toHaveValue('rstp');
    await editor.locator('summary').click();
    await preferences.locator('#settings-language').selectOption('en-US');
    await expect(page.getByRole('region', { name: 'Spanning tree change preparation', exact: true })).toBeVisible();
  } finally {
    await preferences.close();
  }
  await screen(page, 'native-tree-standard');
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await screen(page, 'native-tree-expert');
  await page.getByRole('button', { name: 'Toggle color theme', exact: true }).click();
  await screen(page, 'native-tree-dark');
  await page.getByRole('button', { name: 'Toggle color theme', exact: true }).click();
  for (const [width, height, label] of [[900,1100,'tablet'],[390,844,'mobile']] as const) {
    await page.setViewportSize({ width, height });
    await expect(page.getByRole('button', { name: 'Stage spanning tree change', exact: true })).toHaveCount(0);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    await screen(page, 'native-tree-' + label);
  }
  await page.setViewportSize({ width:1440, height:1000 });
  await stage(page, 'rstp', '4096');
  await screen(page, 'native-tree-validation');
  const path = await apply(page);
  await screen(page, 'native-tree-awaiting-confirmation');
  await expect(page.getByRole('button', { name: 'Confirm configuration', exact: true })).toBeEnabled();
  await confirm(page);
  await waitForTransaction(page.context(), path, 'confirmed');
  await expect(page.getByTestId('safe-state')).toHaveText('confirmed');
  const row = await get(page.context(), source);
  expect(row.spanning_tree.protocol).toBe('rstp');
  expect(row.spanning_tree.configuration['rstp-priority'].value).toBe('4096');
  await screen(page, 'native-tree-confirmed');
});

test('actual management path loss restores captured native flags and raw parameters without replay', async ({ page }) => {
  await login(page, 'native-tree-recover');
  const original = native();
  await stage(page, 'stp', '8192');
  const path = await apply(page);
  try {
    execFileSync('ip', ['link', 'set', fixture.probeInterface, 'down']);
    await expect.poll(() => native()).toBe(original);
  } finally {
    execFileSync('ip', ['link', 'set', fixture.probeInterface, 'up']);
  }
  await waitForTransaction(page.context(), path, 'rolled-back');
  await expect(page.getByTestId('safe-state')).toHaveText('rolled-back');
  const counter = () => execFileSync(fixture.nativeBinary,
    ['--timeout=5',`--db=unix:${fixture.dbSocket}`,'get','Open_vSwitch','.','next_cfg'],{encoding:'utf8'}).trim();
  const settled = counter();
  await page.getByRole('button', { name: 'Refresh evidence', exact: true }).click();
  await expect(page.getByTestId('safe-state')).toHaveText('rolled-back');
  expect(native()).toBe(original);
  expect(counter()).toBe(settled);
  await screen(page, 'native-tree-management-recovered');
});
