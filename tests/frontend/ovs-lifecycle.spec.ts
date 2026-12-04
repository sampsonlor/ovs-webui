import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { OVSLifecycleEvidence } from '../../clients/typescript/public-v1.generated';
import { expectObservationTime } from './observation-time';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires the isolated native Go/OVS frontend fixture.');
const fixture: {
  origin: string;
  accounts: Record<string, string>;
  lifecycleReview: { generation: string; targetVersion: string };
} = JSON.parse(readFileSync(fixturePath, 'utf8'));
const path = '/admin/ovs-lifecycle';
const resource = '/api/v1/ovs-lifecycle/evidence';

async function login(page: Page, account: string) {
  expect((await page.goto(fixture.origin + path))?.status()).toBe(200);
  await page.getByLabel('Username', { exact: true }).fill(account);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[account]);
  const signedIn = page.waitForResponse(
    (reply) => reply.request().method() === 'POST' && reply.url().endsWith('/api/v1/sessions'),
  );
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await signedIn).status()).toBe(201);
}

async function refreshEvidence(page: Page, name: string) {
  const response = page.waitForResponse(
    (reply) => reply.url() === fixture.origin + resource && reply.request().method() === 'GET',
    { timeout: 5_000 },
  );
  const refresh = page.getByRole('button', { name, exact: true });
  await refresh.focus();
  await expect(refresh).toBeFocused();
  await page.keyboard.press('Enter');
  return await response;
}

async function expectPageFits(page: Page) {
  await expect.poll(() => page.evaluate(
    () => document.documentElement.scrollWidth <= window.innerWidth + 1,
  )).toBe(true);
}

test('OVS Lifecycle distinguishes live daemon identity from missing package authority', async ({ page, browser }) => {
  await login(page, 'browser-lifecycle');
  await expect(page.getByRole('heading', { name: 'OVS Lifecycle', exact: true })).toBeVisible();
  const running = page.getByRole('region', { name: 'Running OVS services' });
  await expect(running.getByRole('heading', { name: 'OVS database server', exact: true })).toBeVisible();
  await expect(running.getByRole('heading', { name: 'OVS switch daemon', exact: true })).toBeVisible();
  await expect.poll(async () => {
    const response = await refreshEvidence(page, 'Refresh lifecycle evidence');
    if (!response.ok()) return { status: response.status() };
    const observed: OVSLifecycleEvidence = await response.json();
    return { ...observed, hasPackageVersion: Object.hasOwn(observed.package, 'version') };
  }).toMatchObject({
    database: { identity_state: 'verified', version_state: 'unknown' },
    switch_daemon: { identity_state: 'verified', version_state: 'unknown' },
    binding: {
      state: 'verified',
      instance_generation: fixture.lifecycleReview.generation,
      schema_sha256: expect.stringMatching(/^[a-f0-9]{64}$/),
    },
    package: { state: 'unknown' },
    hasPackageVersion: false,
    preflight: {
      state: 'unknown',
      reason: 'installation-unproven',
      expected_generation_id: fixture.lifecycleReview.generation,
      target_version: fixture.lifecycleReview.targetVersion,
    },
  });
  await expect(page.getByRole('region', { name: 'OVSDB binding' }).getByText('Verified', { exact: true })).toBeVisible();
  const admission = page.getByRole('region', { name: 'Upgrade admission' });
  await expect(admission.getByRole('heading', { name: 'Reviewed transition preflight' })).toBeVisible();
  await expect(admission.getByText(fixture.lifecycleReview.targetVersion, { exact: true })).toBeVisible();
  await expect(admission).toContainText('The installed package could not be bound to this review.');
  await expect(admission).toContainText('unavailable');
  await expect(admission.getByRole('button')).toHaveCount(0);

  await page.goto(fixture.origin + '/admin/settings');
  await page.locator('#settings-theme').selectOption('dark');
  await page.locator('#settings-depth').selectOption('expert');
  await page.locator('#settings-language').selectOption('zh-CN');
  await page.setViewportSize({ width: 900, height: 950 });
  await page.goto(fixture.origin + path);
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(page.locator('html')).toHaveClass(/\bdark\b/);
  const binding = page.getByRole('region', { name: 'OVSDB 绑定', exact: true });
  await expect(binding.getByText('已验证', { exact: true })).toBeVisible();
  const localized = await refreshEvidence(page, '刷新生命周期证据');
  expect(localized.status()).toBe(200);
  const sample: OVSLifecycleEvidence = await localized.json();
  expect(sample.binding.observed_at).toMatch(/^\d{4}-\d{2}-\d{2}T/);
  expect(sample.preflight?.observed_at).toMatch(/^\d{4}-\d{2}-\d{2}T/);
  await expectObservationTime(binding.locator('time'), 'zh-CN', sample.binding.observed_at);
  await expect(binding.getByText(fixture.lifecycleReview.generation, { exact: true })).toBeVisible();
  const localizedAdmission = page.getByRole('region', { name: '升级准入', exact: true });
  await expect(localizedAdmission).toContainText('无法将已安装软件包绑定到此审阅记录。');
  await expectObservationTime(localizedAdmission.locator('time'), 'zh-CN', sample.preflight?.observed_at);
  await expect(localizedAdmission.getByRole('button')).toHaveCount(0);
  await expectPageFits(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole('button', { name: '专家', exact: true }).click();
  await expect(page.getByRole('button', { name: '标准', exact: true })).toBeVisible();
  await expect(binding.getByText('已验证', { exact: true })).toBeVisible();
  await expect(binding.getByText(fixture.lifecycleReview.generation, { exact: true })).toHaveCount(0);
  await expect(localizedAdmission.locator('time')).toHaveCount(0);
  await expect(localizedAdmission.getByRole('button')).toHaveCount(0);
  await expectPageFits(page);

  const denied = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const deniedPage = await denied.newPage();
    await login(deniedPage, 'browser-lifecycle-state-only');
    const rejected = await deniedPage.request.get(fixture.origin + resource);
    expect(rejected.status()).toBe(403);
    await expect(deniedPage.getByRole('region', { name: 'Running OVS services' })).toHaveCount(0);
    await expect(deniedPage.getByRole('heading', { name: 'Reviewed transition preflight' })).toHaveCount(0);
  } finally {
    await denied.close();
  }
});

