import type { Resource, Session } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';

export type TLSLifecycleAction = 'activate' | 'confirm';
export type TLSCertificate = {
  id: string;
  revision: string;
  state: string;
  hostname: string;
  fingerprint: string;
  notAfter: string;
  actions: string[];
  trialDeadline: string | null;
  trialJob: string | null;
  servedOnConnection: boolean | null;
};
const suffix = { activate: 'activations', confirm: 'confirmations' } as const;

export function tlsCertificatePath(id: unknown) {
  return isManagementID(id) ? '/certificates/' + id : null;
}

export function tlsLifecyclePath(id: string, action: TLSLifecycleAction) {
  const certificate = tlsCertificatePath(id);
  return certificate ? certificate + '/' + suffix[action] : null;
}

export function tlsLifecycleTarget(path: string) {
  const match = /^\/certificates\/([^/]+)\/(activations|confirmations)$/.exec(path);
  if (!match || !isManagementID(match[1])) return null;
  return { id: match[1], action: match[2] === 'activations' ? 'activate' as const : 'confirm' as const };
}

export function checkedTLSCertificate(value: unknown, expected: string): TLSCertificate | null {
  if (!value || typeof value !== 'object') return null;
  const row = value as Resource;
  if (!isManagementID(row.id) || row.id !== expected || row.resource_kind !== 'certificate' ||
      typeof row.revision !== 'string' || !/^[A-Za-z0-9_-]{1,128}$/.test(row.revision) ||
      typeof row.state !== 'string' || typeof row.hostname !== 'string' || !row.hostname ||
      typeof row.fingerprint !== 'string' || !/^[0-9a-f]{64}$/.test(row.fingerprint) ||
      typeof row.not_after !== 'string' || !Number.isFinite(Date.parse(row.not_after)) ||
      row.source?.provider_id !== 'local-tls' || row.source.authority !== 'mgrd' || row.source.freshness !== 'fresh' ||
      !Array.isArray(row.allowed_actions) || !row.allowed_actions.every((entry) => typeof entry === 'string')) return null;
  const trialRef = row.tls_activation_job_ref as { kind?: unknown; id?: unknown } | null | undefined;
  return {
    id: row.id, revision: row.revision, state: row.state, hostname: row.hostname,
    fingerprint: row.fingerprint, notAfter: row.not_after, actions: [...row.allowed_actions],
    trialDeadline: typeof row.confirmation_deadline === 'string' && Number.isFinite(Date.parse(row.confirmation_deadline))
      ? row.confirmation_deadline : null,
    trialJob: trialRef?.kind === 'job' && isManagementID(trialRef.id) ? trialRef.id : null,
    servedOnConnection: typeof row.tls_served_on_connection === 'boolean' ? row.tls_served_on_connection : null,
  };
}

export function tlsActionAllowed(target: TLSCertificate, action: TLSLifecycleAction, session: Session | null, elapsed = 0) {
  const time = Date.parse(session?.server_time ?? '') + Math.max(0, elapsed);
  if (!Number.isFinite(time) || !tlsCertificatePath(target.id)) return false;
  if (action === 'activate')
    return ['validated', 'rolled-back', 'superseded'].includes(target.state) &&
      target.actions.includes('activateCertificate') && Date.parse(target.notAfter) > time + 120_000;
  return target.state === 'awaiting-confirmation' && target.actions.includes('confirmCertificate') &&
    target.servedOnConnection === true && !!target.trialJob && Date.parse(target.trialDeadline ?? '') > time;
}

export function sameTLSReview(reviewed: TLSCertificate, current: TLSCertificate) {
  return reviewed.id === current.id && reviewed.revision === current.revision && reviewed.state === current.state &&
    reviewed.hostname === current.hostname && reviewed.fingerprint === current.fingerprint &&
    reviewed.notAfter === current.notAfter && reviewed.trialJob === current.trialJob &&
    reviewed.trialDeadline === current.trialDeadline;
}

export function checkedTLSActivationJob(value: unknown, jobID: string, certificateID: string) {
  if (!value || typeof value !== 'object') return null;
  const job = value as Resource;
  const certificate = job.resource_ref as { kind?: unknown; id?: unknown } | undefined;
  if (job.id !== jobID || job.resource_kind !== 'job' || certificate?.kind !== 'certificate' ||
      certificate.id !== certificateID || job.operation !== 'activateCertificate' || typeof job.state !== 'string') return null;
  return job.state;
}
