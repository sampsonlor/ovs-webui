import assert from 'node:assert/strict';
import { chromium, expect } from '@playwright/test';

const chunks = [];
for await (const chunk of process.stdin) chunks.push(chunk);
const fixture = JSON.parse(Buffer.concat(chunks));
const route = fixture.origin + '/admin/access/tls';
const open = (home) => chromium.launchPersistentContext(home + '/profile', {
  channel: 'chromium', headless: true, viewport: { width: 1440, height: 1000 },
  env: { ...process.env, HOME: home, XDG_CONFIG_HOME: home + '/config', XDG_DATA_HOME: home + '/.local/share' },
  serviceWorkers: 'block',
});
let stage = 'untrusted-profile';
let context;
try {
  context = await open(fixture.untrusted_home);
  const untrusted = context.pages()[0] ?? await context.newPage();
  const failure = await untrusted.goto(route).then(() => '', (error) => error.message);
  assert.match(failure, /ERR_CERT_AUTHORITY_INVALID/);
  await context.close();
  context = null;

  stage = 'trusted-profile';
  context = await open(fixture.trusted_home);
  const page = context.pages()[0] ?? await context.newPage();
  page.setDefaultTimeout(12000);
  assert.equal((await page.goto(route))?.status(), 200);
  assert.equal(await page.evaluate(() => window.isSecureContext), true);
  const reply = (resource, method) => page.waitForResponse((response) =>
    new URL(response.url()).pathname === '/api/v1' + resource && response.request().method() === method);
  const fillPassword = (locator) => locator.evaluate((input, value) => {
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
  }, fixture.password);

  stage = 'sign-in';
  await page.getByLabel('Username', { exact: true }).fill(fixture.username);
  await fillPassword(page.getByLabel('Password', { exact: true }));
  const signIn = reply('/sessions', 'POST');
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  assert.equal((await signIn).status(), 201);

  stage = 'reauthentication';
  const panel = page.getByRole('region', { name: 'Certificate enrollment', exact: true });
  const reauth = panel.getByLabel('Password for reauthentication', { exact: true });
  const chain = panel.getByLabel('Certificate chain file', { exact: true });
  const key = panel.getByLabel('Private key file', { exact: true });
  await expect(reauth).toBeVisible();
  assert.equal(await key.count(), 0);
  await fillPassword(reauth);
  const elevation = reply('/session/reauthentication', 'POST');
  await panel.getByRole('button', { name: 'Verify identity', exact: true }).click();
  assert.equal((await elevation).status(), 200);

  stage = 'enrollment';
  await chain.setInputFiles(fixture.chain);
  await key.setInputFiles(fixture.key);
  const submit = panel.getByRole('button', { name: 'Validate and create candidate', exact: true });
  await expect(submit).toBeDisabled();
  await panel.getByRole('checkbox', { name: 'Confirm sending these files to this management service.', exact: true }).check();
  const admission = reply('/certificates', 'POST');
  await submit.click();
  const response = await admission;
  assert.equal(response.status(), 202);
  const receipt = await response.json();
  assert.equal(receipt.resource_ref?.kind, 'certificate');
  const id = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
  for (const value of [receipt.resource_ref.id, receipt.job_id, receipt.correlation_id, receipt.request_epoch])
    assert.match(value, id);
  assert.equal(receipt.request_domain, 'management');
  await expect(panel.getByText('Certificate candidate recorded.', { exact: true })).toBeVisible();
  assert.equal(await chain.evaluate((input) => input.files.length), 0);
  assert.equal(await key.evaluate((input) => input.files.length), 0);
  assert.equal(await page.evaluate(() => [
    JSON.stringify(localStorage), JSON.stringify(sessionStorage), document.body.textContent,
  ].some((surface) => /BEGIN (?:[A-Z]+ )?PRIVATE KEY/.test(surface))), false);

  stage = 'evidence';
  // These reads use Chromium's HTTPS connection and the browser session. A
  // Playwright APIRequestContext would use a different TLS stack and trust.
  const [candidate, original, job] = await page.evaluate(async (accepted) => {
    const query = new URLSearchParams({ domain: 'management', epoch: accepted.request_epoch });
    const endpoints = [
      '/certificates/' + accepted.resource_ref.id,
      '/requests/' + encodeURIComponent(accepted.request_id) + '?' + query,
      '/jobs/' + accepted.job_id,
    ];
    return Promise.all(endpoints.map(async (path) => {
      const response = await fetch('/api/v1' + path, { cache: 'no-store', credentials: 'same-origin' });
      if (!response.ok) throw new Error('authoritative TLS evidence unavailable');
      return response.json();
    }));
  }, receipt);
  assert.equal(candidate.id, receipt.resource_ref.id);
  assert.equal(candidate.state, 'validated');
  assert.equal(Object.hasOwn(candidate, 'certificate_pem') || Object.hasOwn(candidate, 'private_key_pem'), false);
  assert.equal(original.request_id, receipt.request_id);
  assert.equal(original.request_epoch, receipt.request_epoch);
  assert.equal(original.request_domain, receipt.request_domain);
  assert.equal(original.correlation_id, receipt.correlation_id);
  assert.equal(original.state, 'completed');
  assert.deepEqual(original.resource_ref, receipt.resource_ref);
  assert.deepEqual(original.job_ref, { kind: 'job', id: receipt.job_id });
  assert.equal(job.id, receipt.job_id);
  assert.equal(job.operation, 'createCertificate');
  assert.equal(job.state, 'succeeded');
  assert.equal(job.request_id, receipt.request_id);
  assert.equal(job.request_epoch, receipt.request_epoch);
  assert.equal(job.request_domain, receipt.request_domain);
  assert.equal(job.correlation_id, receipt.correlation_id);
  assert.deepEqual(job.resource_ref, receipt.resource_ref);

  stage = 'review';
  const review = panel.getByRole('link', { name: 'Review certificate record', exact: true });
  assert.equal(new URL(await review.getAttribute('href'), fixture.origin).searchParams.get('filter'), receipt.resource_ref.id);
  await review.click();
  await expect(page.getByRole('cell', { name: 'validated', exact: true })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(panel.getByText('Use the desktop view to enroll a certificate candidate.', { exact: true })).toBeVisible();
  assert.equal(await key.count(), 0);
  assert.equal(await submit.count(), 0);
  await expect(page.getByRole('cell', { name: 'validated', exact: true })).toBeVisible();
  await context.close();
  context = null;
  console.log(JSON.stringify({ certificate_id: receipt.resource_ref.id }));
} catch {
  // Browser diagnostics may include a form value or network command. Retain only a fixed stage label.
  console.error('TLS_BROWSER_STAGE=' + stage);
  process.exitCode = 1;
} finally {
  await context?.close().catch(() => {});
}
