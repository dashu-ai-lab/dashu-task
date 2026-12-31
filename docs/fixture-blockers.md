# 测试夹具边界与外部条件登记（2026-12-31）

变更 ID：`dashu-task-dev`。按 [TKHA-07](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>)／[TKHA-08](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>)、设计 D13 与四级证据分级，把 `t.Skip` 与缺失夹具**精确登记为阻塞**，不以 `t.Skip` 当作通过，不伪造夹具、不改写 `database/<库名>/schema.sql`、不改写 7 份仓内机器稿与控制面交接稿，也不改 02 规范 §1 与归档设计正文。本文件不作联签、真实联验或放行证据。

## 登记口径

- 2026-12-31 `go test ./... -count=1 -v` 采集到 25 条 `--- SKIP`；按设计 D13 均属**阻塞／模拟级缺失，未验证**，不计入通过证据。
- 证据等级按 04 §3.1 四级口径标注；缺条件时精确跳过并登记阻塞与等级，不以其他 Go 版本结果冒充 `go1.24.0` 同条件复测。
- 约束规范 04 §5 只作用于本变更新增／修改的手写 Go 代码；开工前 53 个存量 Go 文件清单见 `docs/style-baseline.txt`。
- `check_task_api.py` 的迁移前路径常量已按设计 D14 修复并复跑，属于**已消除的工具环境阻塞**，不再列入本文件；3.1 复跑时发现的**对端 BASELINE 稿缺件**已由 `dashu-workflow-engine` 仓版本历史恢复并复跑通过，亦属已消除阻塞，见下节；1.4／3.1 当时的历史结论不改写。

## 外部条件与环境变量

| 条件 | 用途 | 当前状态 |
|---|---|---|
| `TASK_TEST_POSTGRES_DSN` | 一次性 PostgreSQL，供真实联库受理／领取／恢复／后台派发用例 | 本轮已在 `/tmp` 起过一次性 PostgreSQL 19.0 并加载两库 `schema.sql`（详见下节），但联库用例仍因**迁移脚本目录结构性缺件**失败；25 条用例中的 PostgreSQL 组仍精确跳过，不以改路径冒充通过 |
| `TASK_TEST_DATABASE_DIR` | 迁移／授权脚本目录，与两库 `schema.sql` 对齐的可复验夹具 | 未提供，不以仓内基线直接改路径假装通过 |
| `TASK_BOUNDS_WIRE_{CA,CERT,KEY}_FILE`、`TASK_BOUNDS_WIRE_ORIGIN`、`TASK_BOUNDS_WIRE_PHASE` | 执行边界专用 mTLS 与对端地址／阶段 wire fixture | 未提供，`TestExecutionBoundsPrivateWire` 跳过 |
| `TASK_METERING_WIRE_{CA,CERT,KEY}_FILE`、`TASK_METERING_WIRE_ORIGIN` | 计量交接私有线规 wire fixture | 未提供，`TestMeteringPrivateWire` 跳过 |
| `WORKER_COORDINATION_WIRE_FIXTURE`、`WORKER_EXECUTION_READ_WIRE_FIXTURE`、`WORKER_TASK_EXECUTION_READ_FIXTURE` | Worker／Identity 执行读回与协调对端夹具 | 未提供，对应 fixture 与进程用例跳过 |
| `TASK_REPLAY_CHILD` | 新进程回执重放子进程入口 | 仅子进程模式可用，`TestTaskReceiptInFreshProcess` 在主进程跳过 |
| 冻结工具链 `go1.24.0` | 与总体方案 V3.5 一致的五项门禁同条件复测 | 本机默认 `go1.27.5 darwin/arm64`；本轮取得缓存的 `go1.24.0 darwin/amd64` 同版本复核（五项门禁全通过，见 `docs/evidence-baseline.md`），**arm64 原生同条件复测仍未取得**，不以 amd64 结果冒充 |

## 已消除的对端缺件与仍存的结构性缺件（3.1／8.2 复跑）

| 条件 | 用途 | 当前状态 |
|---|---|---|
| `dashu-workflow-engine/openapi.workflow-engine.v1.yaml` | `check_task_api.py` 的 `check_workflow_peers` 按 `BASELINE` 档读取，与 `openapi.workflow-engine.target.v1.yaml` 成对核对原绑定 | **已消除**：该稿在 `1e6566e`「按正式九项契约重建宿主实现」时被连旧综合工程实现一并删除；本轮由 `dashu-workflow-engine` 仓 `1e6566e^` 版本历史按字节恢复（SHA-256 `b2034f69…91af97e`，与历史原稿一致，非新造稿），提交 `c41fb01` |
| 迁移／授权脚本目录 `schema/001_task_runtime.sql`、`schema/002_task_claims.sql`、`schema/grant_*.sql`、统一根 `database/` 与 `grants/` | `service_test.go` 的 `fixture`／`baselineFixture`／`testDatabaseSQL` 依赖的迁移前拓扑夹具 | **仍存**：现行仓只有 `database/<库名>/schema.sql`，工作区根无 `database/`；即使提供 `TASK_TEST_POSTGRES_DSN`，`TestPostgresTaskAcceptance` 仍以 `open ../../schema/001_task_runtime.sql: no such file or directory` 失败。按口径不复制仓内基线改路径、不改写测试断言，由数据／规格责任域给出适配现行两库结构的迁移脚本目录 |

