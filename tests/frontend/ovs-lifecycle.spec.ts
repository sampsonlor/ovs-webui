import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { OVSLifecycleEvidence } from '../../clients/typescript/public-v1.generated';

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

test('OVS Lifecycle distinguishes live daemon identity from missing package authority', async ({ page, browser }) => {
  await login(page, 'browser-lifecycle');
  await expect(page.getByRole('heading', { name: 'OVS Lifecycle', exact: true })).toBeVisible();
  const running = page.getByRole('region', { name: 'Running OVS services' });
  await expect(running.getByRole('heading', { name: 'OVS database server', exact: true })).toBeVisible();
  await expect(running.getByRole('heading', { name: 'OVS switch daemon', exact: true })).toBeVisible();
  const refresh = page.getByRole('button', { name: 'Refresh lifecycle evidence', exact: true });
  await expect.poll(async () => {
    const reply = page.waitForResponse(
      (response) => response.url() === fixture.origin + resource && response.request().method() === 'GET',
      { timeout: 5_000 },
    );
    await refresh.click();
    const response = await reply;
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
  await page.getByLabel('Language', { exact: true }).selectOption('zh-CN');
  await page.goto(fixture.origin + path);
  await expect(page.getByRole('region', { name: 'OVSDB 绑定', exact: true })
    .getByText('已验证', { exact: true })).toBeVisible();
  const localizedAdmission = page.getByRole('region', { name: '升级准入', exact: true });
  await expect(localizedAdmission).toContainText('无法将已安装软件包绑定到此审阅记录。');
  await expect(localizedAdmission.getByRole('button')).toHaveCount(0);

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
