# 开发线基线证据（2026-12-31）

变更 ID：`dashu-task-dev`。本文件只记录开发线命令输出与阻塞项，按 [TKHA-07](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>)／[TKHA-08](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>) 与四级证据分级（模拟／真实组件集成／隔离端到端／正式验收）标注；不作联签、契约冻结、真实联验或生产放行证据。**移交 ≠ 解除 ≠ 启用**。命令工作目录为 `dashu-task`，`openspec validate` 在 OpenSpec 根执行。

## 环境与规模口径

| 项 | 基线值 |
|---|---|
| 本机工具链 | `go version go1.27.5 darwin/arm64`，`GOTOOLCHAIN` 未设置 |
| 冻结工具链 | `go.mod` 要求 `go 1.24.0`；总体方案 V3.5 冻结 `1.24.0` 基线 |
| 工具链差异 | 本机版本不等于冻结基线，下列结果**不得冒充** `go1.24.0` 同条件复测，登记为工具链阻塞 |
| 开工前存量规模 | 53 个 Go 文件／15367 行／3 个包（`internal/task-authorization`、`internal/task-coordinator`、`internal/task-private`） |
| 本轮新增 | `internal/task-coordinator/gates.go`、`gates_test.go`；当前 55 个 Go 文件／15571 行／3 个包 |
| 静态检查范围 | 按 04 §5 与设计 D13 只作用于本变更新增／修改的手写 Go 代码，存量清单见 `docs/style-baseline.txt` |

## 五项基线命令（2026-12-31 实测）

| 命令 | 证据等级 | 结果 | 输出摘要 |
|---|---|---|---|
| `go test ./... -count=1` | 模拟／隔离单元 | 通过，退出码 0 | `ok dashu-task/internal/task-authorization 0.283s`、`ok dashu-task/internal/task-coordinator 0.381s`、`ok dashu-task/internal/task-private 0.503s` |
| `go vet ./...` | 静态 | 通过，退出码 0 | 无输出 |
| `go test -race ./...` | 模拟／隔离并发 | 通过，退出码 0 | `ok dashu-task/internal/task-authorization 1.294s`、`ok dashu-task/internal/task-coordinator 1.973s`、`ok dashu-task/internal/task-private 1.304s` |
| `gofmt -l .` | 静态 | 通过，退出码 0 | 无输出 |
| `openspec validate dashu-task-dev --strict` | 静态 | 通过，退出码 0 | `Change 'dashu-task-dev' is valid` |

`go test ./... -count=1 -v` 采集到 **25 条 `--- SKIP`**，按口径**不计为通过**，与缺失夹具一并列入 `docs/fixture-blockers.md`。以上为最低证据等级（模拟／静态），不解除 11 组 `GATE_PENDING`、不登记 25 项权限动作、不宣称联签、真实联验、压测验收或生产放行。

## 阻塞项（单列，不视为通过）

- `go1.24.0` 同条件复测未取得：本机仅 `go1.27.5 darwin/arm64`；需由验收责任域在冻结工具链下重跑五项命令并给出输出。
- 25 条 `--- SKIP` 对应的外部夹具缺失：一次性 PostgreSQL（`TASK_TEST_POSTGRES_DSN`）、迁移／授权脚本目录（`TASK_TEST_DATABASE_DIR`）、专用 mTLS 证书与私钥夹具、跨服务 wire fixture 与 Identity 可执行体；精确清单见 `docs/fixture-blockers.md`。
- 11 组 `GATE_PENDING`、25 项权限动作、`A10-D/V/F`、`C02-I/T/Q`、`W1`／`W3`、`REL-05`／`BG-M04` 与后台多用户压测均未验；`docs/gate-pending.md` 状态不提级。
- 六类冲突台账中「仍需联签／证据」类维持默认阻断；`docs/conflict-register.md` 与 `docs/gate-pending.md` 均为开发线登记，首份门禁交付物由责任域签认方给出。

## 契约静态检查复跑（1.4）

按设计 D14 与 [TKHA-08](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>) 复核：现行工作区布局下 `WORKSPACE = ROOT.parent`、`CONTROL = WORKSPACE/'dashu-control-panel'`、`DOCS = WORKSPACE/'dashu-document'/'03-接口协议'/'02-服务 API 分册'`，`execution` 根取 `WORKSPACE`、`openspec/changes` 取 `WORKSPACE/'openspec'/'changes'`，Identity 权威稿实际读取走 `IDENTITY_PEER_FILE`；`IDENTITY_INPUT_REVIEW` 作为 `authoritative-review-contract` 契约登记值保持不变。以上属工具环境归位，不改 8 个坐标的机器稿正文与契约字段。

| 命令 | 证据等级 | 结果 | 输出摘要 |
|---|---|---|---|
| `python3 check_task_api.py` | 目录自洽（最低等级） | 通过，退出码 0 | 基础档 58/58、Worker 目标档 5/5、计量交接 11/11，合计 **74/74 项**；任务中心静态差异 **0 项**、对端静态差异 **0 项**；门禁待办 `GATE_PENDING` **11 组**独立打印；权限动作待联合登记 **8＋1＋11＋5＝25 项** |
| `python3 check_task_api.py --matrix` | 目录自洽（最低等级） | 通过，退出码 0 | 逐操作矩阵同上：74/74 项、0 静态差异、11 组 `GATE_PENDING`、25 项待联合登记权限动作 |
| `python3 generate_schedule_contract.py --check` | 目录自洽（最低等级） | 通过，退出码 0 | 「计划调度候选：**9 项**（含协调交接），不注册路由」 |

`W1 单根 JSON / WORKFLOW A14 隔离候选静态对照：0 项差异；不代表联签或全域覆盖`。以上仅为目录自洽与候选隔离的静态结论，按 D13 四级证据分级标注为最低等级；**不解除 11 组门禁、不登记 25 项权限动作、不宣称接线、联签、真实联验、压测验收或生产放行**。`docs/fixture-blockers.md` 只保留真实缺夹具与工具链阻塞，不含已消除的迁移前路径常量阻塞条目；`docs/gate-pending.md` 状态不提级。

## 静态质量门禁脚本（1.5，补记入 1.3 台账）

`scripts/check_go_quality.py` 按 04 §5 与设计 D13 只检查本变更新增／修改的手写 Go 代码（存量 53 个文件清单见 `docs/style-baseline.txt`），逐项核对 `gofmt`、≤120 列、函数 ≤80 行、简体中文有效注释 ≥30%、具名常量、表驱动 `t.Run`、禁用 `gomonkey` 与裸错误上抛。

