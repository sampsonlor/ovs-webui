import { label, type Locale } from './preferences.ts';

const editorOperations = [
  ['bridge.create-isolated', 'Create isolated Bridge', '创建独立网桥'],
  ['port.create', 'Create Port + Interface', '创建端口和接口'],
  ['bond.create', 'Create Bond Port + Interfaces', '创建聚合端口和成员接口'],
  ['port.delete', 'Delete Port + member Interfaces', '删除端口和成员接口'],
  ['bridge.delete-tree', 'Delete Bridge + its Ports and Interfaces', '删除网桥及其端口和接口'],
  ['port.move', 'Move Port to another Bridge', '将端口移至另一网桥'],
  ['bond.members.set', 'Change Bond members explicitly', '显式调整聚合成员'],
  ['interface.ofport.set', 'Request OpenFlow port number', '申请 OpenFlow 端口号'],
  ['interface.ofport.clear', 'Use automatic OpenFlow allocation', '自动分配 OpenFlow 端口号'],
  ['interface.patch.connect', 'Convert two internal Interfaces to reciprocal Patch peers', '将两个内部接口转换为互为对端的 Patch 接口'],
  ['interface.patch.disconnect', 'Convert reciprocal Patch peers to internal Interfaces', '将一对 Patch 接口转换为内部接口'],
] as const;

const reviewOperations = [
  ...editorOperations,
  ['tunnel.static.create', 'Create static tunnel', '创建静态隧道'],
  ['tunnel.static.configure', 'Configure static tunnel', '配置静态隧道'],
  ['tunnel.static.delete', 'Delete tunnel', '删除隧道'],
  ['mirror.session.create', 'Create Mirror session', '创建镜像会话'],
  ['mirror.session.configure', 'Configure Mirror session', '配置镜像会话'],
  ['mirror.session.delete', 'Delete Mirror session', '删除镜像会话'],
] as const;

export function topologyOperationChoices(locale: Locale) {
  return editorOperations.map(([operation, en, zh]) => [operation, label(locale, en, zh)] as const);
}

export function topologyReviewName(operation: string | undefined, locale: Locale): string {
  const known = reviewOperations.find(([identifier]) => identifier === operation);
  return known ? label(locale, known[1], known[2]) : label(locale, 'Topology change', '拓扑变更');
}
