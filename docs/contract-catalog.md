# 逐操作契约目录（TKCA-01／D3）

本目录由 `scripts/build_contract_catalog.py` 从[主分册 §2／§2.1／§2.2](<../../../dashu-document/03-接口协议/02-服务 API 分册/大树任务中心 API 接口详细设计-正式版-V1.0.md>) 与 7 份仓内 openapi 机器稿＋控制面交接稿共 8 个静态检查坐标生成，未改写任何正式文档或机器稿。契约状态以主分册原文为权威口径；目录登记、静态一致性、实际装配与协议冻结分层标注，互不提级。单一私有 HTTP 监听，目录行不等于路由已挂载、契约已冻结或现场验收通过。

- 74 项宿主操作：基础档 58（机器覆盖 58）、Worker 目标档 5、计量交接 11；不为模块配置独立地址。
- 四类契约标注：原评审迁移 37 项、新私有候选 7 项、公开投影候选 3 项、兼容／延期评估 2 项；`联合评审未冻结` 冻结标记 3 项，其他评审／交接登记 22 项。
- 候选开关 ID 与 `internal/task-coordinator/gates.go`／`docs/gate-pending.md` 的 11 组一致，状态恒为 `GATE_PENDING`、默认关闭；`—` 表示该行不单独绑定候选开关，仍受台账约束。
- 台账级门禁不逐行绑定：`A0_COVERAGE`、`A14_ACTION_1`、`C02_WINDOW`。
- `P0_BG_TARGET_V1` 五项与基础档有意共用方法、路径和 `operationId`，是独立评审的替位稿，不计作第二条注册；基础档唯一注册数仍为 58，不并挂双处理器、不按报文形状切档。
- 静态差异为 0 或机器覆盖齐全只证明目录自洽，不注册候选路由、不生成生产客户端，不作责任域联签、真实联验或生产放行证据。
- 复验：`python3 scripts/build_contract_catalog.py --check`。

## 8 个静态检查坐标

| # | 坐标 | 归属 | 操作数 | 覆盖目录行 |
|---|---|---|---|---|
| 1 | `openapi.domain-projection-review.yaml` | 仓内机器稿 / 基础档 | 4 | 4 |
| 2 | `openapi.runtime-config-v1-review.yaml` | 仓内机器稿 / 基础档 | 5 | 5 |
| 3 | `openapi.schedule-review.yaml` | 仓内机器稿 / 基础档 | 9 | 9 |
| 4 | `openapi.task-coordination-v1-review.yaml` | 仓内机器稿 / 基础档 | 35 | 35 |
| 5 | `openapi.task-metering-handoff-v1-review.yaml` | 仓内机器稿 / 计量交接 | 11 | 11 |
| 6 | `openapi.worker-task-background-target-v1-review.yaml` | 仓内机器稿 / Worker 目标档 | 5 | 5 |
| 7 | `openapi.workflow-debug-target.v1.yaml` | 仓内机器稿 / 基础档 | 5 | 5 |
| 8 | `openapi.control-v2-handoff-review.yaml` | 控制面交接稿（只读对齐，不部署路由） / 基础档 | 24 | 0 |

控制面交接稿为 `/api/v2` 公开投影坐标，不对应私有目录行；其 `x-target-private-operation` 只作只读对齐，不新增公开方法、路径或操作标识。

## 74 项宿主操作

