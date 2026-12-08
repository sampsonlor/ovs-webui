# OVS 生命周期只读证据

OVS Lifecycle 页面分别展示两条守护进程证据、当前 OVSDB 实例绑定和已验证构件来源。`state.read` 与 `inventory.read` 同时生效，观察前后均检查当前授权。包来源需要通过同一实例 OVSDB schema 核对。只观测到本地进程时，是否有可管理软件包仍显示未知。

部署方可以在 root 持有的运行配置中指定预期的 `ovsdb-server`、`ovs-vswitchd` 文件以及本地 switch 控制 socket。单独的源清单可提供版本与包来源，其 SHA-256 由部署方确认。服务根据已连接 socket 的 Linux 对端进程和运行中二进制进行比对，失去原生证据时返回缺失、未知或不一致。管理页保留证据时间和实际 OVSDB schema 指纹。

预检评估按已审阅平台、目标构件、确认的实例代次、原生配置检查点、经验证的双库归档及管理路径分别评估恢复证据。包、OVS 配置和管理路径各自保留支持程度。当前交付提供观察、预检评估和隔离测试。升级 Job 和管理 IP/路由迁移的实际准入仍需经验证的包执行器、主机路径归属、事务恢复和 VM 验收。

双架构隔离验收从已安装 DEB 的文件归属、包版本、两条运行进程的可执行文件摘要和实时 schema 生成源清单，并通过生产观察器读回。不同目标或实例代次阻断恢复证据读取。指定验收目标时，缺少构件或恢复检查点仍阻断预检，OVS 配置及 `next_cfg` 保持原值。断链会清除实例绑定，重连后重新核对守护进程身份。验收目标仅用于验证门禁。

Linux 管理路径见证先核对地址、路由和接口身份。可达性测试只允许预先指定的一个 TCP 端点，从明确的源地址和接口尝试一次有时限的握手。接口身份变化时丢弃结果。命名空间验收核对真实对端、源地址和空载荷。地址归属、路由规则和竞争路径仍需独立证据。

隔离恢复演练使用独立的测试日志和一条经核对的 IPv4 地址。它在记录补偿意图后和地址已恢复后分别中止子进程。重启后依据实际地址和路由决定补偿或结案，在发现其他变动时保留冲突保护。用例重新核对同一个 Job、请求回执、审计顺序和独立 TCP 对端。演练覆盖的变更限于测试命名空间内的虚拟端口。

## 已审阅目标的只读预检

在 root 持有的运行配置中同时设置 `LIFECYCLE_REVIEWED_TRANSITION` 和
`LIFECYCLE_REVIEWED_TRANSITION_SHA256`，并启用原有的 OVS 守护进程观察配置。
前者指定本机 root 所有的审阅清单，后者是部署方独立批准的清单 SHA-256。
Manager 在读取证据时检查路径所有权、权限、文件身份和固定摘要。清单被移除或校验失败时，
现有运行证据仍可查看，审阅目标和检查结果会被撤回。

清单为不超过 16 KiB 的 JSON 对象，`format` 固定为
`ovs-webui.lifecycle-review.v1`。必须包含以下字段。

- `expected_generation_id` 是批准时从现有 OVSDB 绑定证据取得的实例代次。
- `platform` 包含 `distribution`、`release` 和 `architecture`。
- `from` 和 `to` 分别是严格匹配的源与目标构建。每项包含 `version`、`package_release`、
  `source`、`manifest_sha256`、`schema_sha256`、`database_sha256` 和 `switch_sha256`。
- `explicit_major` 是审批方对本次主版本升级的声明。同一主版本使用 `false`。
- `rollback` 分别声明 `packages`、`native_configuration` 和 `management_path` 的支持度。
  可用值为 `supported`、`partial`、`unsupported`。

页面通过原有证据接口显示审批目标、当前检查和实际恢复证据。缺少目标构件、双库恢复审阅、
本机 OVS 配置检查点或管理路径恢复见证时，相关项保持未知。页面上的预检始终是一次只读观察。

## 双库备份用途核对

启用上述已审阅目标后，可在 root 持有的运行配置中同时指定 `LIFECYCLE_BACKUP_PAIR_ROOT`、
`LIFECYCLE_BACKUP_PAIR_USE` 和 `LIFECYCLE_BACKUP_PAIR_USE_SHA256`。备份根目录仍使用 #48 的私有目录。
用途文件为独立批准的 root 所有 JSON 文件，配置中固定其 SHA-256。文件的 `format` 为
`ovs-webui.lifecycle-pair-use.v1`，并包含以下字段。

