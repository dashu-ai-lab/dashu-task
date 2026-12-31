# 测试夹具边界与外部条件登记（2026-12-31）

变更 ID：`dashu-task-dev`。按 [TKHA-07](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>)／[TKHA-08](<../../openspec/changes/dashu-task-dev/specs/task-host-assembly/spec.md>)、设计 D13 与四级证据分级，把 `t.Skip` 与缺失夹具**精确登记为阻塞**，不以 `t.Skip` 当作通过，不伪造夹具、不改写 `database/<库名>/schema.sql`、不改写 7 份仓内机器稿与控制面交接稿，也不改 02 规范 §1 与归档设计正文。本文件不作联签、真实联验或放行证据。

## 登记口径

- 2026-12-31 `go test ./... -count=1 -v` 采集到 25 条 `--- SKIP`；按设计 D13 均属**阻塞／模拟级缺失，未验证**，不计入通过证据。
- 证据等级按 04 §3.1 四级口径标注；缺条件时精确跳过并登记阻塞与等级，不以其他 Go 版本结果冒充 `go1.24.0` 同条件复测。
- 约束规范 04 §5 只作用于本变更新增／修改的手写 Go 代码；开工前 53 个存量 Go 文件清单见 `docs/style-baseline.txt`。
- `check_task_api.py` 的迁移前路径常量已按设计 D14 修复并复跑，属于**已消除的工具环境阻塞**，不再列入本文件；3.1 复跑时发现新的**对端缺件阻塞**，见下节，不改写 1.4 当时的历史结论。

## 外部条件与环境变量

| 条件 | 用途 | 当前状态 |
|---|---|---|
| `TASK_TEST_POSTGRES_DSN` | 一次性 PostgreSQL，供真实联库受理／领取／恢复／后台派发用例 | 未提供，25 条用例中的 PostgreSQL 组精确跳过 |
| `TASK_TEST_DATABASE_DIR` | 迁移／授权脚本目录，与两库 `schema.sql` 对齐的可复验夹具 | 未提供，不以仓内基线直接改路径假装通过 |
| `TASK_BOUNDS_WIRE_{CA,CERT,KEY}_FILE`、`TASK_BOUNDS_WIRE_ORIGIN`、`TASK_BOUNDS_WIRE_PHASE` | 执行边界专用 mTLS 与对端地址／阶段 wire fixture | 未提供，`TestExecutionBoundsPrivateWire` 跳过 |
| `TASK_METERING_WIRE_{CA,CERT,KEY}_FILE`、`TASK_METERING_WIRE_ORIGIN` | 计量交接私有线规 wire fixture | 未提供，`TestMeteringPrivateWire` 跳过 |
| `WORKER_COORDINATION_WIRE_FIXTURE`、`WORKER_EXECUTION_READ_WIRE_FIXTURE`、`WORKER_TASK_EXECUTION_READ_FIXTURE` | Worker／Identity 执行读回与协调对端夹具 | 未提供，对应 fixture 与进程用例跳过 |
| `TASK_REPLAY_CHILD` | 新进程回执重放子进程入口 | 仅子进程模式可用，`TestTaskReceiptInFreshProcess` 在主进程跳过 |
| 冻结工具链 `go1.24.0` | 与总体方案 V3.5 一致的五项门禁同条件复测 | 本机为 `go1.27.5 darwin/arm64`，未取得同条件复测 |

## 对端缺件与静态契约入口阻塞（3.1 复跑）

| 条件 | 用途 | 当前状态 |
|---|---|---|
| `dashu-workflow-engine/openapi.workflow-engine.v1.yaml` | `check_task_api.py:966-976` 的 `check_workflow_peers` 按 `BASELINE` 档读取，与 `openapi.workflow-engine.target.v1.yaml` 成对核对原绑定 | 全工作区缺失；该仓 `git status --short` 显示大量旧稿与旧代码已删除，仅存 `openapi.workflow-engine.target.v1.yaml`，责任域属 `dashu-workflow-engine` |

