import assert from 'node:assert/strict';
import { test } from 'node:test';
import { capturedTopologyName, topologyBindingKey, topologyTunnelFields } from '../frontend/src/topology-diff.ts';

void test('topology tunnel Diff localizes labels and keeps explicit zero distinct from empty and unset', () => {
  const tunnel = { native_type: 'vxlan', options: { remote_ip: '192.0.2.10', key: '0' } };
  const standard = topologyTunnelFields(tunnel, undefined, 'zh-CN', false);
  assert.deepEqual(standard.map(({ name, value }) => [name, value]), [
    ['隧道类型', 'vxlan'],
    ['远端 IP', '192.0.2.10'],
    ['本地 IP', '原生默认值（未设置）'],
    ['键 / VNI', '0'],
    ['UDP 目的端口', '原生默认值（未设置）'],
  ]);
  const expert = topologyTunnelFields(tunnel, undefined, 'zh-CN', true);
  assert.deepEqual(expert.map(({ name }) => name), [
    'Interface.type', 'options.remote_ip', 'options.local_ip', 'options.key', 'options.dst_port',
  ]);
  assert.deepEqual(expert.map(({ value }) => value), standard.map(({ value }) => value));
  const explicitEmpty = { ...tunnel, options: { ...tunnel.options, local_ip: '' } };
  const invalidLocalIP = topologyTunnelFields(explicitEmpty, 'TUNNEL_LOCAL_IP_INVALID', 'zh-CN', false);
  assert.deepEqual(invalidLocalIP.slice(2).map(({ value }) => value), ['原生值为空', '0', '未知']);
});

void test('partial topology tunnel summaries keep omitted options unknown and known values raw', () => {
  const limited = topologyTunnelFields(
    { native_type: 'vxlan', options: { remote_ip: 'flow', private_option: 'fixture' } },
    'TUNNEL_DYNAMIC_READ_ONLY',
    'en-US',
    false,
  );
  assert.deepEqual(limited.map(({ field, value }) => [field, value]), [
    ['type', 'vxlan'], ['remote_ip', 'flow'], ['local_ip', 'Unknown'], ['key', 'Unknown'], ['dst_port', 'Unknown'],
  ]);
  assert.equal(topologyTunnelFields({ native_type: 'gre', options: null }, undefined, 'en-US', false)[3].value, 'Unknown');
  assert.deepEqual(topologyTunnelFields(null, undefined, 'en-US', false), []);
});

void test('GRE has no default UDP destination and retains explicitly reported invalid data', () => {
  const gre = { native_type: 'gre', options: { remote_ip: '192.0.2.1' } };
  assert.equal(topologyTunnelFields(gre, undefined, 'en-US', false).find((row) => row.field === 'dst_port').value, 'Not applicable');
  const invalid = { ...gre, options: { ...gre.options, dst_port: '4789' } };
  assert.equal(topologyTunnelFields(invalid, 'TUNNEL_DESTINATION_PORT_INVALID', 'zh-CN', true)
    .find((row) => row.field === 'dst_port').value, '4789');
});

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
