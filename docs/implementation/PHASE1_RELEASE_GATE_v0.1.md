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

## 2026-12-02 主线复验

候选 `e3bd02ae6bb00e45f6f02e18e90574c2cb5d0d8a` 独立通过 19 项 CI、10 项
Linux 安装包检查及 Noble、AlmaLinux、OpenFlow 的双架构检查。浏览器在两个架构各完成
90 项真实服务测试。AlmaLinux 本次执行库存预检，可选 RPM 生命周期演练跳过。
[CI](https://github.com/sampsonlor/ovs-webui/actions/runs/46841599519) ·
[安装包](https://github.com/sampsonlor/ovs-webui/actions/runs/46841599451) ·
[AlmaLinux](https://github.com/sampsonlor/ovs-webui/actions/runs/46842066112)

Noble 在两个架构各由 APT 安装同一签名快照中审阅过的七个候选包，核对 OVS 3.3.9、
schema 8.5.1，并在系统 OVS 服务停用的独立虚拟机上复验 schema 切换和封存原字节恢复。
IPv4 管理路径的 `/32` 交接、恢复和外部路由保护在两个架构的私有网络命名空间验证。
正式管理网络写入和系统包升级仍在 [#49](https://github.com/sampsonlor/ovs-webui/issues/49)
跟踪。[Noble 原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46842038574#artifacts) ·
[拓扑原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46841599519#artifacts)

OpenFlow 在两个架构各完成 15 项限定观察和默认关闭对照。既有产品能力为 Observe，流表规则
归属显示为未知。 [原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46842048901#artifacts) ·
[验收标签](https://github.com/sampsonlor/ovs-webui/tree/phase1-native-management-and-flow-evidence-v0.1)

两种架构的原始报告证明了 Web 库伪造会话失败、原生 Applied 前不会开启确认窗、
外部重叠修改触发回滚冲突、损坏 Manager 库进入安全保护，以及真实链路恢复。
三个 OVS 版本分别涵盖提交回复丢失、提交后进程终止和实例换代拒绝旧回滚。
[安全与恢复原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46841599519#artifacts)

## 2026-12-03 主线独立复验

阶段标签 `phase1-operator-evidence-and-localization-v0.1` 指向主线提交
`32a8b0cd9e153f8be5b2657056896c0b6fec9594`。以下五项工作流均对应同一提交，
运行尝试均为 1。
[阶段标签](https://github.com/sampsonlor/ovs-webui/tree/phase1-operator-evidence-and-localization-v0.1)

| 工作流 | 结论与范围 |
| --- | --- |
| [CI](https://github.com/sampsonlor/ovs-webui/actions/runs/47015512779) | 19 项检查通过。amd64、arm64 各通过 95 项正式 Chromium 测试。原生恢复报告涵盖管理链路、托管 TLS、OVSDB 提交回复丢失和跨代次保护。 |
| [Linux 安装包](https://github.com/sampsonlor/ovs-webui/actions/runs/47015512840) | 10 项检查通过。Ubuntu 24.04 amd64 的 DEB 操作手册分别在独立来宾核对首次登录、静态恢复与托管 TLS 恢复。 |
| [Noble](https://github.com/sampsonlor/ovs-webui/actions/runs/47016283154) | 两种架构通过签名库存目标和隔离转换演练。产品升级执行仍由 #49 跟踪。 |
| [AlmaLinux](https://github.com/sampsonlor/ovs-webui/actions/runs/47016283162) | 两种架构通过库存预检，可选 RPM 生命周期按本次运行配置跳过。 |
| [TACACS+](https://github.com/sampsonlor/ovs-webui/actions/runs/47015512763) | 两种架构各通过 15 项 TLS/PAP 与 6 项签名 CRL 验证。正式认证仍为 Local。 |

Noble DEB 恢复报告分别记录了精确包摘要、独立 boot ID、十步手册恢复、旧凭据拒绝、新 Local
管理员、托管私钥与服务端证书核对，以及原有 OVS 实例的真实转发。原始报告还记录了实际平台，
因此带托管证书的操作手册演练按 Ubuntu 24.04 amd64 发布证据引用。
[静态恢复报告](https://github.com/sampsonlor/ovs-webui/actions/runs/47015512840/artifacts/15678389381) ·
[托管 TLS 恢复报告](https://github.com/sampsonlor/ovs-webui/actions/runs/47015512840/artifacts/15679116989)

## 发布状态

主线 `84257f3b86ad99e88f073bbe244292005fb06964` 的双架构 Chromium 各完成 93 项。
Noble amd64 的静态和托管 TLS 独立恢复演练分别归档。复核包含手册原文、恢复步骤、重新引导、
托管证书指纹和密钥权限、旧凭据失效、新 Local 管理员以及保留的 OVSDB 和真实转发。
[主线 CI](https://github.com/sampsonlor/ovs-webui/actions/runs/46871863997) ·
[静态归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46871863829/artifacts/15601342924) ·
[托管归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46871863829/artifacts/15604111486) ·
[阶段标签](https://github.com/sampsonlor/ovs-webui/tree/phase1-operator-views-and-managed-restore-v0.1)

PR #149 的 `927aed6ae155ecb6ca9197f2a9437ec4561d8a70` 在一次性 Noble 来宾中完成 amd64 和
arm64 的签名 OVS 三包升级、三包回退、重启、封存旧库原字节和转发复验。私有 ext4 演练独立验证
竞争写入及路径替换拒绝。软件包执行器、管理路径独占写入权与生产环境中的中断恢复仍由 #49 跟踪。
[双架构 Noble 原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46877669434#artifacts)

PR #149 的 `0f787a6fce674077ea6a81293f2d0bbe51bbb779` 在隔离环境验证了下列能力。

- OpenFlow 双架构各完成 12 项条件写入原型用例和 2 项默认禁用对照。产品仍为 Observe，
  正式管理权、持久事务和重启恢复入口由 #53 跟踪。
  [原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46887100023#artifacts)
- TACACS+ 双架构各完成 14 项 TLS 1.3、PAP 和信任边界用例。客户端证书撤销通过原生文件标记
  验证。签名客户端撤销、Manager 凭据托管和 AAA 策略试切由 #27 跟踪。
  [原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/46886928097#artifacts)

Core Gate 覆盖声明的 userspace 和内核环境。DPDK、实际 NIC offload、硬件队列及 NUMA 性能按 L4 独立记录。
当前保留 Observe，缺少直接硬件证据的字段按 Unknown 或 Unavailable 显示。记录所用 NIC、驱动、固件、
拓扑及测试证据后，再审阅对应能力是否进入支持矩阵。

### 模板、VLAN 工作流与主线复验

| 受测提交 | 正式检查 | 安装和恢复 |
| --- | --- | --- |
| [`b150e54` 主线](https://github.com/sampsonlor/ovs-webui/commit/b150e54ac531cdab8788105d4bf71b9bc1dde55e) | [独立 CI 19/19](https://github.com/sampsonlor/ovs-webui/actions/runs/47106764255)、[固定上游 TACACS+ 2/2](https://github.com/sampsonlor/ovs-webui/actions/runs/47106764236) | [独立安装包 10/10](https://github.com/sampsonlor/ovs-webui/actions/runs/47106764381)，包含 Ubuntu 24.04 amd64 DEB 托管 TLS 恢复 |
| [`1507353` 合并前候选](https://github.com/sampsonlor/ovs-webui/commit/15073532d2749c032aec6332fd7d76d4e60da6e6) | [正式 CI 19/19](https://github.com/sampsonlor/ovs-webui/actions/runs/47116226743)，两种架构各通过 102 项正式浏览器用例；[固定上游 TACACS+ 2/2](https://github.com/sampsonlor/ovs-webui/actions/runs/47116633583) | [安装包 10/10](https://github.com/sampsonlor/ovs-webui/actions/runs/47116226987)，[独立托管 TLS 恢复归档](https://github.com/sampsonlor/ovs-webui/actions/runs/47116226987/artifacts/15732241960) |
| [`6c28cf9` 主线](https://github.com/sampsonlor/ovs-webui/commit/6c28cf95aba3d2ec7cfb1b2429422ba55441ff53) | [独立 CI 19/19](https://github.com/sampsonlor/ovs-webui/actions/runs/47127264951)，代码树与上行候选一致 | 获取 Ubuntu 固定快照曾收到 HTTP 502 或 503。[独立安装包第三次运行 10/10](https://github.com/sampsonlor/ovs-webui/actions/runs/47127264693/attempts/3)，[托管 TLS 恢复归档](https://github.com/sampsonlor/ovs-webui/actions/runs/47127264693/artifacts/15795395761) |

真实 OVS 浏览器验证了跨端口 VLAN 安全应用、模板绑定和覆盖、固定修订重新应用，以及原请求的审计回执。
合并前的恢复归档含证书摘要、密钥权限、旧凭据失效、新 Local 管理员及原 OVSDB 转发。

### 2026-12-04 PR #158 候选复验

以下证据对应 `cab44c89d701912025f7c80eb590d3c67b6220ba`，保留为这个候选的历史归档。

| 工作流 | 结论与范围 |
| --- | --- |
| [CI 第二次运行](https://github.com/sampsonlor/ovs-webui/actions/runs/47245208558/attempts/2) | 19 项通过，amd64、arm64 各 102 项正式浏览器用例通过。首次运行中 OVS 3.3.9 amd64 的 Entries/Endpoints 浏览器任务因网络状态变化失败。 |
| [Linux 安装包](https://github.com/sampsonlor/ovs-webui/actions/runs/47245208544) | 首次运行 10 项通过。Ubuntu 24.04 amd64 DEB 的[托管 TLS 恢复归档](https://github.com/sampsonlor/ovs-webui/actions/runs/47245208544/artifacts/15803110030)包含十步恢复、证书指纹和密钥权限、新 Local 登录、旧凭据拒绝及真实转发。 |
| [Noble 回复丢失与回退](https://github.com/sampsonlor/ovs-webui/actions/runs/47245210390) | 两种架构均完成一次性虚拟机内的已签名 OVS 包升级和回退。核对只派发一次、跨重启只读观察、恢复旧包和 OVSDB 原字节及真实转发。正式程序包执行器与物理管理接口迁移待 #49 验收。 |
| [RSTP Port 专项](https://github.com/sampsonlor/ovs-webui/actions/runs/47245208563) | 两种架构的独立核对和 Linux 设备身份测试通过。两种架构的严格端口恢复运行均因相邻接口变化触发安全拒绝，端口级写入继续由 #43 跟踪。 |

在 [#51](https://github.com/sampsonlor/ovs-webui/issues/51) 汇总上游 #42–#50、关联主单 #20–#28，
以及 #52–#55 的处置。当前 #49 的生产写入与恢复尚待验收。#53 需完成条件处置，缺少权威证明时保留 Observe。
逐页验收、管理员/API 手册演练及发布审阅完成后，再记录最终发布结论。

### 2026-12-07 PR #158 候选及专项证据

`450e15f` 的 RSTP 专项在 amd64 和 arm64 均通过。每种架构的 ASan/UBSan
严格场景通过 9 项，独立 IPv4 和 IPv6 用例分别核对精确地址事件、旧证明拒绝、一次
同步及有效新证明。这些结果覆盖隔离来宾。正式端口写入仍需持续 vport 归属及生产写入权威。
[双架构原件](https://github.com/sampsonlor/ovs-webui/actions/runs/47775688363#artifacts)

| 项目 | 精确提交与验收范围 |
| --- | --- |
| 签名 OVS 升级与回退 | `55e125c` 的 Noble 24.04 amd64 和 arm64 一次性虚拟机均完成单次升级派发、回复丢失后跨重启核对、受审阅三包反向恢复及私有 ext4 竞争写入对照。适用范围为隔离来宾。现场执行器及实体管理接口仍由 #49 跟踪。 [双架构原件](https://github.com/sampsonlor/ovs-webui/actions/runs/47770603691#artifacts) |
| TACACS+ | `090691d` 的固定参考服务器双架构通过 TLS 1.3/PAP 和签名撤销验证，另通过真实 Manager 互操作夹具。真实提供方试切、当前 Local 应急登录与持久恢复由 #27 跟踪。 [参考客户端](https://github.com/sampsonlor/ovs-webui/actions/runs/47773283656) · [Manager 互操作](https://github.com/sampsonlor/ovs-webui/actions/runs/47773672179) |
| OpenFlow | `090691d` 的双架构各通过 13 项原生条件写入用例。同一守护进程的回执绑定精确请求，回复丢失后还需独立核对流表后态。守护进程重启后回执不可用。正式产品维持 Observe，生产独占授权和持久恢复由 #53 跟踪。 [双架构原件](https://github.com/sampsonlor/ovs-webui/actions/runs/47773308553#artifacts) |
| RSTP 端口 | `090691d` 的常规见证两种架构各通过 9 项。amd64 严格校验在相邻端口 IPv6 地址事件后拒绝旧证明，arm64 在显式恢复阶段因目标端口 IPv6 地址事件拒绝新证明。端口写入继续关闭，持续归属和严格恢复由 #43 跟踪。 [双架构原件](https://github.com/sampsonlor/ovs-webui/actions/runs/47773283677#artifacts) |
| AlmaLinux 9.9 | `55e125c` 的完整 RPM 作业在来宾启动前缺少已过期的历史解析归档。`090691d` 的双架构库存检查及 RPMDB 导出通过，固定签名仓库元数据不可用，重新采集未产生依赖解析证据。 [完整 RPM 作业](https://github.com/sampsonlor/ovs-webui/actions/runs/47773207530) · [库存与解析归档](https://github.com/sampsonlor/ovs-webui/actions/runs/47773564511#artifacts) |

### AlmaLinux 9.9 固定签名输入复验

`961a292` 的 amd64 和 arm64 在对应的签名 stock 镜像内完成同一次启动的
库存、RPMDB 与只读 DNF 解析。两份选择均为五个 RPM，版本、大小、SHA-256、
签名者及官方来源与历史软件包集合一致。本轮把新工作流、两个原生 Job、六份
原始归档和两份下载核验回执固定在独立的手动试验配置中。
[原始归档](https://github.com/sampsonlor/ovs-webui/actions/runs/47776942944#artifacts)

### 2026-12-08 主线复验与发布条件

`52ec31319f85c483cebc9afb7a622152c1549b30` 的独立 CI 和固定上游 TACACS+ 在
amd64、arm64 均通过。该提交新增的主机离线检查只验证当前 Local 记录与两端签名信任
是否覆盖所审阅的切换窗口。 [独立 CI](https://github.com/sampsonlor/ovs-webui/actions/runs/47986605922) · [TACACS+](https://github.com/sampsonlor/ovs-webui/actions/runs/47986606013)

发布审阅按相关事项保留以下结论所需的证据。

| 事项 | 仍需核对的验收记录 |
| --- | --- |
| [#27](https://github.com/sampsonlor/ovs-webui/issues/27) | 真实提供方的互信、账号绑定及受控试切，独立 Local 应急会话和运行中恢复。 |
| [#43](https://github.com/sampsonlor/ovs-webui/issues/43) | STP/RSTP 端口的持续 vport 归属、正式写入授权，以及失败与回滚的持久记录。 |
| [#49](https://github.com/sampsonlor/ovs-webui/issues/49) | 实际物理接口管理路径迁移、带外控制台与独立连通性，以及生产包写入和回退的独占执行与恢复。 |
| [#53](https://github.com/sampsonlor/ovs-webui/issues/53) | Phase 1 已完成 Observe 处置。生产独占授权和跨重启恢复随 Expert 写入在 [#162](https://github.com/sampsonlor/ovs-webui/issues/162) 验收。 |
| [#54](https://github.com/sampsonlor/ovs-webui/issues/54) | 按 53 页映射复核真实服务的状态、角色、键盘操作和各设备职责，并关联页面依赖的验收结论。 |
| [#55](https://github.com/sampsonlor/ovs-webui/issues/55) | 用同一已安装候选按管理员手册执行完整联合验收，保留运行版本、原始证据和失败处置。 |

[#29](https://github.com/sampsonlor/ovs-webui/issues/29) 汇总这些事项的验收处置。
[#51](https://github.com/sampsonlor/ovs-webui/issues/51) 在同一候选上核对处置、六项门禁及发布审阅。
