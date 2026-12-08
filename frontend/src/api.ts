import type {
  Accepted,
  AccessVLANProfile,
  AccessVLANProfileBinding,
  AccessVLANProfileOverride,
  Candidate,
  Problem,
  RequestReceipt,
  Role,
  Session,
  Token,
  User,
  UserPortLabel,
} from '../../clients/typescript/public-v1.generated';
import {
  receiptMatches,
  receiptURL,
} from '../../clients/typescript/recovery.ts';
import type { RecoveryIdentity } from '../../clients/typescript/recovery';
import {
  canCancelInterfaceCounter,
  interfaceCounterPath,
  interfaceCounterPortID,
  linkLACPPath,
} from './diagnostics.ts';
import { supportBundlePath } from './support-bundles.ts';
import { capturePath, jobCancellationID } from './packet-capture.ts';
import { checkpointRestorePath, isManagementID } from './checkpoints.ts';
import { canReadUserPortLabel, checkedUserPortLabel, userPortLabelID, userPortLabelPath, validUserPortLabel } from './port-label.ts';
import { has } from './policy.ts';
import { canRecordOVSLifecycle, isOVSLifecyclePreflightPath, lifecycleElevationActive, originalOVSLifecycleJobID } from './ovs-lifecycle.ts';
import {
  accessVLANProfileID, accessVLANProfileKind, accessVLANProfilePath, canReadAccessVLANProfiles,
  checkedAccessVLANProfile, isAccessVLANProfileCommand, validAccessVLANProfile, type AccessVLANProfileDraft,
} from './access-vlan-profile.ts';
import {
  canDraftPortProfile, checkedProfilePortDraftReview, isPortProfileDraftPath,
  matchesStagedPortProfile, portProfileDraftPath, type ProfilePortDraftReview,
} from './profile-port-draft.ts';
import {
  canChangeProfileBinding, checkedProfileBinding, completedProfileBindingReceipt, profileBindingAuthority,
  profileBindingPath, profileBindingPortID, profileBindingResult, sameProfilePort, type ProfileBindingReview,
} from './profile-binding.ts';
import {
  checkedProfileOverrideResult, completedProfileOverrideReceipt, profileOverridePath, profileOverridePortID,
  validProfileOverrideReview, type ProfileOverrideReview,
} from './profile-override.ts';
import { vlanImportPath } from './vlan-transfer.ts';
import { canReviewVLANMembership, type VLANMembershipReview } from './vlan-membership.ts';
import {
  canRevokeToken,
  checkedIssuedSecret,
  tokenElevationRemaining,
  tokenIssuePath,
  tokenIssueReceiptID,
  tokenRevocationID,
  tokenRevokePath,
  validTokenIssue,
  type IssuedToken,
  type TokenIssue,
} from './token-actions.ts';
import {
  canOperateUsers,
  userChangeID,
  userChangePath,
  userCreatePath,
  userPasswordID,
  userPasswordPath,
  validCreateUser,
  validUserPasswordReset,
  validUserRoleUpdate,
  validUserStatus,
  type LocalUserInput,
} from './user-actions.ts';
import {
  canOperateRoles,
  checkedRole,
  roleAuthority,
  roleCapabilityChange,
  roleCommandPath,
  roleMutation,
  roleResultID,
  type RoleDraft,
} from './role-actions.ts';
import { checkedSecurityPage } from './administration.ts';
import { tlsEnrollment, tlsEnrollmentAuthority, tlsEnrollmentPath, validTLSCandidateInput, type TLSCandidateInput } from './tls-enrollment.ts';
import { checkedTLSCertificate, sameTLSReview, tlsActionAllowed, tlsCertificatePath, tlsLifecyclePath,
  tlsLifecycleTarget, type TLSCertificate, type TLSLifecycleAction } from './tls-lifecycle.ts';

export class APIError extends Error {
  status: number;
  problem: Partial<Problem>;
  constructor(status: number, problem: Partial<Problem>) {
    super(problem.code ?? `HTTP_${status}`);
    this.status = status;
    this.problem = problem;
  }
}

