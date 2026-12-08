import { readFileSync } from 'node:fs';

const guide = readFileSync('docs/implementation/PHASE1_OPERATOR_GUIDE_v0.1.md', 'utf8')
  .replaceAll('\r\n', '\n');

export function guideExample<T>(method: 'PATCH' | 'POST', path: string): T {
  const marker = '<!-- example ' + method + ' ' + path + ' -->';
  const example = guide.split(marker)[1]?.match(/^\s*\x60{3}json\n([\s\S]*?)\n\x60{3}/u)?.[1];
  if (!example) throw new Error('Missing named operator guide example for ' + path);
  return JSON.parse(example) as T;
}

export function postExample<T>(path: string): T {
  return guideExample<T>('POST', path);
}

export function revocationEvidencePaths(): { job: string; audit: string; events: string } {
  const marker = '<!-- example GET token-revocation-evidence -->';
  const block = guide.split(marker)[1]?.match(/^\s*\x60{3}http\n([\s\S]*?)\n\x60{3}/u)?.[1];
  const lines = block?.split('\n');
  const job = /^GET (\/api\/v1\/jobs\/[\da-f-]+)$/u.exec(lines?.[0] ?? '')?.[1];
  const audit = /^GET (\/api\/v1\/audit\?[^\s#]+)$/u.exec(lines?.[1] ?? '')?.[1];
  const events = /^GET (\/api\/v1\/events\?[^\s#]+)$/u.exec(lines?.[2] ?? '')?.[1];
  if (lines?.length !== 3 || !job || !audit || !events) {
    throw new Error('Missing token revocation evidence GET examples in the operator guide.');
  }
  return { job, audit, events };
}