| 验证 | 证据等级 | 结果 |
|---|---|---|
| `python3 scripts/check_go_quality.py` | 静态（最低等级） | 退出码 0，`检查 2 个 Go 文件，违规 0 项`（`gates.go`、`gates_test.go`） |
| 故意注入综合反例（`--files /tmp/task_quality_bad.go`） | 静态（最低等级） | 退出码 1，`检查 1 个 Go 文件，违规 8 项`：`gofmt 未格式化`、禁用运行时打桩依赖×2、`函数 84 行超过 80 行`、未具名业务数字常量、裸错误跨层上抛×2、中文注释 0.0% 低于 30%，均指出具体文件与行号 |
| 故意注入超长行反例（`--files /tmp/task_quality_long.go`） | 静态（最低等级） | 退出码 1，`行宽 133 超过 120 列` |

反例文件在验证后删除，不进入代码仓。脚本结论仅为开发线静态核对，不作联签、真实联验或放行证据。

## 第 2 组组合根装配证据（2.5，补记入 1.3 台账）

| 验证 | 证据等级 | 结果 |
|---|---|---|
| `go test ./... -count=1`（含 `cmd/task-host` 装配、缺配置拒绝、未装配操作、分面互斥、装配不等于放行用例） | 模拟／隔离单元 | 通过，`ok dashu-task/cmd/task-host`，其余 3 个存量包与 `internal/scheduler` 编译通过 |
| `go test -race ./...`（`TestConcurrentAssemblyPaths` 8 协程并发校验与装配） | 模拟／隔离并发 | 通过，无数据竞争报告 |
| `python3 scripts/check_go_quality.py` | 静态（最低等级） | `检查 12 个 Go 文件，违规 0 项` |

组合根测试结论：缺任一配置带已登记码与描述拒绝启动、未装配操作按 `Invalid`／`PolicyDown` 失败关闭、BFF／Worker 分面互斥、`production` 强校验通过后候选仍默认关闭且台账不提级。以上仅为开发线证据，不作联签、真实联验或生产放行。

## 第 3 组逐操作契约目录证据（3.1，补记入 1.3 台账）

`scripts/build_contract_catalog.py` 从主分册 §2／§2.1／§2.2 与 7 份仓内机器稿＋控制面交接稿 8 个静态检查坐标生成 `docs/contract-catalog.md`，未改写任何正式文档或机器稿；目录五元组为 `(method, path, operationId, 契约状态, 候选开关)`。

| 验证 | 证据等级 | 结果 |
|---|---|---|
| `python3 scripts/build_contract_catalog.py` | 目录自洽（最低等级） | 退出码 0，生成 74 行目录与 8 个坐标 |
| `python3 scripts/build_contract_catalog.py --check` | 目录自洽（最低等级） | 退出码 0：「74 项宿主操作、58 项基础档机器覆盖、8 个静态检查坐标；四类标注与 `联合评审未冻结` 标记齐全，5 项 `P0_BG_TARGET_V1` 不计第二条注册」 |
| 故意注入反例（把目录第 14 行契约状态改为「已启用」） | 目录自洽（最低等级） | 退出码 1，精确定位 `45` 行目录与来源不一致；恢复后 `--check` 复验退出码 0 |
| `python3 check_task_api.py --matrix`（3.1 复跑） | 入口阻塞 | 非零退出，`FileNotFoundError`：`dashu-workflow-engine/openapi.workflow-engine.v1.yaml`；详见 `docs/fixture-blockers.md`，不以崩溃前部分输出冒充静态结论 |

## 编码规范注释条款与门禁（用户裁决）

用户要求「常量、结构体及成员，全部要加上注释。此规则同步至编码规范中」。已在 [02 规范 04 §5](<../../dashu-document/02-约束规范/04 - 代码组织与分层规范 V1.0（评审稿）.md>) 新增「常量、结构体及成员注释」表格行，并在 `scripts/check_go_quality.py` 新增 `declaration_comments()`：逐项核对 `const` 块内每个常量、单行常量、类型声明与结构体成员是否带简体中文注释，分组注释不替代逐项注释，违规精确到文件与行号。规范改动为显式授权的单行增补，已在 `docs/conflict-register.md` 登记，非静默改写。

| 验证 | 证据等级 | 结果 |
|---|---|---|
| 首次运行新门禁 | 静态（最低等级） | 退出码 1，`检查 22 个 Go 文件，违规 70 项`，逐项列出缺失注释的常量与成员 |
| 补齐 70 处注释并 `gofmt -w` 后 | 静态（最低等级） | 退出码 0，`检查 22 个 Go 文件，违规 0 项` |
| 故意注入反例（`--files /tmp/task_comment_bad.go`） | 静态（最低等级） | 退出码 1，精确定位 `:5 常量缺少简体中文注释`、`:9 结构体成员缺少简体中文注释`；另一压行反例报 `:4 单行结构体成员须展开并逐项注释`；反例文件验证后删除 |
| `go test ./... -count=1`／`go test -race ./...`／`go vet ./...`／`openspec validate dashu-task-dev --strict`／`python3 scripts/build_contract_catalog.py --check` | 模拟／隔离／静态 | 全部通过 |

新增注释只说明业务语义与设计边界，不改变任何行为、契约字段或文档其余条款；11 组 `GATE_PENDING` 与 25 项权限动作状态不变，静态门禁通过不作联签、真实联验或放行证据。

## import 分组长期约定与门禁

用户要求「golang库、业务代码库、第三方库在import时，依次分开」。已按仓内长期约定在 `scripts/check_go_quality.py` 新增 `IMPORT_MODULE_PREFIX = "dashu-task/"`、`import_group()` 与 `import_group_issues()`：含点号的路径首段判为第三方库，业务代码库按本模块前缀识别，其余为 Golang 标准库；`import (` 块内组内不得混排、组间以空行分隔、顺序须严格递增，生产代码与测试代码同样生效。未改 04 规范正文（该文件的显式授权仅覆盖注释条款），也未改任何 Go 源码 import 块。

| 验证 | 证据等级 | 结果 |
|---|---|---|
| `python3 scripts/check_go_quality.py` | 静态（最低等级） | 退出码 0，`检查 22 个 Go 文件，违规 0 项` |
| `python3 scripts/check_go_quality.py --self-test` | 静态（最低等级） | 退出码 0，`import 分组混排`／`import 分组顺序` 两类内存反例均被检出，合规样本无误报 |
| `--files /private/tmp/task_import_bad.go /private/tmp/task_import_mixed.go` | 静态（最低等级） | 退出码 1，`task_import_bad.go:3 import 分组顺序应为 Golang 标准库／业务代码库／第三方库`、`task_import_mixed.go:3 import 分组混排，须按 Golang 标准库／业务代码库／第三方库依次分开`，另有反例目录的 `/private/tmp 模块简体中文有效注释 0.0% 低于 30%`；反例文件验证后删除 |

