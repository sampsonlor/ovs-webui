import { expect, test, type Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type { LocalAAAStatus, Login } from '../../clients/typescript/public-v1.generated';
import { postExample } from './operator-guide-examples';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires the isolated native Go/OVS frontend fixture.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));
const route = '/admin/access/aaa';
const endpoint = '/api/v1/aaa';
const sessions = '/api/v1/sessions';

test.use({ screenshot: 'off', trace: 'off', video: 'off' });

async function localSignIn(page: Page, account: string) {
  try {
    await page.getByLabel('Authentication provider', { exact: true }).selectOption('local');
    await page.getByLabel('Username', { exact: true }).fill(account);
    await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[account]);
    const response = page.waitForResponse((reply) =>
      reply.request().method() === 'POST' && new URL(reply.url()).pathname === sessions);
    await page.getByRole('button', { name: 'Sign in', exact: true }).click();
    expect((await response).status()).toBe(201);
  } catch {
    throw new Error('Fixture Local sign-in failed.');
  }
}

test('opens the formal AAA route with real Manager Local admission evidence', async ({ page }) => {
  expect((await page.goto(fixture.origin + route))?.status()).toBe(200);
  const read = page.waitForResponse((reply) =>
    reply.request().method() === 'GET' && new URL(reply.url()).pathname === endpoint);
  await localSignIn(page, 'browser-page-admin');
  const response = await read;
  expect(response.status()).toBe(200);
  const status: LocalAAAStatus = await response.json();
  expect(status.active_chain).toEqual(['local']);
  expect(status.allowed_actions).toEqual([]);
  expect(status.local_administrator).toBe('present');
  expect(status.tacacs_reason).toBe('AUTH_PROVIDER_UNAVAILABLE');
  expect(status.local_admin_sign_in_at).toBeTruthy();
  await expect(page.getByRole('heading', { name: 'Authentication chain', exact: true })).toBeVisible();
  await expect(page.getByText('Choose Local explicitly on the sign-in page.', { exact: true })).toBeVisible();
  await expect(page.getByRole('link', { name: 'AAA', exact: true })).toHaveAttribute('href', route);
});

test('operator guide recovers from unavailable TACACS+ using a separate Local administrator session', async ({ browser, page }) => {
  expect((await page.goto(fixture.origin + route))?.status()).toBe(200);
  await localSignIn(page, 'browser-aaa-security');
  await expect(page.getByText('Local emergency sign-in is unverified for this session.', { exact: true })).toBeVisible();
  const context = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const emergency = await context.newPage();
    expect((await emergency.goto(fixture.origin + route))?.status()).toBe(200);
    const attempt = { ...postExample<Login>(sessions), provider: 'tacacs' };
    const unavailable = await emergency.evaluate(async ({ sessions, attempt }) => {
      const reply = await fetch(sessions, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(attempt),
      });
      const body = await reply.json() as { code?: string };
      const current = await fetch('/api/v1/session', { cache: 'no-store' });
      return { status: reply.status, code: body.code, sessionStatus: current.status };
    }, { sessions, attempt });
    expect(unavailable).toEqual({ status: 503, code: 'AUTH_PROVIDER_UNAVAILABLE', sessionStatus: 401 });
    await localSignIn(emergency, 'browser-aaa-emergency');
    await expect(emergency.getByText('This session signed in as a protected Local administrator.', { exact: false })).toBeVisible();
    const evidence = emergency.getByRole('region', { name: 'Verify Local emergency sign-in' });
    await expect(evidence.locator('time')).toHaveAttribute('datetime', /T.*Z$/);
    const original = await page.request.get(fixture.origin + endpoint);
    expect(original.status()).toBe(200);
    expect((await original.json() as LocalAAAStatus).local_admin_sign_in_at).toBeUndefined();
  } finally {
    await context.close();
  }
});

test('Reader opens the formal link without acquiring AAA read authority', async ({ page }) => {
  let policyRead = false;
  page.on('request', (request) => {
    if (new URL(request.url()).pathname === endpoint) policyRead = true;
  });
  expect((await page.goto(fixture.origin + route))?.status()).toBe(200);
  await localSignIn(page, 'browser-page-reader');
  await expect(page.getByText('You do not have permission to read AAA policy.', { exact: true })).toBeVisible();
  expect(policyRead).toBe(false);
  await expect(page.getByRole('link', { name: 'AAA', exact: true })).toHaveCount(0);
  const denied = await page.request.get(fixture.origin + endpoint);
  expect(denied.status()).toBe(403);
});
