import assert from 'node:assert/strict';
import { chromium, expect } from '@playwright/test';

const chunks = [];
for await (const chunk of process.stdin) chunks.push(chunk);
const fixture = JSON.parse(Buffer.concat(chunks));
const route = fixture.origin + '/admin/access/tls';
const open = (home, profile = 'profile') => chromium.launchPersistentContext(home + '/' + profile, {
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
  let page = context.pages()[0] ?? await context.newPage();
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

  stage = 'activate';
  const certificateID = receipt.resource_ref.id;
  const resource = '/certificates/' + certificateID;
  const lifecycle = () => page.getByRole('region', { name: 'Certificate activation', exact: true });
  const select = () => lifecycle().getByLabel('Certificate to review', { exact: true });
  const readCurrent = () => lifecycle().getByRole('button', { name: 'Review current certificate', exact: true });
  const startTrial = lifecycle().getByRole('button', { name: 'Start certificate trial', exact: true });
  const authorizedRead = (path) => page.evaluate(async (target) => {
    const response = await fetch('/api/v1' + target, { cache: 'no-store', credentials: 'same-origin' });
    if (!response.ok) throw new Error('TLS evidence unavailable');
    return response.json();
  }, path);
  const previous = await authorizedRead('/certificates/' + fixture.active_certificate);
  assert.equal(previous.state, 'active');
  assert.equal(previous.tls_served_on_connection, true);
  assert.equal(candidate.tls_served_on_connection, false);
  await select().selectOption(certificateID);
  await readCurrent().click();
  await expect(lifecycle().getByText('Certificate activation and confirmation require the desktop view.', { exact: true })).toBeVisible();
  assert.equal(await startTrial.count(), 0);
  await page.setViewportSize({ width: 1440, height: 1000 });
  await expect(startTrial).toBeDisabled();
  let confirmationPosts = 0;
  page.on('request', (request) => {
    if (request.method() === 'POST' && new URL(request.url()).pathname.endsWith('/confirmations')) confirmationPosts++;
  });
  await lifecycle().getByRole('checkbox', { name: 'Start the trial for this reviewed certificate.', exact: true }).check();
  const activation = reply(resource + '/activations', 'POST');
  await startTrial.click();
  const actResponse = await activation;
  assert.equal(actResponse.status(), 202);
  assert.equal(actResponse.request().headers()['if-match'], '"' + candidate.revision + '"');
  const activationReceipt = await actResponse.json();
  assert.deepEqual(activationReceipt.resource_ref, { id: certificateID, kind: 'certificate' });
  await expect(lifecycle().getByText('Trial request recorded. Review the current connection and deadline.', { exact: true })).toBeVisible();
  const trial = await authorizedRead(resource);
  assert.equal(trial.state, 'awaiting-confirmation');
  assert.equal(trial.tls_activation_job_ref.id, activationReceipt.job_id);
  assert.equal(confirmationPosts, 0);

  stage = 'fresh-confirmation';
  // Reopen in a new browser process with the same independent NSS trust
  // directory. Cookies for this synthetic session are handed off in memory.
  const cookies = (await context.cookies(fixture.origin)).filter((cookie) => cookie.name === '__Host-ovs_session');
  assert.equal(cookies.length, 1);
  await context.close();
  context = null;
  context = await open(fixture.trusted_home, 'fresh-confirmation');
  await context.addCookies(cookies);
  page = context.pages()[0] ?? await context.newPage();
  page.setDefaultTimeout(12000);
  assert.equal((await page.goto(route + '?filter=' + certificateID))?.status(), 200);
  await select().selectOption(certificateID);
  await readCurrent().click();
  await expect(lifecycle().getByText('The service used this certificate on the review connection. Confirmation checks its own connection.',
    { exact: true })).toBeVisible();
  const confirmButton = lifecycle().getByRole('button', { name: 'Confirm certificate', exact: true });
  await expect(confirmButton).toBeDisabled();
  await lifecycle().getByRole('checkbox', { name: 'Confirm this certificate for the management service.', exact: true }).check();
  const confirmation = reply(resource + '/confirmations', 'POST');
  await confirmButton.click();
  const confirmResponse = await confirmation;
  assert.equal(confirmResponse.status(), 202);
  assert.equal(confirmResponse.request().headers()['if-match'], '"' + trial.revision + '"');
  const confirmReceipt = await confirmResponse.json();
  assert.deepEqual(confirmReceipt.resource_ref, activationReceipt.resource_ref);
  assert.notEqual(confirmReceipt.job_id, activationReceipt.job_id);

  stage = 'terminal-evidence';
  const originalPath = (entry) => '/requests/' + entry.request_id + '?domain=management&epoch=' + entry.request_epoch;
  const [current, activationJob, activationOriginal, confirmOriginal] = await Promise.all([
    authorizedRead(resource), authorizedRead('/jobs/' + activationReceipt.job_id),
    authorizedRead(originalPath(activationReceipt)), authorizedRead(originalPath(confirmReceipt)),
  ]);
  assert.equal(current.state, 'active');
  assert.equal(current.tls_served_on_connection, true);
  assert.equal(activationJob.state, 'succeeded');
  assert.equal(activationJob.confirmation_state, 'confirmed');
  for (const [entry, original] of [[activationReceipt, activationOriginal], [confirmReceipt, confirmOriginal]]) {
    assert.equal(original.state, 'completed');
    assert.equal(original.request_id, entry.request_id);
    assert.equal(original.correlation_id, entry.correlation_id);
    assert.equal(original.job_ref.id, entry.job_id);
    assert.deepEqual(original.resource_ref, entry.resource_ref);
  }
  await context.close();
  context = null;
  console.log(JSON.stringify({ certificate_id: certificateID }));
} catch {
  // Browser diagnostics may include a form value or network command. Retain only a fixed stage label.
  console.error('TLS_BROWSER_STAGE=' + stage);
  process.exitCode = 1;
} finally {
  await context?.close().catch(() => {});
}
