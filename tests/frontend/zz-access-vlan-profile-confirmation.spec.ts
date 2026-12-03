import { execFileSync } from 'node:child_process';
import { closeSync, constants, fstatSync, lstatSync, openSync, readFileSync, realpathSync } from 'node:fs';
import { basename, dirname, join } from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import type { AccessVLANProfileApplication, AccessVLANProfileBinding, AccessVLANProfileBindingStatus, Accepted, Port, PortsPage, RequestReceipt } from '../../clients/typescript/public-v1.generated';

type NativeFixture = {
  origin: string;
  dbSocket: string;
  ovsDirectory: string;
  accounts: Record<string, string>;
  vlanMigrationSystem: { id: string; port: string };
};

function readNativeFixture(path: string | undefined): NativeFixture {
  if (!path || process.platform !== 'linux' || process.getuid?.() !== 0)
    throw new Error('Requires the private native CI fixture.');
  const root = dirname(path);
  if (dirname(root) !== realpathSync('/var/lib') ||
      !/^ovs-inventory-fixture-[0-9a-f]{10}$/u.test(basename(root)) ||
      path !== join(root, 'browser-private.json') || realpathSync(root) !== root)
    throw new Error('Native CI fixture path differs.');
  const ovs = join(root, 'ovs');
  // Only the Web service group may traverse the fixture root for HTTPS keys.
  // The OVS directory and browser metadata stay private to root.
  for (const [directory, mode] of [[root, 0o750], [ovs, 0o700]] as const) {
    const info = lstatSync(directory);
    if (!info.isDirectory() || info.uid !== 0 || (info.mode & 0o7777) !== mode)
      throw new Error('Native CI fixture directory is outside private custody.');
  }

  const descriptor = openSync(path, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK);
  let fixture: NativeFixture;
  try {
    const info = fstatSync(descriptor);
    if (!info.isFile() || info.nlink !== 1 || info.uid !== 0 || (info.mode & 0o777) !== 0o600 ||
        info.size < 1 || info.size > 256 * 1024)
      throw new Error('Native CI fixture metadata is outside private custody.');
    fixture = JSON.parse(readFileSync(descriptor, 'utf8')) as NativeFixture;
  } finally {
    closeSync(descriptor);
  }

  const socket = join(ovs, 'db.sock');
  const wired = lstatSync(socket);
  if (fixture.ovsDirectory !== ovs || fixture.dbSocket !== socket || !wired.isSocket() || wired.uid !== 0)
    throw new Error('Native CI fixture socket differs from the private OVS instance.');
  return fixture;
}

const drift = '/changes/drift';

const responseFor = (method: string, path: string) => (reply: { request(): { method(): string }; url(): string }) =>
  reply.request().method() === method && new URL(reply.url()).pathname === '/api/v1' + path;

async function signIn(page: Page, fixture: NativeFixture, username: string) {
  const { origin } = fixture;
  await page.goto(origin + drift);
  await page.getByLabel('Username', { exact: true }).fill(username);
  await page.getByLabel('Password', { exact: true }).fill(fixture.accounts[username]);
  const reply = page.waitForResponse(responseFor('POST', '/sessions'));
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  expect((await reply).status()).toBe(201);
  await page.goto(origin + drift);
}

