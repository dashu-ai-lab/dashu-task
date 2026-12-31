# 任务中心六类冲突台账

本台账按 OpenSpec 变更 `dashu-task-dev`（[TKHA-05](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>)、设计 D11）落地，逐条登记「登记内容／默认阻断／责任域／所需证据」。只登记差异，不静默改写 `dashu-document` 正式方案、API 主分册、约束规范、8 个机器契约坐标与 `openspec/specs/` 主规格正文。原则上以技术方案文档为权威基准，契约状态与启用以 [接口评审状态清单](<../../dashu-document/03-接口协议/04-索引与台账/接口评审状态清单.md>) 的单一状态源为准；已确认的用户裁决（SQL 入口四层分工、可复验入口路径）优先于一般口径。**移交 ≠ 解除 ≠ 启用**。

| 冲突类别 | 登记内容 | 默认阻断 | 责任域 | 所需证据 |
|---|---|---|---|---|
| 归属冲突 | 任务中心只持根任务／受理操作／尝试／领取／待办／后台公平与计划发生事实；工作流节点调度归 Engine、推理与沙箱归 Harness、对象授权归统一权限、审批决议归审批域、费率账本与额度归计量、成果字节与证明归成果服务；`scheduler` 不写 `task_runtime` 等其他领域仓储 | 依赖未接线或权威不可用返回带已登记错误码与错误描述的依赖错误（`503002`／`504001`），不代判权、不复制账本或引擎运行状态、不新增第 14 逻辑库 | 任务中心／Engine／Definition／成果／计量／审批 | 责任域签认、在线验权回执、真实联验记录 |
| `task-authorization` 归属边界（归属类附条） | 授权模块只输出当次 Admission／Execution／ResultRead 判定，内部区分 `ALLOW`／`DENY`／`UNDETERMINED`，零值 `Undetermined` 不误放行；资格证据缺失／冲突／超时为 `UnknownEvidence` 并失败关闭；不签令牌、不新增业务表、不缓存正向许可；执行期受限委托由 Identity 签发并持续校验身份／泳道／领取／纪元；五维可信作用域逐维隔离、材料 `ID`／`Version`／`Digest` 三字段共同关联，宿主受众与 `CONFIRM`／`EXECUTE`／`DEBUG`／`RELEASE` 分域由边界适配器核验，授权模块只接可信事实端口 | 不以静态角色、空材料、本地路径或演示模式补齐权威；`KnownGroups` 为假不继续到发布检查或预算估算；`Reason` 统一为安全拒绝类别，不区分对象不存在／撤权／无权、不披露对象存在性；续租不续签凭据或扩大受众，同宿主不走自身 HTTP、跨宿主不跳过原幂等与条件写；日志、追踪、响应不落令牌、密钥、敏感原文或上游详情 | 任务中心／统一权限／Identity | 资格证据链、在线验权与撤权回执、受众分域与脱敏断言记录、真实联验记录 |
| 方案命名与目录冲突（SQL 入口已裁决） | 主方案 §3.1 `dashu-ai-services/database/<工程>/<逻辑库>/<库名>.sql`、02 规范 §1 `<库名>.sql`／`check_layout.py` vs 现行唯一 `dashu-task/database/<库名>/schema.sql`；7 份仓内机器稿＋控制面交接稿 8 个静态检查坐标中 `review`／`target` 是稳定文件名坐标而非契约状态；`dashu-scheduler` 逻辑领域标识 vs 独立进程 | 按状态清单四层分工用户裁决（名形态／位置／职责／登记）定案：代码仓唯一仓内基线入口为 `database/<库名>/schema.sql`，统一根 `<库名>.sql` 属正式入口另一层；方案历史正文保留不改、不建别名、不因文件名把评审稿写成冻结；`dashu-scheduler` 按 D2 定为同宿主逻辑标识；无需再复核 | 目录与文档口径的登记方、数据责任人 | 已裁决记录、目录盘点输出、机器稿坐标清单 |
| 协议冲突 | 主分册「接口级审核状态」vs 评审状态清单「唯一状态源」；`JOINT_REVIEW_REQUIRED` 三项、`x-permission-action-status: JOINT_REGISTRATION_REQUIRED`、A08-R `NOT_MOUNTABLE`、`P0_BG_TARGET_V1` 与基础档同路径同 `operationId`；`action`／`origin_ref` 目标线规 vs 旧报文 | 候选不挂载、不并挂、不按报文形状切档、不宽松解码、不补造字段、不保留别名双轨；不以代码现状反推规范 | 契约联签方、任务中心 | `A01`–`A14`／`C01`–`C03`／`BG-J01`–`BG-J05` 签认、机器契约冻结、真实联验 |
| 门禁冲突 | 11 组 `GATE_PENDING`、25 项权限动作、`A10-D/V/F`、`C02-I/T/Q`、`W1`／`W3` 待联签、`REL-05`／`BG-M04` 与后台多用户压测未验 | 全部 `GATE_PENDING`／候选默认关闭，不自行编号、不推定冻结值、不宣称已验；静态校验、隔离测试与 `openspec validate --strict` 不作放行证据 | 联合评审方、验收责任域 | 送审签认单、逐项实测证据、正式验收等级记录 |
| 历史证据冲突 | 归档 `TC-01`–`TC-07` 未并入 `openspec/specs/` 主规格；归档 `task-db` 的 14 张首版表／6 张候选 vs 方案 §3.1 的 26 张历史业务表；`background_task_queue` 与 `background_worker_capacity` 只是存量记录；`check_task_api.py` 迁移前路径常量已按 D14 修复并复跑（历史口径只作追溯） | 归档 delta 只作对齐依赖、编号另起 `TK*`；不改设计正文、不以存量结构当新表模板、不把 74/74 静态目录通过写成接线；本变更不把正式文档既有 diff 归因于自身 | 规格维护方、数据责任人、测试责任域 | 正式验收等级证据、`openspec validate --strict` 与台账复核记录 |
| 版本状态冲突 | 技术方案「2026-12-26 定版」与 API「2026-12-28 设计定稿」vs「私有接口未冻结／P0-BG 未通过上线验收」；`1.0.0-review`／`target`／`JOINT_REVIEW_REQUIRED` 并存；`go 1.24.0` 冻结基线 vs 本机其他工具链；定稿与启用分离 | 制品统一写「目标档／设计基线定稿／候选默认关闭」，不把定版写成已启用或已部署；`go1.24.0` 同条件复测缺失登记为阻塞，不以其他版本结果冒充 | 发布责任域、验收责任域 | 冻结组件清单、`go1.24.0` 同条件复测输出、上线放行记录 |

