import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { test } from 'node:test';
import Ajv2020 from 'ajv/dist/2020.js';
import addFormats from 'ajv-formats';

const guideURL = new URL('../docs/implementation/PHASE1_OPERATOR_GUIDE_v0.1.md', import.meta.url);
const guide = readFileSync(guideURL, 'utf8');
const openAPI = JSON.parse(readFileSync(new URL('../contracts/v1.openapi.json', import.meta.url), 'utf8'));
const schemaURL = 'https://synthetic.example.test/openapi.json';
const ajv = new Ajv2020({ strict: false });
addFormats(ajv);
ajv.addSchema(openAPI, schemaURL);
const pointer = (key) => key.replaceAll('~', '~0').replaceAll('/', '~1');

function checkExample(name, schema, value) {
  const validate = ajv.compile({ $ref: schemaURL + schema });
  assert.ok(validate(value), name + ' ' + ajv.errorsText(validate.errors));
}

void test('operator guide API and subscription examples match the public contract', () => {
  const examples = new Set();
  const requestIDs = new Set();
  const blocks = guide.matchAll(/<!-- example (POST|PATCH|WS) (\/api\/v1\/[^ ]+) -->\s*`{3}json\s*([\s\S]*?)\s*`{3}/gu);
  for (const [, method, path, source] of blocks) {
    const route = path.slice('/api/v1'.length);
    const example = JSON.parse(source);
    const schema = method === 'WS'
      ? '#/components/schemas/Subscription'
      : '#/paths/' + pointer(route) + '/' + method.toLowerCase() + '/requestBody/content/application~1json/schema';
    checkExample(method + ' ' + route, schema, example);
    if (example.request_id !== undefined) {
      assert.ok(!requestIDs.has(example.request_id), 'Mutation examples use distinct request identities');
      requestIDs.add(example.request_id);
    }
    if (method === 'POST' && route === '/tokens') {
      assert.deepEqual(example.scopes, ['state.read', 'inventory.read']);
    }
    if (method === 'POST' && route === '/transactions/{transaction_id}/decisions') {
      assert.equal(openAPI.paths[route].post['x-request-domain'], 'management');
      assert.equal(example.decision, 'rollback');
    }
    const name = method + ' ' + route;
    assert.ok(!examples.has(name), 'Each operation has one schema example');
    examples.add(name);
  }
  assert.deepEqual(examples, new Set([
    'PATCH /candidate', 'POST /sessions', 'POST /tokens', 'POST /tokens/{token_id}/revocations',
    'POST /transactions', 'POST /transactions/{transaction_id}/decisions', 'POST /validations', 'WS /stream',
    'POST /diagnostics/link-lacp', 'POST /support-bundles',
  ]));
});

void test('operator guide recovery example preserves the original scope and local references', () => {
  const match = /^GET (\/api\/v1\/requests\/\S+)$/mu.exec(guide);
  assert.ok(match, 'The guide includes a request recovery example');
  const receipt = new URL(match[1], schemaURL);
  const route = '/requests/{request_id}';
  const schema = '#/paths/' + pointer(route) + '/get/parameters/';
  for (const [index, parameter] of openAPI.paths[route].get.parameters.entries()) {
    const value = parameter.in === 'path'
      ? receipt.pathname.split('/').at(-1)
      : receipt.searchParams.get(parameter.name);
    if (value != null) checkExample(parameter.name, schema + index + '/schema', value);
    else assert.ok(!parameter.required, 'Required receipt parameter ' + parameter.name);
  }
  assert.ok(guide.includes('`ETAG_MISMATCH`'), 'The guide names the released Candidate conflict code');
  assert.ok(guide.includes('`TRANSACTION_VERSION_CHANGED`'), 'The guide names the released decision sequence conflict code');
  for (const [, relative] of guide.matchAll(/\]\(([^:#)]+?)(?:#[^)]*)?\)/gu)) {
    assert.ok(existsSync(new URL(relative, guideURL)), 'Missing guide reference ' + relative);
  }
});
