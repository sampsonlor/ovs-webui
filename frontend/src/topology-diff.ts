import type { NativeGraphBinding, TopologyNode } from '../../clients/typescript/public-v1.generated';

export function topologyBindingKey(binding: NativeGraphBinding): string {
  return JSON.stringify([binding.table, binding.instance_generation, binding.management_id, binding.ovs_uuid]);
}

export function capturedTopologyName(binding: NativeGraphBinding, side: readonly TopologyNode[]): string | undefined {
  const key = topologyBindingKey(binding);
  return side.find((node) => topologyBindingKey(node.binding) === key)?.name || undefined;
}