## 已裁决项（不与待签冲突混列）

| 裁决 | 具体内容 | 与文档的口径差异 | 落实方式 |
|---|---|---|---|
| SQL 入口四层分工（状态清单用户裁决） | 代码仓每逻辑库唯一 `database/<库名>/schema.sql`，即 `database/task_runtime/schema.sql` 与 `database/task_material/schema.sql`；不建 `<库名>.sql` 别名或第二套并行入口 | 主方案 §3.1 写 `dashu-ai-services/database/<工程>/<逻辑库>/<库名>.sql`，02 规范 §1 写「`<库名>.sql` 为统一入口」 | 以裁决为准，差异在「方案命名与目录冲突」登记，不改正文、不以文档表述回退代码目录命名；由 [TKHA-03](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>) 断言 |
| 可复验入口路径（设计 D14） | `check_task_api.py` 的 `WORKSPACE = ROOT.parent`、`CONTROL = WORKSPACE/'dashu-control-panel'`、`DOCS = WORKSPACE/'dashu-document'/'03-接口协议'/'02-服务 API 分册'`；`IDENTITY_INPUT_REVIEW` 契约登记值保持不变，实际读取走 `IDENTITY_PEER_FILE` | 迁移前拓扑 `access/dashu-control-panel` 与 `dashu-ai-document/03-接口与协议` 已不存在 | 只修工具环境、不改 8 个坐标的机器稿正文与契约字段；复跑结论按 [TKHA-08](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>) 标为目录自洽（最低证据等级） |
| 本期范围调整（设计 D15） | `W1`／`W3`／`A10` 八阶段／`C02` 原窗口／`A14` 契约冻结／后台多用户压测／计划触发缺口保持待联签或 `GATE_PENDING` | 主方案 §3.4 计划触发缺口与 §3.5 正式交付必备的压测验收不在开发线收证 | 只交付机制层不变量与开发线静态／隔离证据，不建表、不开放外部事件入口、不宣告启用或放行 |