test('confirmed native access VLAN profile preserves the original recipe and detects a later tag change', async ({ page, browser }) => {
  test.setTimeout(110_000);
  const fixture = readNativeFixture(process.env.OVS_FRONTEND_FIXTURE);
  const { origin, vlanMigrationSystem: target } = fixture;
  const originURL = new URL(origin);
  expect(originURL.protocol).toBe('https:');
  expect(originURL.hostname).toBe('127.0.0.1');
  expect(target.port).toBe('vl-ui-system');
  const native = (...args: string[]) =>
    execFileSync('ovs-vsctl', ['--timeout=5', '--db=unix:' + fixture.dbSocket, ...args], { encoding: 'utf8' }).trim();
  expect(native('get', 'Port', target.port, 'tag')).toBe('10');
  const user = 'browser-profile-confirmation';
  await signIn(page, fixture, user);
  const recipes = page.getByRole('region', { name: 'Access VLAN profiles', exact: true });
  await recipes.getByRole('button', { name: 'Create profile', exact: true }).click();
  await recipes.getByLabel('Name', { exact: true }).fill('synthetic confirmation recipe');
  await recipes.getByLabel('VLAN tag', { exact: true }).fill('120');
  const creating = page.waitForResponse(responseFor('POST', '/access-vlan-profiles'));
  await recipes.getByRole('button', { name: 'Save profile', exact: true }).click();
  const created = await creating;
  expect(created.status()).toBe(201);
  const { id: profile, revision } = await created.json();

  const portPath = '/ports/' + target.id;
  await page.goto(origin + portPath);
  const port = await (await page.request.get(origin + '/api/v1' + portPath)).json() as Port;
  const draft = page.getByRole('region', { name: 'Access VLAN profile draft', exact: true });
  await draft.getByLabel('Profile', { exact: true }).selectOption(profile);
  await draft.getByRole('button', { name: 'Review profile', exact: true }).click();
  await draft.getByRole('button', { name: 'Stage profile draft', exact: true }).click();
  await expect(page.getByRole('heading', { name: 'Candidate Workspace', exact: true })).toBeVisible();
  expect(native('get', 'Port', target.port, 'tag')).toBe('10');

  await page.getByRole('button', { name: 'Validate Candidate', exact: true }).click();
  await expect(page.getByText('Usable for this revision', { exact: true })).toBeVisible();
  await page.getByLabel('Verify your password', { exact: true }).fill(fixture.accounts[user]);
  await page.getByRole('button', { name: 'Verify identity', exact: true }).click();
  await expect(page.getByText('Identity verified.', { exact: false })).toBeVisible();
  await page.getByLabel('Change reason', { exact: true }).fill('Synthetic profile confirmation test');
  await page.getByRole('checkbox', { name: /^I reviewed this Diff/ }).check();
  const starting = page.waitForResponse(responseFor('POST', '/transactions'));
  await page.getByRole('button', { name: 'Start Safe Apply', exact: true }).click();
  const accepted = await starting;
  expect(accepted.status()).toBe(202);
  const { resource_ref } = await accepted.json() as Accepted;
  expect(resource_ref.kind).toBe('transaction');
  const transactionPath = '/transactions/' + resource_ref.id;
  const endpoint = origin + '/api/v1' + transactionPath + '/access-vlan-profile-evidence';
  await expect(page.getByTestId('safe-state')).toHaveText('awaiting-confirmation');
  expect((await page.request.get(endpoint)).status()).toBe(404);
  const confirm = page.getByRole('button', { name: 'Confirm configuration', exact: true });
  const refresh = page.getByRole('button', { name: 'Refresh evidence', exact: true });
  for (let retry = 0; retry < 4; retry++) {
    const confirming = page.waitForResponse(responseFor('POST', transactionPath + '/decisions'));
    await confirm.click();
    const reply = await confirming;
    if (reply.status() === 202) break;
    expect(reply.status()).toBe(409);
    expect(await reply.json()).toMatchObject({ code: 'TRANSACTION_VERSION_CHANGED', command_effect: 'not-started' });
    await refresh.click();
  }
  await expect(page.getByTestId('safe-state')).toHaveText('confirmed');

  try {
    expect(native('get', 'Port', target.port, 'tag')).toBe('120');
    const panel = page.getByRole('region', { name: 'Applied access VLAN profile', exact: true });
    const check = panel.getByRole('button', { name: 'Check profile evidence', exact: true });
    const reading = page.waitForResponse(responseFor('GET', transactionPath + '/access-vlan-profile-evidence'));
    await check.click();
    const proofReply = await reading;
    expect(proofReply.status()).toBe(200);
    const acceptedProof = await proofReply.json() as AccessVLANProfileApplication;
    expect(acceptedProof).toMatchObject({
      proof: { transaction_id: resource_ref.id, origin: { profile_id: profile, profile_revision: revision },
        port: { management_id: target.id, ovs_uuid: port.ovs_uuid, instance_generation: port.instance_generation },
        applied_vlan_tag: 120 },
      comparison: { state: 'matches', observed_vlan_tag: 120 },
    });
    await expect(panel.getByRole('status')).toHaveText('The live tag matched the tag recorded at confirmation.');
    await expect(panel.getByText('Current saved revision', { exact: true })).toBeVisible();
    await expect(panel.locator('time')).toHaveAttribute('datetime', acceptedProof.proof.confirmed_at);

    const revisionPage = await page.context().newPage();
    try {
      await revisionPage.goto(origin + drift);
      const catalog = revisionPage.getByRole('region', { name: 'Access VLAN profiles', exact: true });
      const recipe = catalog.getByRole('row').filter({ hasText: 'synthetic confirmation recipe' });
      await recipe.getByRole('button', { name: 'Revise', exact: true }).click();
      await catalog.getByLabel('VLAN tag', { exact: true }).fill('122');
      const update = revisionPage.waitForResponse(responseFor('PATCH', '/access-vlan-profiles/' + profile));
      await catalog.getByRole('button', { name: 'Save new version', exact: true }).click();
      const revised = await update;
      expect(revised.status()).toBe(200);
      expect((await revised.json()).revision).not.toBe(revision);
    } finally {
      await revisionPage.close();
    }
    await check.click();
    await expect(panel.getByText('Saved profile revision differs from confirmation', { exact: true })).toBeVisible();
    await expect(panel.getByRole('status')).toHaveText('The live tag matched the tag recorded at confirmation.');
    expect(native('get', 'Port', target.port, 'tag')).toBe('120');

    const bindingPath = portPath + '/access-vlan-profile-binding';
    expect((await page.request.get(origin + '/api/v1' + bindingPath)).status()).toBe(404);
    const bindingPanel = page.getByRole('region', { name: 'Access VLAN profile binding', exact: true });
    await bindingPanel.getByRole('button', { name: 'Review binding from this confirmation', exact: true }).click();
    await expect(bindingPanel.getByText(revision, { exact: true })).toBeVisible();
    const attaching = page.waitForResponse(responseFor('POST', bindingPath));
    await bindingPanel.getByRole('button', { name: 'Attach confirmed profile', exact: true }).click();
    const attachment = await attaching;
    expect(attachment.status()).toBe(201);
    const bound = await attachment.json() as AccessVLANProfileBinding;
    expect(bound).toMatchObject({
      object: acceptedProof.proof.port, profile_id: profile, profile_revision: revision,
      transaction_id: resource_ref.id, vlan_tag: 120, state: 'attached',
    });
    await expect(page).toHaveURL(origin + portPath);
    expect(native('get', 'Port', target.port, 'tag')).toBe('120');

    await page.goto(origin + '/changes' + transactionPath);
    native('set', 'Port', target.port, 'tag=121');
    await expect.poll(async () => {
      const reply = await page.request.get(endpoint);
      try {
        return reply.status() === 200 ? (await reply.json() as AccessVLANProfileApplication).comparison : null;
      } finally {
        await reply.dispose();
      }
    }).toMatchObject({ state: 'drifted', observed_vlan_tag: 121 });
    await check.click();
    await expect(panel.getByRole('status')).toHaveText('The live tag differed from the tag recorded at confirmation.');

    const bindingReviewPage = await page.context().newPage();
    try {
      await bindingReviewPage.goto(origin + portPath);
      const bindingReview = bindingReviewPage.getByRole('region', { name: 'Access VLAN profile binding', exact: true });
      await bindingReview.getByRole('button', { name: 'Check active binding', exact: true }).click();
      await expect(bindingReview.getByText('The current VLAN tag differs from the binding.', { exact: true })).toBeVisible();
      await expect(bindingReview.getByText('Drifted', { exact: true })).toBeVisible();
      await expect(bindingReview.getByText('Outdated Revision', { exact: true })).toBeVisible();
      const override = bindingReview.getByRole('region', { name: 'Profile override', exact: true });
      const overridePath = portPath + '/access-vlan-profile-override';
      await override.getByRole('button', { name: 'Review Accept Current', exact: true }).click();
      const accepting = bindingReviewPage.waitForResponse(responseFor('PATCH', overridePath));
      await override.getByRole('button', { name: 'Accept current VLAN tag', exact: true }).click();
      const acceptedOverride = await accepting;
      expect(acceptedOverride.status()).toBe(200);
      const acceptedOverrideBody = await acceptedOverride.json();
      const overrideHeaders = acceptedOverride.request().headers();
      const overrideRequest = overrideHeaders['idempotency-key'];
      const overrideEpoch = overrideHeaders['x-ovs-request-epoch'];
      expect(overrideRequest).toMatch(/^[a-f0-9-]{36}$/u);
      expect(overrideEpoch).toMatch(/^[a-f0-9-]{36}$/u);
      const overrideReceiptPath = origin + '/api/v1/requests/' + overrideRequest + '?' +
        new URLSearchParams({ domain: 'workspace', epoch: overrideEpoch });
      const readOverrideReceipt = async (): Promise<RequestReceipt> => {
        const reply = await bindingReviewPage.request.get(overrideReceiptPath);
        try {
          expect(reply.status()).toBe(200);
          return await reply.json();
        } finally {
          await reply.dispose();
        }
      };
      const initialOverrideReceipt = await readOverrideReceipt();
      expect(initialOverrideReceipt).toMatchObject({
        request_id: overrideRequest, state: 'completed', command_effect: 'linked-resource',
        resource_ref: { kind: 'access-vlan-profile-override-event', id: acceptedOverrideBody.event_id },
      });
      await expect(bindingReview.getByText('In Sync', { exact: true })).toBeVisible();
      await expect(bindingReview.getByText('Outdated Revision', { exact: true })).toBeVisible();
      expect(acceptedOverrideBody).toMatchObject({ binding_revision: bound.revision, pinned_vlan_tag: 120, override_vlan_tag: 121 });
      expect(native('get', 'Port', target.port, 'tag')).toBe('121');
      await expect(bindingReview.getByRole('button', { name: 'Review reapply', exact: true })).toHaveCount(0);
      await override.getByRole('button', { name: 'View last override event', exact: true }).click();
      await expect(override.getByText('Current tag accepted', { exact: true })).toBeVisible();
      await override.getByRole('button', { name: 'Review clearing override', exact: true }).click();
      const clearing = bindingReviewPage.waitForResponse(responseFor('PATCH', overridePath));
      await override.getByRole('button', { name: 'Clear profile override', exact: true }).click();
      const cleared = await clearing;
      expect(cleared.status()).toBe(200);
      expect(cleared.request().headers()['if-match']).toBe('"' + acceptedOverrideBody.revision + '"');
      expect(await cleared.json()).toMatchObject({ binding_revision: bound.revision, override_vlan_tag: null });
      await expect(bindingReview.getByText('Drifted', { exact: true })).toBeVisible();
      expect(native('get', 'Port', target.port, 'tag')).toBe('121');
      const draftPath = portPath + '/access-vlan-profile-draft';
      const reviewing = bindingReviewPage.waitForResponse(responseFor('GET', draftPath));
      await bindingReview.getByRole('button', { name: 'Review reapply', exact: true }).click();
      const reapplyReview = await reviewing;
      expect(reapplyReview.status()).toBe(200);
      expect(await reapplyReview.json()).toMatchObject({
        binding_revision: bound.revision, profile: { id: profile, revision, vlan_tag: 120 }, target: { current_vlan_tag: 121 },
      });
      const staging = bindingReviewPage.waitForResponse(responseFor('PATCH', draftPath));
      await bindingReview.getByRole('button', { name: 'Stage pinned profile', exact: true }).click();
      const staged = await staging;
      expect(staged.status()).toBe(200);
      expect(await staged.json()).toMatchObject({
        intents: [{ operation: 'port.vlan.set', object: bound.object, before: { tag: 121 }, value: { tag: 120 },
          access_vlan_profile_origin: { profile_id: profile, profile_revision: revision, binding_revision: bound.revision } }],
      });
      expect(native('get', 'Port', target.port, 'tag')).toBe('121');
      await expect(bindingReviewPage.getByRole('heading', { name: 'Candidate Workspace', exact: true })).toBeVisible();
      await bindingReviewPage.getByRole('button', { name: 'Validate Candidate', exact: true }).click();
      await expect(bindingReviewPage.getByText('Usable for this revision', { exact: true })).toBeVisible();
      const stepUp = bindingReviewPage.getByLabel('Verify your password', { exact: true });
      if (await stepUp.isVisible()) {
        await stepUp.fill(fixture.accounts[user]);
        await bindingReviewPage.getByRole('button', { name: 'Verify identity', exact: true }).click();
        await expect(bindingReviewPage.getByText('Identity verified.', { exact: false })).toBeVisible();
      }
      await bindingReviewPage.getByLabel('Change reason', { exact: true }).fill('Synthetic pinned profile reapply');
      await bindingReviewPage.getByRole('checkbox', { name: /^I reviewed this Diff/ }).check();
      const reapplying = bindingReviewPage.waitForResponse(responseFor('POST', '/transactions'));
      await bindingReviewPage.getByRole('button', { name: 'Start Safe Apply', exact: true }).click();
      const reapplied = await reapplying;
      expect(reapplied.status()).toBe(202);
      const reapplyResource = (await reapplied.json() as Accepted).resource_ref;
      expect(reapplyResource.kind).toBe('transaction');
      await expect(bindingReviewPage.getByTestId('safe-state')).toHaveText('awaiting-confirmation');
      for (let retry = 0; retry < 4; retry++) {
        const confirming = bindingReviewPage.waitForResponse(responseFor('POST', '/transactions/' + reapplyResource.id + '/decisions'));
        await bindingReviewPage.getByRole('button', { name: 'Confirm configuration', exact: true }).click();
        const reply = await confirming;
        if (reply.status() === 202) break;
        expect(reply.status()).toBe(409);
        expect(await reply.json()).toMatchObject({ code: 'TRANSACTION_VERSION_CHANGED', command_effect: 'not-started' });
        await bindingReviewPage.getByRole('button', { name: 'Refresh evidence', exact: true }).click();
      }
      await expect(bindingReviewPage.getByTestId('safe-state')).toHaveText('confirmed');
      expect(native('get', 'Port', target.port, 'tag')).toBe('120');
      const profileStatusPath = origin + '/api/v1' + bindingPath + '-status';
      expect(await (await bindingReviewPage.request.get(profileStatusPath)).json()).toMatchObject({
        binding: { revision: bound.revision, profile_revision: revision, transaction_id: resource_ref.id },
        native_comparison: { state: 'in-sync', observed_vlan_tag: 120 },
      });
      // Restore drift and wait for the Manager observation before reviewing detachment.
      native('set', 'Port', target.port, 'tag=121');
      await expect.poll(async () => {
        const reply = await bindingReviewPage.request.get(profileStatusPath);
        try {
          return reply.status() === 200 ? (await reply.json() as AccessVLANProfileBindingStatus).native_comparison : null;
        } finally {
          await reply.dispose();
        }
      }).toMatchObject({ state: 'drifted', observed_vlan_tag: 121 });
      await bindingReviewPage.goto(origin + portPath);
      await bindingReview.getByRole('button', { name: 'Check active binding', exact: true }).click();
      await expect(bindingReview.getByText('The current VLAN tag differs from the binding.', { exact: true })).toBeVisible();
      await bindingReview.getByRole('button', { name: 'Review detachment', exact: true }).click();
      const detaching = bindingReviewPage.waitForResponse(responseFor('PATCH', bindingPath));
      await bindingReview.getByRole('button', { name: 'Detach profile', exact: true }).click();
      const detachment = await detaching;
      expect(detachment.status()).toBe(200);
      expect(detachment.request().headers()['if-match']).toBe('"' + bound.revision + '"');
      await expect(bindingReview.getByRole('status')).toHaveText('The profile was detached.');
      expect(native('get', 'Port', target.port, 'tag')).toBe('121');
      expect((await bindingReviewPage.request.get(origin + '/api/v1' + bindingPath)).status()).toBe(404);
      expect(await readOverrideReceipt()).toMatchObject({
        request_id: overrideRequest, request_epoch: overrideEpoch, state: 'completed',
        correlation_id: initialOverrideReceipt.correlation_id, command_effect: 'historical-resource',
        resource_ref: null,
      });
      expect((await bindingReviewPage.request.get(endpoint)).status()).toBe(200);
    } finally {
      await bindingReviewPage.close();
    }

    const listParams = new URLSearchParams({ confirmed_profile_id: profile, confirmed_profile_revision: revision, limit: '1' });
    const matching = page.waitForResponse(reply => {
      const url = new URL(reply.url());
      return reply.ok() && url.pathname === '/api/v1/ports' &&
        url.searchParams.get('confirmed_profile_id') === profile &&
        url.searchParams.get('confirmed_profile_revision') === revision;
    });
    await panel.getByRole('button', { name: 'Find Ports confirmed with this revision', exact: true }).click();
    const portList = await (await matching).json() as PortsPage;
    expect(portList.items.map(item => item.management_id)).toEqual([target.id]);
    expect(portList.next_cursor).toBeNull();
    await expect(page.getByRole('link', { name: target.port, exact: true })).toHaveAttribute('href', '/ports/' + target.id);

    const outsider = await browser.newContext({ ignoreHTTPSErrors: true });
    try {
      await signIn(await outsider.newPage(), fixture, 'browser-profile-recipes');
      expect((await outsider.request.get(endpoint)).status()).toBe(404);
      const foreign = await outsider.request.get(origin + '/api/v1/ports?' + listParams);
      expect(foreign.status()).toBe(200);
      expect((await foreign.json() as PortsPage).items).toEqual([]);
    } finally {
      await outsider.close();
    }
  } finally {
    native('set', 'Port', target.port, 'tag=10');
  }
});
