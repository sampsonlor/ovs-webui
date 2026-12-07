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

export function topologyMirrorFields(value: unknown, side: readonly TopologyNode[], locale: Locale, expert: boolean) {
  const mirror = record(value);
  if (!mirror) return [];

  const unknown = label(locale, 'Unknown', '未知');
  const none = label(locale, 'None', '无');
  const allPorts = label(locale, 'All Bridge Ports', '网桥的所有端口');
  const allVLANs = label(locale, 'All VLANs', '所有 VLAN');
  const port = (id: unknown) => typeof id === 'string'
    ? side.find(node => node.binding.table === 'Port' && node.binding.management_id === id)?.name
      ?? label(locale, 'Unavailable Port', '端口不可用')
    : unknown;
  function ports(ids: unknown) {
    if (!Array.isArray(ids)) return unknown;
    return ids.length ? ids.map(port).join(', ') : none;
  }
  const entering = ports(mirror.source_port_ids);
  const leaving = ports(mirror.destination_port_ids);
  const vlans = Array.isArray(mirror.select_vlans)
    ? mirror.select_vlans.join(', ') || allVLANs
    : unknown;
  const outputPort = mirror.output_port_id === null ? none : port(mirror.output_port_id);
  const outputVLAN = typeof mirror.output_vlan === 'string' ? mirror.output_vlan : unknown;
  let length = unknown;
  if (mirror.snaplen === null) length = label(locale, 'Native default (unset)', '原生默认值（未设定）');
  else if (typeof mirror.snaplen === 'string') length = mirror.snaplen + label(locale, ' bytes', ' 字节');

  if (!expert) {
    let output = unknown;
    if (typeof mirror.output_port_id === 'string') output = outputPort;
    else if (typeof mirror.output_vlan === 'string') output = 'RSPAN VLAN ' + outputVLAN;
    return [{
      field: 'mirror',
      name: label(locale, 'Mirror selectors and output', '镜像选择器与输出'),
      value: [
        label(locale, 'Entering', '进入') + ': ' + (mirror.select_all === true ? allPorts : entering),
        label(locale, 'leaving', '离开') + ': ' + (mirror.select_all === true ? allPorts : leaving),
        label(locale, 'VLAN filter', 'VLAN 过滤') + ': ' + vlans,
        label(locale, 'output', '输出') + ': ' + output,
        label(locale, 'snap length', '抓取长度') + ': ' + length,
      ].join(' · '),
    }];
  }

  // Match the native Mirror decode in internal/mirror/native.go. The
  // projected Port IDs still resolve only against the captured side.
  const columns = [
    ['select_all', typeof mirror.select_all === 'boolean' ? String(mirror.select_all) : unknown],
    ['select_src_port', entering],
    ['select_dst_port', leaving],
    ['select_vlan', vlans],
    ['output_port', outputPort],
    ['output_vlan', mirror.output_vlan === null ? none : outputVLAN],
    ['snaplen', length],
  ];
  return columns.map(([field, value]) => ({ field, name: field, value }));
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