门禁通过只证明开发线静态自洽，不作责任域联签、真实联验或生产放行证据。

第 8 组收尾核验证据（8.1／8.3／8.4，8.2 阻塞）：8.1 六项门禁复验输出齐全：`gofmt -l .` 为空；`python3 scripts/check_go_quality.py` 输出 `检查 62 个 Go 文件，违规 0 项`（行宽 ≤120、函数 ≤80 行、简体中文有效注释 ≥30%、具名常量、结构体及成员注释、表驱动 `t.Run`、import 三组分组、禁用 `gomonkey` 全部达标）；`--self-test` 输出 2 组 import 反例均被检出、合规样本无违规；`go test ./... -count=1` 五个包全部 `ok`；`go vet ./...` 干净；`go test -race ./...` 五个包全部 `ok`；`openspec validate dashu-task-dev --strict` 输出 `Change 'dashu-task-dev' is valid`。契约静态检查复跑按 8.1 条件分支处理：`python3 scripts/build_contract_catalog.py --check`（74 项宿主操作、58 项基础档机器覆盖、8 个静态检查坐标）与 `python3 generate_schedule_contract.py --check`（9 项计划候选、不注册路由）通过，`python3 check_task_api.py --matrix` 仍因 `dashu-workflow-engine/openapi.workflow-engine.v1.yaml` 缺件 `FileNotFoundError` 非零退出，精确登记为入口阻塞与目录自洽最低证据等级，不以崩溃前部分输出冒充静态结论；25 条 `--- SKIP`、`TASK_TEST_POSTGRES_DSN`／`TASK_TEST_DATABASE_DIR`／wire／Identity 夹具与 `go1.24.0` 同条件复测未取得，见 `docs/fixture-blockers.md`。

8.3 设计侧判据核对：`docs/gate-pending.md` 新增「设计侧判据核对（8.3，逐项状态／差异／责任域）」章节，对照接口评审状态清单 5 行待决契约送审签认单（`ERR-01`／`IDEM-02`／`REV-03`／`SSE-04`／`AUD-05`）与 API 主分册 §4 联合验收五类验收域及 §4.1 目录／投影／专项通过读法，逐组输出 11 行状态、差异与责任域；`gate_design_review_test.go` 表驱动核对 11 组逐行 `GATE_PENDING`、五组送审口径、主分册读法、对端缺件阻塞与「不提级或勾选」，并断言 `CandidateRoutes()` 为空、`CandidateEnabled(CandidateA08R, true)` 仍关闭。台账状态全部 `GATE_PENDING`，无条目被提级或勾选，静态核对不写成联签、契约冻结、真实联验或放行证据。

8.4 复核：六类冲突与 11 组门禁台账状态不变（`docs/conflict-register.md`、`docs/gate-pending.md`）；`database/task_material/schema.sql` 与 `database/task_runtime/schema.sql` 每库恰一份、无别名，仓内无其他 `.sql` 文件；候选开关默认关闭、显式启用请求不改变状态，`production` 装配不等于放行由 `cmd/task-host/assembly_test.go` 断言；`dashu-document` 工作树干净，正式方案、API 主分册、02 规范与 7 份仓内机器稿＋控制面交接稿无改写；`openspec/specs/` 无 TC-01–TC-07 合并，主规格无改写（`openspec` 仓内其余改动属本变更制品与外部既有改动，不归因于本次代码交付）；`openspec status --change "dashu-task-dev"` 显示 `Progress: 4/4 artifacts complete`（proposal／specs／design／tasks 全部 `[x]`），`openspec validate dashu-task-dev --strict` 通过。无 `GATE_PENDING` 被解除，无归档前置放行声明；8.2 可重复联调入口按 `docs/fixture-blockers.md` 单列为阻塞，未勾选完成。

第 7 组授权判定边界证据（7.1–7.5）：`internal/task-authorization` 新增 `stages.go`（`Stage` 三类判定＋零值未确定、`StageFacts`／`stageDecision` 现时事实与不复用决定、`scopeIsolated` 五维逐维隔离、`refBound` 材料三字段关联）、`fail_closed.go`（`AuthorityFacts`／`authorityDecision`／`authorityBlocked`：缺失、冲突、超时、新鲜度未知、`Modes` 为 nil、`KnownGroups` 为假一律 `UnknownEvidence` 失败关闭，静态角色／空材料／本地路径／演示模式替代权威与删演示校验启用一律拒绝）、`continuation.go`（`ContinuationFacts`／`executionContinuation`：执行期身份／泳道／领取／纪元持续校验，续租不续签凭据或扩大受众，不签令牌、不新增业务表、不调用自身 HTTP、不跨模块仓储，保留原幂等与条件写，撤权后新准入立即拒绝）、`disclosure.go`（`safeReason`／`MaterialRejectionFacts`／`materialRejection`／`DisclosureFacts`／`disclosureDecision`：对象不存在／撤权／无权统一 `MaterialUnavailable`，重新判定与无令牌／密钥／敏感原文／上游详情脱敏边界）。以上为机制层不变量判定登记，不改 `admission.go` 既有值模型与 `authorization_adapter.go` 既有防腐层行为。表驱动文件：`stages_test.go`、`fail_closed_test.go`、`continuation_test.go`、`disclosure_test.go`、`authorization_bounds_test.go`，覆盖零值三态、五维作用域、材料三字段、演示模式校验登记、受众分域、统一拒绝类别与脱敏，以及 `identity_scope.go` 宿主受众与阶段同核验、`authorization_adapter.go` 范围显式复制与错误收敛、`wire.go` 三字段信封、`http.go:failure` 取码映射的源码红线。`docs/conflict-register.md` 归属类附条补入五维可信作用域、材料 `ID`／`Version`／`Digest` 三字段、`CONFIRM`／`EXECUTE`／`DEBUG`／`RELEASE` 受众分域、续租凭据边界与日志追踪响应脱敏口径。最终复验：`gofmt -l .`、`python3 scripts/check_go_quality.py`（`检查 61 个 Go 文件，违规 0 项`）与 `--self-test`、`go test ./... -count=1`（含 `internal/task-authorization`、`internal/task-coordinator`、`internal/scheduler` 等包）、`go test -race ./...`、`go vet ./...`、`python3 scripts/build_contract_catalog.py --check`、`python3 generate_schedule_contract.py --check`、`openspec validate dashu-task-dev --strict` 全部通过。真实在线验权、撤权回执、宿主独立读受众与联签仍受 `C01`／权威夹具阻塞，不以静态判定冒充通过；11 组门禁与 25 项权限动作状态不提级。

