import type { CertificateCommand, CertificatePage, Session } from '../../clients/typescript/public-v1.generated';
import { canReadSecurity } from './administration.ts';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export type TLSCandidateInput = Omit<CertificateCommand, 'request_id'>;
export const tlsEnrollmentPath = '/certificates';
export const tlsPEMLimit = 65536;

export function tlsEnrollment(page: CertificatePage | null) {
  const value = page?.tls_enrollment;
  return value === 'managed' || value === 'static' ? value : 'unavailable';
}

export function tlsEnrollmentAuthority(session: Session | null) {
  if (!session || !isManagementID(session.principal_id) || !isManagementID(session.request_epochs?.management) ||
      typeof session.csrf_token !== 'string' || !session.csrf_token || !Array.isArray(session.effective_capabilities) ||
      !canReadSecurity(session, 'certificates') || !has(session, 'requests.read')) return null;
  return JSON.stringify([session.principal_id, session.csrf_token, session.request_epochs.management]);
}

export function validPEMSize(size: number) {
  return Number.isSafeInteger(size) && size > 0 && size <= tlsPEMLimit;
}

export function validTLSCandidateInput(input: TLSCandidateInput) {
  const encoder = new TextEncoder();
  return typeof input.certificate_pem === 'string' &&
    typeof input.private_key_pem === 'string' &&
    validPEMSize(encoder.encode(input.certificate_pem).length) &&
    validPEMSize(encoder.encode(input.private_key_pem).length);
}
