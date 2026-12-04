import { defineConfig } from '@playwright/test';
import { fileURLToPath } from 'node:url';
import base from '../../frontend/playwright.config';

const phase = process.env.OVS_MANAGEMENT_NETWORK_PHASE;
if (phase !== 'matched' && phase !== 'mismatched')
  throw new Error('Requires a reviewed management network fixture phase.');
const result = '../../test-results/ovs-witness/management-network-' + phase;

export default defineConfig({
  ...base,
  testDir: '.',
  testMatch: 'management-network.execution.ts',
  outputDir: fileURLToPath(new URL(result, import.meta.url)),
  reporter: [
    ['list'],
    ['junit', { outputFile: fileURLToPath(new URL(result + '.xml', import.meta.url)) }],
  ],
});