第 6 组计划调度与后台公平派发证据（6.1–6.7）：`internal/scheduler` 新增 `occurrence.go`（`OccurrenceStep` 五态、`OccurrenceFacts` 与 `occurrenceAdmission`：停用／资格双顺序、原发生键幂等、回执未知与夏令时重复触发按原键查证、换键重发与停用自动取消已受理任务封闭）、`dispatch_order.go`（`TierCapacity`／`tierCapacityStep` 两档保留位＋共享容量、`ReadinessFacts`／`readinessStep` 可领取筛选与等待保护、`QueueEntry`／`queueOrder` 按就绪时间与稳定序号排序、`FairnessFacts`／`fairnessChoice` 组织→项目→用户逐层选择、`weightedRuntime` 按执行位×实际占用时长分层加权）、`atomic_slot.go`（`SlotFacts`／`slotAdmission` 同事务、原领取键、四坐标原子锁定、锁外授权与提交复核、仅可信 `RELEASED` 释放、不按形状／缺头／验权失败切档）、`tier_assessment.go`（`TierFacts`／`tierAssessment`／`tierCorrection` 最坏允许路径／Harness 硬约束、P50/P95/P99 尾部与版本变化按重档、无法证明边界不派发、校正规则有版本且只影响后续同类任务）、`batch_pull.go`（`maxCandidateBatch`、`PullFacts`／`batchPullStep`／`candidateBatch` 稳定游标分批、超上限不拒整轮、独立容量池并行、授权失败关闭派发、不持队列锁等待远端）。以上均为机制层不变量判定登记，不建表、不开放外部事件入口、不注册候选路由；`generate_schedule_contract.py --check` 仍为「计划调度候选：9 项（含协调交接），不注册路由」。表驱动文件：`occurrence_test.go`、`dispatch_order_test.go`、`atomic_slot_test.go`、`tier_assessment_test.go`、`batch_pull_test.go`、`plan_gap_test.go`、`dispatch_concurrency_test.go`，覆盖停用竞态、分层公平、原子占位、锁档与校正、大规模候选、计划缺口登记，以及 `docs/gate-pending.md` 的独立调度库／计划待办／三类来源共用受理键缺口、EVENT 延期候选、`A08_R` 未联签不挂载、A07 原键只读查证不代替 A08 受理、`docs/conflict-register.md` 不新增第 14 逻辑库、两库 `schema.sql` 无新表、正式路由无外部事件入口；`dispatch_concurrency_test.go` 用 11 组表驱动、每组 8 个 goroutine × 32 轮在 `go test -race` 下核对并发领取与公平状态重启恢复。`docs/gate-pending.md` 已登记「容量／权重／等待阈值待真实压测冻结；单任务 P0-BG 通过不替代多用户压测」，无压测条目被提级。最终复验：`gofmt -l .`、`python3 scripts/check_go_quality.py`（`检查 52 个 Go 文件，违规 0 项`）与 `--self-test`、`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/build_contract_catalog.py --check`、`python3 generate_schedule_contract.py --check`、`openspec validate dashu-task-dev --strict` 全部通过；真实多用户压测、在线授权与独立容量池联验仍为 `REL-05`／`BG-M04` 与夹具阻塞项，内存并发不作真实压测、联签或放行证据。11 组门禁与 25 项权限动作状态不提级。

第 5 组并发表驱动与组内覆盖证据（5.6）：`claim_recovery_concurrency_test.go` 用 10 组表驱动 `t.Run` 子测试、每组 8 个 goroutine × 32 轮，在 `go test -race` 下核对旧纪元围栏与指令不放行、同键重复回执读回、同键异参 `409002`、保守窗口内续租、迟到回执封闭、取消与恢复串抢、`SAFE` 恢复准入、执行绑定受众与五类事实接纳十条纯判定路径无共享可变状态、无越权或串抢结论；`TestClaimRecoveryGroupCoverage` 逐项核对两处领取序号判定、`recoveryVerdict`、`storedResultReadback`、`executionBindingRead`、两处 `resultReportAdmission` 的生产接线，`stateBegin`／`workerLock` 命令串行，五份组内表驱动文件与 `docs/fixture-blockers.md` 的真实联库夹具阻塞登记。第 5 组测试文件：`claim_readiness_test.go`、`recovery_verdict_test.go`、`claim_recovery_bounds_test.go`、`execution_binding_read_test.go`、`result_report_admission_test.go`、`claim_recovery_concurrency_test.go`。最终复验：`gofmt -l .`、`python3 scripts/check_go_quality.py`（`检查 40 个 Go 文件，违规 0 项`）与 `--self-test`、`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/build_contract_catalog.py --check`、`openspec validate dashu-task-dev --strict` 全部通过；真实联库领取、恢复事务串抢与迟到回执仍为 `docs/fixture-blockers.md` 阻塞项，内存并发不作真实压测、联签或放行证据。11 组门禁与 25 项权限动作状态不提级。

第 5 组结果报告与接纳分离证据（5.5）：`claim_recovery_bounds.go` 的 `ResultReportFacts` 分列报告结果／非空确切 `proof_ref`／六位失败码／执行终止／真实调用／计量／现纪元／确切成果版本／报告边界／员工读路径／租约／同键摘要；`resultReportAdmission` 依次拒绝员工列表读路径代替接纳、越过报告边界、失租与同键异参、首次成功缺确切 Ref、成功或取消携带失败码、`FAILED` 缺六位失败码、未知报告状态及五类权威事实任一缺失；`validFailureCode` 只接受已登记六位异步错误码，另登记 `outcomeCancelled` 以区分取消终态报告与失败报告。`resultReportAdmission` 已接入 `results.go:Complete` 与 `worker_results.go:Complete` 两处 `proof.Verified` 接纳分支（在租约围栏之后、状态推进之前），只接收已由 `ResultEvidence`／`VerifyWorkerResult` 核对的权威事实，行为不变；`RECONCILING` 报告路径不进入接纳判定。`result_report_admission_test.go` 表驱动覆盖 7 组六位码边界、18 组接纳边界，以及两处完成入口的报告只是报告／成果权威验权／现纪元与租约围栏／未决 `RECONCILING`／结果持久登记、`resultHTTP` 严格解码、`validResult` 仅 `FAILED` 传失败码与六位边界、员工列表读路径不写接纳事实且不调用接纳判定、`taskReadAuthority.Confirm` 失败关闭的源码红线。复验：`gofmt -l .` 空、`python3 scripts/check_go_quality.py`（`检查 39 个 Go 文件，违规 0 项`）与 `--self-test`、`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/build_contract_catalog.py --check`、`openspec validate dashu-task-dev --strict` 全部通过。真实执行终止、计量结算与成果版本权威联验仍受 `TASK_TEST_POSTGRES_DSN`／权威夹具阻塞，不以静态判定冒充通过；11 组门禁与 25 项权限动作状态不提级。

