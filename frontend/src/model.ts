import { writable } from 'svelte/store';
import type {
  Accepted,
  AccessVLANProfile,
  AccessVLANProfileBinding,
  AccessVLANProfileBindingStatus,
  AccessVLANProfileOverride,
  AccessVLANProfileList,
  Candidate,
  ContractInfo,
  CaptureArtifact,
  CaptureTargets,
  InterfaceCounterDiagnosticCommand,
  InterfaceCounterDiagnosticResult,
  Login,
  LinkLACPDiagnosticCommand,
  LinkLACPDiagnosticResult,
  LocalAAAStatus,
  ManagementDebugCommand,
  ManagementServiceRestartCommand,
  Interface,
  InterfacePage,
  Port,
  PortsPage,
  Resource,
  ResourceRef,
  OpenFlowReadPage,
  OVSLifecycleEvidence,
  RuntimeAccelerationEvidence,
  Runtime,
  Session,
  SupportBundleMetadata,
  Transaction,
  UserPortLabel,
  Validation,
  VLANConfigurationImportCommand,
  VlanInput,
  Workspace,
} from '../../clients/typescript/public-v1.generated';
import { ResponseFence } from '../../clients/typescript/recovery.ts';
import {
  canStageVlans, canUseVlanTransfer, currentVlanTransferInventory, vlanImportPath,
  vlanTransferQuery, vlanTransferRoute, vlanTransferURL,
} from './vlan-transfer.ts';
import { accelerationKind, validAccelerationEvidence } from './acceleration.ts';
import { canReadProfileApplications, confirmedProfileFilterFor, profileApplicationScope, type ConfirmedProfileFilter, type ConfirmedProfileSelection } from './profile-application-evidence.ts';
import {
  canChangeProfileBinding, checkedProfileBinding, profileAttachmentReview, profileBindingAuthority,
  profileBindingPath, profileBindingPort, sameProfilePort, type ProfileBindingReview,
} from './profile-binding.ts';
import { checkedProfileOverride, checkedProfileOverrideEvent, profileOverridePath, type ProfileOverrideReview } from './profile-override.ts';
import { canRecordOVSLifecycle, canSampleLifecyclePreflight, lifecycleElevationActive, ovsLifecycleEvidencePath, ovsLifecyclePreflightPath, ovsLifecycleRecheckPath, ovsLifecycleRoute } from './ovs-lifecycle.ts';
import { isOpenFlowRoute, openFlowBridgePage, openFlowLocation, openFlowSnapshotPath, validOpenFlowPage } from './openflow.ts';
import { openFlowControllerCursor, openFlowControllerPath, openFlowControllersRoute } from './openflow-controllers.ts';
import { API, APIError } from './api.ts';
import type { Pending } from './api';
import { has } from './policy.ts';
import {
  canReadPortFavorites, currentFavoritePortPage, isPortFavorite, verifiedFavoritePort,
  type PortFavorite, type PortFavoriteVerification,
} from './port-favorites.ts';
import { canReadUserPortLabel, checkedUserPortLabel, userPortLabelPath, validUserPortLabel } from './port-label.ts';
import { interfaceListPath, readInterfaceQuery } from './interface-query.ts';
import { backupRestoreRoute, canReadBackupRestore } from './backup-restore.ts';
import type { InterfaceScope } from './interface-query';
import { telemetryMessage } from './telemetry.ts';
import { jobListLocation, jobListPath, jobsRoute } from './jobs-page.ts';
import { capabilitiesRoute, isManagementHealthRoute } from './management-observation.ts';
import { checkedManagementNetwork, managementNetworkRoute, type ManagementNetworkView } from './management-network.ts';
import {
  aaaCapability,
  aaaRoute,
  aboutRoute,
  checkedContract,
  checkedLocalAAA,
  checkedRuntime,
  checkedRuntimeBuild,
  checkedSecurityPage,
  securityCapability,
  securityEndpoint,
  securityKind,
  type SecurityPage,
} from './administration.ts';
import {
  canOpenTopology,
  checkedSearch,
  checkedTopology,
  localTopologyRoute,
  searchEndpoint,
  searchRoute,
  topologyEndpoint,
  topologySelection,
  type LocalTopology,
  type SearchPage,
} from './navigation-query.ts';
import {
  bondEndpoint,
  bondsRoute,
  checkedSwitchingBonds,
  checkedSwitchingOverview,
  switchingRoute,
  type SwitchingBonds,
  type SwitchingOverview,
} from './switching-read.ts';
import { checkedVlanPortPage, vlanOverviewEndpoint, vlanOverviewRoute, type VlanPortPage } from './vlan-overview.ts';
import {
  canReviewVLANMembership, checkedMembershipRow, currentMembershipReview, maxVLANMembershipPorts,
  membershipList, vlanMembershipDesktop, type VLANMembershipAction, type VLANMembershipReview, type VLANMembershipRow,
} from './vlan-membership.ts';
import { checkpointEvidence, checkpointLocation, checkpointPath, checkpointRestorePath, isManagementID, type CheckpointEvidence } from './checkpoints.ts';
import {
  canRestoreCheckpoint, checkpointDestinationQuery, checkpointPortTarget,
  checkpointRestoreReview, checkpointTarget, type CheckpointTarget,
} from './checkpoint-restore.ts';
import {
  canObserveDiagnostics,
  canCancelInterfaceCounter,
  canSampleInterfaceCounters,
  diagnosticResultID,
  diagnosticResultRoute,
  diagnosticsRoute,
  diagnosticTargetQuery,
  diagnosticTargets,
  diagnosticTemplate,
  interfaceCounterJobPortID,
  interfaceCounterPath,
  interfaceCounterPortID,
  interfaceCounterResultRoute,
  interfaceCounterResultTarget,
  isLinkLACPJob,
  linkLACPPath,
  matchesInterfaceCounterResult,
  terminalDiagnosticJob,
} from './diagnostics.ts';
import {
  authorizedSupportScopes,
  legacySupportBundleRoute,
  supportBundleID,
  supportBundlePath,
  supportBundleResultRoute,
  supportBundleRoute,
  type SupportKind,
} from './support-bundles.ts';
import {
  canCancelCapture,
  captureElevationExpiry,
  captureInputsValid,
  capturePath,
  capturePermission,
  captureResultID,
  captureResultRoute,
  captureRoute,
  isCaptureJob,
  type CaptureProfile,
} from './packet-capture.ts';

import {
  accessVLANProfilePath, canReadAccessVLANProfiles, checkedAccessVLANProfiles,
  validAccessVLANProfile, type AccessVLANProfileDraft,
} from './access-vlan-profile.ts';
import { workspaceDriftRoute } from './workspace-drift.ts';
import {
  canDraftPortProfile, checkedProfilePortDraftReview, isReviewedEmptyCandidate, portProfileDraftPath,
  portProfileTarget, sameProfilePortTarget, sameProfileRevision, type ProfilePortDraftReview,
} from './profile-port-draft.ts';

export type Load<T> = {
  status: 'loading' | 'ready' | 'unavailable' | 'denied';
  value: T | null;
  error: string;
  received: number;
};
export const empty = <T>(): Load<T> => ({
  status: 'loading',
  value: null,
  error: '',
  received: 0,
});
function checkedRead<T>(load: Load<T>, check: (value: unknown) => T | null): Load<T> {
  if (load.status !== 'ready') return load;
  const value = check(load.value);
  return value
    ? { ...load, value }
    : { ...load, status: 'unavailable', value: null, error: 'RESPONSE_SHAPE_INVALID' };
}
function checkedCounterResult(
  load: Load<InterfaceCounterDiagnosticResult>,
  target: string,
): Load<InterfaceCounterDiagnosticResult> {
  if (load.status !== 'ready' || matchesInterfaceCounterResult(load.value, target))
    return load;
  return {
    ...load,
    status: 'unavailable',
    value: null,
    error: 'DIAGNOSTIC_RESULT_IDENTITY_MISMATCH',
  };
}
type RecordValue = Record<string, unknown>;
export type Model = {
  session: Session | null;
  booting: boolean;
  sessionReady: boolean;
  busy: boolean;
  message: string;
  pending: Pending | null;
  path: string;
  query: string;
  ports: Load<PortsPage>;
  portLabelFilter: string;
  confirmedProfileFilter: ConfirmedProfileFilter | null;
  profileFilterReview: boolean;
  port: Load<Port>;
  portLabel: Load<UserPortLabel>;
  accessVLANProfiles: Load<AccessVLANProfileList>;
  interfaces: Load<InterfacePage>;
  interface: Load<Interface>;
  interfaceFilter: string;
  interfaceLimit: number;
  interfaceBridgeID: string;
  interfaceNativeType: string | null;
  interfaceLinkState: string;
  workspace: Load<Workspace>;
  validation: Load<Validation>;
  transaction: Load<Transaction>;
  checkpoint: Load<CheckpointEvidence>;
  checkpointRestorePorts: Load<PortsPage>;
  checkpointRestoreTarget: Load<CheckpointTarget>;
  resource: Load<RecordValue>;
  linkLACPResult: Load<LinkLACPDiagnosticResult>;
  interfaceCounterResult: Load<InterfaceCounterDiagnosticResult>;
  supportBundle: Load<SupportBundleMetadata>;
  captureTargets: Load<CaptureTargets>;
  captureArtifact: Load<CaptureArtifact>;
  acceleration: Load<RuntimeAccelerationEvidence>;
  ovsLifecycle: Load<OVSLifecycleEvidence>;
  openFlowSnapshot: Load<OpenFlowReadPage>;
  vlanTransferPorts: Load<PortsPage>;
  security: Load<SecurityPage>;
  aaa: Load<LocalAAAStatus>;
  managementNetwork: Load<ManagementNetworkView>;
  aboutContract: Load<ContractInfo>;
  aboutRuntime: Load<Runtime>;
  aboutBuild: Load<Resource>;
  search: Load<SearchPage>;
  localTopology: Load<LocalTopology>;
  switchingOverview: Load<SwitchingOverview>;
  switchingBonds: Load<SwitchingBonds>;
  switchingVlans: Load<VlanPortPage>;
};
function profileDetailPortID(path: string): string | null {
  const parts = path.split('/');
  return parts.length === 3 && parts[1] === 'ports' && isManagementID(parts[2]) ? parts[2] : null;
}

