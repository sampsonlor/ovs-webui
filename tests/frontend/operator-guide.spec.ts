import { expect, test } from '@playwright/test';
import { readFileSync } from 'node:fs';
import type {
  Accepted,
  EvidencePage,
  Job,
  Login,
  Port,
  RequestReceipt,
  ResourcePage,
  Session,
  TokenCommand,
  TokenCreated,
} from '../../clients/typescript/public-v1.generated';
import { requestID } from '../../frontend/src/api';
import { postExample, revocationEvidencePaths } from './operator-guide-examples';

const fixturePath = process.env.OVS_FRONTEND_FIXTURE;
if (!fixturePath) throw new Error('Requires the isolated native Go/OVS frontend fixture.');
const fixture: { origin: string; accounts: Record<string, string> } =
  JSON.parse(readFileSync(fixturePath, 'utf8'));

test.use({ trace: 'off', video: 'off', screenshot: 'off' });

test('operator guide scoped token issuance, recovery and revocation work against real OVS inventory', async ({ page }) => {
  const username = 'browser-operator-guide';
  const password = fixture.accounts[username];
  const origin = new URL(fixture.origin);
  if (origin.protocol !== 'https:' || origin.hostname !== '127.0.0.1' || !password)
    throw new Error('Expected the private loopback fixture and its dedicated operator guide account.');

  const sessions = '/api/v1/sessions';
  const tokens = '/api/v1/tokens';
  const revocation = {
    ...postExample<{ request_id: string }>(tokens + '/{token_id}/revocations'),
    request_id: requestID(),
  };
  const login = { ...postExample<Login>(sessions), username, password };
  const command = { ...postExample<TokenCommand>(tokens), request_id: requestID(),
    expires_at: new Date(Date.now() + 3600_000).toISOString() };
  const evidencePaths = revocationEvidencePaths();
  expect([...command.scopes].sort()).toEqual(['inventory.read', 'state.read']);
  expect((await page.goto(fixture.origin + '/overview'))?.status()).toBe(200);

  // Keep the session, CSRF and one-time bearer in the browser context. Return
  // only sanitized results, including when an HTTP or JSON check fails.
  const result = await page.evaluate(async ({ sessions, tokens, login, command, revocation, evidencePaths }) => {
    const fetchExpected = async (step: string, path: string, status: number, init?: RequestInit) => {
      const response = await fetch(path, { ...init, cache: 'no-store', redirect: 'error' });
      if (response.status !== status) throw new Error(step + ' returned HTTP ' + response.status);
      return response;
    };
    const json = async <T>(response: Response): Promise<T> => {
      try {
        return await response.json() as T;
      } catch {
        throw new Error('Operator guide API returned invalid JSON.');
      }
    };
    const post = (value: unknown, headers: Record<string, string> = {}): RequestInit => ({
      method: 'POST', headers: { 'Content-Type': 'application/json', ...headers }, body: JSON.stringify(value),
    });
    await fetchExpected('Liveness', '/healthz', 200);
    await fetchExpected('Readiness', '/readyz', 200);
    await fetchExpected('Runtime contract', '/api/v1/runtime', 200);
    await fetchExpected('Local login', sessions, 201, post(login));
    const session = await json<Session>(await fetchExpected('Current session', '/api/v1/session', 200));
    const csrf = { 'X-OVS-CSRF-Token': session.csrf_token };
    await fetchExpected('Reauthentication', '/api/v1/session/reauthentication', 200, post({ password: login.password }, csrf));
    const epoch = session.request_epochs.management;
    const issue = await fetchExpected('Token issuance', tokens, 201, post(command, {
      ...csrf, 'Idempotency-Key': command.request_id, 'X-OVS-Request-Epoch': epoch,
    }));
    const token = await json<TokenCreated>(issue);
    if (!token.secret_available || !token.secret || [...token.scopes].sort().join() !== [...command.scopes].sort().join())
      throw new Error('Issued token did not preserve the example scope and one-time disclosure.');

    const bearer: RequestInit = { credentials: 'omit', headers: { Authorization: 'Bearer ' + token.secret } };
    const inventory = '/api/v1/ports?limit=20&filter=inv-p1';
    type InventoryPort = ResourcePage['items'][number] & Port;
    const port = async (step: string, init?: RequestInit) => {
      const page = await json<ResourcePage>(await fetchExpected(step, inventory, 200, init));
      return page.items.find((item): item is InventoryPort => item.name === 'inv-p1');
    };
    const observed = await port('Session inventory');
    const visible = await port('Bearer inventory', bearer);
    if (observed?.source.freshness !== 'fresh' || !observed.ovs_uuid || !observed.vlan.native ||
        visible?.source.freshness !== 'fresh' || visible.management_id !== observed.management_id || visible.ovs_uuid !== observed.ovs_uuid ||
        visible.instance_generation !== observed.instance_generation || visible.vlan.native !== null)
      throw new Error('Bearer inventory did not preserve the native identity and withhold VLAN configuration.');
    await fetchExpected('Bearer configuration authority', '/api/v1/candidate', 403, bearer);

    const receiptPath = (requestID: string) => '/api/v1/requests/' + requestID +
      '?' + new URLSearchParams({ domain: 'management', epoch });
    const recovered = await fetchExpected('Original token receipt', receiptPath(command.request_id), 200);
    const receipt = await json<RequestReceipt>(recovered);
    if (receipt.request_id !== command.request_id || receipt.request_domain !== 'management' || receipt.request_epoch !== epoch ||
        receipt.resource_ref?.kind !== 'token' || receipt.resource_ref.id !== token.id || JSON.stringify(receipt).includes(token.secret))
      throw new Error('Recovery did not return only the matching token metadata.');
    const revoke = await json<Accepted>(await fetchExpected(
      'Token revocation', tokens + '/' + encodeURIComponent(token.id) + '/revocations', 202,
      post(revocation, { ...csrf, 'Idempotency-Key': revocation.request_id, 'X-OVS-Request-Epoch': epoch }),
    ));
    const revokeReceipt = await json<RequestReceipt>(
      await fetchExpected('Original token revocation receipt', receiptPath(revocation.request_id), 200),
    );
    if (revoke.request_id !== revocation.request_id || revoke.request_domain !== 'management' ||
        revoke.request_epoch !== epoch || revoke.resource_ref?.kind !== 'token' || revoke.resource_ref.id !== token.id ||
        revokeReceipt.request_id !== revocation.request_id || revokeReceipt.request_domain !== 'management' ||
        revokeReceipt.request_epoch !== epoch || revokeReceipt.resource_ref?.kind !== 'token' ||
        revokeReceipt.resource_ref.id !== token.id || revokeReceipt.job_ref?.kind !== 'job' ||
        typeof revoke.job_id !== 'string' || revokeReceipt.job_ref.id !== revoke.job_id ||
        revokeReceipt.correlation_id !== revoke.correlation_id ||
        JSON.stringify(revokeReceipt).includes(token.secret))
      throw new Error('Revocation did not return the expected token and Job evidence.');

    const jobPath = evidencePaths.job.replace(/[^/]+$/u, encodeURIComponent(revokeReceipt.job_ref.id));
    const scopedEvidencePath = (example: string) => {
      const url = new URL(example, location.origin);
      url.searchParams.set('job_id', revoke.job_id);
      url.searchParams.set('correlation_id', revokeReceipt.correlation_id);
      return url.pathname + url.search;
    };
    const [job, audit, events] = await Promise.all([
      fetchExpected('Revocation Job', jobPath, 200).then(json<Job>),
      fetchExpected('Revocation Audit', scopedEvidencePath(evidencePaths.audit), 200).then(json<EvidencePage>),
      fetchExpected('Revocation Events', scopedEvidencePath(evidencePaths.events), 200).then(json<EvidencePage>),
    ]);
    if (job.id !== revokeReceipt.job_ref.id || job.operation !== 'revokeToken' || job.state !== 'succeeded' ||
        job.correlation_id !== revokeReceipt.correlation_id || job.resource_ref?.kind !== 'token' ||
        job.resource_ref.id !== token.id) {
      throw new Error('The recovered Job did not show a completed revocation for the same token.');
    }
    const linked = (entry: EvidencePage['items'][number]) =>
      entry.correlation_id === revokeReceipt.correlation_id && entry.job_id === revoke.job_id &&
      entry.object_refs.some((ref) => ref.kind === 'token' && ref.id === token.id);
    if (!audit.items.some((entry) => linked(entry) && entry.code === 'revokeToken' && entry.result === 'success') ||
        !events.items.some((entry) => linked(entry) && entry.code === 'job-created') ||
        JSON.stringify([job, audit, events]).includes(token.secret)) {
      throw new Error('Revocation evidence did not preserve the correlation and redaction boundary.');
    }
    await fetchExpected('Revoked bearer inventory', inventory, 401, bearer);
    const activeSession = await json<Session>(await fetchExpected('Browser session after revocation', '/api/v1/session', 200));
    const currentPort = await port('Browser inventory after revocation');
    if (activeSession.principal_id !== session.principal_id || currentPort?.management_id !== observed.management_id)
      throw new Error('Revoking the API credential altered the browser session or inventory identity.');
    return { readiness: true, scopedInventory: true, receiptRecovery: true, scopedRevocation: true, correlatedEvidence: true };
  }, { sessions, tokens, login, command, revocation, evidencePaths });
  expect(result).toEqual({ readiness: true, scopedInventory: true, receiptRecovery: true, scopedRevocation: true, correlatedEvidence: true });
});
