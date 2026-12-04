import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { ManagementNetworkObservation } from '../../clients/typescript/public-v1.generated';
import { expectObservationTime } from './observation-time';

const fixturePath = process.env.OVS_MANAGEMENT_NETWORK_FIXTURE;
if (!fixturePath) throw new Error('Requires the isolated native management network fixture.');
const fixture: {
  origin: string;
  username: string;
  password: string;
  interface: string;
  generation: string;
  phase: 'matched' | 'mismatched';
} = JSON.parse(readFileSync(fixturePath, 'utf8'));

const route = '/admin/management-network';
const endpoint = fixture.origin + '/api/v1/management-network';
const settings = fixture.origin + '/admin/settings';

async function openObservation(page: Page) {
  const response = page.waitForResponse((reply) => reply.url() === endpoint && reply.request().method() === 'GET');
  expect((await page.goto(fixture.origin + route))?.status()).toBe(200);
  const read = await response;
  expect(read.status()).toBe(200);
  return await read.json() as ManagementNetworkObservation;
}

test('Management Network renders the host-approved Interface and withholds a mismatched native identity', async ({ page }) => {
  await page.goto(settings);
  await page.getByLabel('Username', { exact: true }).fill(fixture.username);
  await page.getByLabel('Password', { exact: true }).fill(fixture.password);
  const signIn = page.waitForResponse((reply) =>
    reply.url() === fixture.origin + '/api/v1/sessions' && reply.request().method() === 'POST');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await signIn).status()).toBe(201);
  await expect(page.locator('#settings-language')).toHaveValue('en-US');

  const mutations: string[] = [];
  page.on('request', (request) => {
    if (request.url().startsWith(fixture.origin + '/api/v1/') && !['GET', 'HEAD'].includes(request.method()))
      mutations.push(request.method());
  });
  const snapshot = await openObservation(page);
  expect(snapshot.state).toBe('unbound');
  expect(snapshot.allowed_actions).toEqual([]);
  await expect(page.getByRole('heading', { name: 'Management path evidence', exact: true })).toBeVisible();
  const status = page.getByRole('main').getByRole('status');
  const generation = page.getByText(fixture.generation, { exact: true });
  const display = page.getByRole('main').locator('time');
  const link = page.getByRole('link', { name: 'View Interface', exact: true });
  if (fixture.phase === 'mismatched') {
    expect(snapshot).toMatchObject({
      reason: 'MANAGEMENT_NETWORK_INTERFACE_UNPROVEN',
      instance_generation: null, linux_association: 'unavailable', linux_observed_at: null,
    });
    expect(snapshot).not.toHaveProperty('interface_ref');
    await expect(status).toHaveText('The Interface no longer matches the approved OVS identity.');
    await page.getByRole('button', { name: 'Standard', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Expert', exact: true })).toBeVisible();
    await expect(link).toHaveCount(0);
    await expect(generation).toHaveCount(0);
    await expect(display).toHaveCount(0);
    expect(mutations).toEqual([]);
    return;
  }

  expect(snapshot).toMatchObject({
    reason: 'MANAGEMENT_NETWORK_LINK_INCARNATION_UNPROVEN',
    instance_generation: fixture.generation, interface_ref: { kind: 'interface', id: fixture.interface },
    linux_association: 'observed',
  });
  expect(snapshot.linux_observed_at).toBeTruthy();
  await expect(status).toHaveText('The Linux device was sampled. Its continuity and management path remain unverified.');
  await expect(link).toHaveAttribute('href', '/switching/interfaces/' + fixture.interface);
  await expect(generation).toHaveCount(0);
  await expect(display).toHaveCount(1);
  await expectObservationTime(display.first(), 'en-US', snapshot.linux_observed_at ?? undefined);
  await page.getByRole('button', { name: 'Standard', exact: true }).click();
  await expect(generation).toBeVisible();
  await expect(display).toHaveCount(2);
  await expectObservationTime(display.last(), 'en-US', snapshot.source.observed_at ?? undefined);
  await page.getByRole('button', { name: 'Expert', exact: true }).click();

  await page.goto(settings);
  await page.locator('#settings-language').selectOption('zh-CN');
  await page.setViewportSize({ width: 390, height: 844 });
  const mobile = await openObservation(page);
  expect(mobile.interface_ref).toEqual(snapshot.interface_ref);
  expect(mobile.linux_observed_at).toBeTruthy();
  expect(mobile.allowed_actions).toEqual([]);
  await expect(page.getByRole('heading', { name: '管理路径证据', exact: true })).toBeVisible();
  const mobileLink = page.getByRole('link', { name: '查看接口', exact: true });
  await expect(mobileLink).toHaveAttribute('href', '/switching/interfaces/' + fixture.interface);
  await expectObservationTime(display, 'zh-CN', mobile.linux_observed_at ?? undefined);
  await mobileLink.focus();
  await expect(mobileLink).toBeFocused();
  expect(mutations).toEqual([]);
});