恢复后复跑结论：`python3 check_task_api.py` 与 `--matrix` 均退出 0，输出「W1 单根 JSON / WORKFLOW A14 隔离候选静态对照：0 项差异」「目录/OpenAPI 74/74 项」「任务中心静态差异 0 项」「对端静态差异 0 项」「门禁待办 GATE_PENDING 11 组」，权限动作 8＋1＋11＋5＝25 项；与 D14 上午修复路径常量后的结论一致。`python3 scripts/build_contract_catalog.py --check`（74 项宿主操作、58 项基础档机器覆盖、8 个静态检查坐标）、`python3 generate_schedule_contract.py --check`（9 项计划候选、不注册路由）、`python3 scripts/check_go_quality.py` 与 `--self-test` 均通过。以上仅为目录自洽与候选隔离的最低证据等级；11 组 `GATE_PENDING`、25 项权限动作、`REL-05`／`BG-M04` 状态不变，静态入口恢复不得用来解除门禁或宣称联签、真实联验、生产放行。

## 25 条 SKIP 用例清单（按包内顺序）

`internal/task-coordinator`：`TestPostgresBackgroundDispatchGrants`、`TestPostgresBackgroundDispatchCapacity`、`TestPostgresModelAuthorization`、`TestPostgresModelAuthorizationWithWorker`、`TestPostgresLocalClaims`、`TestExecutionBoundsPrivateWire`、`TestMeteringPrivateWire`、`TestPostgresLivePricingPinsPreviewAndSubmission`、`TestPostgresTaskPreflightRechecksBeforeAcceptance`、`TestPostgresTaskResults`、`TestPostgresResultsUpgrade`、`TestTaskReceiptInFreshProcess`、`TestPostgresContinuationWire`、`TestPostgresTaskPanelList`、`TestPostgresProtectedTaskList`、`TestPostgresMaterialWithdrawalBlocksAdmission`、`TestPostgresTaskOriginAdmission`、`TestPostgresTaskAcceptance`、`TestWorkerExecutionReadAgainstIdentityFixture`、`TestPostgresExecutionReadAgainstIdentityProcess`、`TestIdentityWorkerRuntimeAgainstIdentityFixture`、`TestPostgresRuntimeAuthorization`、`TestPostgresWorkerClaims`、`TestPostgresDebugAcceptance`、`TestPostgresDebugAcceptanceRollback`。

## 8.2 可重复联调入口阻塞（留待最后统一联调）

按本轮「先开发代码，最后统一联调」的顺序，8.2 的正式管理接口注册与回读、前置流程真实回执、正常／无权／撤权／旧纪元／重复／未知回执／依赖故障边界及复测收尾**未执行、不勾选完成**。本轮已补齐可自主完成的前置：对端 BASELINE 稿恢复后静态契约入口可用；用一次性 PostgreSQL 19.0（`/tmp` 临时集群，跑完 `pg_ctl stop -m fast` 并清理）加载 `database/task_runtime/schema.sql` 与 `database/task_material/schema.sql`，实测 `task_runtime` 13 张表、`task_material` 1 张表、两库互不出现对方 Schema、库内外键 21 条，取得**真实组件集成（仅 DDL 加载层）**证据；`go1.24.0 darwin/amd64` 同版本五项门禁复核通过。仍缺 `TASK_TEST_DATABASE_DIR` 所指的现行两库迁移／授权脚本目录、mTLS／wire／Identity 夹具与 `go1.24.0` arm64 原生同条件复测，`TestPostgresTaskAcceptance` 实测因 `schema/001_task_runtime.sql` 缺件失败；25 条 `--- SKIP` 不作通过证据。报告按「模拟／真实组件集成／隔离端到端／正式验收」四级标注，隔离端到端与正式验收两级证据均未取得；密钥明文不进入文档、代码、日志或测试报告。缺件由各自责任域补齐后统一联调，不以静态校验、DDL 加载、隔离测试或 `openspec validate --strict` 冒充联验或生产放行；11 组 `GATE_PENDING` 与 25 项权限动作状态不提级。

## 证据边界

- 上述条件缺失时，`go test ./... -count=1`、`go vet ./...`、`go test -race ./...`、`gofmt -l` 与 `openspec validate --strict` 的通过只覆盖无外部夹具的开发线路径，输出见 `docs/evidence-baseline.md`。
- 真实组件集成只取得「一次性 PG 加载两库 DDL」这一层，隔离端到端与正式验收两级证据均未取得；`docs/gate-pending.md` 的 11 组门禁仍为 `GATE_PENDING`，`REL-05`／`BG-M04` 与后台多用户压测单列为阻塞。