test('synthetic Lifecycle rollback matrix scrolls by keyboard within the zoomed page', async ({ page }) => {
  await login(page, 'browser-lifecycle');
  const live = await page.request.get(fixture.origin + resource);
  expect(live.status()).toBe(200);
  const observed: OVSLifecycleEvidence = await live.json();
  const axis = { declared: 'supported', effective: 'unknown', evidence: 'missing' } as const;
  // The native fixture does not have installed-package authority. Supply only
  // the conditional display data in this separate browser layout check.
  await page.route(fixture.origin + resource, (route) => route.fulfill({
    json: {
      ...observed,
      preflight: {
        ...observed.preflight,
        state: 'missing-prerequisites', reason: 'required-evidence-failed',
        rollback: { declared: 'supported', effective: 'unknown', packages: axis, native_configuration: axis, management_path: axis },
      },
    } satisfies OVSLifecycleEvidence,
  }));
  await page.setViewportSize({ width: 640, height: 900 });
  await page.reload();
  const matrix = page.getByRole('region', { name: 'Rollback evidence', exact: true });
  await expect(matrix).toHaveCount(0);
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await page.evaluate(() => { document.documentElement.style.fontSize = '200%'; });
  await expect(matrix.getByRole('rowheader', { name: 'Management path', exact: true })).toBeVisible();
  await expect(matrix.getByRole('columnheader', { name: 'Effective grade', exact: true })).toBeVisible();
  await expect(matrix.getByRole('row', { name: /Management path/ })).toContainText('unknown');
  await expect(matrix).toHaveAttribute('tabindex', '0');
  await expect.poll(() => matrix.evaluate((region) => region.scrollWidth - region.clientWidth)).toBeGreaterThan(0);
  await matrix.focus();
  await expect(matrix).toBeFocused();
  await page.keyboard.press('ArrowRight');
  await expect.poll(() => matrix.evaluate((region) => region.scrollLeft)).toBeGreaterThan(0);
  await expectPageFits(page);
});