export function currentAccessVLANProfiles(model: Model): AccessVLANProfileList | null {
  return (model.path === workspaceDriftRoute || profileDetailPortID(model.path)) &&
    model.sessionReady && canReadAccessVLANProfiles(model.session) &&
    model.accessVLANProfiles.status === 'ready' ? model.accessVLANProfiles.value : null;
}

export function currentPortProfileDraft(model: Model, profile: AccessVLANProfile | undefined) {
  const portID = profileDetailPortID(model.path);
  if (!portID || !model.sessionReady || !canDraftPortProfile(model.session) ||
    model.port.status !== 'ready' || model.workspace.status !== 'ready') return null;
  const target = portProfileTarget(model.port.value, portID);
  const liveProfile = currentAccessVLANProfiles(model)?.items.find((item) => item.id === profile?.id);
  const candidate = model.workspace.value?.candidate;
  if (!target || !profile || !liveProfile || !sameProfileRevision(profile, liveProfile) ||
    !isReviewedEmptyCandidate(candidate)) return null;
  return { target, profile: liveProfile, candidate_id: candidate.id, candidate_revision: candidate.revision };
}

function matchesPortProfileDraft(expected: ProfilePortDraftReview, current: ProfilePortDraftReview | null) {
  return !!current && expected.candidate_id === current.candidate_id && expected.candidate_revision === current.candidate_revision &&
    expected.binding_revision === current.binding_revision &&
    sameProfileRevision(expected.profile, current.profile) && sameProfilePortTarget(expected.target, current.target);
}

function profileDesktop(desktop: boolean) {
  return desktop && (typeof window === 'undefined' ||
    (window.isSecureContext && window.location.protocol === 'https:' && window.innerWidth >= 1100));
}

export function currentUserPortLabel(model: Model): UserPortLabel | null {
  const port = model.port.value;
  if (!model.sessionReady || !canReadUserPortLabel(model.session) ||
      model.port.status !== 'ready' || model.portLabel.status !== 'ready' || !port ||
      model.path !== `/ports/${port.management_id}` ||
      !verifiedFavoritePort(port, { id: port.management_id, generation: port.instance_generation }))
    return null;
  return checkedUserPortLabel(model.portLabel.value, port.management_id, port.instance_generation);
}

