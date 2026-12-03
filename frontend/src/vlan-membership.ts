import type { Candidate, Port, Session, VLANMembershipStageCommand } from '../../clients/typescript/public-v1.generated';
import { editReason, has } from './policy.ts';
import { isReviewedEmptyCandidate } from './profile-port-draft.ts';
import { checkedVlanPort, type VlanPort } from './vlan-overview.ts';

export const maxVLANMembershipPorts = 8;
export type VLANMembershipAction = VLANMembershipStageCommand['action'];
export type VLANMembershipCommand = Omit<VLANMembershipStageCommand, 'request_id'>;
type Target = VLANMembershipCommand['targets'][number];
export type VLANMembershipRow = {
  target: Target;
  name: string;
  bridge: string;
  before: number[];
  after: number[];
};
export type VLANMembershipReview = {
  candidateID: string;
  candidateRevision: string;
  principal: string;
  epoch: string;
  query: string;
  command: VLANMembershipCommand;
  rows: VLANMembershipRow[];
};

const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/;
const revision = /^[a-f0-9]{64}$/;

export function canReviewVLANMembership(session: Session | null) {
  return ['inventory.read', 'state.read', 'configuration.read', 'workspace.read', 'workspace.write', 'ovs.port.vlan.write']
    .every((permission) => has(session, permission));
}

export function vlanMembershipDesktop(desktop: boolean) {
  return desktop && matchMedia('(min-width: 1100px)').matches;
}

export function currentMembershipReview(review: VLANMembershipReview, candidate: Candidate | null | undefined, session: Session | null, query: string) {
  return session?.principal_id === review.principal && session.request_epochs.workspace === review.epoch &&
    query === review.query && isReviewedEmptyCandidate(candidate) &&
    candidate.id === review.candidateID && candidate.revision === review.candidateRevision;
}

export function membershipList(port: VlanPort, vlan: number, action: VLANMembershipAction): number[] | null {
  const native = port.native;
  if (!native?.vlan_mode || !['trunk', 'native-tagged', 'native-untagged'].includes(native.vlan_mode) ||
      native.cvlans.length || native.trunks.length === 0 || native.trunks.some((id) => id < 1 || id > 4094) ||
      (native.vlan_mode === 'trunk' ? native.tag !== null : native.tag === null || native.tag < 1 || native.tag > 4094)) return null;
  const present = native.trunks.includes(vlan);
  if (action === 'add') return present ? null : [...native.trunks, vlan];
  return present && native.trunks.length > 1 && native.tag !== vlan ? native.trunks.filter((id) => id !== vlan) : null;
}

export function checkedMembershipRow(detail: Port, listed: VlanPort, session: Session, vlan: number, action: VLANMembershipAction): VLANMembershipRow | null {
  const current = checkedVlanPort(detail, listed.generation, true);
  if (!current?.native || current.id !== listed.id || current.name !== listed.name ||
      current.bridge.id !== listed.bridge.id || !uuid.test(detail.ovs_uuid) ||
      typeof detail.vlan_membership_review_revision !== 'string' ||
      !revision.test(detail.vlan_membership_review_revision) || !Array.isArray(detail.allowed_operations) ||
      editReason(detail, session, true)) return null;
  const after = membershipList(current, vlan, action);
  if (!after) return null;
  return {
    target: {
      object: { management_id: current.id, ovs_uuid: detail.ovs_uuid, instance_generation: current.generation, table: 'Port' },
      review_revision: detail.vlan_membership_review_revision,
    },
    name: current.name,
    bridge: current.bridge.id,
    before: current.native.trunks,
    after,
  };
}