export function requestID(): string {
  const b = crypto.getRandomValues(new Uint8Array(16));
  let time = BigInt(Date.now());
  for (let i = 5; i >= 0; i--) {
    b[i] = Number(time & BigInt(255));
    time >>= BigInt(8);
  }
  b[6] = (b[6] & 15) | 0x70;
  b[8] = (b[8] & 63) | 0x80;
  const h = Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

export type Pending = RecoveryIdentity & {
  principal_id: string;
  path: string;
  target_port_id?: string;
  expected_candidate_id?: string;
  profile_binding_action?: ProfileBindingReview['action'];
};
export type StoragePort = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>;
type CandidateReview = { id: string; stillCurrent: () => boolean };
type TokenReview = { input: TokenIssue; stillCurrent: () => boolean };

const debugPath = '/health/debug';
const restartPath = '/health/service-restarts';
const managementHealthID = '31fa3492-67e6-4a39-bfce-000000000001';

function isUserCommand(path: string): boolean {
  return path === userCreatePath || !!userChangeID(path) || !!userPasswordID(path);
}

function isTLSCommand(path: string) {
  return path === tlsEnrollmentPath || !!tlsLifecycleTarget(path);
}

// No credentials, CSRF tokens, form data or native configuration are persisted.
// The principal-bound command identity and its original Port reference survive navigation and restart.
export class API {
  session: Session | null = null;
  private transport: typeof fetch;
  private storage: StoragePort;
  constructor(transport: typeof fetch, storage: StoragePort) {
    this.transport = transport;
    this.storage = storage;
  }
  private key(principal: string) {
    return `ovs.pending.v1.${principal}`;
  }
  pending(): Pending | null {
    if (!this.session) return null;
    const raw = this.storage.getItem(this.key(this.session.principal_id));
    if (!raw) return null;
    const p = JSON.parse(raw) as Pending;
    if (
      p.principal_id !== this.session.principal_id ||
      !/^[0-9a-f-]{36}$/.test(p.request_id) ||
      !/^[0-9a-f-]{36}$/.test(p.request_epoch) ||
      !['workspace', 'management'].includes(p.request_domain) ||
      ((p.path === tokenIssuePath || tokenRevocationID(p.path)) && p.request_domain !== 'management') ||
      (userPortLabelID(p.path) !== null && p.request_domain !== 'workspace') ||
      ((isUserCommand(p.path) || isTLSCommand(p.path)) && p.request_domain !== 'management') ||
      ((roleCommandPath(p.path) || jobCancellationID(p.path)) && p.request_domain !== 'management') ||
      (profileBindingPortID(p.path) !== null && (p.request_domain !== 'management' ||
        (p.profile_binding_action !== 'attach' && p.profile_binding_action !== 'detach'))) ||
      (profileOverridePortID(p.path) !== null && p.request_domain !== 'workspace') ||
      (p.path === checkpointRestorePath &&
        (p.request_domain !== 'workspace' || !isManagementID(p.expected_candidate_id))) ||
      (p.path === interfaceCounterPath &&
        !interfaceCounterPortID({ kind: 'port', id: p.target_port_id }))
    ) {
      throw new Error('RECOVERY_IDENTITY_INVALID');
    }
    return p;
  }
  async read<T>(path: string): Promise<T> {
    return this.send<T>(path);
  }
  async send<T>(
    path: string,
    method = 'GET',
    body?: unknown,
    headers: Record<string, string> = {},
  ): Promise<T> {
    const response = await this.transport(`/api/v1${path}`, {
      method,
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      signal: AbortSignal.timeout(12000),
      headers: {
        Accept: 'application/json',
        ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
        ...(method !== 'GET' && this.session
          ? { 'X-OVS-CSRF-Token': this.session.csrf_token }
          : {}),
        ...headers,
      },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    if (response.status === 204) return undefined as T;
    if (!response.headers.get('Content-Type')?.includes('json'))
      throw new Error('INVALID_API_RESPONSE');
    const value: unknown = await response.json();
    if (!response.ok)
      throw new APIError(response.status, value as Partial<Problem>);
    return value as T;
  }
  async command<T>(
    path: string,
    method: 'POST' | 'PATCH',
    domain: 'workspace' | 'management',
    body: object,
    revision?: string,
    review?: CandidateReview,
  ): Promise<T> {
    return this.withRequestLock(() => {
      if (userPortLabelID(path)) throw new Error('PORT_LABEL_REVIEW_CHANGED');
      if (isAccessVLANProfileCommand(path) || isPortProfileDraftPath(path)) throw new Error('PROFILE_REVIEW_CHANGED');
      if (profileBindingPortID(path)) throw new Error('PROFILE_BINDING_REVIEW_CHANGED');
      if (profileOverridePortID(path)) throw new Error('PROFILE_OVERRIDE_REVIEW_CHANGED');
      if (roleCommandPath(path)) throw new Error('ROLE_REVIEW_CHANGED');
      if (isUserCommand(path)) throw new Error('USER_REVIEW_CHANGED');
      if (isTLSCommand(path)) throw new Error('TLS_REVIEW_CHANGED');
      if (path !== checkpointRestorePath) return this.dispatch<T>(path, method, domain, body, revision);
      if (domain !== 'workspace' || !review || !isManagementID(review.id) ||
          !isManagementID(revision) || !review.stillCurrent())
        throw new Error('CHECKPOINT_REVIEW_CHANGED');
      return this.dispatch<T>(path, method, domain, body, revision, review.id);
    });
  }
  recordLifecyclePreflight(path: string, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(() => {
      if (!isOVSLifecyclePreflightPath(path) || !stillCurrent() ||
          !canRecordOVSLifecycle(this.session) || !lifecycleElevationActive(this.session, Date.now()))
        throw new Error('LIFECYCLE_PREFLIGHT_REVIEW_CHANGED');
      return this.dispatch<Accepted>(path, 'POST', 'management', {});
    });
  }
  stageVLANMembership(review: VLANMembershipReview, stillCurrent: () => boolean): Promise<Candidate> {
    return this.withRequestLock(() => {
      if (!stillCurrent() || !canReviewVLANMembership(this.session)) throw new Error('VLAN_MEMBERSHIP_TARGET_CHANGED');
      return this.dispatch<Candidate>('/candidate', 'PATCH', 'workspace', review.command, review.candidateRevision, review.candidateID);
    });
  }
  saveUserPortLabel(view: UserPortLabel, label: string, stillCurrent: () => boolean): Promise<UserPortLabel> {
    return this.withRequestLock(() => {
      if (!stillCurrent() || !canReadUserPortLabel(this.session) || !has(this.session, 'workspace.write') ||
          !checkedUserPortLabel(view, view.port_id, view.instance_generation) || !validUserPortLabel(label))
        throw new Error('PORT_LABEL_REVIEW_CHANGED');
      return this.dispatch<UserPortLabel>(userPortLabelPath(view.port_id), 'PATCH', 'workspace', {
        label, expected_generation: view.instance_generation,
      }, view.revision);
    });
  }
  saveAccessVLANProfile(review: AccessVLANProfile | null, draft: AccessVLANProfileDraft,
    stillCurrent: () => boolean): Promise<AccessVLANProfile> {
    return this.withRequestLock(() => {
      if (!stillCurrent() || !canReadAccessVLANProfiles(this.session) || !has(this.session, 'workspace.write') ||
          !validAccessVLANProfile(draft) || (review && (!checkedAccessVLANProfile(review) || review.version >= 16 ||
            (draft.name === review.name && draft.vlan_tag === review.vlan_tag))))
        throw new Error('PROFILE_REVIEW_CHANGED');
      const path = review ? accessVLANProfilePath + '/' + review.id : accessVLANProfilePath;
      return this.dispatch<AccessVLANProfile>(
        path, review ? 'PATCH' : 'POST', 'workspace', draft, review?.revision,
        undefined, undefined, { version: (review?.version ?? 0) + 1 },
      );
    });
  }
  stagePortProfile(review: ProfilePortDraftReview, stillCurrent: () => boolean): Promise<Candidate> {
    const authority = profileBindingAuthority(this.session);
    return this.withRequestLock(async () => {
      const port = review.target.object.management_id;
      const path = portProfileDraftPath(port);
      const verified = checkedProfilePortDraftReview(review, port);
      if (!path || !verified || !stillCurrent() || !canDraftPortProfile(this.session))
        throw new Error('PROFILE_REVIEW_CHANGED');
      if (verified.binding_revision) {
        if (!authority || !canChangeProfileBinding(this.session) || this.pending()) throw new Error('PROFILE_REVIEW_CHANGED');
        const session = await this.read<Session>('/session');
        if (!stillCurrent() || profileBindingAuthority(session) !== authority || profileBindingAuthority(this.session) !== authority)
          throw new Error('PROFILE_BINDING_AUTHORITY_CHANGED');
      }
      return this.dispatch<Candidate>(path, 'PATCH', 'workspace', {
        profile_id: verified.profile.id,
        profile_revision: verified.profile.revision,
        target_revision: verified.target.target_revision,
        ...(verified.binding_revision ? { binding_revision: verified.binding_revision } : {}),
      }, verified.candidate_revision, verified.candidate_id, undefined, { review: verified });
    });
  }
  changeProfileBinding(review: ProfileBindingReview, stillCurrent: () => boolean): Promise<AccessVLANProfileBinding> {
    const authority = profileBindingAuthority(this.session);
    const current = () => !!authority && stillCurrent() && canChangeProfileBinding(this.session) &&
      profileBindingAuthority(this.session) === authority;
    return this.withRequestLock(async () => {
      const port = review.action === 'attach' ? review.proof.port : review.binding.object;
      const path = profileBindingPath(port.management_id);
      if (!current() || !path || (review.action === 'attach'
        ? !sameProfilePort(review.target.object, port) || review.target.current_vlan_tag !== review.proof.applied_vlan_tag
        : !checkedProfileBinding(review.binding, port))) throw new Error('PROFILE_BINDING_REVIEW_CHANGED');
      if (this.pending()) throw new Error('REQUEST_RECOVERY_REQUIRED');
      const session = await this.read<Session>('/session');
      if (!current() || profileBindingAuthority(session) !== authority) throw new Error('PROFILE_BINDING_AUTHORITY_CHANGED');
      const binding = { binding: review, stillCurrent: current };
      if (review.action === 'detach') return this.dispatch<AccessVLANProfileBinding>(
        path, 'PATCH', 'management', {}, review.binding.revision, undefined, undefined, binding,
      );
      return this.dispatch<AccessVLANProfileBinding>(path, 'POST', 'management', {
        object: review.proof.port,
        profile_id: review.proof.origin.profile_id,
        profile_revision: review.proof.origin.profile_revision,
        transaction_id: review.proof.transaction_id,
        target_revision: review.target.target_revision,
      }, undefined, undefined, undefined, binding);
    });
  }
  changeProfileOverride(review: ProfileOverrideReview, stillCurrent: () => boolean): Promise<AccessVLANProfileOverride> {
    const authority = profileBindingAuthority(this.session);
    const current = () => !!authority && stillCurrent() && canChangeProfileBinding(this.session) &&
      profileBindingAuthority(this.session) === authority;
    return this.withRequestLock(async () => {
      const path = profileOverridePath(review.binding.object.management_id);
      if (!current() || !path || !validProfileOverrideReview(review)) throw new Error('PROFILE_OVERRIDE_REVIEW_CHANGED');
      if (this.pending()) throw new Error('REQUEST_RECOVERY_REQUIRED');
      const session = await this.read<Session>('/session');
      if (!current() || profileBindingAuthority(session) !== authority) throw new Error('PROFILE_BINDING_AUTHORITY_CHANGED');
      const target = review.action === 'accept-current' ? review.view.target : null;
      return this.dispatch<AccessVLANProfileOverride>(path, 'PATCH', 'workspace', {
        object: review.binding.object, binding_revision: review.binding.revision, action: review.action,
        target_revision: target?.target_revision ?? null, observed_vlan_tag: target?.current_vlan_tag ?? null,
      }, review.view.revision, undefined, undefined, { override: review, stillCurrent: current });
    });
  }
  private async withRequestLock<T>(run: () => Promise<T>): Promise<T> {
    // A shared pending key alone is not a compare-and-swap across browser tabs.
    // Hold a same-origin Web Lock through persistence and acknowledgement.
    if (typeof window !== 'undefined') {
      if (!navigator.locks) throw new Error('CROSS_TAB_LOCK_UNAVAILABLE');
      return navigator.locks.request(
        `ovs.command.v1.${this.session?.principal_id ?? 'anonymous'}`,
        { ifAvailable: true },
        (lock) => {
          if (!lock) throw new Error('REQUEST_IN_PROGRESS_IN_ANOTHER_TAB');
          return run();
        },
      );
    }
    return run();
  }
  cancelInterfaceCounter(job: Record<string, unknown>, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(() => {
      if (!stillCurrent() || !canCancelInterfaceCounter(job, this.session))
        throw new Error('COUNTER_CANCELLATION_REVIEW_CHANGED');
      return this.dispatch<Accepted>(`/jobs/${job.id}/cancellations`, 'POST', 'management', {});
    });
  }
  issueToken(input: TokenIssue, stillCurrent: () => boolean): Promise<IssuedToken> {
    return this.withRequestLock(() => {
      if (!stillCurrent() || !validTokenIssue(input, this.session) || tokenElevationRemaining(this.session) <= 0)
        throw new Error('TOKEN_REVIEW_CHANGED');
      return this.dispatch<IssuedToken>(
        tokenIssuePath, 'POST', 'management', input, undefined, undefined, { input, stillCurrent },
      );
    });
  }
  revokeToken(token: Token, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(() => {
      const path = tokenRevokePath(token.id);
      if (!path || !stillCurrent() || !canRevokeToken(this.session, token) || tokenElevationRemaining(this.session) <= 0)
        throw new Error('TOKEN_REVIEW_CHANGED');
      return this.dispatch<Accepted>(path, 'POST', 'management', {});
    });
  }
  private tlsApproval(stillCurrent: () => boolean) {
    const authority = tlsEnrollmentAuthority(this.session);
    return (session: Session | null = this.session) => !!authority && stillCurrent() &&
      tlsEnrollmentAuthority(this.session) === authority && tlsEnrollmentAuthority(session) === authority &&
      tokenElevationRemaining(session) > 0 && (typeof window === 'undefined' ||
        window.isSecureContext && window.location.protocol === 'https:' && window.innerWidth >= 1100);
  }
  private async checkTLSService(approved: (session?: Session | null) => boolean) {
    if (this.pending()) throw new Error('REQUEST_RECOVERY_REQUIRED');
    const page = checkedSecurityPage('certificates', await this.read('/certificates?limit=1'));
    if (!approved() || page?.kind !== 'certificates' || tlsEnrollment(page.data) !== 'managed')
      throw new Error('TLS_ENROLLMENT_UNAVAILABLE');
    const session = await this.read<Session>('/session');
    if (!approved(session)) throw new Error('TLS_REVIEW_CHANGED');
    return session;
  }
  createTLSCandidate(input: TLSCandidateInput, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(async () => {
      const approved = this.tlsApproval(stillCurrent);
      const material = { certificate_pem: input.certificate_pem, private_key_pem: input.private_key_pem };
      if (!approved() || !validTLSCandidateInput(material)) throw new Error('TLS_REVIEW_CHANGED');
      await this.checkTLSService(approved);
      if (!approved()) throw new Error('TLS_REVIEW_CHANGED');
      return this.dispatch<Accepted>(tlsEnrollmentPath, 'POST', 'management', material);
    });
  }
  changeTLSCertificate(target: TLSCertificate, action: TLSLifecycleAction, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(async () => {
      const approved = this.tlsApproval(stillCurrent);
      const reviewed = { ...target, actions: [...target.actions] };
      const detail = tlsCertificatePath(reviewed.id);
      const path = tlsLifecyclePath(reviewed.id, action);
      if (!detail || !path || !approved() || !tlsActionAllowed(reviewed, action, this.session)) throw new Error('TLS_REVIEW_CHANGED');
      const session = await this.checkTLSService(approved);
      const sampled = performance.now();
      const current = checkedTLSCertificate(await this.read(detail), reviewed.id);
      if (!approved(session) || !current || !sameTLSReview(reviewed, current) ||
          !tlsActionAllowed(current, action, session, performance.now() - sampled))
        throw new Error('TLS_REVIEW_CHANGED');
      return this.dispatch<Accepted>(path, 'POST', 'management', {}, reviewed.revision);
    });
  }
  createLocalUser(input: LocalUserInput, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(() => {
      if (!stillCurrent() || !validCreateUser(input, this.session) || tokenElevationRemaining(this.session) <= 0)
        throw new Error('USER_REVIEW_CHANGED');
      return this.dispatch<Accepted>(userCreatePath, 'POST', 'management', input);
    });
  }
  setUserDisabled(reviewed: User, disabled: boolean, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(() => {
      const path = userChangePath(reviewed.id);
      if (!path || !stillCurrent() || !validUserStatus(reviewed, disabled, this.session) ||
          tokenElevationRemaining(this.session) <= 0) throw new Error('USER_REVIEW_CHANGED');
      return this.dispatch<Accepted>(path, 'PATCH', 'management', {
        disabled, role_ids: [...reviewed.role_ids],
      }, reviewed.revision);
    });
  }
  setUserRoles(reviewed: User, roleIDs: readonly string[], stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(() => {
      const path = userChangePath(reviewed.id);
      if (!path || !stillCurrent() || !validUserRoleUpdate(reviewed, roleIDs, this.session) ||
          tokenElevationRemaining(this.session) <= 0) throw new Error('USER_REVIEW_CHANGED');
      return this.dispatch<Accepted>(path, 'PATCH', 'management', {
        disabled: reviewed.disabled, role_ids: [...roleIDs],
      }, reviewed.revision);
    });
  }
  resetLocalUserPassword(reviewed: User, password: string, stillCurrent: () => boolean): Promise<Accepted> {
    return this.withRequestLock(() => {
      const path = userPasswordPath(reviewed.id);
      if (!path || !stillCurrent() || !validUserPasswordReset(reviewed, password, this.session) ||
          tokenElevationRemaining(this.session) <= 0) throw new Error('USER_REVIEW_CHANGED');
      return this.dispatch<Accepted>(path, 'POST', 'management', { password }, reviewed.revision);
    });
  }
  createManagedRole(input: RoleDraft, stillCurrent: () => boolean): Promise<Accepted> {
    return this.submitRole(input, stillCurrent);
  }
  changeManagedRole(role: Role, input: RoleDraft, stillCurrent: () => boolean): Promise<Accepted> {
    return this.submitRole(input, stillCurrent, role);
  }
  private submitRole(input: RoleDraft, stillCurrent: () => boolean, reviewed?: Role): Promise<Accepted> {
    return this.withRequestLock(async () => {
      const authority = roleAuthority(this.session);
      const approved = () => !!authority && stillCurrent() && roleAuthority(this.session) === authority &&
        tokenElevationRemaining(this.session) > 0;
      const target = reviewed ? checkedRole(reviewed, reviewed.id) : null;
      const plan = roleMutation(this.session, input, target ?? undefined);
      if (!approved() || (reviewed && !target) || !plan) throw new Error('ROLE_REVIEW_CHANGED');
      if (this.pending()) throw new Error('REQUEST_RECOVERY_REQUIRED');
      if (target) {
        const current = checkedRole(await this.read(plan.path), target.id);
        if (!current || current.revision !== target.revision || current.name !== target.name)
          throw new Error('ROLE_REVIEW_CHANGED');
        const change = roleCapabilityChange(target, current);
        if (change.added.length || change.removed.length || !approved()) throw new Error('ROLE_REVIEW_CHANGED');
      }
      return this.dispatch<Accepted>(plan.path, plan.method, 'management', plan.body, plan.revision);
    });
  }
  private forget(pending: Pending) {
    const key = this.key(pending.principal_id);
    // A delayed recovery must never remove a newer request's identity.
    const raw = this.storage.getItem(key);
    if (raw === JSON.stringify(pending)) this.storage.removeItem(key);
  }
  private async dispatch<T>(
    path: string,
    method: 'POST' | 'PATCH',
    domain: 'workspace' | 'management',
    body: object,
    revision?: string,
    expectedCandidateID?: string,
    tokenReview?: TokenReview,
    profile?: { version: number } | { review: ProfilePortDraftReview } |
      { binding: ProfileBindingReview; stillCurrent: () => boolean } |
      { override: ProfileOverrideReview; stillCurrent: () => boolean },
  ): Promise<T> {
    const session = this.session;
    if (!session) throw new Error('SESSION_REQUIRED');
    if (this.pending()) throw new Error('REQUEST_RECOVERY_REQUIRED');
    if (path === tokenIssuePath && !tokenReview) throw new Error('TOKEN_REVIEW_CHANGED');
    const submitted = (body as { target_ref?: { kind: string; id: string } })
      .target_ref;
    const counterTarget =
      path === interfaceCounterPath ? interfaceCounterPortID(submitted) : null;
    if (path === interfaceCounterPath && !counterTarget)
      throw new Error('INVALID_DIAGNOSTIC_TARGET');
    const pending: Pending = {
      principal_id: session.principal_id,
      path,
      request_id: requestID(),
      request_domain: domain,
      request_epoch: session.request_epochs[domain],
      ...(counterTarget ? { target_port_id: counterTarget } : {}),
      ...(expectedCandidateID ? { expected_candidate_id: expectedCandidateID } : {}),
      ...(profile && 'binding' in profile ? { profile_binding_action: profile.binding.action } : {}),
    };
    const key = this.key(session.principal_id);
    // A storage failure must stop dispatch, not turn a lost reply into a new POST.
    this.storage.setItem(key, JSON.stringify(pending));
    const result = await this.send<T>(
      path,
      method,
      { ...body, request_id: pending.request_id },
      {
        'Idempotency-Key': pending.request_id,
        'X-OVS-Request-Epoch': pending.request_epoch,
        ...(revision ? { 'If-Match': `"${revision}"` } : {}),
      },
    ).catch((error: unknown) => {
      if (
        error instanceof APIError &&
        ['none', 'not-started'].includes(error.problem.command_effect ?? '') &&
        error.problem.request_id === pending.request_id &&
        error.problem.request_domain === domain
      )
        this.forget(pending);
      throw error;
    });
    if (profile && 'binding' in profile) {
      const checked = profileBindingResult(result, profile.binding);
      if (!checked || !profile.stillCurrent()) throw new Error('PROFILE_BINDING_RECEIPT_REQUIRED');
      const receipt = await this.read<RequestReceipt>(receiptURL(pending).replace('/api/v1', ''));
      if (!receiptMatches(receipt, pending) ||
        !completedProfileBindingReceipt(receipt, profile.binding.action, checked.revision))
        throw new Error('RECEIPT_RESOURCE_MISMATCH');
      if (!profile.stillCurrent()) throw new Error('PROFILE_BINDING_RECEIPT_REQUIRED');
      this.forget(pending);
      return result;
    }
    if (profile && 'override' in profile) {
      const checked = checkedProfileOverrideResult(result, profile.override);
      if (!checked?.event_id || !profile.stillCurrent()) throw new Error('PROFILE_OVERRIDE_RECEIPT_REQUIRED');
      const receipt = await this.read<RequestReceipt>(receiptURL(pending).replace('/api/v1', ''));
      if (!receiptMatches(receipt, pending) || !completedProfileOverrideReceipt(receipt, checked.event_id))
        throw new Error('RECEIPT_RESOURCE_MISMATCH');
      if (!profile.stillCurrent()) throw new Error('PROFILE_OVERRIDE_RECEIPT_REQUIRED');
      this.forget(pending);
      return result;
    }
    if (tokenReview) {
      // A replay returns only the original receipt. The first response includes
      // a secret but omits request identity, so correlate it against that receipt.
      const replayed = tokenIssueReceiptID(result, pending);
      if (replayed) {
        if (tokenReview.stillCurrent()) this.forget(pending);
        return { id: replayed, secret: null } as T;
      }
      const issued = checkedIssuedSecret(result, tokenReview.input);
      if (!issued || !tokenReview.stillCurrent()) throw new Error('TOKEN_RECEIPT_REQUIRED');
      const receipt = await this.read<RequestReceipt>(receiptURL(pending).replace('/api/v1', ''));
      if (tokenIssueReceiptID(receipt, pending) !== issued.id) throw new Error('RECEIPT_RESOURCE_MISMATCH');
      const current = tokenReview.stillCurrent();
      if (current) this.forget(pending);
      return { id: issued.id, secret: current ? issued.secret : null } as T;
    }
    const data = result as Record<string, unknown> | undefined;
    if (isAccessVLANProfileCommand(path)) {
      const proposed = body as AccessVLANProfileDraft;
      const parsed = checkedAccessVLANProfile(result);
      const target = accessVLANProfileID(path);
      if (!parsed || parsed.name !== proposed.name || parsed.vlan_tag !== proposed.vlan_tag ||
          !profile || !('version' in profile) || parsed.version !== profile.version ||
          (target && (parsed.id !== target || parsed.revision === revision)))
        throw new Error('COMMAND_RESPONSE_IDENTITY_MISMATCH');
      this.forget(pending);
      return result;
    }
    if (isPortProfileDraftPath(path)) {
      if (!profile || !('review' in profile) || !matchesStagedPortProfile(result, profile.review))
        throw new Error('COMMAND_RESPONSE_IDENTITY_MISMATCH');
      this.forget(pending);
      return result;
    }
    const labelPort = userPortLabelID(path);
    if (labelPort) {
      const submitted = body as { label: string; expected_generation: string };
      const parsed = checkedUserPortLabel(result, labelPort, submitted.expected_generation);
      if (!parsed || parsed.label !== submitted.label) throw new Error('COMMAND_RESPONSE_IDENTITY_MISMATCH');
      this.forget(pending);
      return result;
    }
    const uuid = (value: unknown) =>
      typeof value === 'string' && /^[0-9a-f-]{14}4[0-9a-f-]{21}$/.test(value);
    const submittedInterface = (body as { interface_id?: unknown })
      .interface_id;
    const accepted = data?.resource_ref as
      | { kind?: unknown; id?: unknown }
      | null
      | undefined;
    const cancelled = jobCancellationID(path);
    if (
      !data ||
      (domain === 'management'
        ? data.request_id !== pending.request_id ||
          data.request_domain !== domain ||
          data.request_epoch !== pending.request_epoch ||
          !uuid(data.job_id) ||
          (cancelled && (!isManagementID(data.job_id) || data.job_id === cancelled)) ||
          ((roleCommandPath(path) || isUserCommand(path) || isTLSCommand(path)) && !isManagementID(data.job_id)) ||
          (isTLSCommand(path) && !isManagementID(data.correlation_id)) ||
          !this.resourceMatches(path, data.resource_ref, data.job_id) ||
          ((path === linkLACPPath || path === interfaceCounterPath) &&
            (accepted?.kind !== submitted?.kind ||
              accepted?.id !== submitted?.id)) ||
          (path === supportBundlePath && accepted?.id !== data.job_id) ||
          (path === capturePath && accepted?.id !== submittedInterface)
        : !uuid(data.id) ||
          (!!expectedCandidateID && data.id !== expectedCandidateID) ||
          !uuid(data.revision) ||
          !Array.isArray(data.intents))
    ) {
      throw new Error('COMMAND_RESPONSE_IDENTITY_MISMATCH');
    }
    this.forget(pending);
    return result;
  }
  async recover(stillCurrent: () => boolean = () => true): Promise<RequestReceipt> {
    return this.withRequestLock(() => this.recoverOriginal(stillCurrent));
  }
  recoverTLSCandidate(reviewed: Pending, stillCurrent: () => boolean): Promise<RequestReceipt> {
    return this.withRequestLock(() => {
      const pending = this.pending();
      if (!stillCurrent() || !tlsEnrollmentAuthority(this.session) || !pending || !isTLSCommand(pending.path) ||
          pending.path !== reviewed.path || pending.principal_id !== reviewed.principal_id ||
          pending.request_id !== reviewed.request_id || pending.request_domain !== reviewed.request_domain ||
          pending.request_epoch !== reviewed.request_epoch) throw new Error('TLS_REVIEW_CHANGED');
      return this.recoverOriginal();
    });
  }
  recoverManagedUser(reviewed: Pending, stillCurrent: () => boolean): Promise<RequestReceipt> {
    return this.withRequestLock(() => {
      const pending = this.pending();
      if (!stillCurrent() || !canOperateUsers(this.session) || !pending || !isUserCommand(pending.path) ||
          pending.path !== reviewed.path || pending.principal_id !== reviewed.principal_id ||
          pending.request_id !== reviewed.request_id || pending.request_domain !== reviewed.request_domain ||
          pending.request_epoch !== reviewed.request_epoch) throw new Error('USER_REVIEW_CHANGED');
      return this.recoverOriginal();
    });
  }
  recoverManagedRole(reviewed: Pending, stillCurrent: () => boolean): Promise<RequestReceipt> {
    return this.withRequestLock(() => {
      const pending = this.pending();
      if (!stillCurrent() || !canOperateRoles(this.session) || !pending || !roleCommandPath(pending.path) ||
          pending.path !== reviewed.path || pending.principal_id !== reviewed.principal_id ||
          pending.request_id !== reviewed.request_id || pending.request_domain !== reviewed.request_domain ||
          pending.request_epoch !== reviewed.request_epoch) throw new Error('ROLE_REVIEW_CHANGED');
      return this.recoverOriginal();
    });
  }
  private async recoverOriginal(stillCurrent: () => boolean = () => true): Promise<RequestReceipt> {
    const pending = this.pending();
    if (!pending) throw new Error('NO_PENDING_REQUEST');
    const bindingAction = profileBindingPortID(pending.path) ? pending.profile_binding_action : undefined;
    const override = profileOverridePortID(pending.path) !== null;
    const authority = bindingAction || override ? profileBindingAuthority(this.session) : '';
    const current = () => stillCurrent() && !!authority && profileBindingAuthority(this.session) === authority &&
      (override ? has(this.session, 'requests.read') : canChangeProfileBinding(this.session));
    if ((bindingAction || override) && !current()) throw new Error('PROFILE_BINDING_AUTHORITY_CHANGED');
    const receipt = await this.read<RequestReceipt>(
      receiptURL(pending).replace('/api/v1', ''),
    );
    if (!receiptMatches(receipt, pending))
      throw new Error('RECEIPT_IDENTITY_MISMATCH');
    if (bindingAction) {
      if (!current()) throw new Error('PROFILE_BINDING_AUTHORITY_CHANGED');
      if (!completedProfileBindingReceipt(receipt, bindingAction)) throw new Error('RECEIPT_RESOURCE_MISMATCH');
      this.forget(pending);
      return receipt;
    }
    if (override) {
      if (!current()) throw new Error('PROFILE_BINDING_AUTHORITY_CHANGED');
      if (!completedProfileOverrideReceipt(receipt)) throw new Error('RECEIPT_RESOURCE_MISMATCH');
      this.forget(pending);
      return receipt;
    }
    if (userPortLabelID(pending.path) && receipt.command_effect === 'historical-resource') {
      if (receipt.state !== 'completed' || receipt.resource_ref !== null || receipt.job_ref !== null ||
          !isManagementID(receipt.correlation_id)) throw new Error('RECEIPT_RESOURCE_MISMATCH');
      this.forget(pending);
      return receipt;
    }
    if (isAccessVLANProfileCommand(pending.path) && ['accepted', 'completed'].includes(receipt.state)) {
      if (receipt.state !== 'completed' || receipt.command_effect !== 'linked-resource' || receipt.job_ref !== null ||
          !this.resourceMatches(pending.path, receipt.resource_ref) || !isManagementID(receipt.correlation_id))
        throw new Error('RECEIPT_RESOURCE_MISMATCH');
      this.forget(pending);
      return receipt;
    }
    if (isPortProfileDraftPath(pending.path) && ['accepted', 'completed'].includes(receipt.state)) {
      if (receipt.state !== 'completed' || receipt.command_effect !== 'linked-resource' || receipt.job_ref !== null ||
          !isManagementID(pending.expected_candidate_id) || !this.referenceMatches('candidate', receipt.resource_ref) ||
          receipt.resource_ref?.id !== pending.expected_candidate_id || !isManagementID(receipt.correlation_id))
        throw new Error('RECEIPT_RESOURCE_MISMATCH');
      this.forget(pending);
      return receipt;
    }
    if (pending.path === tokenIssuePath) {
      if (!tokenIssueReceiptID(receipt, pending)) throw new Error('RECEIPT_RESOURCE_MISMATCH');
      this.forget(pending);
      return receipt;
    }
    if (isTLSCommand(pending.path) && tlsLifecycleTarget(pending.path)?.action !== 'activate' &&
        receipt.state !== 'completed') return receipt;
    // Unknown future receipt states cannot unlock another configuration command.
    if (['accepted', 'completed'].includes(receipt.state)) {
      const cancelled = jobCancellationID(pending.path);
      if (
        !this.resourceMatches(
          pending.path,
          receipt.resource_ref,
          receipt.job_ref?.id,
        ) ||
        ((roleCommandPath(pending.path) || isUserCommand(pending.path) || isTLSCommand(pending.path)) && (
          receipt.job_ref?.kind !== 'job' || !isManagementID(receipt.job_ref.id)
        )) ||
        (isTLSCommand(pending.path) && !isManagementID(receipt.correlation_id)) ||
        (isOVSLifecyclePreflightPath(pending.path) && receipt.job_ref?.kind !== 'job') ||
        (cancelled && (receipt.job_ref?.kind !== 'job' || !isManagementID(receipt.job_ref.id) ||
          receipt.job_ref.id === cancelled)) ||
        ((pending.path === linkLACPPath ||
          pending.path === interfaceCounterPath ||
          pending.path === capturePath ||
          pending.path === debugPath ||
          pending.path === restartPath ||
          tokenRevocationID(pending.path)) &&
          !this.referenceMatches('job', receipt.job_ref)) ||
        (pending.path === checkpointRestorePath && receipt.resource_ref?.id !== pending.expected_candidate_id) ||
        (pending.path === interfaceCounterPath &&
          interfaceCounterPortID(receipt.resource_ref) !==
            pending.target_port_id) ||
        (pending.path === supportBundlePath &&
          (!this.referenceMatches('job', receipt.job_ref) ||
            receipt.resource_ref?.id !== receipt.job_ref?.id))
      )
        throw new Error('RECEIPT_RESOURCE_MISMATCH');
      this.forget(pending);
    }
    return receipt;
  }
  private resourceMatches(
    path: string,
    value: unknown,
    jobID?: unknown,
  ): boolean {
    if (path === debugPath)
      return (
        this.referenceMatches('health', value) &&
        (value as { id: string }).id === managementHealthID
      );
    if (path === restartPath)
      return (
        this.referenceMatches('job', value) &&
        (value as { id: string }).id === jobID
      );
    if (isOVSLifecyclePreflightPath(path))
      return this.referenceMatches('job', value) &&
        (value as { id: string }).id === jobID && jobID !== originalOVSLifecycleJobID(path);
    if (path === interfaceCounterPath) return !!interfaceCounterPortID(value);
    if (path === linkLACPPath)
      return (
        this.referenceMatches('bridge', value) ||
        this.referenceMatches('port', value)
      );
    if (path === supportBundlePath)
      return this.referenceMatches('artifact', value);
    if (path === capturePath) return this.referenceMatches('interface', value);
    if (isAccessVLANProfileCommand(path)) {
      const expected = accessVLANProfileID(path);
      return this.referenceMatches(accessVLANProfileKind, value) &&
        (!expected || (value as { id: string }).id === expected);
    }
    const labelPort = userPortLabelID(path);
    if (labelPort) return this.referenceMatches('port', value) && (value as { id: string }).id === labelPort;
    const token = tokenRevocationID(path);
    if (token) return this.referenceMatches('token', value) && (value as { id: string }).id === token;
    if (isTLSCommand(path)) {
      if (!this.referenceMatches('certificate', value)) return false;
      const { id } = value as { id: string };
      const expected = tlsLifecycleTarget(path)?.id;
      return expected ? id === expected : isManagementID(id);
    }
    if (path === userCreatePath) return this.referenceMatches('user', value);
    const user = userChangeID(path) ?? userPasswordID(path);
    if (user) return this.referenceMatches('user', value) && (value as { id: string }).id === user;
    if (roleCommandPath(path)) return !!roleResultID(path, value);
    const cancelled = jobCancellationID(path);
    if (cancelled)
      return (
        this.referenceMatches('job', value) &&
        (value as { id: string }).id === cancelled
      );
    const kind =
      path === '/candidate' || path === vlanImportPath || path === checkpointRestorePath
        ? 'candidate'
        : path === '/validations'
          ? 'validation'
          : path.startsWith('/transactions')
            ? 'transaction'
            : '';
    return !!kind && this.referenceMatches(kind, value);
  }
  private referenceMatches(kind: string, value: unknown): boolean {
    if (!value || typeof value !== 'object') return false;
    const ref = value as Record<string, unknown>;
    return (
      ref.kind === kind &&
      typeof ref.id === 'string' &&
      /^[0-9a-f-]{14}4[0-9a-f-]{21}$/.test(ref.id)
    );
  }
}