function route(value: string) {
  const [path, ...queryParts] = value.split('?');
  const query = queryParts.join('?');
  return { path: existingPage(path), query: query ? `?${query}` : '' };
}
function existingPage(path: string) {
  if (path === '/overview') return '/';
  if (/^\/switching\/(bridges|ports|interfaces)(\/|$)/u.test(path))
    return path.slice('/switching'.length);
  if (path === '/changes/workspace') return '/changes/candidate';
  if (path === '/changes/workspace/diff') return '/changes/validations';
  if (/^\/changes\/apply\/[0-9a-f-]{36}$/u.test(path))
    return '/changes/transactions/' + path.slice('/changes/apply/'.length);
  if (path === '/admin/configuration') return vlanTransferRoute;
  if (path === legacySupportBundleRoute) return supportBundleRoute;
  return path;
}
function initial(path: string): Model {
  return {
    session: null,
    booting: true,
    sessionReady: false,
    busy: false,
    message: '',
    pending: null,
    ...route(path),
    ports: empty(),
    portLabelFilter: '',
    confirmedProfileFilter: null,
    profileFilterReview: false,
    port: empty(),
    portLabel: empty(),
    accessVLANProfiles: empty(),
    interfaces: empty(),
    interface: empty(),
    ...readInterfaceQuery(route(path).query),
    workspace: empty(),
    validation: empty(),
    transaction: empty(),
    checkpoint: empty(),
    checkpointRestorePorts: empty(),
    checkpointRestoreTarget: empty(),
    resource: empty(),
    linkLACPResult: empty(),
    interfaceCounterResult: empty(),
    supportBundle: empty(),
    captureTargets: empty(),
    captureArtifact: empty(),
    acceleration: empty(),
    ovsLifecycle: empty(),
    openFlowSnapshot: empty(),
    vlanTransferPorts: empty(),
    security: empty(),
    aaa: empty(),
    managementNetwork: empty(),
    aboutContract: empty(),
    aboutRuntime: empty(),
    aboutBuild: empty(),
    search: empty(),
    localTopology: empty(),
    switchingOverview: empty(),
    switchingBonds: empty(),
    switchingVlans: empty(),
  };
}
export function refPath(ref: ResourceRef | null): string | null {
  if (!ref || !/^[0-9a-f-]{36}$/.test(ref.id)) return null;
  const base: Record<string, string> = {
    candidate: '/changes/candidates',
    validation: '/changes/validations',
    transaction: '/changes/transactions',
    job: '/operations/jobs',
    event: '/operations/events',
    audit: '/operations/audit',
    port: '/ports',
    bridge: '/bridges',
    interface: '/interfaces',
    mirror: '/switching/mirrors',
    qos: '/switching/qos',
    statistic: '/visibility/statistics',
    neighbor: '/visibility/neighbors',
    lldp_neighbor: '/visibility/lldp',
    fdb_entry: '/visibility/fdb',
    endpoint: '/visibility/endpoints',
    capability: capabilitiesRoute,
  };
  return base[ref.kind] ? `${base[ref.kind]}/${ref.id}` : null;
}
export function errorText(error: unknown): string {
  if (
    error instanceof APIError &&
    error.problem.command_effect === 'not-started' &&
    error.problem.code === 'TRANSACTION_VERSION_CHANGED'
  )
    return 'The transaction changed before this decision was accepted. Review the refreshed evidence and choose again.';
  if (error instanceof APIError) {
    const code = error.problem.code;
    if (code && /^(?:INVALID_)?TELEMETRY_/.test(code))
      return telemetryMessage(code, error.message);
  }
  return error instanceof Error ? error.message : 'UNKNOWN_ERROR';
}
export class Controller {
  state: Model;
  readonly store;
  private fence = new ResponseFence();
  private routeGeneration = 0;
  private context = 0;
  private reading = false;
  private queued = false;
  readonly api: API;
  constructor(api: API, path = '/ports') {
    this.api = api;
    this.state = initial(path);
    this.store = writable(this.state);
  }
  private update(value: Partial<Model>) {
    this.state = { ...this.state, ...value };
    this.store.set(this.state);
  }
  private reset(session: Session | null) {
    this.context++;
    this.fence.reset();
    this.portCursor = '';
    this.api.session = session;
    this.state = {
      ...initial(this.state.path + this.state.query),
      session,
      booting: false,
      sessionReady: !!session,
    };
    this.update({ pending: this.api.pending() });
  }
  async login(value: Login) {
    if (this.state.busy) return;
    this.update({ busy: true, message: '' });
    try {
      const session = await this.api.send<Session>('/sessions', 'POST', value);
      this.reset(session);
      await this.refresh();
    } catch (e) {
      this.update({ message: errorText(e), busy: false, booting: false });
    }
  }
  async logout() {
    const apiSession = this.api.session;
    this.context++;
    this.fence.reset();
    this.update({ busy: true, sessionReady: false });
    try {
      await this.api.send('/session', 'DELETE');
      this.reset(null);
    } catch (e) {
      this.api.session = apiSession;
      this.update({
        message: `Sign-out was not acknowledged: ${errorText(e)}`,
        busy: false,
      });
    }
  }
  async elevate(password: string) {
    if (this.state.busy) return;
    const context = this.context;
    this.update({ busy: true, message: '' });
    try {
      const session = await this.api.send<Session>(
        '/session/reauthentication',
        'POST',
        { password },
      );
      if (context === this.context) {
        this.api.session = session;
        this.update({
          session,
          message:
            'Identity verified. Authorization is checked again for each command.',
        });
      }
    } catch (e) {
      if (context === this.context) this.update({ message: errorText(e) });
    } finally {
      if (context === this.context) {
        this.update({ busy: false });
        await this.refresh();
      }
    }
  }
  go(path: string) {
    this.routeGeneration++;
    this.fence.reset();
    const target = route(path);
    this.update({
      ...target,
      ...(target.path !== '/ports' ? { profileFilterReview: false } : {}),
      ...(target.path === '/interfaces'
        ? readInterfaceQuery(target.query)
        : {}),
      port: empty(),
      portLabel: empty(),
      accessVLANProfiles: empty(),
      interfaces: empty(),
      interface: empty(),
      validation: empty(),
      transaction: empty(),
      checkpoint: empty(),
      checkpointRestorePorts: empty(),
      checkpointRestoreTarget: empty(),
      resource: empty(),
      linkLACPResult: empty(),
      interfaceCounterResult: empty(),
      supportBundle: empty(),
      captureTargets: empty(),
      captureArtifact: empty(),
      acceleration: empty(),
      ovsLifecycle: empty(),
      openFlowSnapshot: empty(),
      vlanTransferPorts: empty(),
      security: empty(),
      aaa: empty(),
      managementNetwork: empty(),
      aboutContract: empty(),
      aboutRuntime: empty(),
      aboutBuild: empty(),
      search: empty(),
      localTopology: empty(),
      switchingOverview: empty(),
      switchingBonds: empty(),
      switchingVlans: empty(),
      message: '',
    });
    void this.refresh();
  }
  notify(message: string) {
    this.update({ message });
  }
  async refresh() {
    if (this.reading) {
      this.queued = true;
      return;
    }
    this.reading = true;
    const context = this.context;
    const ticket = this.fence.begin(this.state.path + this.state.query);
    const valid = () => context === this.context && this.fence.accepts(ticket);
    const path = this.state.path;
    const query = this.state.query;
    const selectedBridge = readInterfaceQuery(query).interfaceBridgeID;
    try {
      const session = await this.api.read<Session>('/session');
      if (!valid()) return;
      const old = this.state.session;
      if (
        old &&
        (old.principal_id !== session.principal_id ||
          JSON.stringify(old.effective_capabilities) !==
            JSON.stringify(session.effective_capabilities))
      ) {
        this.reset(session);
        this.queued = true;
        return;
      }
      this.api.session = session;
      this.update({
        session,
        sessionReady: true,
        booting: false,
        pending: this.api.pending(),
      });
      const read = async <T>(
        url: string,
        capability?: string,
      ): Promise<Load<T>> => {
        if (capability && !has(session, capability))
          return {
            status: 'denied',
            value: null,
            error: 'CAPABILITY_DENIED',
            received: 0,
          };
        try {
          return {
            status: 'ready',
            value: await this.api.read<T>(url),
            error: '',
            received: performance.now(),
          };
        } catch (e) {
          // Any auth failure invalidates the whole read batch, including delayed
          // successes from requests that started before revocation.
          if (e instanceof APIError && (e.status === 401 || e.status === 403))
            throw e;
          return {
            status: 'unavailable',
            value: null,
            error: errorText(e),
            received: performance.now(),
          };
        }
      };
      const workspace = await read<Workspace>('/workspace', 'workspace.read');
      const candidate = workspace.value?.candidate;
      let transactionID = workspace.value?.latest_transaction?.id;
      const parts = path.split('/').filter(Boolean);
      const validationView = parts[0] === 'changes' && parts[1] === 'validations';
      const workspaceDiff = validationView && !parts[2];
      const validationID = validationView && parts[2] ? parts[2] : workspace.value?.latest_validation?.id;
      if (parts[1] === 'transactions') transactionID = parts[2];
      const tasks: Promise<void>[] = [];
      const changes: Partial<Model> = { workspace };
      if (path === workspaceDriftRoute || path === '/ports' && this.state.profileFilterReview ||
          (profileDetailPortID(path) && canDraftPortProfile(session))) {
        if (canReadAccessVLANProfiles(session)) {
          tasks.push(read<AccessVLANProfileList>(accessVLANProfilePath).then((load) => {
            changes.accessVLANProfiles = checkedRead(load, checkedAccessVLANProfiles);
          }));
        } else {
          changes.accessVLANProfiles = { status: 'denied', value: null, error: 'CAPABILITY_DENIED', received: 0 };
        }
      }
      if (path === switchingRoute) {
        tasks.push(read<SwitchingOverview>('/inventory', 'inventory.read').then((load) => {
          changes.switchingOverview = checkedRead(load, checkedSwitchingOverview);
        }));
      }
      if (path === bondsRoute) {
        const required = has(session, 'state.read') ? 'inventory.read' : 'state.read';
        tasks.push(read<SwitchingBonds>(bondEndpoint(query), required).then((load) => {
          changes.switchingBonds = checkedRead(load, checkedSwitchingBonds);
        }));
      }
      if (path === vlanOverviewRoute) {
        const endpoint = vlanOverviewEndpoint(query);
        if (endpoint) {
          const required = has(session, 'state.read') ? 'inventory.read' : 'state.read';
          tasks.push(read<VlanPortPage>(endpoint, required).then((load) => {
            changes.switchingVlans = checkedRead(load, (value) => checkedVlanPortPage(value, has(session, 'configuration.read')));
          }));
        }
      }
      const access = securityKind(path, query);
      if (access) {
        tasks.push(
          read<SecurityPage>(securityEndpoint(access, query), securityCapability(access)).then((load) => {
            changes.security = checkedRead(load, (value) => checkedSecurityPage(access, value));
          }),
        );
      }
      if (path === aaaRoute) {
        tasks.push(read<LocalAAAStatus>('/aaa', aaaCapability).then((load) => {
          changes.aaa = checkedRead(load, checkedLocalAAA);
        }));
      }
      if (path === managementNetworkRoute && !query) {
        const required = has(session, 'state.read') ? 'inventory.read' : 'state.read';
        const started = performance.now();
        tasks.push(read<ManagementNetworkView>('/management-network', required).then((load) => {
          changes.managementNetwork = checkedRead({ ...load, received: started }, checkedManagementNetwork);
        }));
      }
      if (path === aboutRoute) {
        tasks.push(
          read<ContractInfo>('/contract').then((load) => { changes.aboutContract = checkedRead(load, checkedContract); }),
          read<Runtime>('/runtime').then((load) => { changes.aboutRuntime = checkedRead(load, checkedRuntime); }),
          read<Resource>('/about', 'state.read').then((load) => { changes.aboutBuild = checkedRead(load, checkedRuntimeBuild); }),
        );
      }
      if (path === searchRoute) {
        const endpoint = searchEndpoint(query);
        if (endpoint) {
          tasks.push(read<SearchPage>(endpoint, 'state.read').then((load) => {
            changes.search = checkedRead(load, checkedSearch);
          }));
        }
      }
      if (path === localTopologyRoute && canOpenTopology(session)) {
        const anchor = topologySelection(query);
        const endpoint = topologyEndpoint(query);
        if (anchor && endpoint) {
          tasks.push(read<LocalTopology>(endpoint).then((load) => {
            changes.localTopology = checkedRead(load, (value) => checkedTopology(value, anchor));
          }));
        }
      }
      if (path.startsWith('/ports')) {
        if (parts[1]) {
          tasks.push(
            read<Port>(`/ports/${parts[1]}`, 'inventory.read').then((port) => {
              changes.port = port;
            }),
          );
          const portID = parts[1];
          if (parts.length === 2 && /^[0-9a-f-]{36}$/.test(portID) && canReadUserPortLabel(session)) {
            tasks.push(read<UserPortLabel>(userPortLabelPath(portID), 'workspace.read').then((load) => {
              changes.portLabel = checkedRead(load, (value) => checkedUserPortLabel(value, portID));
            }));
          }
        } else {
          const portQuery = new URLSearchParams();
          if (this.portCursor) portQuery.set('cursor', this.portCursor);
          if (this.state.portLabelFilter) portQuery.set('user_label', this.state.portLabelFilter);
          const profile = confirmedProfileFilterFor(session, this.state.confirmedProfileFilter);
          if (profile) {
            portQuery.set('confirmed_profile_id', profile.id);
            portQuery.set('confirmed_profile_revision', profile.revision);
          }
          const encoded = portQuery.toString();
          tasks.push(read<PortsPage>(encoded ? '/ports?' + encoded : '/ports', 'inventory.read').then((ports) => {
              changes.ports = ports;
            }),
          );
        }
      }
      if (parts[0] === 'interfaces') {
        if (parts[1])
          tasks.push(
            read<Interface>(`/interfaces/${parts[1]}`, 'inventory.read').then(
              (value) => {
                changes.interface = value;
              },
            ),
          );
        else {
          const query = new URLSearchParams(this.state.query);
          if (!query.has('limit')) query.set('limit', '25');
          tasks.push(
            read<InterfacePage>(
              `/interfaces?${query}`,
              !has(session, 'inventory.read')
                ? 'inventory.read'
                : query.has('native_type')
                  ? 'configuration.read'
                  : 'inventory.read',
            ).then((value) => {
              changes.interfaces = value;
            }),
          );
        }
      }
      if (validationID && (validationView || has(session, 'configuration.validate')))
        tasks.push(
          read<Validation>(
            `/validations/${validationID}`,
            'configuration.validate',
          ).then((validation) => {
            changes.validation = validation;
          }),
        );
      else changes.validation = workspaceDiff ? { ...workspace, value: null } : empty();
      if (transactionID)
        tasks.push(
          read<Transaction>(
            `/transactions/${transactionID}`,
            'configuration.read',
          ).then((transaction) => {
            changes.transaction = transaction;
          }),
        );
      else changes.transaction = empty();
      let resourceURL = '';
      let capability = '';
      const checkpoint = checkpointLocation(path);
      if (checkpoint) {
        const required = has(session, 'configuration.read') ? 'inventory.read' : 'configuration.read';
        const url = checkpoint.id ? `${checkpointPath}/${checkpoint.id}` : checkpointPath;
        tasks.push(read<unknown>(url, required).then(async (load) => {
          const evidence = load.status === 'ready' ? checkpointEvidence(load.value, checkpoint.id) : null;
          changes.checkpoint = evidence === undefined
            ? { ...load, status: 'unavailable', value: null, error: 'CHECKPOINT_EVIDENCE_UNAVAILABLE' }
            : { ...load, value: evidence };
          changes.checkpointRestorePorts = empty();
          changes.checkpointRestoreTarget = empty();
          if (!checkpoint.id || !evidence || !canRestoreCheckpoint(session) || !valid()) return;
          const { filter, cursor, target, invalidTarget } = checkpointDestinationQuery(query);
          if (invalidTarget) return;
          if (!target) {
            changes.checkpointRestorePorts = await read<PortsPage>(vlanTransferURL(filter, cursor, true), 'inventory.read');
            return;
          }
          const port = await read<Port>(`/ports/${target}`, 'inventory.read');
          const binding = port.status === 'ready' ? checkpointPortTarget(port.value, evidence.generation, session) : null;
          let destination: CheckpointTarget | null = null;
          if (port.value && binding?.id === target && valid()) {
            const member = await read<Interface>(`/interfaces/${binding.member}`, 'inventory.read');
            if (member.status === 'ready' && member.value)
              destination = checkpointTarget(port.value, member.value, evidence.generation, session);
          }
          changes.checkpointRestoreTarget = destination
            ? { status: 'ready', value: destination, error: '', received: performance.now() }
            : { status: 'unavailable', value: null, error: 'CHECKPOINT_DESTINATION_UNAVAILABLE', received: performance.now() };
        }));
      } else if (path === vlanTransferRoute) {
        if (canUseVlanTransfer(session)) {
          const { filter, cursor } = vlanTransferQuery(query);
          tasks.push(read<PortsPage>(vlanTransferURL(filter, cursor, true), 'inventory.read').then((ports) => {
            changes.vlanTransferPorts = ports;
          }));
        }
      } else if (path === openFlowControllersRoute) {
        const cursor = openFlowControllerCursor(query);
        capability = has(session, 'state.read') ? 'inventory.read' : 'state.read';
        if (cursor !== null) resourceURL = openFlowControllerPath(cursor);
      } else if (isOpenFlowRoute(path)) {
        const location = openFlowLocation(query);
        capability = has(session, 'state.read') ? 'inventory.read' : 'state.read';
        if (location.kind === 'inventory') {
          resourceURL = openFlowBridgePage(location.filter, location.cursor);
        } else if (location.kind === 'snapshot') {
          tasks.push(read<OpenFlowReadPage>(openFlowSnapshotPath(location.id, location.offset), capability).then((snapshot) => {
            changes.openFlowSnapshot = snapshot.status === 'ready' && !validOpenFlowPage(snapshot.value, location.id, location.offset)
              ? { status: 'unavailable', value: null, error: 'OPENFLOW_VIEW_MISMATCH', received: snapshot.received }
              : snapshot;
          }));
        }
      } else if (accelerationKind(path)) {
        const required = has(session, 'state.read') ? 'inventory.read' : 'state.read';
        tasks.push(read<RuntimeAccelerationEvidence>('/runtime/acceleration', required).then((acceleration) => {
          changes.acceleration = acceleration.status === 'ready' && !validAccelerationEvidence(acceleration.value)
            ? { status: 'unavailable', value: null, error: 'ACCELERATION_EVIDENCE_INVALID', received: acceleration.received }
            : acceleration;
        }));
      } else if (path === ovsLifecycleRoute) {
        const required = has(session, 'state.read') ? 'inventory.read' : 'state.read';
        tasks.push(read<OVSLifecycleEvidence>(ovsLifecycleEvidencePath, required).then((evidence) => {
          changes.ovsLifecycle = evidence;
        }));
      } else if (path === backupRestoreRoute) {
        if (canReadBackupRestore(session)) {
          resourceURL = '/inventory';
          capability = 'inventory.read';
        }
      } else if (isManagementHealthRoute(path)) {
        resourceURL = '/health';
        capability = 'state.read';
      } else if (path === captureRoute) {
        const id = captureResultID(query);
        if (id) {
          const required = capturePermission(session)
            ? 'artifacts.read'
            : 'diagnostics.disruptive';
          tasks.push(
            read<CaptureArtifact>(`${capturePath}/${id}`, required).then(
              (captureArtifact) => {
                changes.captureArtifact = captureArtifact;
              },
            ),
          );
        } else
          tasks.push(
            read<CaptureTargets>(
              `${capturePath}/targets`,
              'diagnostics.disruptive',
            ).then((captureTargets) => {
              changes.captureTargets = captureTargets;
            }),
          );
      } else if (path === supportBundleRoute) {
        const id = supportBundleID(query);
        if (id) {
          const required = has(session, 'support_bundle.create')
            ? 'artifacts.read'
            : 'support_bundle.create';
          tasks.push(
            read<SupportBundleMetadata>(
              `${supportBundlePath}/${id}`,
              required,
            ).then((supportBundle) => {
              changes.supportBundle = supportBundle;
            }),
          );
        }
      } else if (path === diagnosticsRoute) {
        const template = diagnosticTemplate(query, session);
        const authorization =
          template === 'interface-counters' ? 'diagnostics.active' : 'diagnostics.read';
        capability = has(session, authorization) ? 'inventory.read' : authorization;
        const jobID = diagnosticResultID(query);
        if (jobID && template === 'interface-counters') {
          const target = interfaceCounterResultTarget(query);
          if (target && canSampleInterfaceCounters(session))
            tasks.push(
              read<InterfaceCounterDiagnosticResult>(
                `${interfaceCounterPath}/${jobID}`,
                'diagnostics.active',
              ).then((result) => {
                changes.interfaceCounterResult = checkedCounterResult(result, target);
              }),
            );
          else
            changes.interfaceCounterResult = {
              status: 'unavailable',
              value: null,
              error: 'DIAGNOSTIC_RESULT_TARGET_UNKNOWN',
              received: 0,
            };
        } else if (jobID)
          tasks.push(
            read<LinkLACPDiagnosticResult>(
              `${linkLACPPath}/${jobID}`,
              capability,
            ).then((result) => {
              changes.linkLACPResult = result;
            }),
          );
        else resourceURL = diagnosticTargetQuery(query, template).inventory;
      } else if (
        path === capabilitiesRoute ||
        path.startsWith(capabilitiesRoute + '/')
      ) {
        resourceURL =
          path === capabilitiesRoute
            ? '/capabilities' + query
            : '/capabilities/' +
              encodeURIComponent(path.slice(capabilitiesRoute.length + 1));
        capability = has(session, 'state.read')
          ? 'capabilities.read'
          : 'state.read';
      } else if (path === jobsRoute) {
        const location = jobListLocation(query);
        if (location) resourceURL = jobListPath(location);
        capability = 'jobs.read';
      } else if (parts[0] === 'operations') {
        resourceURL =
          `/${parts.slice(1).join('/')}` + (parts.length === 2 ? query : '');
        capability =
          (
            {
              jobs: 'jobs.read',
              events: 'events.read',
              audit: 'audit.read',
            } as Record<string, string>
          )[parts[1]] ?? 'unavailable';
      } else if (
        path === '/switching/mirrors' ||
        path.startsWith('/switching/mirrors/')
      ) {
        resourceURL =
          path === '/switching/mirrors/new'
            ? '/inventory/topology?domain=mirror'
            : parts.length === 2
              ? '/mirrors' + query
              : `/mirrors/${encodeURIComponent(parts[2])}`;
        capability = 'configuration.read';
      } else if (
        path === '/switching/tunnels' ||
        path.startsWith('/switching/tunnels/')
      ) {
        resourceURL =
          path === '/switching/tunnels/new'
            ? '/inventory/topology?domain=tunnel'
            : parts.length === 2
              ? '/tunnels' + query
              : `/tunnels/${encodeURIComponent(parts[2])}`;
        capability = 'configuration.read';
      } else if (
        path === '/switching/qos' ||
        path.startsWith('/switching/qos/')
      ) {
        resourceURL =
          parts.length === 2
            ? '/qos' + query
            : `/qos/${encodeURIComponent(parts[2])}`;
        capability = 'configuration.read';
      } else if (
        path === '/visibility/statistics' ||
        path.startsWith('/visibility/statistics/')
      ) {
        const statisticQuery = new URLSearchParams(query);
        if (!statisticQuery.has('limit')) statisticQuery.set('limit', '25');
        resourceURL =
          parts.length === 2
            ? `/statistics?${statisticQuery}`
            : `/statistics/${encodeURIComponent(parts[2])}`;
        capability = has(session, 'inventory.read')
          ? 'state.read'
          : 'inventory.read';
      } else if (
        path === '/visibility/neighbors' ||
        path.startsWith('/visibility/neighbors/')
      ) {
        const neighborQuery = new URLSearchParams(query);
        if (!neighborQuery.has('limit')) neighborQuery.set('limit', '25');
        resourceURL =
          parts.length === 2
            ? `/neighbors?${neighborQuery}`
            : `/neighbors/${encodeURIComponent(parts[2])}`;
        capability = has(session, 'inventory.read')
          ? 'state.read'
          : 'inventory.read';
      } else if (
        path === '/visibility/lldp' ||
        path.startsWith('/visibility/lldp/')
      ) {
        const lldpQuery = new URLSearchParams(query);
        if (!lldpQuery.has('limit')) lldpQuery.set('limit', '25');
        resourceURL =
          parts.length === 2
            ? `/lldp?${lldpQuery}`
            : `/lldp/${encodeURIComponent(parts[2])}`;
        capability = has(session, 'inventory.read')
          ? 'state.read'
          : 'inventory.read';
      } else if (
        path === '/visibility/endpoints' ||
        path.startsWith('/visibility/endpoints/')
      ) {
        const endpointQuery = new URLSearchParams(query);
        if (parts.length === 2) {
          if (!endpointQuery.has('limit')) endpointQuery.set('limit', '25');
          resourceURL = '/endpoints?' + endpointQuery;
        } else {
          const ip = endpointQuery.get('ip');
          const detailQuery =
            ip === null ? '' : '?' + new URLSearchParams({ ip });
          resourceURL =
            '/endpoints/' + encodeURIComponent(parts[2]) + detailQuery;
        }
        capability = has(session, 'inventory.read')
          ? 'state.read'
          : 'inventory.read';
      } else if (
        path === '/visibility/fdb' ||
        path.startsWith('/visibility/fdb/')
      ) {
        const fdbQuery = new URLSearchParams(query);
        if (!fdbQuery.has('limit')) fdbQuery.set('limit', '25');
        resourceURL =
          parts.length === 2
            ? `/fdb?${fdbQuery}`
            : `/fdb/${encodeURIComponent(parts[2])}`;
        capability = has(session, 'inventory.read')
          ? 'state.read'
          : 'inventory.read';
      } else if (
        path === '/visibility/telemetry' ||
        path.startsWith('/visibility/telemetry/')
      ) {
        const telemetryQuery = new URLSearchParams(query);
        if (!telemetryQuery.has('limit')) telemetryQuery.set('limit', '25');
        resourceURL =
          parts.length === 2
            ? `/telemetry?${telemetryQuery}`
            : `/telemetry/${encodeURIComponent(parts[2])}`;
        capability = has(session, 'inventory.read')
          ? 'configuration.read'
          : 'inventory.read';
      } else if (path === '/switching/topology') {
        resourceURL = '/inventory/topology';
        capability = 'configuration.read';
      } else if (
        path === '/switching/spanning-tree' ||
        path.startsWith('/switching/spanning-tree/')
      ) {
        resourceURL =
          parts.length === 2
            ? '/inventory/spanning-tree' + query
            : `/bridges/${encodeURIComponent(parts[2])}/spanning-tree`;
        capability = 'inventory.read';
      } else if (
        path === '/switching/multicast' ||
        path.startsWith('/switching/multicast/')
      ) {
        resourceURL =
          parts.length === 2
            ? '/bridges' + query
            : `/bridges/${encodeURIComponent(parts[2])}`;
        capability = 'inventory.read';
      } else if (
        path === '/switching/isolation' ||
        path.startsWith('/switching/isolation/')
      ) {
        resourceURL =
          parts.length === 2
            ? '/ports' + query
            : `/ports/${encodeURIComponent(parts[2])}`;
        capability = 'inventory.read';
      } else if (parts[0] === 'bridges') {
        resourceURL = path + (parts.length === 1 ? query : '');
        capability = 'inventory.read';
      } else if (path === '/interfaces' && selectedBridge) {
        resourceURL = `/bridges/${encodeURIComponent(selectedBridge)}`;
        capability = 'inventory.read';
      } else if (path === '/changes/transactions') {
        resourceURL = '/transactions';
        capability = 'configuration.read';
      } else if (path === '/') resourceURL = '/runtime';
      // The server reports remaining Controller evidence life when it reads the snapshot.
      // Counting from our GET start includes transport and processing time.
      const resourceReadStarted = performance.now();
      if (resourceURL)
        tasks.push(
          read<RecordValue>(resourceURL, capability).then(async (resource) => {
            changes.resource = path === openFlowControllersRoute ? { ...resource, received: resourceReadStarted } : resource;
            if (
              parts[0] !== 'operations' ||
              parts[1] !== 'jobs' ||
              parts.length !== 3
            )
              return;
            const job = resource.value;
            changes.linkLACPResult = empty();
            changes.interfaceCounterResult = empty();
            changes.captureArtifact = empty();
            if (
              !valid() ||
              !job ||
              job.id !== parts[2] ||
              !terminalDiagnosticJob(job.state)
            )
              return;
            const target = canSampleInterfaceCounters(session)
              ? interfaceCounterJobPortID(job, session)
              : null;
            if (target) {
              changes.interfaceCounterResult = checkedCounterResult(
                await read<InterfaceCounterDiagnosticResult>(
                  `${interfaceCounterPath}/${job.id}`,
                  'diagnostics.active',
                ),
                target,
              );
            } else if (canObserveDiagnostics(session) && isLinkLACPJob(job, session)) {
              changes.linkLACPResult = await read<LinkLACPDiagnosticResult>(
                `${linkLACPPath}/${job.id}`,
                'diagnostics.read',
              );
            } else if (
              capturePermission(session) &&
              has(session, 'artifacts.read') &&
              isCaptureJob(job, session)
            ) {
              changes.captureArtifact = await read<CaptureArtifact>(
                `${capturePath}/${job.id}`,
                'artifacts.read',
              );
            }
          }),
        );
      await Promise.all(tasks);
      if (!valid()) return;
      this.update(changes);
      if (path === '/changes/candidate' && candidate)
        navigate(`/changes/candidates/${candidate.id}`, true);
    } catch (e) {
      if (!valid()) return;
      if (e instanceof APIError && e.status === 401) {
        this.reset(null);
        this.update({
          message:
            'Session expired or revoked. Sign in to resume server-owned resources.',
        });
      } else {
        // Clear protected values on failure rather than keeping revoked data in
        // page-local caches. Existing safety tasks continue on mgrd.
        this.update({
          booting: false,
          sessionReady: false,
          message: errorText(e),
          ports: empty(),
          port: empty(),
          portLabel: empty(),
          accessVLANProfiles: empty(),
          interfaces: empty(),
          interface: empty(),
          workspace: empty(),
          validation: empty(),
          transaction: empty(),
          checkpoint: empty(),
          checkpointRestorePorts: empty(),
          checkpointRestoreTarget: empty(),
          resource: empty(),
          linkLACPResult: empty(),
          interfaceCounterResult: empty(),
          supportBundle: empty(),
          captureTargets: empty(),
          captureArtifact: empty(),
          acceleration: empty(),
          ovsLifecycle: empty(),
          openFlowSnapshot: empty(),
          vlanTransferPorts: empty(),
          security: empty(),
          aaa: empty(),
          managementNetwork: empty(),
          aboutContract: empty(),
          aboutRuntime: empty(),
          aboutBuild: empty(),
          search: empty(),
          localTopology: empty(),
          switchingOverview: empty(),
          switchingBonds: empty(),
          switchingVlans: empty(),
        });
      }
    } finally {
      this.reading = false;
      if (this.queued) {
        this.queued = false;
        void this.refresh();
      }
    }
  }
  private portCursor = '';
  private readingPortFavorite = false;
  async verifyFavoritePort(favorite: PortFavorite): Promise<PortFavoriteVerification> {
    const { session, query } = this.state;
    const context = this.context;
    const routeGeneration = this.routeGeneration;
    const cursor = this.portCursor;
    const active = () => {
      const current = this.state;
      const page = currentFavoritePortPage(current.ports, performance.now());
      return context === this.context && routeGeneration === this.routeGeneration && cursor === this.portCursor &&
        current.path === '/ports' && current.query === query && current.sessionReady &&
        canReadPortFavorites(current.session) && current.session?.principal_id === session?.principal_id &&
        current.session?.csrf_token === session?.csrf_token &&
        current.session?.request_epochs.management === session?.request_epochs.management &&
        (!page || page.instance_generation === favorite.generation);
    };
    if (!isPortFavorite(favorite) || !active()) return 'changed';
    if (this.readingPortFavorite) return 'busy';
    this.readingPortFavorite = true;
    try {
      const port = await this.api.read<unknown>(`/ports/${favorite.id}`);
      if (!active()) return 'changed';
      return verifiedFavoritePort(port, favorite) ? 'verified' : 'unavailable';
    } catch (error) {
      if (!active()) return 'changed';
      if (error instanceof APIError && (error.status === 401 || error.status === 403)) {
        void this.refresh();
        return 'withheld';
      }
      return error instanceof APIError && error.status === 404 ? 'missing' : 'unavailable';
    } finally {
      this.readingPortFavorite = false;
    }
  }
  interfacePage(
    filter = this.state.interfaceFilter,
    limit = this.state.interfaceLimit,
    cursor = '',
    scope: InterfaceScope = {
      bridgeID: this.state.interfaceBridgeID,
      nativeType: this.state.interfaceNativeType,
      linkState: this.state.interfaceLinkState,
    },
  ) {
    const path = interfaceListPath(filter, limit, cursor, scope);
    if (typeof window !== 'undefined') history.pushState(null, '', path);
    this.go(path);
  }
  page(cursor = '') {
    this.portCursor = cursor;
    this.fence.reset();
    this.update({ ports: empty() });
    return this.refresh();
  }
  setPortLabelFilter(label: string) {
    if (this.state.path !== '/ports' || !this.state.sessionReady ||
        !canReadUserPortLabel(this.state.session) || !validUserPortLabel(label) ||
        label === this.state.portLabelFilter) return;
    this.update({ portLabelFilter: label });
    return this.page();
  }
  reviewConfirmedProfileFilters() {
    if (this.state.path !== '/ports' || this.state.profileFilterReview || !this.state.sessionReady ||
        !canReadProfileApplications(this.state.session)) return;
    this.update({ profileFilterReview: true });
    return this.refresh();
  }
  setConfirmedProfileFilter(profile: ConfirmedProfileSelection | null, openList = false) {
    const { session, sessionReady, path } = this.state;
    if (!session || !sessionReady || !canReadProfileApplications(session) || !openList && path !== '/ports' ||
        profile && (!isManagementID(profile.id) || !isManagementID(profile.revision))) return;
    const confirmedProfileFilter = profile ? {
      id: profile.id, revision: profile.revision, principal: session.principal_id,
      workspaceEpoch: session.request_epochs.workspace,
    } : null;
    this.update({ confirmedProfileFilter, profileFilterReview: true });
    if (openList) {
      this.portCursor = '';
      this.update({ ports: empty() });
      if (typeof window !== 'undefined') history.pushState(null, '', '/ports');
      this.go('/ports');
      return;
    }
    return this.page();
  }
  async mutate<T extends Candidate | Accepted | UserPortLabel | AccessVLANProfile | AccessVLANProfileBinding | AccessVLANProfileOverride>(
    run: () => Promise<T>,
    after?: (value: T) => string | null,
  ) {
    if (this.state.busy || !this.state.sessionReady || this.state.pending)
      return;
    const context = this.context;
    this.update({ busy: true, message: '' });
    try {
      const result = await run();
      if (context !== this.context) return;
      // Reads started before the acknowledgement may still contain the previous
      // Candidate revision. Do not expose its command controls while the fresh
      // authoritative read is queued behind that older batch.
      this.fence.reset();
      this.update({
        workspace: empty(),
        validation: empty(),
        transaction: empty(),
        pending: this.api.pending(),
        message: 'Request acknowledged. Reading authoritative state…',
      });
      const path = after?.(result);
      if (path) navigate(path);
    } catch (e) {
      if (context === this.context)
        this.update({ pending: this.api.pending(), message: errorText(e) });
    } finally {
      if (context === this.context) {
        this.update({ busy: false });
        await this.refresh();
      }
    }
  }
  async reviewPortProfile(profile: AccessVLANProfile, desktop: boolean): Promise<ProfilePortDraftReview | null> {
    const expected = currentPortProfileDraft(this.state, profile);
    if (!expected || !profileDesktop(desktop) || this.state.pending || this.state.busy) return null;
    const context = this.context;
    const route = this.routeGeneration;
    const session = this.state.session;
    const port = expected.target.object.management_id;
    const url = portProfileDraftPath(port);
    if (!url) return null;
    const query = new URLSearchParams({profile_id: profile.id, profile_revision: profile.revision});
    const response = await this.api.read<unknown>(url + '?' + query);
    const checked = checkedProfilePortDraftReview(response, port);
    if (!checked || !matchesPortProfileDraft(checked, expected))
      throw new Error('PROFILE_REVIEW_CHANGED');
    if (context !== this.context || route !== this.routeGeneration ||
      this.state.session?.csrf_token !== session?.csrf_token ||
      this.state.session?.request_epochs.workspace !== session?.request_epochs.workspace ||
      !profileDesktop(desktop) || !matchesPortProfileDraft(checked, currentPortProfileDraft(this.state, profile)))
      return null;
    return checked;
  }