第 5 组执行绑定与锁定配置受众证据（5.4）：`claim_recovery_bounds.go` 的 `ExecutionBindingFacts` 分列独立受众／`CONFIRM`／`EXECUTE` 阶段／设备证明／执行坐标请求／锁定发布代次／原 `accept_before`／按形状选 `PILOT`，`executionBindingRead` 依次核对 `verifyAudiencePhase`、按形状切档拒绝、`CONFIRM` 越界读 `EXECUTE` 坐标返回 `Forbidden`、`EXECUTE` 缺设备证明或只读验真凭据冒充执行接通返回 `Unauthorized`、锁版或 `accept_before` 重算返回 `PolicyDown`，不以最新配置或最新登记改绑在途 `run_key`。`executionBindingRead` 已接入 `worker_http.go:recoveryConfig` 的锁定配置读回成功路径（在 `b.Config != ref` 冲突核对之后），行为不变。`execution_binding_read_test.go` 表驱动覆盖 12 组受众／阶段／设备证明／锁版边界与三类反例，并用源码红线核对 `identity_scope.go` 受众阶段常量、`endpoint` 同时核验、`configHTTP` 的 `EXECUTE`／`CONFIRM` 分支与不按形状切档、`recoveryConfig`／`recoveryBinding` 各自独立受众、`workerConfigReadAction`／`workerBindingAction` 独立动作、`executionReadAdapter` 设备传输证明、`readExecution` 原四元组与 `context.WithDeadline(ctx, c.Expires)` 及 `Confirm` 现时阻断、`ReadExecutionConfig` 锁版代次、`readCurrent` 现时任务状态与租约、`decodeCurrentBounds` 发布摘要／有效期／能力精确匹配。复验：`gofmt -l .` 空、`python3 scripts/check_go_quality.py`（`检查 38 个 Go 文件，违规 0 项`）与 `--self-test`、`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/build_contract_catalog.py --check`、`openspec validate dashu-task-dev --strict` 全部通过。真实设备证明、宿主独立受众与发布代次联验仍受 `C01`／权威夹具阻塞，不以静态判定冒充通过；11 组门禁与 25 项权限动作状态不提级。

第 5 组保守租约与原键读回证据（5.3）：新增 `internal/task-coordinator/claim_recovery_bounds.go`，集中 `leaseBasisLeadSeconds`／`renewGraceSeconds` 具名常量、`LeaseStep` 三态（`RENEW`／`SEAL`／`UNDECIDED`）、`renewalWindow`（`expires_at−90s` 保守基准、基准后 `10s` 最迟续租）、`leaseReceiptDecision`（仅落在保守窗口且旧保护期可完成门禁更新才续租，其余立即按原围栏封闭，迟到成功回执不续活出站、不重计、不补发追赶）、`StoredReceiptFacts`（现时查证权／原动作授权／原命令键／原报文摘要／原回执可解码／原坐标／恢复写权分列）与 `storedResultReadback`（同键异参 `KeyConflict`(`409002`)、查证权或原键缺失失败关闭、旧租约失效不恢复写权）。`storedResultReadback` 已接入 `results.go:stateReplay`，替换散落的字面量条件，行为不变；`acceptance_decision_test.go` 与 `idempotency_contract_test.go` 的源码红线同步改为核对集中判定坐标，未放宽断言。`claim_recovery_bounds_test.go` 表驱动覆盖保守窗口常量、9 组迟到回执收口、9 组原键读回边界，以及 `stateReplay` 现时查证权／原坐标／不改写回执／不补发事件、`claimReplay` 与 `worker.go:replay` 原键查证与 `409002`、两处续租的现时未到期与数据库围栏、续租不重计事件、两处 `INSERT INTO task_runtime.results` 已持久处理事实、带码 `Fault = 409002` 的源码红线。文件另登记 `executionBindingRead`／`validFailureCode`／`ResultReportFacts`／`resultReportAdmission`，供 5.4／5.5 接线与测试使用，本组不宣称其已完成。复验：`gofmt -l .` 空、`python3 scripts/check_go_quality.py`（`检查 37 个 Go 文件，违规 0 项`）与 `--self-test`、`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/build_contract_catalog.py --check`、`openspec validate dashu-task-dev --strict` 全部通过。真实续租回执迟到、重启查证与旧租约失效收口仍受 `TASK_TEST_POSTGRES_DSN`／权威夹具阻塞，不以静态判定冒充通过；11 组门禁与 25 项权限动作状态不提级。

第 5 组恢复裁决与 SAFE 恢复事务证据（5.2）：新增 `internal/task-coordinator/recovery_verdict.go`，集中 `RecoveryVerdict` 三态（`WAIT`／`UNKNOWN`／`SAFE`）、`recoveryVerdict`（WAIT 携带引用视为伪造停止证据、UNKNOWN／SAFE 缺确切引用或未知状态返回已登记 `PolicyDown`）、`RecoveryFacts`（证据／隔离／任务状态／授权／容量／取消意图／同事务／epoch 推进／新委托／原键与 journal／计量事实分列）与 `recoveryAdmission`（换键补发／清空 journal／零用量先失败关闭；UNKNOWN 与取消争抢仍进 `RECONCILING`；SAFE 事实齐备才准入）。`recoveryVerdict` 已接入 `worker.go:take` 的恢复事务分支，替换散落的字符串三态判断，行为不变。`recovery_verdict_test.go` 表驱动覆盖 9 组裁决与 16 组准入边界（调用方自行解除限制被拒、WAIT 不证明失败、UNKNOWN 不证明未执行、复用旧委托／沙箱被拒），以及 `worker_recovery_holds` 保留、同事务退役旧领取与创建新领取、`epoch = old.Epoch + 1`、`BootstrapWorker` 新委托、`s.permit` 容量授权复核、`stateBegin` 取消命令串行锁的源码红线。真实权威隔离与恢复事务仍受 `TASK_TEST_POSTGRES_DSN`／Identity 夹具阻塞，不以静态判定冒充通过。命令结果见下方复验行。