| # | 方法 | 路径 | operationId | 契约状态 | 候选开关 | 契约档 / 接收宿主 | 机器坐标 |
|---|---|---|---|---|---|---|---|
| 1 | GET | `/internal/v1/runtime-configs/{config_id}/versions/{version_id}` | `readEffectiveRuntimeConfig` | P0_BG_TARGET_V1 待联签 | `WORKER_TARGET_V1` | Worker 目标档 / dashu-task | `openapi.worker-task-background-target-v1-review.yaml` |
| 2 | GET | `/internal/v1/tasks/{task_id}/attempts/{attempt_id}/execution-binding` | `readCurrentTaskExecutionBinding` | P0_BG_TARGET_V1 待联签 | `WORKER_TARGET_V1` | Worker 目标档 / dashu-task | `openapi.worker-task-background-target-v1-review.yaml` |
| 3 | POST | `/internal/v1/worker-claims` | `claimNextBackgroundTask` | P0_BG_TARGET_V1 待联签 | `WORKER_TARGET_V1` | Worker 目标档 / dashu-task | `openapi.worker-task-background-target-v1-review.yaml` |
| 4 | POST | `/internal/v1/worker-runtime-authorizations` | `checkWorkerRuntimeAuthorization` | P0_BG_TARGET_V1 待联签 | `WORKER_TARGET_V1` | Worker 目标档 / dashu-task | `openapi.worker-task-background-target-v1-review.yaml` |
| 5 | POST | `/internal/v1/worker-tasks/{task_id}/claims/{claim_id}/results` | `completeWorkerClaim` | P0_BG_TARGET_V1 待联签 | `WORKER_TARGET_V1` | Worker 目标档 / dashu-task | `openapi.worker-task-background-target-v1-review.yaml` |
| 6 | GET | `/internal/v1/artifact-acceptance-decisions/{acceptance_id}` | `getArtifactAcceptanceDecision` | 联合评审未冻结，成果服务专用只读 | `A14_FREEZE` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 7 | GET | `/internal/v1/projects/{project_id}/tasks` | `listProjectTasks` | 公开投影候选 | `—` | 基础档 / dashu-task | `openapi.domain-projection-review.yaml` |
| 8 | GET | `/internal/v1/runtime-configs/{config_id}/versions/{version_id}` | `readEffectiveRuntimeConfig` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.runtime-config-v1-review.yaml` |
| 9 | GET | `/internal/v1/schedule-plans` | `listSchedulePlans` | 新私有候选 | `SCHEDULE_ACTIONS_8` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 10 | GET | `/internal/v1/schedule-plans/{plan_id}` | `getSchedulePlan` | 新私有候选 | `SCHEDULE_ACTIONS_8` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 11 | GET | `/internal/v1/schedule-plans/{plan_id}/occurrences` | `listScheduleOccurrences` | 新私有候选 | `SCHEDULE_ACTIONS_8` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 12 | GET | `/internal/v1/task-materials` | `listTaskSourceMaterials` | 联合评审未冻结 | `MATERIAL_PROJECTION` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 13 | GET | `/internal/v1/task-operations/{operation_id}` | `getTaskOperation` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 14 | GET | `/internal/v1/tasks` | `listTasks` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 15 | GET | `/internal/v1/tasks/{task_id}` | `getTask` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 16 | GET | `/internal/v1/tasks/{task_id}/attempts/{attempt_id}/execution-binding` | `readCurrentTaskExecutionBinding` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 17 | GET | `/internal/v1/tasks/{task_id}/claims/{claim_id}` | `getClaim` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 18 | GET | `/internal/v1/tasks/{task_id}/events` | `listTaskEvents` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 19 | GET | `/internal/v1/todos` | `listTodos` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 20 | GET | `/internal/v1/todos/count` | `getTodoCount` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 21 | GET | `/internal/v1/todos/{todo_id}` | `getTodo` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 22 | GET | `/internal/v1/worker-tasks/{task_id}/claims/{claim_id}` | `readWorkerClaim` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 23 | GET | `/internal/v1/workflow-instances` | `listFlows` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 24 | GET | `/internal/v1/workflow-instances/{workflow_instance_id}` | `getFlow` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 25 | GET | `/internal/v1/workflow-templates` | `listTemplates` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 26 | GET | `/internal/v1/workflow-templates/{template_id}/versions/{version_id}` | `getTemplateVersion` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 27 | PATCH | `/internal/v1/schedule-plans/{plan_id}` | `updateSchedulePlan` | 新私有候选 | `SCHEDULE_ACTIONS_8` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 28 | POST | `/internal/v1/dev-tasks` | `startDevTask` | 公开投影候选 | `—` | 基础档 / dashu-task | `openapi.domain-projection-review.yaml` |
| 29 | POST | `/internal/v1/interactive-runtime-config-resolutions` | `resolveInteractiveRuntimeConfig` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.runtime-config-v1-review.yaml` |
| 30 | POST | `/internal/v1/interactive-runtime-sessions/{session_id}/closures` | `closeInteractiveRuntimeSession` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.runtime-config-v1-review.yaml` |
| 31 | POST | `/internal/v1/non-task-runtime-config-checks` | `checkNonTaskRuntimeConfig` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.runtime-config-v1-review.yaml` |
| 32 | POST | `/internal/v1/quota-prechecks` | `checkTaskQuota` | 联合评审未冻结 | `QUOTA_PRECHECK` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 33 | POST | `/internal/v1/repositories/{repository_id}/index-runs` | `startIndexRun` | 兼容／延期评估，不纳入首期 | `—` | 基础档 / dashu-task | `openapi.domain-projection-review.yaml` |
| 34 | POST | `/internal/v1/requirements/{requirement_id}/reviews` | `requestRequirementReview` | 公开投影候选 | `—` | 基础档 / dashu-task | `openapi.domain-projection-review.yaml` |
| 35 | POST | `/internal/v1/runtime-config-resolutions` | `resolveRuntimeConfig` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.runtime-config-v1-review.yaml` |
| 36 | POST | `/internal/v1/schedule-event-occurrences` | `recordScheduleEvent` | EVENT 延期候选，不纳入首期 | `—` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 37 | POST | `/internal/v1/schedule-occurrences/{occurrence_id}/reconciliations` | `reconcileScheduleOccurrence` | 新私有候选 | `SCHEDULE_ACTIONS_8` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 38 | POST | `/internal/v1/schedule-plans` | `createSchedulePlan` | 新私有候选 | `SCHEDULE_ACTIONS_8` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 39 | POST | `/internal/v1/schedule-plans/{plan_id}/state-changes` | `changeSchedulePlanState` | 新私有候选 | `SCHEDULE_ACTIONS_8` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 40 | POST | `/internal/v1/scheduled-task-acceptances` | `acceptScheduledTask` | 跨宿主交接候选，A08-R 未联签不挂载 | `A08_R` | 基础档 / dashu-task | `openapi.schedule-review.yaml` |
| 41 | POST | `/internal/v1/task-drafts/preview` | `previewTask` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 42 | POST | `/internal/v1/tasks` | `startTask` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 43 | POST | `/internal/v1/tasks/{task_id}/cancellations` | `cancelTask` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 44 | POST | `/internal/v1/tasks/{task_id}/claims` | `claimTask` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 45 | POST | `/internal/v1/tasks/{task_id}/claims/{claim_id}/events` | `recordClaimEvent` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 46 | POST | `/internal/v1/tasks/{task_id}/claims/{claim_id}/renewals` | `renewClaim` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 47 | POST | `/internal/v1/tasks/{task_id}/claims/{claim_id}/results` | `completeClaim` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 48 | POST | `/internal/v1/tasks/{task_id}/continuations` | `continueTask` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 49 | POST | `/internal/v1/worker-claims` | `claimNextBackgroundTask` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 50 | POST | `/internal/v1/worker-runtime-authorizations` | `checkWorkerRuntimeAuthorization` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 51 | POST | `/internal/v1/worker-tasks/{task_id}/claims/{claim_id}/events` | `recordWorkerClaimEvent` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 52 | POST | `/internal/v1/worker-tasks/{task_id}/claims/{claim_id}/renewals` | `renewWorkerClaim` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 53 | POST | `/internal/v1/worker-tasks/{task_id}/claims/{claim_id}/results` | `completeWorkerClaim` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 54 | POST | `/internal/v1/workflow-debug-admission-checks` | `checkWorkflowDebugAdmission` | Definition 专用只读门禁候选 | `WORKFLOW_DEBUG_5` | 基础档 / dashu-task | `openapi.workflow-debug-target.v1.yaml` |
| 55 | POST | `/internal/v1/workflow-debug-inputs/read` | `readWorkflowDebugInputs` | 交接增量候选 | `WORKFLOW_DEBUG_5` | 基础档 / dashu-task | `openapi.workflow-debug-target.v1.yaml` |
| 56 | POST | `/internal/v1/workflow-debug-runs` | `acceptWorkflowDebugRun` | 交接增量候选 | `WORKFLOW_DEBUG_5` | 基础档 / dashu-task | `openapi.workflow-debug-target.v1.yaml` |
| 57 | POST | `/internal/v1/workflow-instances` | `startFlow` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 58 | POST | `/internal/v1/workflow-instances/{workflow_instance_id}/dispatch-reconciliations` | `reconcileDispatch` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 59 | POST | `/internal/v1/workflow-instances/{workflow_instance_id}/material-confirmations` | `confirmMaterials` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 60 | POST | `/internal/v1/workflow-instances/{workflow_instance_id}/resubmissions` | `resubmitFlow` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 61 | POST | `/internal/v1/workflow-release-inputs/read` | `readWorkflowReleaseInput` | W1 正式发布输入只读候选，待联合登记 | `WORKFLOW_DEBUG_5` | 基础档 / dashu-task | `openapi.workflow-debug-target.v1.yaml` |
| 62 | POST | `/internal/v1/workflow-runtime-authorizations` | `authorizeWorkflowRuntime` | 交接增量候选 | `WORKFLOW_DEBUG_5` | 基础档 / dashu-task | `openapi.workflow-debug-target.v1.yaml` |
| 63 | POST | `/internal/v1/workflow-templates/recommendations` | `recommendTemplates` | 原评审迁移 | `—` | 基础档 / dashu-task | `openapi.task-coordination-v1-review.yaml` |
| 64 | GET | `/internal/v1/root-budget-preparations/{preparation_id}` | `readRootBudgetPreparation` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / dashu-metering | `openapi.task-metering-handoff-v1-review.yaml` |
| 65 | GET | `/internal/v1/tasks/{task_id}/attempts/{attempt_id}/metering-facts` | `readAttemptMeteringFacts` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / dashu-metering | `openapi.task-metering-handoff-v1-review.yaml` |
| 66 | POST | `/internal/v1/root-budget-preparations/{preparation_id}` | `prepareRootBudget` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / dashu-metering | `openapi.task-metering-handoff-v1-review.yaml` |
| 67 | POST | `/internal/v1/usage/invocations/{invocation_id}/admission-finalizations` | `finalizeUnknownBackgroundAdmission` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / dashu-metering | `openapi.task-metering-handoff-v1-review.yaml` |
| 68 | GET | `/internal/v1/tasks/{task_id}/attempts/{attempt_id}/root-budget-binding` | `readExecutionRootBudgetBinding` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / dashu-task | `openapi.task-metering-handoff-v1-review.yaml` |
| 69 | GET | `/internal/v1/tasks/{task_id}/root-budget-basis` | `readRootBudgetBasis` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / dashu-task | `openapi.task-metering-handoff-v1-review.yaml` |
| 70 | GET | `/internal/v1/gateway/invocations/{invocation_id}/metering-evidence` | `readInvocationMeteringEvidence` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / model-gateway-adapter | `openapi.task-metering-handoff-v1-review.yaml` |
| 71 | GET | `/internal/v1/gateway/tasks/{task_id}/attempts/{attempt_id}/invocation-closure` | `readAttemptInvocationClosure` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / model-gateway-adapter | `openapi.task-metering-handoff-v1-review.yaml` |
| 72 | GET | `/internal/v1/gateway/tasks/{task_id}/attempts/{attempt_id}/invocation-closures/{closure_ref}/members/{invocation_id}` | `readClosedAdmissionMember` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / model-gateway-adapter | `openapi.task-metering-handoff-v1-review.yaml` |
| 73 | POST | `/internal/v1/gateway/tasks/{task_id}/attempts/{attempt_id}/invocation-closure` | `closeAttemptInvocations` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / model-gateway-adapter | `openapi.task-metering-handoff-v1-review.yaml` |
| 74 | POST | `/internal/v1/gateway/tasks/{task_id}/attempts/{attempt_id}/invocation-gate` | `initializeAttemptInvocationGate` | 计量交接待联合登记 | `METERING_HANDOFF_11` | 计量交接 / model-gateway-adapter | `openapi.task-metering-handoff-v1-review.yaml` |

## `P0_BG_TARGET_V1` 五项替位（不计第二条注册）

- `GET /internal/v1/runtime-configs/{config_id}/versions/{version_id}` · `readEffectiveRuntimeConfig`：与基础档同方法、同路径、同 `operationId`。
- `GET /internal/v1/tasks/{task_id}/attempts/{attempt_id}/execution-binding` · `readCurrentTaskExecutionBinding`：与基础档同方法、同路径、同 `operationId`。
- `POST /internal/v1/worker-claims` · `claimNextBackgroundTask`：与基础档同方法、同路径、同 `operationId`。
- `POST /internal/v1/worker-runtime-authorizations` · `checkWorkerRuntimeAuthorization`：与基础档同方法、同路径、同 `operationId`。
- `POST /internal/v1/worker-tasks/{task_id}/claims/{claim_id}/results` · `completeWorkerClaim`：与基础档同方法、同路径、同 `operationId`。

## 分层标注与门禁移交

- 目录登记：本表与 `check_task_api.py` 的目录自洽结论只属最低证据等级。
- 静态一致性：8 坐标字段对照，不等于装配、联签或真实联验。
- 实际装配：`cmd/task-host` 单一组合根按 BFF／Worker 分面选择，候选不注册。
- 协议冻结：11 组 `GATE_PENDING` 与 25 项权限动作仍待联合登记，见 `docs/gate-pending.md`。