- `pair_id` 和 `pair_manifest_sha256` 对应 #48 封存备份的 ID 及 `backup-pair-<id>/manifest.json` 的精确摘要。
- `expected_generation_id`、`expected_schema_sha256` 和 `expected_ovsdb_root_uuid` 为经审阅的迁移前实例身份。
- `target_manifest_sha256` 为同一次转换审阅中目标构建的清单摘要。

Manager 启动后在请求处理之外校验两个 SQLite 镜像、角色清单和总清单。归档的实例身份从同一个已核对
摘要的 Manager 镜像中读取，要求归档保留已确认的 `Open_vSwitch` 绑定且没有待审阅或恢复标记。
后续预检只复核目录及文件身份、有界的总清单和用途文件，并通过在线 OVSDB 监听再次确认实例身份。
启动校验尚未完成、用途撤回、文件被替换、出现 SQLite 附属日志或实例变化时，备份项保持未知。
更换或重新封存所选备份后，使用新的已审阅用途及摘要重新启动 Manager 来完整校验。

`management-backup-pair` 的核对涵盖封存双库及批准用途。目标及回退软件包、OVS 原生配置检查点、
管理路径及实际恢复仍有各自的检查。直接恢复到运行目录仍遵循 [#48 恢复流程](MANAGEMENT_BACKUP_v0.1.md)。

## Ubuntu 24.04 材料核对

设置 `LIFECYCLE_PACKAGE_ROOT` 后，Manager 启动时在请求路径之外核对该目录。仅支持 Ubuntu
24.04 的两组精确构件。amd64 的起始版本为 `3.3.0-1ubuntu3.2`，arm64 为 `3.3.0-1ubuntu1`，
目标均为 `3.3.9-0ubuntu0.24.04.1`。字节摘要来自 `20261126T000000Z` 快照的签名索引与已核验的
归档。两条实际运行守护进程、审阅构建和在线 OVSDB 实例仍由原有预检核对。
[签名与转换验收](https://github.com/sampsonlor/ovs-webui/actions/runs/46395151316)

在本机 root 所有的审阅目录中分别建立 `prior/` 和 `candidate/`。每个子目录保留该架构和版本的
`openvswitch-common.deb`、`openvswitch-switch.deb`，以及从后者提取的 `vswitch.ovsschema`。
所有父目录和文件须通过 root 所有权及写权限检查。配置使用绝对路径，文件须是常规文件，
且不得通过软链接或硬链接提供。Manager 核对四个 `.deb` 与两份 schema 的大小和摘要，并把
结构化 schema 摘要与转换声明绑定。部署方在准备材料时只需提取 schema，无需执行包脚本。

`target-artifacts` 从同一代次及审阅声明中报告新旧输入的核验结果。首次校验未完成、任一文件变更或
代次不匹配时，证据会保持未知或撤回。更换材料后须按新审阅内容重新启动 Manager。
若 `prior/` 和 `candidate/` 还分别保留同一签名索引中的 `python3-openvswitch.deb`，Manager 会按相同
的文件归属、大小和摘要规则验证。`transition-package-archives` 单独报告两组软件包的核验结果。
缺少任一归档、包版本不符或已核验文件身份改变时，该项为未知。原有两个包和 schema 仍通过
`target-artifacts` 单独核对。

包恢复能力仍未知，需要独立核验依赖闭包、包数据库和服务切换恢复。升级执行、配置恢复检查点、
管理路径和系统重启也有各自的门禁。

启用 `LIFECYCLE_PACKAGE_ROOT` 时，`installed-package-state` 还会单独校验 Ubuntu Noble 实际的 dpkg 状态文件。
Manager 只读固定的 `/var/lib/dpkg/status`，最多读取 8 MiB，核对读取前后的文件身份，以及
`openvswitch-common`、`openvswitch-switch` 和 `python3-openvswitch` 的精确架构和软件包版本。
三个包均须处于 `install ok installed` 状态。状态文件读取与同一 OVSDB 监听实例的前后核对绑定。
读取状态前后均要求 dpkg 的 `/var/lib/dpkg/updates` 目录为空且身份及时间戳一致。
存在未合并的更新或无法确认目录时，当前安装状态显示未知。
签名归档提供 `target-artifacts`。系统状态文件提供当时的安装元数据。系统状态不可用时，该项显示未知。
包管理器事务准入、互斥和回退权限仍需单独核验。

## 记录只读预检

启用上述已审阅目标及已安装软件包核验后，具有 `ovs.lifecycle.manage`、`state.read` 和 `inventory.read` 的用户可在重新认证后提交 `POST /api/v1/ovs-lifecycle/preflights`。请求仅指定请求标识，审阅内容由部署方配置。

Manager 将一次有时限的观测、Job、请求回执和 Audit 共同提交。Job 成功表示只读评估已保存。若评估显示未知或缺少恢复前提，Job 详情会保留当时的状态。当前仍具备所需权限的作业所有者可通过 `GET /api/v1/jobs/{job_id}` 读取原始 `lifecycle_preflight`，其中包含观测时间。新的现场状态请从生命周期证据接口读取。

具有相同身份、权限、请求 epoch 和请求 ID 的重试返回原 Job。生产 OVS 操作及包事务依然需要独立的执行准入。

重试和按请求 ID 恢复回执时，Manager 会核对已完成的回执、原 Job 标识、所属用户、请求 epoch、关联 ID
以及存档的计划和结果摘要。若恢复后的存储缺少原 Job，或记录之间的关联不一致，接口返回
`LIFECYCLE_PREFLIGHT_EVIDENCE_INVALID`。一致的历史记录可在 Manager 重启后读回。此过程无需重新观测 OVS。

### 软件升级材料记录

同一次预检若核验了新旧共六个已审阅的 OVS 软件包、目标 schema 和适用于当前实例的双库封存，Manager
还会在该 Job 的内部计划中记录软件包集合摘要、源和目标发行版本、目标 schema 摘要、双库 ID 及总清单摘要。
任何输入未核验时，预检仍可保存原有检查结果。没有材料记录的旧 Job 保留原摘要。

这份记录对应检查发生时的现场。升级准入仍需取得当前操作授权、主机的排他写入权、已核验的配置与管理路径恢复条件，
并在调用包事务前重新核对已安装状态。启动或重放预检只读取已保存的检查结果。

### 复核原预检

在桌面 OVS 生命周期页验证身份并记录只读预检，随后在作业详情选择「复核已记录输入」。接口
`POST /api/v1/ovs-lifecycle/preflights/{job_id}/rechecks` 通过原作业与当前授权和请求 epoch 核对
所属用户、回执及封存记录。Manager 在采样前和写入新作业前再次核对原作业。新作业记录本次现场
与原预检是否一致、变化或缺少可核验材料。对同一请求 ID 的重试读回这一次比较，保留原作业。

「一致」指两次采样到的审阅范围、OVS 运行身份、dpkg 状态、包集合和备份材料相符。观察间隔以及
升级执行、排他租约和连通性恢复有单独的验收要求。无法核对当前审阅范围时，接口返回
`LIFECYCLE_PREFLIGHT_SCOPE_UNPROVEN`。

### 已审阅 APT 解析计划

Ubuntu 24.04 上可在 root 持有的 `/etc/ovs-webui/runtime.env` 中同时设置 `LIFECYCLE_PACKAGE_PLAN` 和
`LIFECYCLE_PACKAGE_PLAN_SHA256`。两项分别指向已审阅的常规文件与独立批准的 SHA-256。
直接启动 Manager 时对应参数为 `--lifecycle-package-plan` 和 `--lifecycle-package-plan-sha256`。
该配置依赖同一份 Lifecycle 审阅清单以及已验证的新旧六个 OVS DEB。

计划文件是不超过 16 KiB 的严格 JSON，`format` 为 `ovs-webui.noble-resolver-plan.v1`。
从隔离 APT 演练保留 `architecture`、`apt`、`dpkg_status_sha256`、`native_output_sha256` 和
有序 `actions`。将 `review_sha256` 固定为同一次审阅清单的 SHA-256，并使用本产品计算的
`archive_set_sha256`。构件集合以 ASCII 行连接，包含固定首行
`ovs-webui.noble-stock-archive-set.v1`、架构行，然后依次为原版和目标版的发行版本行及三项
`文件名=SHA-256` 行，文件顺序为 openvswitch-common.deb、openvswitch-switch.deb、
python3-openvswitch.deb，每行以换行结束。对整段字节计算 SHA-256。

Manager 会核对已审阅的 `apt 2.8.3` 和精确前向计划。动作仅允许当前架构的三个 OVS 包各一次
`Inst`、随后各自一次 `Conf`，版本必须匹配固定目标集合。计划保留的 dpkg 摘要须与当前已核验的
完整安装状态一致。预检和重新核对显示审阅计划与当前材料的一致性，具备完整暂存材料的 Job
同时封存计划摘要。发送给客户端的结果仅包含状态与原因。启用执行仍需要受保护的原生写入、
服务交接及回退证据。
