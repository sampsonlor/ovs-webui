# OpenFlow 本地托管写入设计

Phase 1 已按 [#53](https://github.com/sampsonlor/ovs-webui/issues/53) 验收 Observe，
使用现有 [原生观察](NATIVE_OPENFLOW_ACCELERATION_v0.1.md) 能力。Scope P1-SW-11 的条件型
Expert 写入由 [#162](https://github.com/sampsonlor/ovs-webui/issues/162) 继续跟踪。开放写入前
须完成本设计的原生执行、独占授权和恢复验收。

## 协议与权威边界

候选协议采用 OpenFlow 1.4 及以上版本提供的 ordered atomic bundle。会话应显式协商并验证目标
确实支持两项标志和拟使用的 Flow Mod 操作。Bundle 能成组提交操作，但标准协议没有将之前读到的
规则、当前写入租约和 strict 操作一起比较的条件。严格匹配可定位 table、priority 和规范化 match，
也可以约束 cookie。它无法证明该规则仍保留被审阅的指令。当前没有配置 Controller、连接使用主角色、
当前快照未出现冲突及 Manager 内部互斥，均无法独立阻止第三方通过其他本地入口写入。
[OpenFlow 1.4.1 §6.9](https://opennetworking.org/wp-content/uploads/2014/10/openflow-switch-v1.4.1.pdf)
[OVS bundle 文档](https://docs.openvswitch.org/en/stable/topics/design/)

独立审阅核对了 OVS 3.3.9 的本地管理连接。即使没有配置 Controller，`ovs-vswitchd` 仍创建
本地管理 socket。新连接使用 EQUAL，PRIMARY 只降级另一条 PRIMARY 连接。仅开放创建也无法取得
原子保护，因为精确匹配已有规则时 ADD 仍能替换该规则，即使设置了 CHECK_OVERLAP。
[管理入口](https://github.com/openvswitch/ovs/blob/v3.3.9/vswitchd/bridge.c#L3644-L3656)
[连接角色](https://github.com/openvswitch/ovs/blob/v3.3.9/ofproto/connmgr.c#L809-L824)
[精确创建行为](https://github.com/openvswitch/ovs/blob/v3.3.9/ofproto/ofproto.c#L4900-L4932)

执行 provider 须提供一个能验证的原子边界。若无完整可证的独占写入路径，该边界须与 OVS 的 bridge
实例、规则表提交路径及本地入口所有权一致，在同一次提交中比较权威代次、规则旧值和依赖，提交后用
独立观察核对实际规则。应评估经过版本化审阅的 OVS 扩展，验证接入点能覆盖本地管理 socket、OpenFlow
控制连接以及 daemon 内部对托管范围的变更。无法纳入同一权威证明的来源或版本保持 Observe。

绑定包含 OVSDB 实例代次、Bridge 强身份、实际 `ovs-vswitchd` 进程和构建、本地连接对端、datapath ID、
托管范围及权威代次。托管证据需要覆盖后台重启、同名 Bridge 重建，以及 Controller 的接入和切换。
权威被撤销或不明时，立即撤回 capability，曾经审阅的 Candidate 需要按新证据重建。Expert 仅决定显示深度。

## 候选操作与审阅

首轮仅考虑一个专用 table 范围内、已核对 ownership 的单条流的创建、严格替换和严格删除。
创建的预期值为空，替换和删除封存完整旧规则。使用 typed match、优先级和动作白名单，规范化后固定
精确身份与目标作用域。初始范围排除通配删除、隐式学习、到期规则、跨表跳转、Group、Meter、任意 shell
及不可逆动作。若现有规则、依赖或流表所有权不完整，验证应拒绝该候选。

Candidate 保存审阅范围与精确 Diff。正式提交校验当前 grant、风险 capability 和短时重新认证，并在
第一次写入前持久化 Job、入场回执、变更与回滚计划和 Audit。互斥仅限同一作用域并由 Manager 持续管理。
事件记录 bundle 的协议结果和独立重读结果，明确使用 `openflow` 证据。`next_cfg` 和 `cur_cfg` 只记录
OVSDB 生命周期，OpenFlow 的 Applied 需要权威在原实例内核验期望规则及其作用域。

## 提交与恢复

已核验 Applied 后才开始 Safe Apply 确认窗。提交回复明确失败时，仍需核对 bundle 的终态。
回复丢失或进程中断时进入 OutcomeUnknown，重连后按同一 Bridge 及权威代次获取有界证据。结案需要
从原生提交边界查询该次操作的可归因终态，绑定请求 ID、作用域、权威代次和精确审阅动作，并独立重读
实际规则。第三方可能产生同样的目标状态，原状态也可能在一次提交后被重新写入。无法归因时保留
Recovery Required。需要回滚时，同一原子边界比较当前规则仍等于本次目标，并且权威代次
和依赖连续，才按封存计划补偿。规则改变、部分结果、作用域被接管、进程换代或无法判定是否已补偿时持久化
Recovery Required，阻断该作用域写入并保存现场。重启从 Journal 恢复核对，从不重发结果未知的 bundle。

固定流表槽位的隔离原型在原生操作确认后保留一次进程内回执。只读查询比较原 nonce、Bridge
及进程身份、动作、权威代次和原表版本。原型在同一原生读取锁内核对当前连接代次、已提交的表版本及规则。
验收在收到回执后独立重读目标规则。同样的目标规则缺少有效原回执时
保持 Recovery Required。进程重启或回执被后续确认替换时，原型会撤回这份证据。
跨进程的持久归因及正式托管权仍需独立验收。

## 验收

| 场景 | 通过条件 |
| --- | --- |
| 正常、拒绝及范围 | 原生 amd64/arm64 上逐项核对 strict 创建、替换、删除及确认窗，未授权账户和范围外操作在发送前拒绝 |
| 并发与身份 | 控制器接入、第三方本地连接、同名 Bridge 重建或 daemon 重启发生在读与提交之间时，原子拒绝或保留恢复状态 |
| 协议失败 | 协商不支持、bundle 内单条失败、提交前断链及提交回复丢失分别有 Job 和协议证据，规则始终符合故障边界 |
| 回复丢失后的归因 | 原生回执缺失时，第三方写入相同目标值或精确恢复旧值均保留 Recovery Required，重复核对无重放或补偿 |
| 恢复和重启 | Applied 后超时补偿，结果丢失时独立核对，冲突保留第三方当前规则，Manager 重启后从持久证据恢复 |
| 已有边界 | stock OVS、controller-owned 和证据未知继续 Observe，DPDK 与 Offload 能力不变 |

发布审阅需要一并核对实际 OVS 版本和构建、两种架构、原生数据路径，以及独立证明上述原子比较成立的
实现和失败测试。仅有现有观察及 bundle 支持时，此范围仍保留 Observe。
现有 Manager 测试使用具有正式权限且已重新认证的管理员，确认两条预留写操作在入场前被拒绝，
并核对回执、Job、Event 和 Audit 计数。