  stagePortProfile(review: ProfilePortDraftReview, desktop: boolean) {
    const context = this.context;
    const route = this.routeGeneration;
    const session = this.state.session;
    const stillCurrent = () => profileDesktop(desktop) && context === this.context &&
      route === this.routeGeneration && this.state.session?.csrf_token === session?.csrf_token &&
      this.state.session?.request_epochs.workspace === session?.request_epochs.workspace &&
      matchesPortProfileDraft(review, currentPortProfileDraft(this.state, review.profile));
    if (!stillCurrent()) return;
    return this.mutate(() => this.api.stagePortProfile(review, stillCurrent), () => '/changes/candidate');
  }
  private profileBindingCurrent(write: boolean, desktop: boolean) {
    const context = this.context;
    const route = this.routeGeneration;
    const authority = profileBindingAuthority(this.state.session);
    return () => !!authority && context === this.context && route === this.routeGeneration && this.state.sessionReady &&
      profileBindingAuthority(this.state.session) === authority &&
      (!write || profileDesktop(desktop) && canChangeProfileBinding(this.state.session));
  }
  private currentBindingPort() {
    const id = profileDetailPortID(this.state.path);
    return id && this.state.port.status === 'ready' ? profileBindingPort(this.state.port.value, id) : null;
  }
  private profileBindingProofCurrent(proof: Extract<ProfileBindingReview, { action: 'attach' }>['proof']) {
    const live = this.state.transaction;
    return live.status === 'ready' && live.value?.id === proof.transaction_id &&
      live.value.instance_generation === proof.port.instance_generation &&
      !!profileApplicationScope(this.state.path, this.state.session, live.value);
  }
  async reviewProfileBindingAttachment(proof: Extract<ProfileBindingReview, { action: 'attach' }>['proof'], desktop: boolean) {
    const current = this.profileBindingCurrent(true, desktop);
    const portID = proof.port.management_id;
    if (!current() || !profileBindingPath(portID) || !this.profileBindingProofCurrent(proof) ||
      this.state.pending || this.state.busy) return null;
    const port = await this.api.read<Port>('/ports/' + portID);
    return current() && this.profileBindingProofCurrent(proof) ? profileAttachmentReview(proof, port) : null;
  }
  async readProfileBinding() {
    const current = this.profileBindingCurrent(false, false);
    const port = this.currentBindingPort();
    const path = port && profileBindingPath(port.management_id);
    if (!current() || !port || !path) return undefined;
    const stillCurrent = () => {
      const active = this.currentBindingPort();
      return current() && !!active && sameProfilePort(active, port);
    };
    try {
      const status = await this.api.read<AccessVLANProfileBindingStatus>(path + '-status');
      if (!stillCurrent()) return undefined;
      const checked = checkedProfileBinding(status?.binding, port);
      if (!checked || !status.native_comparison) throw new Error('PROFILE_BINDING_RESPONSE_INVALID');
      return { ...checked, native_comparison: status.native_comparison };
    } catch (error) {
      if (!stillCurrent()) return undefined;
      if (error instanceof APIError && error.status === 404 && error.problem.code === 'PROFILE_BINDING_NOT_FOUND') return null;
      if (error instanceof APIError && (error.status === 401 || error.status === 403)) void this.refresh();
      throw error;
    }
  }
  private profileOverrideCurrent(binding: AccessVLANProfileBinding, write: boolean, desktop: boolean) {
    const current = this.profileBindingCurrent(write, desktop);
    return () => {
      const port = this.currentBindingPort();
      return current() && !!port && sameProfilePort(port, binding.object);
    };
  }
  async readProfileOverride(binding: AccessVLANProfileBinding) {
    const current = this.profileOverrideCurrent(binding, false, false);
    const path = profileOverridePath(binding.object.management_id);
    if (!current() || !path) return null;
    const query = new URLSearchParams({ binding_revision: binding.revision });
    const view = await this.api.read<unknown>(path + '?' + query);
    if (!current()) return null;
    const checked = checkedProfileOverride(view, binding);
    if (!checked) throw new Error('PROFILE_OVERRIDE_RESPONSE_INVALID');
    return checked;
  }
  async readProfileOverrideEvent(binding: AccessVLANProfileBinding, id: string) {
    const current = this.profileOverrideCurrent(binding, false, false);
    const path = profileOverridePath(binding.object.management_id);
    if (!current() || !path || !isManagementID(id) || !has(this.state.session, 'audit.read')) return null;
    const query = new URLSearchParams({ binding_revision: binding.revision });
    const value = await this.api.read<unknown>(path + '/events/' + id + '?' + query);
    if (!current() || !has(this.state.session, 'audit.read')) return null;
    const event = checkedProfileOverrideEvent(value, binding, id);
    if (!event || event.owner_id !== this.state.session?.principal_id) throw new Error('PROFILE_OVERRIDE_EVENT_INVALID');
    return event;
  }
  changeProfileOverride(review: ProfileOverrideReview, desktop: boolean, stillReviewed: () => boolean) {
    const current = this.profileOverrideCurrent(review.binding, true, desktop);
    const stillCurrent = () => current() && stillReviewed();
    if (!stillCurrent()) return;
    let acknowledged = false;
    return this.mutate(() => this.api.changeProfileOverride(review, stillCurrent), () => {
      acknowledged = current();
      return null;
    }).then(() => acknowledged);
  }
  private currentBoundProfileDraft(binding: AccessVLANProfileBinding) {
    const port = this.currentBindingPort();
    const target = port && portProfileTarget(this.state.port.value, port.management_id);
    const candidate = this.state.workspace.status === 'ready' ? this.state.workspace.value?.candidate : null;
    return port && target && checkedProfileBinding(binding, port) && target.current_vlan_tag !== binding.vlan_tag &&
      isReviewedEmptyCandidate(candidate) ? { target, candidate_id: candidate.id, candidate_revision: candidate.revision } : null;
  }
  private matchesBoundProfileDraft(binding: AccessVLANProfileBinding, draft: ProfilePortDraftReview) {
    const live = this.currentBoundProfileDraft(binding);
    return !!live && draft.binding_revision === binding.revision && draft.profile.id === binding.profile_id &&
      draft.profile.revision === binding.profile_revision && draft.profile.vlan_tag === binding.vlan_tag &&
      sameProfilePortTarget(draft.target, live.target) && draft.candidate_id === live.candidate_id &&
      draft.candidate_revision === live.candidate_revision;
  }
  async reviewBoundProfile(binding: AccessVLANProfileBinding, desktop: boolean) {
    const current = this.profileBindingCurrent(true, desktop);
    const portID = binding.object.management_id;
    const path = portProfileDraftPath(portID);
    if (!current() || !path || !this.currentBoundProfileDraft(binding) || this.state.busy || this.state.pending) return null;
    const query = new URLSearchParams({
      profile_id: binding.profile_id, profile_revision: binding.profile_revision, binding_revision: binding.revision,
    });
    const draft = checkedProfilePortDraftReview(await this.api.read<unknown>(path + '?' + query), portID);
    return current() && draft && this.matchesBoundProfileDraft(binding, draft) ? draft : null;
  }
  stageBoundProfile(binding: AccessVLANProfileBinding, draft: ProfilePortDraftReview, desktop: boolean, stillReviewed: () => boolean) {
    const current = this.profileBindingCurrent(true, desktop);
    const stillCurrent = () => current() && stillReviewed() && this.matchesBoundProfileDraft(binding, draft);
    if (!stillCurrent()) return;
    let acknowledged = false;
    return this.mutate(() => this.api.stagePortProfile(draft, stillCurrent), () => {
      acknowledged = true;
      return current() ? '/changes/candidate' : null;
    }).then(() => acknowledged);
  }
  changeProfileBinding(review: ProfileBindingReview, desktop: boolean, stillReviewed: () => boolean) {
    const current = this.profileBindingCurrent(true, desktop);
    const stillCurrent = () => {
      if (!current() || !stillReviewed()) return false;
      if (review.action === 'attach') return this.profileBindingProofCurrent(review.proof);
      const port = this.currentBindingPort();
      return !!port && sameProfilePort(port, review.binding.object);
    };
    if (!stillCurrent()) return;
    let acknowledged = false;
    return this.mutate(() => this.api.changeProfileBinding(review, stillCurrent), () => {
      acknowledged = true;
      return review.action === 'attach' && current() ? '/ports/' + review.proof.port.management_id : null;
    }).then(() => acknowledged);
  }

