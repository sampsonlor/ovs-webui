# Phase 1 发布审阅

对应 [#51](https://github.com/sampsonlor/ovs-webui/issues/51)、Architecture Baseline §15.3 和 Scope §14–15。
合并后的 `main` 候选提交应记录完整 SHA、每项检查的 run/attempt、构建和测试范围、制品摘要，以及支持矩阵和已知限制。
引用历史运行时保留其原提交及环境记录。候选上变动的路径须重新验证。发布结论还应核对正式页面、关联功能主单和管理员手册。

| 门禁 | 核对提交和原始证据 |
| --- | --- |
| Gate 1 · 代码质量 | `CI` 的 Quality and build 及两条原生 Go runtime job。保留 lint、类型检查、Go vet、单元/域、竞态和有时限的协议 fuzz 报告。 |
| Gate 2 · 契约 | `pnpm contracts:check` 证明生成物一致，兼容测试保留冻结的同 major 接口。发布 API 示例以候选提交的 `contracts/v1.openapi.json` 核对。 |
| Gate 3 · OVS 集成 | 原生 OVSDB、vswitchd、拓扑、静态隧道、Mirror 和可选 witness。核对 3.3.9、3.7.1、4.0.0 的真实来源和实际转发，注明需要专门打补丁的能力。 |
| Gate 4 · 架构和发行版 | 核对原生 amd64、arm64 构建及 runtime gate。发行版制品独立核对已验收的 Ubuntu 24.04、Debian 13 和 AlmaLinux 9.9，按实际运行的格式与版本声明支持。 |
| Gate 5 · 系统和恢复 | 核对 systemd、内核、重启和 VM 安装生命周期归档。关联 #48 双库恢复、#49 管理路径与 OVS 自身升级，分别核对生产调用入口及恢复证明。 |
| Gate 6 · 安全 | 记录 Go 与 JavaScript 的依赖扫描、提交密钥扫描及审计/日志脱敏回归。记录公告模型、严重度、适用范围、修复版本及待审阅项。扫描无法完成时保留失败或缺证状态。 |

CI 的 Dependency and credential checks 使用固定版本的 govulncheck 和 Gitleaks，并查询经锁定的
JavaScript 依赖。发现可达的 Go 漏洞、JavaScript 高危及以上公告、密钥扫描命中或扫描命令失败，
均会使 CI Gate 失败。密钥扫描覆盖候选的受版本控制文件和传入提交，输出使用完整脱敏。
发布审阅仍需检查中低危公告的适用性，以及 Support Bundle、Audit 和 Debug Log 的脱敏结果。
正式构建采用 `go.mod` 指定的 Go 1.27.4，包含 1.27 系列已发布的标准库安全修复。
[Go 发行记录](https://go.dev/doc/devel/release#go1.27.minor)

在 Gate 5、6 核对下列故障用例。确认实际执行并归档断点、前后状态和最终结论。

- `web.db` 或 Web 发来的 actor/capability 被篡改时，Manager 从自身权威存储拒绝提权。
- OVSDB 已提交但回复丢失时，原入场回执仍可查询。Job 等待权威重对账，禁止盲目重提。
- Safe Apply 在 `cur_cfg` 或等价原生 Applied 证据成立后开始确认窗。测试重启、超时、独立连通性和 touched-field 原子比较。
- OVS 实例换代阻止旧 Candidate 和回滚。Manager 数据库受损触发保护状态，依赖可核对的 #48 闭环恢复。
- 正式 Svelte/API 浏览器通过原生服务确认当前账号、权限撤销、并发占用、刷新恢复和标准/专家/设备职责。
  按 [53 页映射](PHASE1_SCOPE_TRACEABILITY_v0.1.md) 逐页复核。

## 可复核的历史证据

- `57593c0` 的 Ubuntu 24.04、Debian 13 和 AlmaLinux 9.9 在双架构完成已列的 12 个包生命周期。
  按已验收格式和发行版引用，Rocky Linux 仍需独立执行。[#50](https://github.com/sampsonlor/ovs-webui/issues/50)
- `ca2349545c83c7070399cda122a33fc9cce36b40` 已验收双库和受支持的管理 VLAN 迁移恢复流程。
  包执行器、实际物理接口管理 L3 迁移及原地 OVS 升级由 #49 继续跟踪。[#48](https://github.com/sampsonlor/ovs-webui/issues/48) · [#49](https://github.com/sampsonlor/ovs-webui/issues/49)

## 发布状态

Core Gate 覆盖声明的 userspace 和内核环境。DPDK、实际 NIC offload、硬件队列及 NUMA 性能按 L4 独立记录。
记录所用 NIC、驱动、固件、拓扑及测试证据后，才能将对应能力纳入支持矩阵。

在 [#51](https://github.com/sampsonlor/ovs-webui/issues/51) 汇总上游 #42–#50、关联主单 #20–#28，
以及 #52–#55 的处置。当前 #49 的生产写入与恢复尚待验收。#53 需完成条件处置，缺少权威证明时保留 Observe。
逐页验收、管理员/API 手册演练及发布审阅完成后，再记录最终发布结论。
