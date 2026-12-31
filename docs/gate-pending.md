# GATE_PENDING 台账与候选开关清单

本清单是 `dashu-task-dev` 的开发线登记，与 [docs/conflict-register.md](conflict-register.md) 配套。所有条目状态固定为 `GATE_PENDING`、默认关闭；代码交付、静态校验（含 `python3 check_task_api.py`、`--matrix` 与 `generate_schedule_contract.py --check`）、隔离测试与 `openspec validate --strict` 都不提级为联签、契约冻结、真实联验或生产放行。**移交 ≠ 解除 ≠ 启用**。

命令 `python3 check_task_api.py` 实测输出「门禁待办 GATE_PENDING（11 组，已移交实施／验收，不计入静态失败）」，并独立打印 8＋1＋11＋5＝25 项待联合登记权限动作；`python3 generate_schedule_contract.py --check` 输出「计划调度候选：9 项（含协调交接），不注册路由」。二者仅为目录自洽的最低证据等级，不解除下列任何条目。

## 11 组 GATE_PENDING（与静态检查输出逐组对应）

| 组 | 候选／门禁 ID | 登记内容 | 默认关闭行为 | 责任域 | 状态 |
|---|---|---|---|---|---|
| 1 | `A08_R` | A08-R 跨宿主 HTTP 适配：原发生查证与 `Location` 授权读回待联合签认 | 不挂载 `scheduled-task-acceptances` 跨宿主适配、不重发旧代次、未知保留原发生；A07 原键只读查证不代替 A08 受理 | 契约联签方、任务中心 | `GATE_PENDING` |
| 2 | `SCHEDULE_ACTIONS_8` | 计划评审稿 8 项权限动作：`createSchedulePlan`／`listSchedulePlans`／`getSchedulePlan`／`updateSchedulePlan`／`changeSchedulePlanState`／`listScheduleOccurrences`／`reconcileScheduleOccurrence`／`acceptScheduledTask` | 不登记权限动作、不注册候选路由、不授正向证据 | 联合评审方、任务中心 | `GATE_PENDING` |
| 3 | `A0_COVERAGE` | A0 已有评审稿但未全域冻结：`debug`／`local`／`multifile`／`storage`／`background-beyond-small-text`／`w1-schema-version`／`read-side` | 待成果等权威联签、完整线规及真实联验；静态对照 0 差异不写成全域覆盖 | 成果、契约联签方、验收 | `GATE_PENDING` |
| 4 | `C02_WINDOW` | `C02` 原轮询／窗外查证，仍待 `C02-I`／`C02-T`／`C02-Q` 签认 | 不开放 `C02` 原轮询／窗外原键查证、不推定冻结值、不保留别名双轨；可信窗口内按原键原报文查证仅为开发线判定结论，不新增查证入口 | 契约联签方、任务中心 | `GATE_PENDING` |
| 5 | `A14_FREEZE` | `A14` 契约冻结：基础档 `GET /internal/v1/artifact-acceptance-decisions/{acceptance_id}` 有评审契约仍阻止冻结 | 不注册路由、不生成生产客户端、不把静态通过写成已冻结 | 契约联签方、成果 | `GATE_PENDING` |
| 6 | `MATERIAL_PROJECTION` | 材料来源投影：基础档 `GET /internal/v1/task-materials` 有评审契约仍阻止冻结 | 不挂载、不注册、不以材料 `Ref` 部分字段投影替代权威 | 契约联签方、成果 | `GATE_PENDING` |
| 7 | `QUOTA_PRECHECK` | 额度预检：基础档 `POST /internal/v1/quota-prechecks` 有评审契约仍阻止冻结 | `checkTaskQuota` 不注册、不代计量判定额度、不假空页 | 契约联签方、计量 | `GATE_PENDING` |
| 8 | `A14_ACTION_1` | `openapi.task-coordination-v1-review.yaml` 的 `getArtifactAcceptanceDecision` 1 项权限动作 | 未登记、不挂载、不按报文形状切档 | 联合评审方、成果 | `GATE_PENDING` |
| 9 | `METERING_HANDOFF_11` | 计量交接 11 项：`readRootBudgetBasis`／`readExecutionRootBudgetBinding`／`prepareRootBudget`／`readRootBudgetPreparation`／`readAttemptMeteringFacts`／`initializeAttemptInvocationGate`／`closeAttemptInvocations`／`readAttemptInvocationClosure`／`readClosedAdmissionMember`／`finalizeUnknownBackgroundAdmission`／`readInvocationMeteringEvidence` | 不登记权限动作、不复制费率账本、不按零用量结算 | 联合评审方、计量 | `GATE_PENDING` |
| 10 | `WORKER_TARGET_V1` | Worker `P0_BG_TARGET_V1` 五项共用基础路径 | 不并挂、不回退基础档、不由请求形状／缺头／验权失败切档；待联签和在线验证 | Worker、契约联签方 | `GATE_PENDING` |
| 11 | `WORKFLOW_DEBUG_5` | 工作流权限 5 项：`acceptWorkflowDebugRun`／`authorizeWorkflowRuntime`／`readWorkflowReleaseInput`／`checkWorkflowDebugAdmission`／`readWorkflowDebugInputs` | 候选不注册、`DEBUG` 与 `RELEASE` 受众不互用、不返回部分输入 | 联合评审方、工作流 | `GATE_PENDING` |

