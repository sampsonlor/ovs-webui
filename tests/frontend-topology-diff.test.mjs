import assert from 'node:assert/strict';
import { test } from 'node:test';
import { capturedTopologyName, topologyBindingKey } from '../frontend/src/topology-diff.ts';

const binding = {
  table: 'Port',
  instance_generation: '11111111-1111-4111-8111-111111111111',
  management_id: '22222222-2222-4222-8222-222222222222',
  ovs_uuid: '33333333-3333-4333-8333-333333333333',
};
const otherIdentity = '44444444-4444-4444-8444-444444444444';
const node = (record, name) => ({ binding: record, name });

void test('topology member names require the complete binding in the compared evidence', () => {
  const historical = node(binding, 'captured-uplink');
  const renamed = node(binding, 'later-uplink');
  assert.equal(capturedTopologyName(binding, [historical]), 'captured-uplink');
  assert.equal(capturedTopologyName(binding, []), undefined);
  assert.equal(capturedTopologyName(binding, [renamed]), 'later-uplink');
  for (const record of [
    { ...binding, table: 'Interface' },
    { ...binding, instance_generation: otherIdentity },
    { ...binding, management_id: otherIdentity },
    { ...binding, ovs_uuid: otherIdentity },
  ]) {
    assert.notEqual(topologyBindingKey(record), topologyBindingKey(binding));
    assert.equal(capturedTopologyName(binding, [node(record, 'unrelated-name')]), undefined);
  }
  assert.equal(capturedTopologyName(binding, [node(binding, '')]), undefined);
});

void test('unchanged topology members use matching evidence only from their column', () => {
  const historical = node(binding, 'captured-uplink');
  const current = node(binding, 'later-uplink');
  assert.equal(capturedTopologyName(binding, [], [historical]), 'captured-uplink');
  assert.equal(capturedTopologyName(binding, [], [current]), 'later-uplink');
  assert.equal(capturedTopologyName(binding, [current], [historical]), 'later-uplink');
  assert.equal(capturedTopologyName(binding, [], [node({ ...binding, ovs_uuid: otherIdentity }, historical.name)]), undefined);
  assert.equal(capturedTopologyName(binding, []), undefined);
});