第 5 组领取唯一性与 READY 分层证据（5.1）：新增 `internal/task-coordinator/claim_readiness.go`，集中 `eventStarted`／`eventProgress`／`firstEventSequence`／`firstProgressNumber`／`stageReady` 具名常量、`claimLeaseFence`（租约有效维持围栏、到期且证据未就绪保留领取、证据就绪只开放权威查证，不自动退役／不释放执行位）、`claimEventSequence`（领取内独立编号空间，`STARTED` 固定 `1`、`PROGRESS` 从 `2` 起连续）与 `instructionStep`（领取确认 → `STARTED` 核验 → `READY`／当前授权／租约齐备才提交用户指令）。`claimEventSequence` 已接入 `results.go:RecordEvent` 与 `worker_results.go:RecordEvent` 两处生产判定，替换原有内联序号条件，行为不变。`claim_readiness_test.go` 表驱动覆盖 4 组租约围栏、9 组序号边界、8 组指令提交分层，以及 `database/task_runtime/schema.sql` 的 `uk_claims_one_current_task_claim` 部分唯一索引、`currentForWrite` 纪元／领取／租约围栏、两处集中序号判定、`READY` 不进公开 `Task.status` 枚举、无删除领取行的源码红线。真实联库领取、旧纪元续租与事件上报仍受 `TASK_TEST_POSTGRES_DSN` 与夹具阻塞，不以静态判定冒充通过。命令结果见下方复验行，11 组门禁与 25 项权限动作状态不提级。

第 4 组完成口径（用户授权自行裁决）：4.3–4.7 勾选指开发线「机制层不变量判定登记 + 表驱动／并发隔离测试 + 源码红线」已实现并通过，符合设计 D15「只交付机制层不变量与开发线静态／隔离证据」；新增判定函数除 `acceptanceReadCoordinate` 接入 `http.go:startHTTP` 外均为开发线判定登记，不被生产事务调用，不宣称已实现权威事务、真实核对或宿主受众级读权。真实受理事务复核、停止确认与计量结算、审批权威一次续办、成果域接纳短事务、宿主独立读受众、联库并发终态竞争分别受 `TASK_TEST_POSTGRES_DSN`／权威夹具与 `C01`／`C02_WINDOW`／`A14_FREEZE`／`A14_ACTION_1` 门禁阻塞，按 `tasks.md` 头部约束属后续验收类适用项（8.2／8.3），不在本组勾选范围，也不以静态判定冒充通过。正式契约口径复核后已按控制面协议 §34 的 `Flow` 字段、主分册 `TaskAccepted` 的 `QUEUED|ACCEPTED`、`AcceptanceId` 与「幂等键等于原 ID」修正开发线形状，不改写正式文档、不提级任何门禁。

第 4 组并发与终态竞争证据（4.7）：`lifecycle_concurrency_test.go` 用 5 组表驱动 `t.Run` 子测试、每组 8 个 goroutine × 32 轮，在 `go test -race` 下核对受理回执坐标、取消三事实、一次续办、成果接纳决定与未知查证五条纯判定路径无共享可变状态、无越权或串抢结论；同文件表驱动核对 `stateBegin` 命令先于根任务串行、`accept` 同键事务锁与原键查证、`updateState` 快照原子推进与操作状态同步，以及 `docs/fixture-blockers.md` 的真实联库并发夹具阻塞登记。第 4 组测试文件：`preview_admission_test.go`、`lifecycle_identity_test.go`、`acceptance_receipt_test.go`、`cancellation_facts_test.go`、`continuation_intent_test.go`、`acceptance_decision_test.go`、`lifecycle_concurrency_test.go`。最终复验：`gofmt -l`、`python3 scripts/check_go_quality.py`（含 `--self-test`）、`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/build_contract_catalog.py --check` 与 `openspec validate dashu-task-dev --strict` 全部通过；真实联库并发受理与终态竞争仍为 `docs/fixture-blockers.md` 阻塞项，内存并发不作真实压测、联签或放行证据。11 组门禁与 25 项权限动作状态不提级。

第 4 组成果接纳决定证据（4.6）：新增 `internal/task-coordinator/acceptance_decision.go`，集中 `acceptanceID`（服务端按原结果命令键与规范化摘要生成，取 `AcceptanceId`／幂等键字符集的 `acceptance_` 稳定标识，拒绝自填／畸形坐标）、`AcceptanceFacts`（精确版本保护回执、现纪元、取消、决定有效期、网关 `CLOSED` 集合核对、计量快照、确切 `proof_ref`、已完成终态、未知、账本复制分列）与 `acceptanceOutcome`（未知／已完成／复制账本 → `HOLD`；事实不全或错绑 → `CLOSED_WITHOUT_ACCEPTANCE`；齐备 → `ACCEPTED`）。`acceptance_decision_test.go` 表驱动覆盖 5 组标识生成与稳定性、15 组接纳决定边界（空集合也核对、错绑不接纳、重放不改写终态），以及 `results.go:Complete` 报告只是报告、`VerifyResult` 证据核对、`stateReplay` 同键异参冲突与原快照沿用、候选不注册路由的源码红线。真实成果域接纳短事务仍受 `A14_FREEZE`／`A14_ACTION_1` 门禁与 PostgreSQL 夹具阻塞，不以静态判定冒充通过。命令结果见下方复验行。

第 4 组一次续办证据（4.5）：新增 `internal/task-coordinator/continuation_intent.go`，集中 `actionTaskContinue` 具名动作常量、`SubmissionIntent`（同轮意图／当前阶段／确切获准版本／当前办理资格／旧待办关闭／旧审批不可决策／决议新鲜度／原运行标识分列）、`continuationVersionMatches` 与 `continuationOutcome`（原等待仍在只推进已确认的原 `run_id`，一次有效续办，其余保持 `StepHold`）。`service.go` 两处 `"task.continue"` 字面量收敛为该常量；`continuation_intent_test.go` 表驱动覆盖 14 组续办组合与重复判定、候选显式启用仍关闭／`CandidateRoutes()` 为空，以及 `checkContinuation` 确切版本与成果权威、`accept` 同轮唯一键域、试点隔离续改入口、路由范围不含 W1／W3 的源码红线。W3 活动分支消费与 W1 增量为 `GATE_PENDING`，本组不启用；真实审批权威与联库一次续办仍受夹具阻塞，不以静态判定冒充通过。命令结果见下方复验行。