## 25 项权限动作与待联签子项（单列，不勾选）

- 计划 8 项（组 2）＋协调 1 项（组 8）＋计量交接 11 项（组 9）＋工作流 5 项（组 11）＝25 项，状态均为 `x-permission-action-status: JOINT_REGISTRATION_REQUIRED`，不登记、不编号、不授正向证据。
- `A10-D`／`A10-V`／`A10-F`：A10 八阶段的正向证据、派发与冻结单待联签，不以受众或 Schema 校验代替动作已登记。
- `C02-I`／`C02-T`／`C02-Q`：原轮询／窗外查证的签认子项，未签认前不开放 `C02` 原轮询／窗外原键查证（可信窗口内的判定结论不属此类）。
- `W1` 终态治理与 `W3` 活动运行消费：待联签，W3 活动分支消费与 W1 增量不启用。
- `REL-05`／`BG-M04` 与后台多用户压测：未验，容量／权重／等待阈值待真实压测冻结；单任务 P0-BG 通过不替代多用户压测。
- `A01`–`A14`／`A08-R`／`A0`／`C01`–`C03`／`BG-J01`–`BG-J05`：责任域取值与契约冻结均不裁决；`getTaskOperation` 的 `C01` 独立读受众仍待确认，开发线只按应用端口的独立读动作现时验权，不新增宿主受众或凭据档案；宿主受众级独立读权不视为已实现。
- 标准流程 `startFlow` 内部 WORKFLOW 受理、绑定与丢回执恢复待联签：开发线只作 `201 + Flow` 已创建实例定位登记与普通受理分离，不另造 `Flow` 回执字段、不注册第二个网络写入口、不套用开放式任务回执；`C02_WINDOW` 组 4 状态不变，可信窗口内原键原报文查证仅为判定结论，不开放窗外查证或新入口。
- 计划触发缺口（独立调度库、计划／待办／任务来源登记表、三类来源共用受理键）与 EVENT 延期候选：只作评审缺口登记，不建表、不开放外部事件入口；`generate_schedule_contract.py --check` 的 9 项候选不注册路由。

## 候选开关清单（代码侧登记源同名）

`internal/task-coordinator/gates.go` 登记与上表同名的 11 组 ID 与固定状态；`gates_test.go` 用表驱动 `t.Run` 断言：每个候选默认关闭、显式启用请求不改变状态、`CandidateRoutes()` 为空、状态恒为 `GATE_PENDING`，并核对台账与代码清单标识一致、正式路由表无候选路径。台账与代码清单必须同步修改，任何一侧单独开启都视为越权提级。

| 开关 | 默认值 | 显式启用请求 | 状态 |
|---|---|---|---|
| 11 组 `GATE_PENDING` 候选 ID | `Enabled=false` | 忽略，仍返回关闭 | 固定 `GATE_PENDING` |
| 25 项权限动作登记单 | 未登记 | 拒绝 | 待联合登记 |
| `P0_BG_TARGET_V1` 五项／EVENT／`startIndexRun`／额度预检／材料来源投影／成果决定查证／研发主线私有候选 | 不注册、不生成生产客户端 | 忽略 | 未冻结 |

## 设计侧判据核对（8.3，逐项状态／差异／责任域）

