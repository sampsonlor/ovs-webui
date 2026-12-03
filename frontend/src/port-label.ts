import type { Session, UserPortLabel } from '../../clients/typescript/public-v1.generated';
import { isManagementID } from './checkpoints.ts';
import { has } from './policy.ts';

export function canReadUserPortLabel(session: Session | null) {
  return ['workspace.read', 'inventory.read', 'state.read'].every(capability => has(session, capability));
}

export function userPortLabelPath(port: string): string {
  return `/ports/${port}/user-label`;
}

export function userPortLabelID(path: unknown): string | null {
  if (typeof path !== 'string') return null;
  const match = /^\/ports\/([0-9a-f-]+)\/user-label$/.exec(path);
  return match && isManagementID(match[1]) ? match[1] : null;
}

export function validUserPortLabel(text: unknown): text is string {
  // Match the server's Unicode code-point limit.
  return typeof text === 'string' && Array.from(text).length <= 48 &&
    !/^\p{White_Space}|\p{White_Space}$/u.test(text) && !/[\p{Cc}\p{Cs}\p{Zl}\p{Zp}]/u.test(text);
}

export function checkedUserPortLabel(value: unknown, portID: string, generation?: string): UserPortLabel | null {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return null;
  const label = value as Record<string, unknown>;
  if (Object.keys(label).length !== 4 || label.port_id !== portID || !isManagementID(portID) ||
      !isManagementID(label.instance_generation) || (generation && label.instance_generation !== generation) ||
      !validUserPortLabel(label.label) || typeof label.revision !== 'string' || !/^[a-f0-9]{64}$/.test(label.revision))
    return null;
  return label as UserPortLabel;
}
