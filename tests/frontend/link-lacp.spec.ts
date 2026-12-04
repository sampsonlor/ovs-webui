import { expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type {
  Accepted,
  Job,
  LinkLACPDiagnosticCommand,
  LinkLACPDiagnosticResult,
} from '../../clients/typescript/public-v1.generated';
import { postExample } from './operator-guide-examples';
import { expectObservationTime } from './observation-time';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath)
  throw new Error('Requires the isolated native Go/OVS frontend fixture.');
const fixture: {
  origin: string;
  accounts: Record<string, string>;
  isolation: { name: string; management_id: string };
} = JSON.parse(readFileSync(fixturePath, 'utf8'));

test('Link and LACP observes an exact native Port through one durable Job', async ({
  page,
}) => {
  const diagnostic = '/api/v1/diagnostics/link-lacp';
  const example = postExample<LinkLACPDiagnosticCommand>(diagnostic);
  const target = fixture.isolation;
  const account = 'browser-interfaces';
  expect(
    (await page.goto(fixture.origin + '/operations/diagnostics'))?.status(),
  ).toBe(200);
  await page.getByLabel('Username', { exact: true }).fill(account);
  await page
    .getByLabel('Password', { exact: true })
    .fill(fixture.accounts[account]);
  const signedIn = page.waitForResponse(
    (reply) =>
      reply.request().method() === 'POST' &&
      reply.url().endsWith('/api/v1/sessions'),
  );
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await signedIn).status()).toBe(201);

  await expect(
    page.getByRole('heading', { name: 'Diagnostics', exact: true }),
  ).toBeVisible();
  await page.getByLabel('Target type', { exact: true }).selectOption('port');
  await page.getByLabel('Target name', { exact: true }).fill(target.name);
  await page.getByRole('button', { name: 'Find targets', exact: true }).click();
  const port = page.getByLabel('Port', { exact: true });
  await expect(
    port.getByRole('option', { name: target.name, exact: true }),
  ).toHaveAttribute('value', target.management_id);
  await port.selectOption(target.management_id);
  await expect(page.getByLabel('Maximum ports', { exact: true })).toHaveValue(
    '10',
  );
  await page.getByLabel('Maximum ports', { exact: true }).selectOption(String(example.port_limit));
  await page
    .getByLabel('Observation budget', { exact: true })
    .selectOption(String(example.sample_seconds));

  const posts: LinkLACPDiagnosticCommand[] = [];
  page.on('request', (request) => {
    if (request.method() === 'POST' && request.url().endsWith(diagnostic))
      posts.push(request.postDataJSON() as LinkLACPDiagnosticCommand);
  });
  const posted = page.waitForResponse(
    (reply) =>
      reply.request().method() === 'POST' && reply.url().endsWith(diagnostic),
  );
  await page
    .getByRole('button', { name: 'Run diagnostic', exact: true })
    .click();
  const acceptedReply = await posted;
  expect(acceptedReply.status()).toBe(202);
  const accepted: Accepted = await acceptedReply.json();
  expect(accepted.resource_ref).toEqual({
    kind: 'port',
    id: target.management_id,
  });
  expect(posts).toEqual([
    {
      ...example,
      request_id: accepted.request_id,
      target_ref: { ...example.target_ref, id: target.management_id },
    },
  ]);
  expect(await acceptedReply.request().headerValue('Idempotency-Key')).toBe(
    accepted.request_id,
  );

  const jobPath = `/operations/jobs/${accepted.job_id}`;
  await expect(page).toHaveURL(fixture.origin + jobPath);
  const panel = page.getByRole('region', {
    name: 'Link and LACP result',
    exact: true,
  });
  await expect(
    panel.getByText('Configured LACP', { exact: false }),
  ).toBeVisible();
  const [jobResponse, resultResponse] = await Promise.all([
    page.request.get(fixture.origin + `/api/v1/jobs/${accepted.job_id}`),
    page.request.get(fixture.origin + `${diagnostic}/${accepted.job_id}`),
  ]);
  expect(jobResponse.status()).toBe(200);
  expect(resultResponse.status()).toBe(200);
  const job: Job = await jobResponse.json();
  const result: LinkLACPDiagnosticResult = await resultResponse.json();
  expect(job).toMatchObject({
    id: accepted.job_id,
    operation: 'runLinkLACPDiagnostic',
    state: 'succeeded',
    resource_ref: accepted.resource_ref,
  });
  expect(result).toMatchObject({
    template_id: 'diag.net.link-lacp',
    target_ref: accepted.resource_ref,
    authority: 'ovsdb-structured',
    truncated: false,
  });
  const jobDetails = page.getByRole('heading', { name: job.operation, exact: true }).locator('..');
  await expectObservationTime(jobDetails.locator('time').first(), 'en-US', String(job.created_at));
  await expectObservationTime(jobDetails.locator('time').last(), 'en-US', String(job.updated_at));
  expect(['complete', 'partial']).toContain(result.state);
  expect(result.observed_at).toBeTruthy();
  await expectObservationTime(panel.locator('time'), 'en-US', result.observed_at);
  expect(result.ports).toHaveLength(1);
  expect(result.ports[0].port_ref).toEqual(accepted.resource_ref);
  expect(result.ports[0].members).toHaveLength(1);
  await expect(
    panel.getByRole('columnheader', { name: 'LACP current' }),
  ).toBeVisible();

  expect((await page.reload())?.status()).toBe(200);
  await expect(
    panel.getByText('Configured LACP', { exact: false }),
  ).toBeVisible();
  expect(posts).toHaveLength(1);

  await page.goto(fixture.origin + '/admin/settings');
  await page.getByLabel('View depth', { exact: true }).selectOption('expert');
  await page.locator('#settings-language').selectOption('zh-CN');
  const apiResult = fixture.origin + `${diagnostic}/${accepted.job_id}`;
  let release = () => {};
  const hold = new Promise<void>((resolve) => { release = resolve; });
  await page.route(apiResult, async route => {
    await hold;
    await route.fulfill({ json: {
      ...result, state: 'truncated', partial: true, truncated: true, reason_code: 'FIXTURE_OUTPUT_LIMIT',
    } });
  });
  try {
    await page.goto(fixture.origin + `/operations/diagnostics?job_id=${accepted.job_id}`);
    const localized = page.getByRole('region', { name: '链路与 LACP 结果', exact: true });
    await expect(localized.getByText('正在加载权威状态…', { exact: true })).toBeVisible();
    release();
    await expect(localized.getByText('结果已达到输出上限，可能还有其他端口或接口。', { exact: true })).toBeVisible();
    await expect(localized.getByText('FIXTURE_OUTPUT_LIMIT', { exact: true })).toBeVisible();
    await expect(localized.getByRole('columnheader', { name: '当前 LACP 状态', exact: true })).toBeVisible();
    await expectObservationTime(localized.locator('time'), 'zh-CN', result.observed_at);
    await page.setViewportSize({ width: 900, height: 844 });
    await expectObservationTime(localized.locator('time'), 'zh-CN', result.observed_at);
    await expect(localized.getByRole('link', { name: `端口 · ${target.management_id}`, exact: true }).first())
      .toHaveAttribute('href', `/ports/${target.management_id}`);
    expect(posts).toHaveLength(1);
  } finally {
    release();
    await page.unroute(apiResult);
  }
  await page.route(apiResult, route => route.fulfill({ json: {
    ...result, state: 'evidence-unavailable', observed_at: undefined, authority: undefined, ports: [],
  } }));
  try {
    await page.reload();
    const localized = page.getByRole('region', { name: '链路与 LACP 结果', exact: true });
    await expect(localized.getByText('尚未采样', { exact: true })).toBeVisible();
    await expect(localized.locator('time')).toHaveCount(0);
  } finally {
    await page.unroute(apiResult);
  }
  await page.route(apiResult, route => route.fulfill({ status: 403, json: { code: 'CAPABILITY_DENIED' } }));
  try {
    await page.reload();
    await expect(page.getByRole('status').filter({ hasText: '当前权限或连接状态不允许执行此诊断。' })).toBeVisible();
    await expect(page.getByRole('region', { name: '链路与 LACP 结果', exact: true })).toHaveCount(0);
  } finally {
    await page.unroute(apiResult);
  }
});
