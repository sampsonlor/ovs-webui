import { execFileSync } from 'node:child_process';
import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('.', import.meta.url));

function verifiedSourceRevision(): string | null {
  const revision = process.env.OVS_WEBUI_SPA_SOURCE_REVISION;
  if (revision === undefined) return null;
  if (revision.length !== 40 || !/^[a-f0-9]{40}$/.test(revision)) {
    throw new Error('The frontend source revision must be a full lowercase Git commit SHA.');
  }
  const options = { cwd: root, encoding: 'utf8' as const };
  const head = execFileSync('git', ['rev-parse', 'HEAD'], options).trim();
  const changes = execFileSync('git', ['status', '--porcelain=v1', '--untracked-files=all'], options);
  if (head !== revision || changes !== '') {
    throw new Error('The frontend source revision requires the exact clean Git checkout.');
  }
  return revision;
}

export default defineConfig({
  root,
  plugins: [svelte()],
  define: { __OVS_WEBUI_SPA_SOURCE_REVISION__: JSON.stringify(verifiedSourceRevision()) },
  build: {
    outDir: '../internal/web/assets/spa',
    emptyOutDir: true,
    sourcemap: false,
    target: 'es2022',
  },
});
