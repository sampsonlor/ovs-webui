import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  canReadOVSLifecycle,
  lifecycleProofLabel,
  lifecycleReason,
  ovsLifecycleEvidencePath,
  ovsLifecycleRoute,
  ovsLifecycleView,
} from '../frontend/src/ovs-lifecycle.ts';

const generation = '11111111-1111-4111-8111-111111111111';
const schema = '7'.repeat(64);
const timestamp = '2026-10-20T12:00:00.123456789Z';
const daemon = {
  identity_state: 'verified',
  version_state: 'verified',
  version: '3.3.9',
  reason: 'running-executable-and-version-verified',
  observed_at: timestamp,
};
const evidence = {
  database: { ...daemon },
  switch_daemon: { ...daemon },
  binding: {
    state: 'verified',
    reason: 'monitor-binding-current',
    instance_generation: generation,
    schema_sha256: schema,
    observed_at: timestamp,
  },
  package: {
    state: 'verified',
    distribution: 'ubuntu',
    os_release: '24.04',
    architecture: 'arm64',
    version: '3.3.9',
    package_release: '3.3.9-1~fixture',
    source: 'deb',
    observed_at: timestamp,
  },
};

await test('OVS Lifecycle requires both observation grants', () => {
  assert.equal(ovsLifecycleRoute, '/admin/ovs-lifecycle');
  assert.equal(ovsLifecycleEvidencePath, '/ovs-lifecycle/evidence');
  for (const session of [
    null,
    { effective_capabilities: [] },
    { effective_capabilities: ['state.read'] },
    { effective_capabilities: ['inventory.read'] },
    { effective_capabilities: ['ovs.lifecycle.manage'] },
    { effective_capabilities: 'state.read inventory.read' },
  ]) {
    assert.equal(canReadOVSLifecycle(session), false);
  }
  assert.equal(
    canReadOVSLifecycle({
      effective_capabilities: ['state.read', 'inventory.read'],
    }),
    true,
  );
});

await test('OVS Lifecycle keeps verified process, binding and installed build evidence distinct', () => {
  const view = ovsLifecycleView(evidence);
  assert.equal(view.database.version, '3.3.9');
  assert.equal(view.switchDaemon.observedAt, timestamp);
  assert.deepEqual(view.binding, {
    state: 'verified',
    generation,
    schema,
    reason: 'monitor-binding-current',
    observedAt: timestamp,
  });
  assert.equal(view.installed.state, 'verified');
  assert.deepEqual(view.installed.build, {
    source: 'DEB package',
    distribution: 'ubuntu',
    release: '24.04',
    architecture: 'arm64',
    version: '3.3.9',
    packageRelease: '3.3.9-1~fixture',
  });
  assert.equal(lifecycleProofLabel('verified'), 'Verified');
  assert.equal(lifecycleProofLabel('verified', 'zh-CN'), '已验证');
  assert.equal(ovsLifecycleView(evidence, 'zh-CN').installed.build.source, 'DEB 软件包');
  assert.notEqual(
    lifecycleProofLabel('missing'),
    lifecycleProofLabel('contradicted'),
  );
});

await test('OVS Lifecycle withholds current identifiers when a proof is incomplete or contradicted', () => {
  const unavailable = ovsLifecycleView({
    ...evidence,
    database: {
      ...daemon,
      identity_state: 'missing',
      reason: 'daemon-socket-missing',
    },
    switch_daemon: {
      ...daemon,
      version_state: 'contradicted',
      reason: 'running-build-digest-mismatch',
    },
    binding: {
      ...evidence.binding,
      state: 'unknown',
      reason: 'monitor-binding-unavailable',
    },
  });
  assert.equal(unavailable.database.identity, 'missing');
  assert.equal(unavailable.database.version, undefined);
  assert.equal(unavailable.switchDaemon.versionState, 'contradicted');
  assert.equal(unavailable.switchDaemon.version, undefined);
  assert.equal(unavailable.binding.generation, undefined);
  assert.equal(unavailable.binding.schema, undefined);
  assert.match(
    lifecycleReason(unavailable.binding.reason),
    /no current binding evidence/,
  );
  assert.equal(lifecycleReason(unavailable.binding.reason, 'zh-CN'), '监视器缺少当前的绑定证据。');
  assert.equal(unavailable.installed.state, 'unknown');
  assert.equal(unavailable.installed.build, null);
  for (const partial of [
    { ...evidence, binding: { ...evidence.binding, schema_sha256: 'invalid' } },
    { ...evidence, switch_daemon: { ...daemon, version: '3.7.1' } },
    { ...evidence, package: { ...evidence.package, source: 'unsupported' } },
  ]) {
    assert.equal(ovsLifecycleView(partial).installed.state, 'unknown');
    assert.equal(ovsLifecycleView(partial).installed.build, null);
  }
});

await test('OVS Lifecycle bounds timestamps and reason tokens before rendering Expert evidence', () => {
  const view = ovsLifecycleView({
    ...evidence,
    database: {
      ...daemon,
      reason: '/var/run/test-fixture',
      observed_at: 'yesterday',
    },
    switch_daemon: { ...daemon, reason: 'constructor', observed_at: timestamp },
  });
  assert.equal(view.database.reason, undefined);
  assert.equal(view.database.observedAt, undefined);
  assert.equal(lifecycleReason(view.switchDaemon.reason), undefined);
  assert.equal(view.switchDaemon.observedAt, timestamp);
});
