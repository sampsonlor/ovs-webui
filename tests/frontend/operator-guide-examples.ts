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