对照 [接口评审状态清单](<../../dashu-document/03-接口协议/04-索引与台账/接口评审状态清单.md>) 的 5 行待决契约送审签认单（`ERR-01`／`IDEM-02`／`REV-03`／`SSE-04`／`AUD-05`，均为 `GATE_PENDING`）、[API 主分册 §4 联合验收](<../../dashu-document/03-接口协议/02-服务 API 分册/大树任务中心 API 接口详细设计-正式版-V1.0.md>) 的 5 类验收域与 §4.1「目录通过／投影通过／专项通过均非冻结或现场验收」读法，逐组只作设计侧判据核对。差异列记录开发线静态／隔离证据与设计侧所需证据之间的缺口，不写成送审口径经责任域确认、契约冻结或验收通过；状态列全部沿用 `GATE_PENDING`，无条目被提级或勾选。

| 组 | ID | 逐项状态 | 与设计侧判据的差异 | 责任域 |
|---|---|---|---|---|
| 1 | `A08_R` | `GATE_PENDING` | 仅登记原键查证与候选目录；缺 A08-R 回读联签、真实跨宿主适配与 `Location` 授权读回 | 契约联签方、任务中心 |
| 2 | `SCHEDULE_ACTIONS_8` | `GATE_PENDING` | 9 项计划候选不注册路由；缺 8 项权限动作联合登记与发生持久化实测 | 联合评审方、任务中心 |
| 3 | `A0_COVERAGE` | `GATE_PENDING` | 静态对照 0 差异不等于全域冻结；缺权威联签、完整线规与真实联验 | 成果、契约联签方、验收 |
| 4 | `C02_WINDOW` | `GATE_PENDING` | 可信窗口内原键原报文查证仅为判定；缺 `IDEM-02` 保留期冻结值与 `C02-I/T/Q` 签认 | 契约联签方、任务中心 |
| 5 | `A14_FREEZE` | `GATE_PENDING` | 有评审契约仍阻止冻结；缺成果决定查证联签与接纳决定现场验收 | 契约联签方、成果 |
| 6 | `MATERIAL_PROJECTION` | `GATE_PENDING` | 未挂载；缺材料来源投影权威与精确版本／摘要的现场证据 | 契约联签方、成果 |
| 7 | `QUOTA_PRECHECK` | `GATE_PENDING` | `checkTaskQuota` 不注册、不假空页；缺计量域额度判定与冻结 | 契约联签方、计量 |
| 8 | `A14_ACTION_1` | `GATE_PENDING` | 1 项权限动作未登记；缺 `A14` 八阶段与权限动作联合登记 | 联合评审方、成果 |
| 9 | `METERING_HANDOFF_11` | `GATE_PENDING` | 不复制费率账本、不按零用量结算；缺 11 项交接动作登记与实际计量证据 | 联合评审方、计量 |
| 10 | `WORKER_TARGET_V1` | `GATE_PENDING` | 不并挂、不回退基础档；缺 `SSE-04` 协议放行、`BG-S04`／`BG-S09`／`BG-S28` 与多用户压测 | Worker、契约联签方 |
| 11 | `WORKFLOW_DEBUG_5` | `GATE_PENDING` | `DEBUG`／`RELEASE` 分域只作静态登记；缺 5 项权限动作登记与 `AUD-05` 审计意图承载签认 | 联合评审方、工作流 |

主分册 §4 五类验收域要求的真实 HTTP 回包、锁定配置与占位事务、撤权／未知回执、分档公平积压出队、计划发生持久化、精确版本保护与实际计量，开发线只有静态目录自洽与隔离测试；`python3 check_task_api.py --matrix` 仍因对端 `dashu-workflow-engine/openapi.workflow-engine.v1.yaml` 缺件非零退出，按 `docs/fixture-blockers.md` 登记为入口阻塞，不以崩溃前部分输出冒充静态结论。§4.1 各操作「待核 C01／待签」口径不变；本核对不作责任域联签、契约冻结、真实联验或生产放行证据。

## 复核口径

- 本清单由 `docs/evidence-baseline.md` 记录命令输出、`docs/fixture-blockers.md` 单列缺夹具与工具链阻塞；三者均为开发线登记，首份门禁交付物仍由责任域签认方给出。
- 归档只办制品移交，不解除门禁、不勾选未测验收 Case、不宣称责任域联签、真实联验或生产放行。