## 文件名状态单列（8 个静态检查坐标）

下列文件名是稳定静态检查坐标，不代表契约状态；`review` 不表示已冻结，`target` 不表示已挂载。控制面交接稿位于 `dashu-control-panel/`，只读对齐。

| 坐标 | 文件名状态 | 口径 |
|---|---|---|
| 1 | `openapi.task-coordination-v1-review.yaml` | 评审稿；含 `getArtifactAcceptanceDecision` 1 项待联合登记权限动作 |
| 2 | `openapi.runtime-config-v1-review.yaml` | 评审稿；运行配置与锁版读回线规 |
| 3 | `openapi.schedule-review.yaml` | 评审稿；计划调度 8 项待联合登记权限动作，A08-R 不挂载 |
| 4 | `openapi.domain-projection-review.yaml` | 评审稿；材料来源投影等候选登记 |
| 5 | `openapi.task-metering-handoff-v1-review.yaml` | 交接评审稿；计量交接 11 项待联合登记权限动作 |
| 6 | `openapi.worker-task-background-target-v1-review.yaml` | 目标评审稿；`P0_BG_TARGET_V1` 五项与基础档同路径同 `operationId`，不并挂不回退 |
| 7 | `openapi.workflow-debug-target.v1.yaml` | 目标评审稿；工作流权限 5 项待联合登记 |
| 8 | `dashu-control-panel/openapi.control-v2-handoff-review.yaml` | 控制面交接稿，只读对齐；不算仓内第 8 份 `dashu-task` 机器稿 |

历史口径：主方案 §3.1 的 `dashu-ai-services/database/.../<库名>.sql` 与 02 规范 §1 的 `<库名>.sql`／`check_layout.py` 属迁移前拓扑与另一层正式入口，均**只登记差异、不改写正文、不建别名**；现行代码仓入口按已裁决 `database/<库名>/schema.sql`。

**用户裁决（编码规范注释条款）：** 用户明确要求「常量、结构体及成员，全部要加上注释。此规则同步至编码规范中」，据此在[02 规范 04 §5](<../../dashu-document/02-约束规范/04 - 代码组织与分层规范 V1.0（评审稿）.md>) 的规则表新增「常量、结构体及成员注释」一行，属**显式授权的单行规范增补，不是静默改写**；未改正式技术方案、API 主分册、02 规范其他条款、8 个机器契约坐标与 `openspec/specs/` 主规格。责任域为编码规范维护方与本变更开发线；所需证据为 `scripts/check_go_quality.py` 的逐项核对输出、反例精确行号记录与 `docs/evidence-baseline.md` 台账。历史存量按 04 §5 总口径不因本条一次性改写，门禁只作用于本变更新增／修改的手写 Go 代码。

## 复核口径

- 本台账由 `docs/gate-pending.md` 的候选开关清单、`docs/evidence-baseline.md` 的证据记录与 `docs/fixture-blockers.md` 的阻塞登记配套；四件套均为开发线登记，不代表责任域签认。
- 变更顺序按状态清单「变更顺序（固化）」：契约改动 → 清单 → API 主分册 → 技术方案 → 时序图 → 验收清单 → 代码；代码位于末位。
- 发现新的跨服务契约差异时，按 07 OpenSpec 约束 §2「先确认、不得以实现反推规范」先评审确认、统一更新文档链，再恢复开发或放行。
