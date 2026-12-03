import assert from 'node:assert/strict';
import test from 'node:test';
import { validAccelerationEvidence } from '../frontend/src/acceleration.ts';

void test('acceleration view distinguishes missing and unavailable runtime evidence', () => {
  assert.equal(validAccelerationEvidence({}), false);
  assert.equal(validAccelerationEvidence({ ovs: { state: 'ready' } }), false);
  assert.equal(validAccelerationEvidence({ ovs: { state: 'unknown' } }), true);
  assert.equal(validAccelerationEvidence({ ovs: { state: 'unavailable' }, host: {} }), false);
  assert.equal(validAccelerationEvidence({ ovs: { state: 'unavailable' }, host: { state: 'unavailable' } }), true);
  assert.equal(validAccelerationEvidence({ ovs: { state: 'stale' }, host: { state: 'observed' } }), false);
});

void test('observed acceleration blocks incomplete nested samples and non-numeric pool values', () => {
  const sample = { state: 'observed', value: 0 };
  const absent = { state: 'unknown' };
  const snapshot = {
    ovs: {
      state: 'ready',
      observation: {
        instance_generation: 'synthetic-generation', observed_at: '2026-12-03T02:00:00Z',
        dpdk: { init_mode: absent, socket_memory_mib: absent, configured_pmd_cpus: absent,
          reported_initialized: absent, reported_version: absent, pmd_threads: sample,
          rx_queues: sample, numa_affinity: { state: 'observed', value: [0, 1] } },
        offload: { configured: absent, tc_policy: absent, hardware_support: absent, hardware_flows: sample,
          software_fallback: absent },
      },
    },
    host: { state: 'partial', online_numa_nodes: absent,
      huge_pages: [{ size_kib: 2048, persistent_pages: sample, free_pages: sample, reserved_pages: absent, surplus_pages: absent }] },
  };
  assert.equal(validAccelerationEvidence(snapshot), true);
  snapshot.host.huge_pages[0].size_kib = '2048';
  assert.equal(validAccelerationEvidence(snapshot), false);
  snapshot.host.huge_pages[0].size_kib = 2048;
  snapshot.ovs.observation.dpdk.pmd_threads = { state: 'observed', value: {} };
  assert.equal(validAccelerationEvidence(snapshot), false);
});
