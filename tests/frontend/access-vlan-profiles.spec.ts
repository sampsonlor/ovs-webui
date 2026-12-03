import { expect, test, type Page } from '@playwright/test';
import { mkdirSync, readFileSync } from 'node:fs';
import type { AccessVLANProfile, Candidate, Port } from '../../clients/typescript/public-v1.generated';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires actual isolated Go/OVS services.');
const fixture: { origin: string; accounts: Record<string, string>; vlanMigrationSystem: { id: string } } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));
const endpoint = '/api/v1/access-vlan-profiles';
const drift = '/changes/drift';

async function signIn(page: Page, username: string) {
  await page.goto(fixture.origin + drift);
  await page.getByLabel('Username', { exact: true }).fill(username);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[username]);
  const reply = page.waitForResponse((r) => r.request().method() === 'POST' && r.url().endsWith('/api/v1/sessions'));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await reply).status()).toBe(201);
  await page.goto(fixture.origin + drift);
}

test('owner creates and revises an access VLAN template through the native web services', async ({ page, browser }) => {
  await signIn(page, 'browser-profile-recipes');
  const panel = page.getByRole('region', { name: 'Access VLAN profiles', exact: true });
  await expect(panel.getByText('No profiles saved.', { exact: true })).toBeVisible();
  const context = page.context();
  const wsURL = fixture.origin + '/api/v1/workspace';
  const before = (await (await context.request.get(wsURL)).json()).candidate;
  await panel.getByRole('button', { name: 'Create profile', exact: true }).click();
  await expect(panel.getByLabel('Name', { exact: true })).toBeFocused();
  await panel.getByLabel('Name', { exact: true }).fill('synthetic office access');
  await panel.getByLabel('VLAN tag', { exact: true }).fill('4095');
  const submit = panel.getByRole('button', { name: 'Save profile', exact: true });
  await expect(submit).toBeDisabled();
  await panel.getByLabel('VLAN tag', { exact: true }).fill('101');
  const create = page.waitForResponse((response) =>
    new URL(response.url()).pathname === endpoint && response.request().method() === 'POST');
  await submit.click();
  const createdReply = await create;
  expect(createdReply.status()).toBe(201);
  const created: AccessVLANProfile = await createdReply.json();
  expect(created).toMatchObject({ version: 1, managed_field: 'Port.tag', vlan_tag: 101 });

  await expect(panel.getByRole('row', { name: /synthetic office access.*101.*1/ })).toBeVisible();
  await panel.getByRole('button', { name: 'Revise', exact: true }).click();
  await panel.getByLabel('VLAN tag', { exact: true }).fill('102');
  const revise = page.waitForResponse((response) =>
    new URL(response.url()).pathname === endpoint + '/' + created.id && response.request().method() === 'PATCH');
  await panel.getByRole('button', { name: 'Save new version', exact: true }).click();
  const revisedReply = await revise;
  expect(revisedReply.status()).toBe(200);
  expect(revisedReply.request().headers()['if-match']).toBe('"' + created.revision + '"');
  const revised: AccessVLANProfile = await revisedReply.json();
  expect(revised).toMatchObject({ id: created.id, version: 2, vlan_tag: 102 });
  expect(revised.revision).not.toBe(created.revision);
  const historical = await context.request.get(fixture.origin + endpoint + '/' + created.id + '/revisions/' + created.revision);
  expect(historical.status()).toBe(200);
  expect(await historical.json()).toEqual(created);
  const after = (await (await context.request.get(wsURL)).json()).candidate;
  expect(after).toMatchObject({ id: before.id, revision: before.revision, intents: [] });

  await page.goto(fixture.origin + '/admin/settings');
  await page.locator('#settings-language').selectOption('zh-CN');
  await page.goto(fixture.origin + drift);
  const localized = page.getByRole('region', { name: '接入 VLAN 模板', exact: true });
  await expect(localized.getByRole('row', { name: /synthetic office access.*102.*2/ })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(localized.getByRole('button', { name: '修订', exact: true })).toHaveCount(0);
  const table = localized.getByRole('region', { name: '已保存的模板', exact: true });
  await expect(table.getByRole('cell', { name: '102', exact: true })).toBeVisible();
  await expect(table.getByRole('cell', { name: '2', exact: true })).toBeVisible();
  expect(await table.evaluate((region) => region.scrollWidth <= region.clientWidth + 1)).toBe(true);
  mkdirSync('test-results/frontend-evidence', { recursive: true });
  await page.screenshot({ path: 'test-results/frontend-evidence/access-vlan-profile-zh-mobile.png', fullPage: true });

  const outsider = await browser.newContext({ ignoreHTTPSErrors: true });
  try {
    const other = await outsider.newPage();
    await signIn(other, 'browser-profile-recipes-other');
    const theirs = other.getByRole('region', { name: 'Access VLAN profiles', exact: true });
    await expect(theirs.getByText('No profiles saved.', { exact: true })).toBeVisible();
    const foreign = await outsider.request.get(fixture.origin + endpoint + '/' + created.id);
    expect(foreign.status()).toBe(404);
  } finally {
    await outsider.close();
  }
});

test('access VLAN profile reviews an exact Port and stages only the ordinary Candidate', async ({ page }) => {
  await signIn(page, 'browser-profile-draft');
  const portID = fixture.vlanMigrationSystem.id;
  const origin = fixture.origin;
  const portPath = '/api/v1/ports/' + portID;
  const draftPath = portPath + '/access-vlan-profile-draft';
  const readPort = async () => {
    const response = await page.request.get(origin + portPath);
    expect(response.status()).toBe(200);
    return await response.json() as Port;
  };
  const before = await readPort();
  expect(before.vlan.native?.vlan_mode).toBe('access');
  expect(before.vlan.native?.tag).toBe(10);
  expect(before.access_vlan_profile_target).toMatchObject({
    object: { management_id: portID, ovs_uuid: before.ovs_uuid, instance_generation: before.instance_generation },
    current_vlan_tag: 10,
  });

  const recipes = page.getByRole('region', { name: 'Access VLAN profiles', exact: true });
  await recipes.getByRole('button', { name: 'Create profile', exact: true }).click();
  await recipes.getByLabel('Name', { exact: true }).fill('synthetic profile draft');
  await recipes.getByLabel('VLAN tag', { exact: true }).fill('120');
  const issued = page.waitForResponse((response) =>
    new URL(response.url()).pathname === endpoint && response.request().method() === 'POST');
  await recipes.getByRole('button', { name: 'Save profile', exact: true }).click();
  const issuedResponse = await issued;
  expect(issuedResponse.status()).toBe(201);
  const profile: AccessVLANProfile = await issuedResponse.json();

  await page.goto(origin + '/ports/' + portID);
  const draft = page.getByRole('region', { name: 'Access VLAN profile draft', exact: true });
  await expect(draft.getByLabel('Profile', { exact: true })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(draft).toHaveCount(0);
  await page.setViewportSize({ width: 1440, height: 1000 });
  await draft.getByLabel('Profile', { exact: true }).selectOption(profile.id);
  const reviewed = page.waitForResponse((response) =>
    new URL(response.url()).pathname === draftPath && response.request().method() === 'GET');
  await draft.getByRole('button', { name: 'Review profile', exact: true }).click();
  const review = await reviewed;
  expect(review.status()).toBe(200);
  expect(new URL(review.url()).searchParams.get('profile_revision')).toBe(profile.revision);
  await expect(draft.getByText('Current VLAN tag', { exact: true })).toBeVisible();
  await expect(draft.getByText('Proposed VLAN tag', { exact: true })).toBeVisible();
  const staged = page.waitForResponse((response) =>
    new URL(response.url()).pathname === draftPath && response.request().method() === 'PATCH');
  await draft.getByRole('button', { name: 'Stage profile draft', exact: true }).click();
  const stage = await staged;
  const problem = stage.ok() ? undefined : await stage.json() as { code?: string };
  expect(stage.status(), problem?.code).toBe(200);
  const prepared: Candidate = await stage.json();
  expect(prepared.state).toBe('dirty');
  expect(prepared.intents).toHaveLength(1);
  expect(prepared.intents[0]).toMatchObject({
    operation: 'port.vlan.set',
    object: { management_id: portID, ovs_uuid: before.ovs_uuid, instance_generation: before.instance_generation, table: 'Port' },
    before: { vlan_mode: 'access', tag: 10 },
    value: { vlan_mode: 'access', tag: 120 },
  });
  await expect(page.getByRole('heading', { name: 'Candidate Workspace', exact: true })).toBeVisible();
  const after = await readPort();
  expect(after.config_revision).toBe(before.config_revision);
  expect(after.vlan.native).toEqual(before.vlan.native);
});
