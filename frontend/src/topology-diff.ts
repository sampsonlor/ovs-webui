import type { NativeGraphBinding, TopologyMemberName, TopologyNode } from '../../clients/typescript/public-v1.generated';
import { label, type Locale } from './preferences.ts';

const tunnelOptionLabels = [
  ['remote_ip', 'Remote IP', '远端 IP'],
  ['local_ip', 'Local IP', '本地 IP'],
  ['key', 'Key / VNI', '键 / VNI'],
  ['dst_port', 'UDP destination port', 'UDP 目的端口'],
] as const;

function record(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
    ? value as Record<string, unknown>
    : null;
}

export function topologyTunnelFields(value: unknown, reason: unknown, locale: Locale, expert: boolean) {
  const tunnel = record(value);
  if (!tunnel) return [];
  const options = record(tunnel.options);
  const unknown = label(locale, 'Unknown', '未知');
  const unset = label(locale, 'Native default (unset)', '原生默认值（未设置）');
  const notApplicable = label(locale, 'Not applicable', '不适用');
  const empty = label(locale, 'Empty native value', '原生值为空');
  function display(raw: unknown, fallback: string) {
    return typeof raw === 'string' ? raw || empty : fallback;
  }
  const complete = options !== null && (reason === undefined || reason === '');
  return [
    {
      field: 'type',
      name: expert ? 'Interface.type' : label(locale, 'Tunnel type', '隧道类型'),
      value: display(tunnel.native_type, unknown),
    },
    ...tunnelOptionLabels.map(([key, en, zh]) => {
      let unreported = unknown;
      if (complete && key !== 'remote_ip') {
        unreported = key === 'dst_port' && tunnel.native_type === 'gre' ? notApplicable : unset;
      }
      return {
        field: key,
        name: expert ? 'options.' + key : label(locale, en, zh),
        value: options && Object.hasOwn(options, key) ? display(options[key], unknown) : unreported,
      };
    }),
  ];
}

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