- `inventory()` 在 `DEBUG` 坐标分支调用 `check_workflow_peers`，`python3 check_task_api.py` 与 `--matrix` 均以 `FileNotFoundError` 非零退出；崩溃前打印的「W1 单根 JSON / WORKFLOW A14 隔离候选静态对照：0 项差异」只是部分输出，**不构成完整静态结论**，不得以它冒充 74/74 或 0 静态差异。
- 按 D14 只改 `dashu-task` 工具环境路径、不改契约字段与正式文档：不伪造 BASELINE 稿、不改 `check_workflow_peers` 的双档对照口径、不捕获异常绕过校验、不改 7 份仓内机器稿与控制面交接稿。缺件由对端责任域补齐后复跑。
- 影响范围：1.4 的契约静态检查与 8.1 的「契约静态检查复跑（若入口阻塞已修复）」暂不可用；`python3 generate_schedule_contract.py --check` 与 `python3 scripts/build_contract_catalog.py --check` 不依赖该对端稿，仍可用且只作目录自洽的最低证据等级。
- 11 组 `GATE_PENDING`、25 项权限动作、`REL-05`／`BG-M04` 状态不变；静态入口失效不得用来解除门禁，也不得用来宣称联签、真实联验或生产放行。

## 25 条 SKIP 用例清单（按包内顺序）

`internal/task-coordinator`：`TestPostgresBackgroundDispatchGrants`、`TestPostgresBackgroundDispatchCapacity`、`TestPostgresModelAuthorization`、`TestPostgresModelAuthorizationWithWorker`、`TestPostgresLocalClaims`、`TestExecutionBoundsPrivateWire`、`TestMeteringPrivateWire`、`TestPostgresLivePricingPinsPreviewAndSubmission`、`TestPostgresTaskPreflightRechecksBeforeAcceptance`、`TestPostgresTaskResults`、`TestPostgresResultsUpgrade`、`TestTaskReceiptInFreshProcess`、`TestPostgresContinuationWire`、`TestPostgresTaskPanelList`、`TestPostgresProtectedTaskList`、`TestPostgresMaterialWithdrawalBlocksAdmission`、`TestPostgresTaskOriginAdmission`、`TestPostgresTaskAcceptance`、`TestWorkerExecutionReadAgainstIdentityFixture`、`TestPostgresExecutionReadAgainstIdentityProcess`、`TestIdentityWorkerRuntimeAgainstIdentityFixture`、`TestPostgresRuntimeAuthorization`、`TestPostgresWorkerClaims`、`TestPostgresDebugAcceptance`、`TestPostgresDebugAcceptanceRollback`。

## 8.2 可重复联调入口阻塞（留待最后统一联调）

按本轮「先开发代码，最后统一联调」的顺序，8.2 的自动隔离环境、正式管理接口注册与回读、前置流程真实回执、正常／无权／撤权／旧纪元／重复／未知回执／依赖故障边界及复测收尾**未执行、不勾选完成**。当前缺 `TASK_TEST_POSTGRES_DSN`、`TASK_TEST_DATABASE_DIR`、mTLS／wire／Identity 夹具与 `go1.24.0` 同条件工具链，`check_task_api.py --matrix` 仍因对端 BASELINE 稿缺件非零退出；25 条 `--- SKIP` 与上节对端缺件条目均为阻塞，不作通过证据。报告按「模拟／真实组件集成／隔离端到端／正式验收」四级标注，真实组件集成、隔离端到端与正式验收三级证据均未取得；密钥明文不进入文档、代码、日志或测试报告。缺件由各自责任域补齐后统一联调，不以静态校验、隔离测试或 `openspec validate --strict` 冒充联验或生产放行；11 组 `GATE_PENDING` 与 25 项权限动作状态不提级。

## 证据边界

- 上述条件缺失时，`go test ./... -count=1`、`go vet ./...`、`go test -race ./...`、`gofmt -l` 与 `openspec validate --strict` 的通过只覆盖无外部夹具的开发线路径，输出见 `docs/evidence-baseline.md`。
- 真实组件集成、隔离端到端与正式验收三级证据均未取得；`docs/gate-pending.md` 的 11 组门禁仍为 `GATE_PENDING`，`REL-05`／`BG-M04` 与后台多用户压测单列为阻塞。