第 4 组取消三事实证据（4.4）：新增 `internal/task-coordinator/cancellation_facts.go`，集中 `CancellationFact` 三态（零值 `FactUnknown` 不误放行）、`CancellationFacts`（执行方已停止／任务取消终态／计量已结算／用量已知分列）、`cancellationOutcome`（三事实均确认且用量已知才给 `CANCELLED`，执行事实未决进 `RECONCILING`／`CANCEL_REQUESTED`）、`cancellationSettlement`（未知用量返回已登记 `Unknown` 码，不按零结算）、`workflowDispatchCoordinate`（按原任务与原尝试的派发事实键坐标，非 HTTP 入口）。`cancellation_facts_test.go` 表驱动覆盖 7 组三事实组合、5 组结算边界、4 组原尝试坐标，以及 `results.go:Cancel` 先验权与取消请求中只收口、`cancellationState` 非 Harness 不查领取历史、`currentForWrite` 取消后不新写副作用、`recordDispatchSQL` 按最高尝试序号且状态集合不含 `CANCEL_REQUESTED` 的源码红线。真实停止确认与计量结算仍待 PostgreSQL／权威夹具，不以静态判定冒充通过；11 组门禁与 25 项权限动作状态不提级。命令结果见下方复验行。

第 4 组受理回执与操作查询分离证据（4.3）：新增 `internal/task-coordinator/acceptance_receipt.go`，集中 `acceptanceReadCoordinate`（完整可信 202 校验标识不互换、非终态、`Location` 指向操作权威查询入口，并给出按原 `task_id` 直读的唯一坐标）、`unknownVerification`（获权原操作 → 窗口内原键原报文 → 未决的三态判定）、`flowCreation`（`201 + Flow` 已创建实例定位，不另造回执字段）及 `actionOperationRead`／`actionTaskRead`／`statusQueued`／`statusAccepted` 具名常量；`http.go:startHTTP` 应答前先核对完整回执坐标，`service.go:GetOperation` 与受理重放改用独立读动作常量，先验后读。`acceptance_receipt_test.go` 表驱动覆盖 10 组完整回执／`SUCCEEDED` 等终态／`Location` 错指、10 组未知查证顺序与窗口未知／届满／换键／异参保持未决、201 + Flow 实例定位与开放式受理回执分离，以及独立读权、应答体不展示执行完成、不挂流程入口的源码红线。真实 `startFlow` 内部受理、绑定与丢回执恢复仍待联签，已在 `docs/gate-pending.md` 单列；`C02_WINDOW` 未解除，可信窗口内原键原报文查证仅为判定结论，不执行查证、不开放窗外查证或新入口。`getTaskOperation` 独立读权落在应用动作 `task.operation.read` 与现时验权，宿主独立读受众仍待 `C01` 确认，不新增凭据档案。命令结果见下方复验行，静态与隔离证据不提级为联签、真实联验或放行。

第 4 组标识与状态机证据（4.2）：`lifecycle_identity_test.go` 表驱动核对 `TaskFilter.valid()` 的十状态目标枚举、`terminal()`／`liveTask()` 边界、`WAITING_EXTERNAL` 与 `RECONCILING` 不混淆，以及 `run_key=(task_id,attempt_id,claim_id,epoch)` 与五类标识不互换、旧纪元迟到事件不改写终态、仅凭 `task_id` 被拒的静态口径。`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/check_go_quality.py`（`检查 22 个 Go 文件，违规 0 项`）与 `openspec validate dashu-task-dev --strict` 通过；真实并发终态竞争仍待 PostgreSQL 夹具，不以静态断言冒充通过。

第 4 组预览受理证据（4.1）：沿用 `service.go` 的 `preview`／`acceptPreview`／`confirmAdmission`／`commitAdmission`，未改任务运行库结构。`preview_admission_test.go` 表驱动核对预览摘要随事实变化、预览只写 `previews` 且 `ON CONFLICT DO NOTHING`、同预览唯一消费、受理复核顺序与五类写入在单一事务恰好提交一次；三类反例（同预览重复建单、受理复核失败、摘要变化）的拒绝口径齐全，真实联库复核仍受 `TASK_TEST_POSTGRES_DSN` 阻塞。`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/check_go_quality.py`（`检查 21 个 Go 文件，违规 0 项`）与 `openspec validate dashu-task-dev --strict` 通过。

第 3 组依赖失败关闭与组内测试（3.6／3.7）：`dependency_failure_test.go` 表驱动核对 `authorityError` 对裸错误／超时／已登记码／跨层包装的带码带描述失败关闭，以及假空页、未知计数为零、依赖故障伪装队列确空、按报文形状切档、并挂双处理器五类反例；候选路径不在 `cmd/task-host/assemble.go` 与 `internal/task-private/bff.go`，11 组候选仍 `GATE_PENDING`、默认关闭、`CandidateRoutes()` 为空。`catalog_contract_test.go` 用逐行 `t.Run` 复验 `docs/contract-catalog.md` 的 74 行五元组、四类标注与冻结标记、8 坐标、候选开关与 `P0_BG` 替位。第 3 组测试文件：`wire_contract_test.go`、`identity_scope_test.go`、`idempotency_contract_test.go`、`decoding_contract_test.go`、`dependency_failure_test.go`、`catalog_contract_test.go`，另有 `scripts/build_contract_catalog.py --check`。最终复验：`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/check_go_quality.py`（`检查 20 个 Go 文件，违规 0 项`）与 `openspec validate dashu-task-dev --strict` 全部通过；`check_task_api.py` 仍受对端缺件阻塞，不作目录自洽结论之外的证据等级。11 组门禁与 25 项权限动作状态不提级。

第 3 组严格解码（3.5）：沿用 `http.go` 的 `scan`／`decode`／`fields`、`events.go` 的有界水位续读与 `model.go:normalizeSelections` 的 `resource_ref.id` 判重，未改正式字段与机器稿。`decoding_contract_test.go` 表驱动覆盖重复键、大小写别名、未知字段、`null` 必填、尾部值、内容类型、超深嵌套、超限载荷、旧游标／越界序号／分页上限，以及 `after_sequence=0` 合法与 `409001` 水位续读口径；`null` 必填由字段守卫拒绝、依赖缺失先按 `PolicyDown` 失败关闭，二者均不推进业务写入。`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/check_go_quality.py`（`检查 18 个 Go 文件，违规 0 项`）与 `openspec validate dashu-task-dev --strict` 通过。

第 3 组幂等键域（3.4）：沿用 `service.go`／`results.go`／`claims.go`／`worker.go`／`worker_results.go` 既有 `(tenant, environment, employee, action, command_key)` 键域与 `digest` 规范化摘要，未新增第二套幂等框架、未改任务运行库结构。`idempotency_contract_test.go` 表驱动核对五元组逐维隔离、`keyPattern` 边界、先验权在查证之前、同键同参原回执、同键异参 `KeyConflict`(`409002`)、换键重放与三类未知用例的原对象／原键查证口径；`TASK_REPLAY_CHILD` 与 PostgreSQL 夹具下的真实新进程重放仍属 `docs/fixture-blockers.md` 的阻塞项，不以静态断言冒充通过。`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/check_go_quality.py`（`检查 17 个 Go 文件，违规 0 项`）与 `openspec validate dashu-task-dev --strict` 通过，门禁状态不提级。

