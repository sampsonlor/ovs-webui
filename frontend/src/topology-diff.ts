import type { NativeGraphBinding, TopologyMemberName, TopologyNode } from '../../clients/typescript/public-v1.generated';

export function topologyBindingKey(binding: NativeGraphBinding): string {
  return JSON.stringify([binding.table, binding.instance_generation, binding.management_id, binding.ovs_uuid]);
}

export function capturedTopologyName(
  binding: NativeGraphBinding,
  side: readonly TopologyNode[],
  memberNames: readonly TopologyMemberName[] = [],
): string | undefined {
  const key = topologyBindingKey(binding);
  const row = side.find((node) => topologyBindingKey(node.binding) === key);
  return (row ? row.name : memberNames.find((member) => topologyBindingKey(member.binding) === key)?.name) || undefined;
}