  saveAccessVLANProfile(review: AccessVLANProfile | null, draft: AccessVLANProfileDraft, desktop: boolean) {
    const context = this.context;
    const route = this.routeGeneration;
    const session = this.state.session;
    const stillCurrent = () => {
      const profiles = currentAccessVLANProfiles(this.state);
      const current = profiles?.items.find((item) => item.id === review?.id);
      return desktop && (typeof window === 'undefined' ||
        (window.isSecureContext && window.location.protocol === 'https:' && window.innerWidth >= 1100)) &&
        context === this.context && route === this.routeGeneration &&
        !!session && this.state.session?.principal_id === session.principal_id &&
        this.state.session.csrf_token === session.csrf_token &&
        this.state.session.request_epochs.workspace === session.request_epochs.workspace &&
        has(this.state.session, 'workspace.write') && !!profiles &&
        (review
          ? current?.revision === review.revision && current.name === review.name &&
            current.vlan_tag === review.vlan_tag && current.version === review.version && current.version < 16 &&
            (draft.name !== review.name || draft.vlan_tag !== review.vlan_tag)
          : profiles.items.length < 32);
    };
    if (!stillCurrent() || !validAccessVLANProfile(draft)) return;
    let saved = false;
    return this.mutate(
      () => this.api.saveAccessVLANProfile(review, draft, stillCurrent),
      () => {
        saved = true;
        this.update({ accessVLANProfiles: empty() });
        return null;
      },
    ).then(() => saved);
  }
  setUserPortLabel(review: UserPortLabel, draft: string, desktop: boolean) {
    const context = this.context;
    const route = this.routeGeneration;
    const stillCurrent = () => {
      const current = currentUserPortLabel(this.state);
      return desktop && (typeof window === 'undefined' ||
        (window.isSecureContext && window.location.protocol === 'https:' && window.innerWidth >= 1100)) &&
        context === this.context && route === this.routeGeneration &&
        current?.port_id === review.port_id && current.instance_generation === review.instance_generation &&
        current.revision === review.revision && has(this.state.session, 'workspace.write');
    };
    if (!stillCurrent() || !validUserPortLabel(draft)) return;
    return this.mutate(() => this.api.saveUserPortLabel(review, draft, stillCurrent));
  }
  recordLifecyclePreflight(desktop: boolean, originalJobID?: string) {
    const { path, session, resource, ovsLifecycle } = this.state;
    if (!desktop || !canRecordOVSLifecycle(session) || !lifecycleElevationActive(session, Date.now()) ||
        (typeof window !== 'undefined' &&
          (!window.isSecureContext || window.location.protocol !== 'https:' || window.innerWidth < 1100))) return;
    const url = originalJobID === undefined ? ovsLifecyclePreflightPath : ovsLifecycleRecheckPath(originalJobID);
    const original = resource.status === 'ready' ? resource.value : null;
    if (!url || (originalJobID === undefined
      ? path !== ovsLifecycleRoute || ovsLifecycle.status !== 'ready' || !canSampleLifecyclePreflight(ovsLifecycle.value)
      : path !== `/operations/jobs/${originalJobID}` || original?.id !== originalJobID ||
        original.operation !== 'preflightOVSLifecycle' || original.owner_id !== session?.principal_id ||
        original.request_epoch !== session?.request_epochs.management || !original.lifecycle_preflight)) return;
    const route = this.routeGeneration;
    const stillCurrent = () => this.routeGeneration === route && this.state.sessionReady &&
      this.state.session?.principal_id === session?.principal_id &&
      this.state.session?.request_epochs.management === session?.request_epochs.management &&
      this.state.session?.csrf_token === session?.csrf_token &&
      (typeof window === 'undefined' ||
        (window.isSecureContext && window.location.protocol === 'https:' && window.innerWidth >= 1100));
    return this.mutate(
      () => this.api.recordLifecyclePreflight(url, stillCurrent),
      (response) => this.routeGeneration === route && isManagementID(response.job_id)
        ? `/operations/jobs/${response.job_id}` : null,
    );
  }
  setManagementDebug(duration: ManagementDebugCommand['duration_seconds']) {
    if (
      !isManagementHealthRoute(this.state.path) ||
      !has(this.state.session, 'management.debug.write')
    )
      return;
    return this.mutate(() =>
      this.api.command<Accepted>('/health/debug', 'POST', 'management', {
        duration_seconds: duration,
      }),
    );
  }
  stageVlanTransfer(command: Omit<VLANConfigurationImportCommand, 'request_id'>, reviewedRevision: string) {
    const { path, session, workspace, vlanTransferPorts } = this.state;
    const candidate = workspace.status === 'ready' ? workspace.value?.candidate : null;
    const inventory = vlanTransferPorts.status === 'ready' ? currentVlanTransferInventory(vlanTransferPorts.value) : null;
    if (path !== vlanTransferRoute || !canStageVlans(session) || !candidate || candidate.revision !== reviewedRevision ||
        inventory?.instance_generation !== command.expected_generation) return;
    return this.mutate(
      () => this.api.command<Candidate>(vlanImportPath, 'POST', 'workspace', command, candidate.revision),
      (response) => this.state.path === vlanTransferRoute ? refPath({ kind: 'candidate', id: (response as Candidate).id }) : null,
    );
  }
  async reviewVLANMembership(ids: readonly string[], vlan: number, action: VLANMembershipAction, desktop: boolean): Promise<VLANMembershipReview | null> {
    const { session, workspace, switchingVlans, query } = this.state;
    const candidate = workspace.value?.candidate;
    if (!session || !canReviewVLANMembership(session) || !isReviewedEmptyCandidate(candidate) ||
        !Number.isInteger(vlan) || vlan < 1 || vlan > 4094 || ids.length === 0 ||
        ids.length > maxVLANMembershipPorts || ids.length !== new Set(ids).size) return null;
    const expected = {
      candidateID: candidate.id, candidateRevision: candidate.revision, query,
      principal: session.principal_id, epoch: session.request_epochs.workspace,
    };
    const context = this.context;
    const route = this.routeGeneration;
    const active = () => this.state.path === vlanOverviewRoute &&
      this.state.sessionReady && !this.state.pending && !this.state.busy && vlanMembershipDesktop(desktop) &&
      this.context === context && this.routeGeneration === route && this.state.session?.csrf_token === session.csrf_token &&
      canReviewVLANMembership(this.state.session) &&
      this.state.workspace.value?.candidate?.revision === expected.candidateRevision && this.state.query === expected.query;
    const page = switchingVlans.value;
    if (!active() || !page || page.availability !== 'complete' || page.source.freshness !== 'fresh') return null;
    const rows = await Promise.all(ids.map(async (id) => {
      const listed = page.ports.find((port) => port.id === id);
      if (!listed || !membershipList(listed, vlan, action)) return null;
      const detail = await this.api.read<Port>(`/ports/${id}`);
      return checkedMembershipRow(detail, listed, session, vlan, action);
    })).catch((error: unknown) => {
      if (error instanceof APIError && (error.status === 401 || error.status === 403)) void this.refresh();
      throw error;
    });
    if (!active()) return null;
    if (!rows.every((row): row is VLANMembershipRow => row !== null)) throw new Error('VLAN_MEMBERSHIP_TARGET_CHANGED');
    return { ...expected, rows, command: { operation: 'stage-vlan-membership', action, vlan, targets: rows.map((row) => row.target) } };
  }
  stageVLANMembership(review: VLANMembershipReview, desktop: boolean) {
    const context = this.context;
    const route = this.routeGeneration;
    const session = this.state.session;
    const current = () => vlanMembershipDesktop(desktop) && context === this.context && route === this.routeGeneration &&
      this.state.path === vlanOverviewRoute && this.state.sessionReady && canReviewVLANMembership(this.state.session) &&
      this.state.session?.csrf_token === session?.csrf_token &&
      currentMembershipReview(review, this.state.workspace.value?.candidate, this.state.session, this.state.query);
    if (!current()) return;
    return this.mutate(
      () => this.api.stageVLANMembership(review, current),
      () => this.state.path === vlanOverviewRoute && route === this.routeGeneration
        ? `/changes/candidates/${review.candidateID}` : null,
    );
  }
  restoreCheckpoint(reviewKey: string) {
    const review = checkpointRestoreReview(this.state);
    if (!review || review.key !== reviewKey) return;
    const { path, query } = this.state;
    const context = this.context;
    const routeGeneration = this.routeGeneration;
    return this.mutate(
      async () => {
        try {
          return await this.api.command<Candidate>(checkpointRestorePath, 'POST', 'workspace', review.command, review.candidate.revision, {
            id: review.candidate.id,
            stillCurrent: () => this.context === context && this.routeGeneration === routeGeneration &&
              checkpointRestoreReview(this.state)?.key === reviewKey,
          });
        } catch (error) {
          if (error instanceof Error && !this.api.pending()) {
            if (error.message === 'CHECKPOINT_REVIEW_CHANGED' || error.message === 'CONFIG_DESTINATION_MEMBER_CHANGED')
              throw new Error('The checkpoint or destination changed. Refresh and review the current evidence.');
            if (error.message === 'CONFIG_NO_CHANGES')
              throw new Error('The destination already matches the checkpoint VLAN settings.');
          }
          throw error;
        }
      },
      () => this.state.path === path && this.state.query === query && this.routeGeneration === routeGeneration
        ? refPath({ kind: 'candidate', id: review.candidate.id }) : null,
    );
  }
  restartManagementService(
    service: ManagementServiceRestartCommand['service'],
  ) {
    if (
      !isManagementHealthRoute(this.state.path) ||
      !has(this.state.session, 'management.services.control')
    )
      return;
    return this.mutate(
      () =>
        this.api.command<Accepted>(
          '/health/service-restarts',
          'POST',
          'management',
          { service },
        ),
      (response) => '/operations/jobs/' + (response as Accepted).job_id,
    );
  }
  runLinkLACP(
    target: ResourceRef,
    duration: LinkLACPDiagnosticCommand['sample_seconds'],
    portLimit: number,
  ) {
    if (
      this.state.path !== diagnosticsRoute ||
      diagnosticResultID(this.state.query) ||
      diagnosticTemplate(this.state.query, this.state.session) !== 'link-lacp' ||
      !canObserveDiagnostics(this.state.session)
    )
      return;
    const { kind } = diagnosticTargetQuery(this.state.query);
    const available = diagnosticTargets(this.state.resource.value, kind);
    if (
      !available?.some(
        ({ ref }) => ref.id === target.id && ref.kind === target.kind,
      ) ||
      ![5, 10, 15].includes(duration) ||
      !Number.isInteger(portLimit) ||
      portLimit < 1 ||
      portLimit > 10
    )
      return;
    return this.mutate(
      () =>
        this.api.command<Accepted>(linkLACPPath, 'POST', 'management', {
          target_ref: { kind: target.kind, id: target.id },
          sample_seconds: duration,
          port_limit: portLimit,
        }),
      (response) =>
        this.state.path === diagnosticsRoute
          ? diagnosticResultRoute(
              (response as Accepted).job_id,
              this.state.session,
            )
          : null,
    );
  }
  runInterfaceCounters(
    target: ResourceRef,
    duration: InterfaceCounterDiagnosticCommand['sample_seconds'],
  ) {
    const { path, query, session, resource } = this.state;
    const portID = interfaceCounterPortID(target);
    if (
      path !== diagnosticsRoute ||
      diagnosticResultID(query) ||
      diagnosticTemplate(query, session) !== 'interface-counters' ||
      !canSampleInterfaceCounters(session) ||
      !portID ||
      resource.status !== 'ready' ||
      !diagnosticTargets(resource.value, 'port')?.some(
        ({ ref }) => ref.id === portID,
      ) ||
      ![5, 10, 15].includes(duration)
    )
      return;
    return this.mutate(
      () =>
        this.api.command<Accepted>(interfaceCounterPath, 'POST', 'management', {
          target_ref: { kind: 'port', id: portID },
          sample_seconds: duration,
        }),
      (response) =>
        this.state.path === path &&
        this.state.query === query &&
        canSampleInterfaceCounters(this.state.session)
          ? interfaceCounterResultRoute(
              (response as Accepted).job_id,
              portID,
              this.state.session,
            )
          : null,
    );
  }
  createSupportBundle(kinds: readonly SupportKind[]) {
    if (
      this.state.path !== supportBundleRoute ||
      supportBundleID(this.state.query) ||
      !has(this.state.session, 'support_bundle.create') ||
      !authorizedSupportScopes(kinds, this.state.session)
    )
      return;
    return this.mutate(
      () =>
        this.api.command<Accepted>(supportBundlePath, 'POST', 'management', {
          include_kinds: [...kinds],
          redact: true,
        }),
      (response) =>
        this.state.path === supportBundleRoute
          ? supportBundleResultRoute((response as Accepted).job_id)
          : null,
    );
  }
  startCapture(
    interfaceID: string,
    duration: number,
    bytes: number,
    profile: CaptureProfile,
    acknowledged: boolean,
    desktop: boolean,
  ) {
    const { session, path, query, captureTargets } = this.state;
    if (
      path !== captureRoute ||
      captureResultID(query) ||
      !desktop ||
      !acknowledged ||
      !capturePermission(session) ||
      !(captureElevationExpiry(session) > Date.now()) ||
      !captureInputsValid(interfaceID, duration, bytes, profile) ||
      captureTargets.status !== 'ready' ||
      captureTargets.value?.policy_state !== 'enabled' ||
      !captureTargets.value.targets.some((target) => target.id === interfaceID)
    )
      return;
    return this.mutate(
      () =>
        this.api.command<Accepted>(capturePath, 'POST', 'management', {
          interface_id: interfaceID,
          duration_seconds: duration,
          max_bytes: bytes,
          filter: profile,
        }),
      (response) =>
        this.state.path === captureRoute
          ? captureResultRoute(
              (response as Accepted).job_id,
              this.state.session,
            )
          : null,
    );
  }
  cancelInterfaceCounter(id: string, stillDesktop: () => boolean) {
    const reviewed = this.state.resource.value;
    const session = this.state.session;
    const routeGeneration = this.routeGeneration;
    const jobPath = `/operations/jobs/${id}`;
    const approved = () => {
      const current = this.state;
      const job = current.resource.value;
      return stillDesktop() && current.sessionReady && routeGeneration === this.routeGeneration &&
        current.path === jobPath && current.resource.status === 'ready' &&
        current.session?.principal_id === session?.principal_id &&
        current.session?.request_epochs.management === session?.request_epochs.management &&
        current.session?.csrf_token === session?.csrf_token &&
        job?.id === id && job.sequence === reviewed?.sequence &&
        canCancelInterfaceCounter(job, current.session);
    };
    if (!reviewed || !approved()) return;
    return this.mutate(
      () => this.api.cancelInterfaceCounter(reviewed, approved),
      () => {
        if (routeGeneration === this.routeGeneration && this.state.path === jobPath)
          this.update({ resource: empty() });
        return null;
      },
    );
  }
  cancelCapture(id: string) {
    const { session, path, resource } = this.state;
    if (
      path !== `/operations/jobs/${id}` ||
      resource.value?.id !== id ||
      resource.status !== 'ready' ||
      !capturePermission(session) ||
      !canCancelCapture(resource.value, session)
    )
      return;
    return this.mutate(() =>
      this.api.command<Accepted>(
        `/jobs/${id}/cancellations`,
        'POST',
        'management',
        {},
      ),
    );
  }
  stage(port: Port, value: VlanInput) {
    const c = this.state.workspace.value?.candidate;
    if (!c) return;
    const existing = c.intents.find(
      (i) =>
        i.operation === 'port.vlan.set' &&
        i.object.management_id === port.management_id,
    );
    return this.mutate(
      () =>
        this.api.command<Candidate>(
          '/candidate',
          'PATCH',
          'workspace',
          {
            operation: 'stage',
            intents: [
              {
                intent_id: existing?.intent_id ?? crypto.randomUUID(),
                operation: 'port.vlan.set',
                object: {
                  management_id: port.management_id,
                  ovs_uuid: port.ovs_uuid,
                  instance_generation: port.instance_generation,
                  table: 'Port',
                },
                value,
              },
            ],
          },
          c.revision,
        ),
      (v) => `/changes/candidates/${(v as Candidate).id}`,
    );
  }
  stageMTU(item: Interface, requested: number | null) {
    const c = this.state.workspace.value?.candidate;
    if (!c) return;
    const existing = c.intents.find(
      (i) =>
        (i.operation === 'interface.mtu.set' ||
          i.operation === 'interface.mtu.clear') &&
        i.object.management_id === item.management_id,
    );
    return this.mutate(
      () =>
        this.api.command<Candidate>(
          '/candidate',
          'PATCH',
          'workspace',
          {
            operation: 'stage',
            intents: [
              {
                intent_id: existing?.intent_id ?? crypto.randomUUID(),
                operation:
                  requested === null
                    ? 'interface.mtu.clear'
                    : 'interface.mtu.set',
                object: {
                  management_id: item.management_id,
                  ovs_uuid: item.ovs_uuid,
                  instance_generation: item.instance_generation,
                  table: 'Interface',
                },
                ...(requested === null ? {} : { mtu_request: requested }),
              },
            ],
          },
          c.revision,
        ),
      (v) => `/changes/candidates/${(v as Candidate).id}`,
    );
  }
  stagePolicing(
    item: Interface,
    policing: { mode: 'disabled' | 'bandwidth' | 'packets'; rate: number },
  ) {
    const c = this.state.workspace.value?.candidate;
    if (!c) return;
    const existing = c.intents.find(
      (i) =>
        i.operation === 'interface.policing.set' &&
        i.object.management_id === item.management_id,
    );
    return this.mutate(
      () =>
        this.api.command<Candidate>(
          '/candidate',
          'PATCH',
          'workspace',
          {
            operation: 'stage',
            intents: [
              {
                intent_id: existing?.intent_id ?? crypto.randomUUID(),
                operation: 'interface.policing.set',
                object: {
                  management_id: item.management_id,
                  ovs_uuid: item.ovs_uuid,
                  instance_generation: item.instance_generation,
                  table: 'Interface',
                },
                policing,
              },
            ],
          },
          c.revision,
        ),
      (v) => `/changes/candidates/${(v as Candidate).id}`,
    );
  }
  stageSpanningTree(
    item: {
      management_id: string;
      ovs_uuid: string;
      instance_generation: string;
    },
    spanning_tree: {
      protocol: 'disabled' | 'stp' | 'rstp';
      parameters: Record<string, string | null>;
    },
    executable = false,
  ) {
    const c = this.state.workspace.value?.candidate;
    if (!c) return;
    const existing = c.intents.find(
      (i) =>
        i.operation ===
          (executable
            ? 'bridge.spanning-tree.configure'
            : 'bridge.spanning-tree.prepare') &&
        i.object.management_id === item.management_id,
    );
    return this.mutate(
      () =>
        this.api.command<Candidate>(
          '/candidate',
          'PATCH',
          'workspace',
          {
            operation: 'stage',
            intents: [
              {
                intent_id: existing?.intent_id ?? crypto.randomUUID(),
                operation: executable
                  ? 'bridge.spanning-tree.configure'
                  : 'bridge.spanning-tree.prepare',
                object: {
                  management_id: item.management_id,
                  ovs_uuid: item.ovs_uuid,
                  instance_generation: item.instance_generation,
                  table: 'Bridge',
                },
                spanning_tree,
              },
            ],
          },
          c.revision,
        ),
      (v) => `/changes/candidates/${(v as Candidate).id}`,
    );
  }
  candidateCommand(body: object) {
    const c = this.state.workspace.value?.candidate;
    if (!c) return;
    return this.mutate(() =>
      this.api.command<Candidate>(
        '/candidate',
        'PATCH',
        'workspace',
        body,
        c.revision,
      ),
    );
  }
  stageNativeIntent(intent: object) {
    const c = this.state.workspace.value?.candidate;
    if (!c) return;
    return this.mutate(
      () =>
        this.api.command<Candidate>(
          '/candidate',
          'PATCH',
          'workspace',
          { operation: 'stage', intents: [intent] },
          c.revision,
        ),
      (value) => `/changes/candidates/${(value as Candidate).id}`,
    );
  }
  validate() {
    const c = this.state.workspace.value?.candidate;
    if (!c) return;
    return this.mutate(
      () =>
        this.api.command<Accepted>('/validations', 'POST', 'management', {
          candidate_id: c.id,
          candidate_revision: c.revision,
        }),
      (r) => refPath((r as Accepted).resource_ref),
    );
  }
  apply(reason: string) {
    const c = this.state.workspace.value?.candidate,
      v = this.state.validation.value;
    if (!c || !v) return;
    return this.mutate(
      () =>
        this.api.command<Accepted>('/transactions', 'POST', 'management', {
          candidate_id: c.id,
          candidate_revision: c.revision,
          validation_id: v.id,
          mode: 'safe-apply',
          reason,
        }),
      (r) => refPath((r as Accepted).resource_ref),
    );
  }
  decide(decision: 'confirm' | 'rollback') {
    const t = this.state.transaction.value;
    if (!t) return;
    return this.mutate(() =>
      this.api.command<Accepted>(
        `/transactions/${t.id}/decisions`,
        'POST',
        'management',
        { decision, expected_sequence: t.sequence },
      ),
    );
  }
  async recover() {
    if (this.state.busy || !this.state.sessionReady) return;
    const context = this.context;
    const pendingPath = this.state.pending?.path;
    this.update({ busy: true });
    try {
      const receipt = await this.api.recover(() => context === this.context && this.state.sessionReady);
      if (context !== this.context) return;
      this.update({
        pending: this.api.pending(),
        message: `Original receipt: ${receipt.state}. No command was resubmitted.`,
      });
      let path: string | null = null;
      if (pendingPath === supportBundlePath) {
        if (
          receipt.job_ref?.kind === 'job' &&
          has(this.state.session, 'support_bundle.create')
        )
          path = supportBundleResultRoute(receipt.job_ref.id);
      } else if (pendingPath === capturePath) {
        if (
          receipt.job_ref?.kind === 'job' &&
          capturePermission(this.state.session)
        )
          path = captureResultRoute(receipt.job_ref.id, this.state.session);
      } else if (pendingPath === interfaceCounterPath) {
        const portID = interfaceCounterPortID(receipt.resource_ref);
        if (
          ['accepted', 'completed'].includes(receipt.state) &&
          receipt.job_ref?.kind === 'job' &&
          portID &&
          canSampleInterfaceCounters(this.state.session)
        )
          path = interfaceCounterResultRoute(
            receipt.job_ref.id,
            portID,
            this.state.session,
          );
      } else if (pendingPath === linkLACPPath) {
        if (
          receipt.job_ref?.kind === 'job' &&
          canObserveDiagnostics(this.state.session)
        )
          path = diagnosticResultRoute(receipt.job_ref.id, this.state.session);
      } else path = refPath(receipt.resource_ref);
      if (path) navigate(path);
    } catch (e) {
      if (context === this.context)
        this.update({
          message: `Original outcome remains unknown: ${errorText(e)}. Refresh evidence; do not submit another command.`,
        });
    } finally {
      if (context === this.context) {
        this.update({ busy: false });
        await this.refresh();
      }
    }
  }
}

// Browser construction is lazy so authority/recovery logic can be tested without
// DOM globals or mock production services.
export let controller: Controller;
export function start(): Controller {
  controller = new Controller(
    new API(fetch.bind(window), localStorage),
    location.pathname + location.search,
  );
  return controller;
}
export function navigate(path: string, replace = false) {
  if (replace) history.replaceState(null, '', path);
  else history.pushState(null, '', path);
  controller.go(path);
}