第 3 组可信身份链（3.3）：`internal/task-coordinator/identity_scope.go` 集中 `trustedScope`（五维可信作用域只取已验真 `Principal`）、`rejectSelfReported`（自报身份／受众／`action` 旧报文入口拒绝）、`verifyAudiencePhase`（宿主受众与 `CONFIRM`／`EXECUTE` 同时核验）、`inputPurposePairs`／`verifyInputPurpose`（`DEBUG`／`RELEASE` 联评设计值静态分域登记，不作运行时受众登记）；`http.go` 的 `endpoint` 接入三处守卫。`identity_scope_test.go` 表驱动覆盖四类反例：`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/check_go_quality.py`（`检查 16 个 Go 文件，违规 0 项`）与 `openspec validate dashu-task-dev --strict` 通过。以上不注册候选路由、不补造字段、不提级门禁。

第 3 组公共线规（3.2）：`internal/task-coordinator/wire.go` 集中 `PublicWire`（唯一 `X-Request-ID`、`no-store`、405 协议层无正文与 `Allow`）、`created`／`accepted`（201/202 的 `Location`），`response` 集中 401 的 `WWW-Authenticate` 与三字段信封；`cmd/task-host/assemble.go` 用 `tasks.PublicWire` 包装唯一宿主入口。`internal/task-coordinator/wire_contract_test.go` 表驱动 `t.Run` 核对已登记码与 `floor(code/1000)==HTTP`、五类降级反例、公共头与 201/202 `Location`；`go test ./... -count=1`、`go test -race ./...`、`go vet ./...`、`python3 scripts/check_go_quality.py`（`检查 14 个 Go 文件，违规 0 项`）与 `openspec validate dashu-task-dev --strict` 全部通过。405 按公共约定不自行登记 405 编号、无正文；202 仍只表示持久受理。以上仅为开发线静态与隔离测试证据，不提级为联签、真实联验或放行。

目录统计：基础档 58／Worker 目标档 5／计量交接 11；四类契约标注为原评审迁移 37 项、新私有候选 7 项、公开投影候选 3 项、兼容／延期评估 2 项，`联合评审未冻结` 冻结标记 3 项、其他评审／交接登记 22 项；候选开关 ID 全部取自 `internal/task-coordinator/gates.go` 的 11 组，状态恒为 `GATE_PENDING`，台账级 `A0_COVERAGE`／`A14_ACTION_1`／`C02_WINDOW` 不逐行绑定。`P0_BG_TARGET_V1` 五项与基础档同方法、同路径、同 `operationId`，基础档唯一注册数仍为 58，不计作第二条注册。以上只为目录登记与静态自洽，**不注册候选路由、不生成生产客户端、不宣称协议冻结、联签、真实联验或生产放行**；11 组门禁与 25 项权限动作状态不提级。

## 收口复验（对端稿恢复、冻结工具链复核与两库 DDL 加载，2026-12-31）

本轮为「完成所有工作」收口复验，只登记可自主取得的事实，不改契约、不改测试断言、不勾选 8.2、不提级门禁。

| 命令／动作 | 证据等级 | 结果 |
|---|---|---|
| 由 `dashu-workflow-engine` 仓 `1e6566e^` 按字节恢复 `openapi.workflow-engine.v1.yaml`（SHA-256 `b2034f69ba0e89a7f8475286d2ac8fc54f723e1e0ae029e8589f091f691af97e`，提交 `c41fb01`） | 工具环境修复 | 与历史原稿一致，非新造稿；不改双档对照口径与 7 份仓内机器稿 |
| `python3 check_task_api.py` / `--matrix` | 目录自洽（最低等级） | 退出 0；74/74 项（58/58、5/5、11/11）、任务中心静态差异 0 项、对端静态差异 0 项、11 组 `GATE_PENDING`、25 项待联合登记权限动作 |
| `python3 scripts/build_contract_catalog.py --check` | 目录自洽 | 通过：74 项宿主操作、58 项基础档机器覆盖、8 个静态检查坐标、四类标注齐全 |
| `python3 generate_schedule_contract.py --check` | 目录自洽 | 9 项计划候选、不注册路由 |
| `python3 scripts/check_go_quality.py` / `--self-test` | 静态 | 检查 62 个 Go 文件违规 0 项；2 组 import 反例均检出、合规样本无违规 |
| `GOTOOLCHAIN=go1.24.0 go test ./... -count=1` / `go vet ./...` / `go test -race ./...` | 同版本 amd64 复核 | `go1.24.0 darwin/amd64`，5 个包全部 ok，vet 干净、race 全通过；`gofmt -l .` 为空。**arm64 原生同条件复测仍未取得**，不以本行冒充 |
| `openspec validate dashu-task-dev --strict` | 静态 | `Change 'dashu-task-dev' is valid`；`openspec list` 仍为 45/46 |
| 一次性 PostgreSQL 19.0（`/tmp` 临时集群，`pg_ctl stop -m fast` 并清理）加载两库 `schema.sql` | **真实组件集成（仅 DDL 加载层）** | 两库 `-v ON_ERROR_STOP=1` 均加载成功；`task_runtime` 13 张表、`task_material` 1 张表，两库互不出现对方 Schema，运行库库内外键 21 条、无跨库对象 |
| `TASK_TEST_POSTGRES_DSN` 下 `go test -run '^TestPostgresTaskAcceptance$'` | 阻塞（非通过） | `open ../../schema/001_task_runtime.sql: no such file or directory`；现行仓只有 `database/<库名>/schema.sql`，工作区根无统一 `database/`，联库用例所需迁移／授权脚本目录属结构性缺件，不复制基线改路径、不改测试断言 |

结论：本轮消除了「对端 BASELINE 稿缺件」与「静态契约入口不可复跑」两项阻塞，补得同版本 amd64 门禁复核与两库 DDL 层真实组件证据；8.2 的正式管理接口注册回读、真实回执、七类边界、复测收尾与四级报告仍未执行，`tasks.md:71` 保持未勾选。25 条 `--- SKIP`、11 组 `GATE_PENDING`、25 项权限动作、`REL-05`／`BG-M04` 与后台多用户压测状态不提级，静态结论不作联签、契约冻结、真实联验或生产放行证据。
