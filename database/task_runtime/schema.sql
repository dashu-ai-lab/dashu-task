-- 大树任务运行库空库基线（评审稿，非冻结）：逻辑库 task-runtime / 库名与 Schema task_runtime。
-- 文件名统一为 schema.sql；代码目录按库名 task_runtime/ 隔离，即 ./database/{库名}/schema.sql（相对模块代码根），为 2026-12-29 最终裁决的唯一现行口径、不再变更。
-- 依据：大树总体技术方案 V3.5 §2/§9/§11/§11.1、大树任务中心服务技术方案-正式版-V1.0 §1–§7、大树计划调度模块技术方案 V1.0 §2/§3、大树任务中心 API 接口详细设计-正式版-V1.0 §1/§1.1/§2/§4/§6（仅稳定标识、幂等键域、纪元、状态、接纳决定、契约档与回执语义）、数据库设计规范 V1.1 §1–§7，以及 openspec/changes/dashu-task/design.md 的 5 组 14 张首版目标表裁决（本库 13 张）。
-- `dashu-ai-services` 仓与统一 database/ 根已不存在；统一根 <库名>.sql 正式入口、13 份基线名与 check_layout.py 的 SCHEMAS/SERVICES/expected/extra 登记／跨仓改造清单一并废弃，只作历史对照。
-- 本文件标「评审稿，非冻结」：只含首版任务运行库 13 张表；独立调度库 3 张、C02 轮询决定 1 张与 W1 止写／对账决定 2 张共 6 张候选默认关闭，不进入基线；不建 background_task_queue、background_worker_capacity、task_read_grants／task_list_cursors 可重建读优化表或跨域镜像。
-- 所有环境共用同一套结构口径，不按环境复制、派生或改写 DDL，不设 candidate/、_review/、评审索引或第二份基线 SQL；环境差异只在连接、账号、凭据与授权配置。
-- 本文件内全部对象限于 task_runtime 单库 Schema；材料授权事实另库 task_material，无跨库外键、JOIN、共享写账号或分布式事务，域外只存稳定引用，由权威 API 在线校验。
-- 每个字段正上方紧贴一行中文 -- 注释「含义和用途；取值：范围、单位、是否可空等」；COMMENT ON TABLE 保留但不替代行上注释；不以 COMMENT ON COLUMN 替代。
-- 作用域来自受信服务上下文的 environment_ref／tenant_id，不由请求体自报；任务表启用并强制 RLS，租户以事务作用域 control_plane.tenant_id 限定，连接池切换租户不残留上下文，环境／员工／泳道／对象权限由查询条件与应用判权保证。
-- 摘要格式统一 sha256: 加 64 位小写十六进制；状态迁移以当前状态、纪元或租约作写入条件；jsonb 只装有边界、版本与大小限制的快照，不藏业务唯一键、授权字段或凭据；时长单位 _ms、大小单位 _bytes，接口统一 UTC。
-- 每个逻辑库独立执行；角色授权由责任域按需配置，运行／迁移／授权发布角色分离。仅用于全新空库，不执行历史迁移、不回填、不启用候选。TDB-Q1–TDB-Q5、TDB-G1–TDB-G3 仍为 GATE_PENDING，本文件不代表责任域联签、结构冻结或生产放行。

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

CREATE SCHEMA task_runtime;

SET default_tablespace = '';
SET default_table_access_method = heap;

-- A · 配置、预览、根任务、尝试与受理操作 ---------------------------------------

CREATE TABLE task_runtime.configs (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出，不接受请求体自报。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出，不接受请求体自报。
    tenant_id varchar(160) NOT NULL,
    -- 锁定配置稳定标识；取值：原生 uuid，必填，服务端生成，重放返回原值不登记别名。
    config_id uuid NOT NULL,
    -- 配置修订，锁版后不可覆盖；取值：正整数，默认 1，必填，受理与执行验权按原修订核对，不以最新配置重算。
    config_revision bigint DEFAULT 1 NOT NULL,
    -- 配置发布代次，与修订不得互换；取值：正整数，默认 1，必填，由发布权威核验，不以浮动最新版本代替。
    publication_generation bigint DEFAULT 1 NOT NULL,
    -- 配置规范化摘要，用于锁版验真；取值：sha256: 加 64 位小写十六进制，共 71 字符，必填，排除凭据与诊断头。
    config_digest varchar(71) NOT NULL,
    -- 核准配置技术引用；取值：最多 512 字符，必填，只存稳定引用，不存配置正文或密钥。
    manifest_ref varchar(512) NOT NULL,
    -- 允许模型稳定引用；取值：最多 256 字符，可空，具体模型与版本由运行配置契约校验，不以空串代替未知。
    model_ref varchar(256),
    -- 允许工具范围与输入范围，边界清晰且有版本与大小限制；取值：jsonb 对象或 NULL，最多 65536 字节，由配置契约校验内容，不藏业务唯一键或凭据。
    tool_scope jsonb,
    -- 单次尝试调用次数上限；取值：正整数，必填，与重试上限共同约束执行预算，由配置契约校验具体档位。
    max_calls integer NOT NULL,
    -- 重试上限；取值：非负整数，必填，超时或失败重试不换键、不新建尝试。
    max_retries integer NOT NULL,
    -- 总执行时限；取值：bigint 毫秒（_ms），正整数，必填，与 accept_before 分列，不以零值代替未知。
    total_deadline_ms bigint NOT NULL,
    -- 容量需求档；取值：非空文本，必填，轻重档与容量池由后台调度契约校验，不在本表推导执行位数量。
    capacity_requirement text NOT NULL,
    -- 配置状态；取值：非空文本，必填，状态迁移由当前状态与发布代次作写入条件，枚举由配置契约校验。
    state text NOT NULL,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    -- 有效变更更新时点，列的默认值不负责更新；取值：timestamptz，默认当前时点，必填，由写入方随有效变更更新。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_configs PRIMARY KEY (environment_ref, tenant_id, config_id, config_revision),
    CONSTRAINT uk_configs_generation UNIQUE (environment_ref, tenant_id, config_id, publication_generation),
    CONSTRAINT ck_configs_digest CHECK (config_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT ck_configs_tool_scope CHECK (tool_scope IS NULL OR jsonb_typeof(tool_scope) = 'object'),
    CONSTRAINT ck_configs_revision CHECK (config_revision >= 1 AND publication_generation >= 1),
    CONSTRAINT ck_configs_limits CHECK (max_calls > 0 AND max_retries >= 0 AND total_deadline_ms > 0),
    CONSTRAINT ck_configs_refs CHECK (manifest_ref <> '' AND capacity_requirement <> '' AND state <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.configs IS '任务运行库拥有的锁定配置修订与发布代次；每次尝试必选一份原配置，受理与验权按原修订核对，不以最新配置重算，不清理仍被任务引用的配置';

CREATE INDEX idx_configs_scope_created
    ON task_runtime.configs (environment_ref, tenant_id, config_id, created_at, config_revision);

CREATE TABLE task_runtime.previews (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 预览稳定标识；取值：原生 uuid，必填，服务端生成，预览不等于已创建任务。
    preview_id uuid NOT NULL,
    -- 预览唯一键，防同一预览重复建单；取值：最多 256 字符，必填，由预览契约给出，重放返回原预览。
    preview_key varchar(256) NOT NULL,
    -- 解析预览时锁定的配置标识；取值：原生 uuid，必填，受理重新检查来源、发布和预算，不以最新配置重算。
    config_id uuid NOT NULL,
    -- 解析预览时锁定的配置修订；取值：正整数，必填，与 config_id 共同构成原配置锁定值。
    config_revision bigint NOT NULL,
    -- 规范化输入摘要；取值：sha256: 加 64 位小写十六进制，共 71 字符，必填，排除凭据与诊断头。
    input_digest varchar(71) NOT NULL,
    -- 只读费用估算与配置解析快照，不预占额度；取值：jsonb 对象或 NULL，最多 65536 字节，不藏业务唯一键或凭据，估算单位与币种由预览契约校验。
    estimate_snapshot jsonb,
    -- 预览有效期边界，接口统一 UTC；取值：timestamptz，必填，过期不以伪造日期或零值代替未知，受理时按权威时间复核。
    preview_expires_at timestamptz NOT NULL,
    -- 最多受理一次的受理操作稳定引用；取值：原生 uuid，可空，多个 NULL 表示尚未受理（规范 §3 明确语义），非空时由受理事务按原操作核验，不建循环外键。
    acceptance_operation_id uuid,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_previews PRIMARY KEY (environment_ref, tenant_id, preview_id),
    CONSTRAINT uk_previews_scope_key UNIQUE (environment_ref, tenant_id, preview_key),
    -- 同轮唯一送审／一次续办意图不落第二张表：受理操作原键在 operations 中唯一，预览只保留受理标记。
    CONSTRAINT uk_previews_acceptance UNIQUE (environment_ref, tenant_id, acceptance_operation_id),
    CONSTRAINT fk_previews_config FOREIGN KEY (environment_ref, tenant_id, config_id, config_revision)
        REFERENCES task_runtime.configs (environment_ref, tenant_id, config_id, config_revision),
    CONSTRAINT ck_previews_digest CHECK (input_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT ck_previews_estimate CHECK (estimate_snapshot IS NULL OR jsonb_typeof(estimate_snapshot) = 'object'),
    CONSTRAINT ck_previews_revision CHECK (config_revision >= 1),
    CONSTRAINT ck_previews_refs CHECK (preview_key <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.previews IS '任务运行库拥有的只读预览事实与最多受理一次的标记；预览不预占额度、不等于已创建任务，受理重新检查来源、发布和预算';

CREATE TABLE task_runtime.tasks (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出，RLS 按事务作用域限定本列。
    tenant_id varchar(160) NOT NULL,
    -- 根任务稳定标识 task_id，与 attempt_id／operation_id／claim_id 不得互换；取值：原生 uuid，必填，服务端生成，重放返回原值。
    task_id uuid NOT NULL,
    -- 任务来源种类；取值：非空文本，必填，由受理契约校验，不以空串代替未知来源。
    source_kind text NOT NULL,
    -- 来源稳定引用；取值：最多 512 字符，必填，域外来源由权威 API 在线校验，不复制来源正文。
    source_ref varchar(512) NOT NULL,
    -- 来源到根任务的幂等受理键；取值：最多 256 字符，必填，同一受理键重复请求返回原任务，不换键重试。
    acceptance_key varchar(256) NOT NULL,
    -- 可信主体稳定引用；取值：最多 256 字符，必填，主体是否仍有办理资格由权限权威按当前关系核验。
    subject_ref varchar(256) NOT NULL,
    -- 组织／项目归属稳定引用；取值：最多 256 字符，可空，用于分层公平与可见性，不作为业务唯一键。
    org_project_ref varchar(256),
    -- 根任务状态，状态迁移以当前状态与纪元作写入条件；取值：QUEUED／RUNNING／WAITING_APPROVAL／WAITING_EXTERNAL／RECOVERING／CANCEL_REQUESTED／RECONCILING／SUCCEEDED／FAILED／CANCELLED，必填。
    status text NOT NULL,
    -- 任务快照，与事件序号同事务推进；取值：jsonb 对象，必填，最多 65536 字节，只含本域稳定状态与引用，不存凭据、模型正文或成果字节。
    task_snapshot jsonb NOT NULL,
    -- 计划触发稳定引用；取值：最多 256 字符，可空，独立调度库契约冻结前不写入，不并入任务运行库。
    scheduling_ref varchar(256),
    -- 取消意图登记时点；取值：timestamptz，可空，合法取消优先于尚未提交的根终态，不以伪造日期代替未知。
    cancellation_requested_at timestamptz,
    -- 终态关闭时点；取值：timestamptz，可空，仅终态非空，已提交终态不因迟到事件或重复请求改变。
    closed_at timestamptz,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    -- 有效变更更新时点；取值：timestamptz，默认当前时点，必填，由写入方随有效变更更新。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_tasks PRIMARY KEY (environment_ref, tenant_id, task_id),
    CONSTRAINT uk_tasks_acceptance_key UNIQUE (environment_ref, tenant_id, acceptance_key),
    CONSTRAINT ck_tasks_status CHECK (status IN ('QUEUED', 'RUNNING', 'WAITING_APPROVAL', 'WAITING_EXTERNAL', 'RECOVERING', 'CANCEL_REQUESTED', 'RECONCILING', 'SUCCEEDED', 'FAILED', 'CANCELLED')),
    CONSTRAINT ck_tasks_snapshot CHECK (jsonb_typeof(task_snapshot) = 'object'),
    CONSTRAINT ck_tasks_closed CHECK (closed_at IS NULL OR status IN ('SUCCEEDED', 'FAILED', 'CANCELLED')),
    CONSTRAINT ck_tasks_refs CHECK (source_kind <> '' AND source_ref <> '' AND acceptance_key <> '' AND subject_ref <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.tasks IS '任务运行库拥有的根任务状态机与受理键；受理与根任务、尝试、操作、命令、审计意图同一事务，终态不因迟到事件或重复请求改变';

CREATE INDEX idx_tasks_scope_status_created
    ON task_runtime.tasks (environment_ref, tenant_id, status, created_at, task_id);

CREATE TABLE task_runtime.attempts (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 执行尝试稳定标识 attempt_id，与 task_id 不得互换；取值：原生 uuid，必填，重试仍属原根任务并新增尝试记录。
    attempt_id uuid NOT NULL,
    -- 所属根任务稳定引用；取值：原生 uuid，必填，与作用域构成组合外键。
    task_id uuid NOT NULL,
    -- 根任务内尝试序号，用于稳定排序；取值：正整数，必填，一次领取到期不等于一次新尝试。
    attempt_no bigint NOT NULL,
    -- 锁定的配置标识；取值：原生 uuid，必填，与 config_revision 共同构成原配置锁定值。
    config_id uuid NOT NULL,
    -- 锁定的配置修订；取值：正整数，必填，受理与执行验权按原修订核对，不以最新配置重算。
    config_revision bigint NOT NULL,
    -- 每尝试档位快照；取值：LIGHT 或 HEAVY，必填，后台分档判定依据，不反改在途档位。
    tier text NOT NULL,
    -- 派发策略与容量参数快照，边界清晰且有版本与大小限制；取值：jsonb 对象，必填，最多 65536 字节，不藏业务唯一键或凭据。
    strategy_snapshot jsonb NOT NULL,
    -- 原受理键稳定引用；取值：最多 256 字符，必填，与根任务受理键同源校验，不换键重做。
    acceptance_key varchar(256) NOT NULL,
    -- 执行路径；取值：LOCAL／BACKGROUND／WORKFLOW，必填，工作流尝试不走 Harness 领取，一次尝试只取一种路径。
    execution_path text NOT NULL,
    -- 根预算准备稳定引用；取值：最多 256 字符，可空，账户准备不是预占或发送许可，由计量权威在线校验。
    preparation_id varchar(256),
    -- 派发绑定稳定引用；取值：最多 256 字符，可空，与计量快照摘要一并核对，不复制账本。
    dispatch_ref varchar(256),
    -- 计量快照摘要；取值：sha256: 加 64 位小写十六进制，共 71 字符，可空，仅保存摘要与可信读取水位，不存账本正文。
    metering_snapshot_digest varchar(71),
    -- 闭合证据复用尝试恢复事实；取值：jsonb 对象或 NULL，最多 65536 字节，只含闭合证据与原绑定稳定引用，不另设账本或跨域缓存。
    closure_evidence jsonb,
    -- 闭合稳定引用；取值：最多 256 字符，可空，成果接纳与取消闭合按原围栏核验，不以零值或空串代替未知。
    closure_ref varchar(256),
    -- 根接纳截止边界，绑定事务内持久化且不可延长；取值：timestamptz，可空，接口统一 UTC，不以伪造日期代替未知。
    accept_before timestamptz,
    -- 总截止输入，派生执行计划与租约边界；取值：timestamptz，可空，接口统一 UTC，与 accept_before 分列。
    deadline_at timestamptz,
    -- 恢复裁决；取值：WAIT／UNKNOWN／SAFE 或 NULL，WAIT 不证明失败、UNKNOWN 不证明未执行、SAFE 须带权威隔离与恢复证据。
    recovery_decision text,
    -- 尝试状态；取值：非空文本，必填，状态迁移以当前状态与纪元作写入条件，枚举由任务协调契约校验。
    attempt_state text NOT NULL,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    -- 有效变更更新时点；取值：timestamptz，默认当前时点，必填，由写入方随有效变更更新，未决保持待核对。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_attempts PRIMARY KEY (environment_ref, tenant_id, attempt_id),
    CONSTRAINT uk_attempts_task_no UNIQUE (environment_ref, tenant_id, task_id, attempt_no),
    CONSTRAINT fk_attempts_task FOREIGN KEY (environment_ref, tenant_id, task_id)
        REFERENCES task_runtime.tasks (environment_ref, tenant_id, task_id),
    CONSTRAINT fk_attempts_config FOREIGN KEY (environment_ref, tenant_id, config_id, config_revision)
        REFERENCES task_runtime.configs (environment_ref, tenant_id, config_id, config_revision),
    CONSTRAINT ck_attempts_tier CHECK (tier IN ('LIGHT', 'HEAVY')),
    CONSTRAINT ck_attempts_path CHECK (execution_path IN ('LOCAL', 'BACKGROUND', 'WORKFLOW')),
    CONSTRAINT ck_attempts_recovery CHECK (recovery_decision IS NULL OR recovery_decision IN ('WAIT', 'UNKNOWN', 'SAFE')),
    CONSTRAINT ck_attempts_snapshots CHECK (jsonb_typeof(strategy_snapshot) = 'object' AND (closure_evidence IS NULL OR jsonb_typeof(closure_evidence) = 'object')),
    CONSTRAINT ck_attempts_digest CHECK (metering_snapshot_digest IS NULL OR metering_snapshot_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT ck_attempts_refs CHECK (attempt_no >= 1 AND config_revision >= 1 AND acceptance_key <> '' AND attempt_state <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.attempts IS '任务运行库拥有的执行尝试、锁定配置与档位／策略快照、计量快照摘要及尝试恢复闭合证据；闭合证据复用本表，不另设账本或跨域缓存';

CREATE INDEX idx_attempts_task_created
    ON task_runtime.attempts (environment_ref, tenant_id, task_id, created_at, attempt_id);

CREATE INDEX idx_attempts_config_ref
    ON task_runtime.attempts (environment_ref, tenant_id, config_id, config_revision);

CREATE TABLE task_runtime.operations (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 受理操作稳定标识 operation_id，与 attempt_id 不得互换；取值：原生 uuid，必填，201/202 的 Location 指向此权威查询入口。
    operation_id uuid NOT NULL,
    -- 所属根任务稳定引用；取值：原生 uuid，必填，与作用域构成组合外键。
    task_id uuid NOT NULL,
    -- 相关尝试稳定引用；取值：原生 uuid，可空，受理、送审与续办意图按原尝试核对，旧纪元不得写入。
    attempt_id uuid,
    -- 操作种类，与稳定调用方及原键构成幂等键域；取值：非空文本，必填，由任务协调契约校验，不按接口数扩表。
    operation_kind text NOT NULL,
    -- 稳定服务调用方引用；取值：最多 256 字符，必填，由可信身份给出，不接受请求体自报。
    caller_ref varchar(256) NOT NULL,
    -- 原幂等键（写命令 Idempotency-Key）；取值：最多 256 字符，必填，后台轮询为 window_id + '_' + nonce，不持久化凭据正文。
    idempotency_key varchar(256) NOT NULL,
    -- 规范化请求摘要，绑定路径、原键与全部规范化 Body；取值：sha256: 加 64 位小写十六进制，共 71 字符，必填，排除凭据与诊断头。
    request_digest varchar(71) NOT NULL,
    -- 原 HTTP 状态，持久回执的一部分；取值：100–599 整数，可空，提交未知先按原键查证，不换键盲重放。
    http_status integer,
    -- 持久回执，同键同参返回原回执；取值：jsonb 对象或 NULL，最多 65536 字节，不存凭据或敏感全文。
    receipt jsonb,
    -- 送审／续办唯一意图稳定引用；取值：最多 256 字符，可空，多个 NULL 表示无意图（规范 §3 明确语义），非空时同轮唯一送审与一次有效续办不生成第二份决定。
    intent_ref varchar(256),
    -- 最小审计意图，技术 Trace 与业务审计分离；取值：最多 512 字符，可空，不落令牌、密钥或敏感全文日志。
    audit_intent varchar(512),
    -- 命令状态；取值：非空文本，必填，状态迁移由当前状态作写入条件，枚举由任务协调契约校验。
    state text NOT NULL,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    -- 有效变更更新时点；取值：timestamptz，默认当前时点，必填，同键重放返回原回执、异参按 409002 拒绝。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_operations PRIMARY KEY (environment_ref, tenant_id, operation_id),
    CONSTRAINT uk_operations_idempotency UNIQUE (environment_ref, tenant_id, caller_ref, operation_kind, idempotency_key),
    CONSTRAINT uk_operations_intent UNIQUE (environment_ref, tenant_id, operation_kind, intent_ref),
    CONSTRAINT fk_operations_task FOREIGN KEY (environment_ref, tenant_id, task_id)
        REFERENCES task_runtime.tasks (environment_ref, tenant_id, task_id),
    CONSTRAINT fk_operations_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT ck_operations_digest CHECK (request_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT ck_operations_status CHECK (http_status IS NULL OR http_status BETWEEN 100 AND 599),
    CONSTRAINT ck_operations_receipt CHECK (receipt IS NULL OR jsonb_typeof(receipt) = 'object'),
    CONSTRAINT ck_operations_refs CHECK (operation_kind <> '' AND caller_ref <> '' AND idempotency_key <> '' AND state <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.operations IS '任务运行库统一承载受理操作、持久命令去重、规范化摘要、原回执与最小审计意图；送审／续办唯一意图由原键承载，不另设命令表';

CREATE INDEX idx_operations_task_created
    ON task_runtime.operations (environment_ref, tenant_id, task_id, created_at, operation_id);

-- B · 领取、事件、结果与成果接纳决定 -------------------------------------------

CREATE TABLE task_runtime.claims (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 领取稳定标识 claim_id，完整 run_key 的第三坐标；取值：原生 uuid，必填，服务端生成，不复用旧委托、门禁或沙箱。
    claim_id uuid NOT NULL,
    -- 所属根任务稳定引用；取值：原生 uuid，必填，与作用域构成组合外键。
    task_id uuid NOT NULL,
    -- 所属尝试稳定引用；取值：原生 uuid，必填，与作用域构成组合外键，重试须经独立受理建立新尝试。
    attempt_id uuid NOT NULL,
    -- 领取代次，同一根任务内区分代次；取值：正整数，必填，严格递增不回退，旧纪元续租／事件／结果上报拒绝。
    epoch bigint NOT NULL,
    -- 执行持有者稳定引用；取值：最多 256 字符，必填，原尝试、用途、绑定和现时对象权限均须独立核对。
    holder_ref varchar(256) NOT NULL,
    -- 租约到期边界，接口统一 UTC；取值：timestamptz，必填，到期不自动置位退役时点，也不证明旧执行已停止。
    lease_expires_at timestamptz NOT NULL,
    -- 领取退役时点；取值：timestamptz，可空，SAFE 后在同一事务退役旧领取、推进 epoch、写新领取，不以伪造日期代替未知。
    retired_at timestamptz,
    -- 契约档，按唯一现行受管登记确定且不是新的幂等命名空间；取值：PILOT 或 P0_BG_TARGET_V1，必填，目标头缺失按 400002 拒绝，不按试点处理。
    contract_profile text NOT NULL,
    -- 原登记稳定引用；取值：最多 256 字符，可空，领取时锁定原 registration_ref 与 revision，后续查询／事件／结果使用原绑定。
    registration_ref varchar(256),
    -- 预留执行位稳定引用；取值：最多 256 字符，可空，与容量占位同事务锁定，不建循环外键到执行位表。
    slot_ref varchar(256),
    -- 首次执行前门禁稳定引用；取值：最多 256 字符，可空，仅 OPEN 回执可用于本域授权事务，不产生模型发送许可。
    gate_ref varchar(256),
    -- 执行授权决定稳定引用；取值：最多 256 字符，可空，与 Identity 授权交接按原档裁决，不采信客户端时间。
    execute_decision_ref varchar(256),
    -- 原轮询决定稳定引用；取值：最多 256 字符，可空，C02 待联签候选不建表，仅登记稳定引用，空回执确证为空的事实另记候选。
    poll_decision_key varchar(256),
    -- 执行路径；取值：LOCAL 或 BACKGROUND，必填，工作流尝试不走本机／后台领取。
    execution_path text NOT NULL,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    -- 有效变更更新时点；取值：timestamptz，默认当前时点，必填，续租与退役随有效变更更新。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_claims PRIMARY KEY (environment_ref, tenant_id, claim_id),
    CONSTRAINT uk_claims_epoch UNIQUE (environment_ref, tenant_id, claim_id, epoch),
    CONSTRAINT uk_claims_run_key UNIQUE (environment_ref, tenant_id, task_id, attempt_id, claim_id, epoch),
    CONSTRAINT fk_claims_task FOREIGN KEY (environment_ref, tenant_id, task_id)
        REFERENCES task_runtime.tasks (environment_ref, tenant_id, task_id),
    CONSTRAINT fk_claims_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT ck_claims_profile CHECK (contract_profile IN ('PILOT', 'P0_BG_TARGET_V1')),
    CONSTRAINT ck_claims_path CHECK (execution_path IN ('LOCAL', 'BACKGROUND')),
    CONSTRAINT ck_claims_epoch CHECK (epoch >= 1),
    CONSTRAINT ck_claims_refs CHECK (holder_ref <> '' AND environment_ref <> '' AND tenant_id <> '')
);

-- 方案 §3.3 的 one_current_task_claim：同一根任务仅一个未退役领取；租约到期不自动移除该行。
CREATE UNIQUE INDEX uk_claims_one_current_task_claim
    ON task_runtime.claims (environment_ref, tenant_id, task_id)
    WHERE retired_at IS NULL;

COMMENT ON TABLE task_runtime.claims IS '任务运行库拥有的领取、纪元、契约档与原登记／执行位绑定；当前领取唯一，SAFE 后退役旧领取并推进 epoch，旧纪元不得上报，租约到期不自动移除行';

CREATE INDEX idx_claims_attempt_epoch
    ON task_runtime.claims (environment_ref, tenant_id, attempt_id, epoch, claim_id);

CREATE INDEX idx_claims_lease_scan
    ON task_runtime.claims (environment_ref, tenant_id, lease_expires_at, claim_id);

CREATE TABLE task_runtime.events (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 所属根任务稳定引用；取值：原生 uuid，必填，与 event_seq 构成按任务／尝试单调递增的业务键。
    task_id uuid NOT NULL,
    -- 所属尝试稳定引用；取值：原生 uuid，必填，与作用域构成组合外键，旧纪元不得写入。
    attempt_id uuid NOT NULL,
    -- 按任务／尝试单调递增的事件序号，与任务快照原子提交；取值：正整数，必填，消费端按事件标识去重。
    event_seq bigint NOT NULL,
    -- 关联领取标识；取值：原生 uuid，可空，上报类事件须有当前领取与纪元，获准的历史只读查证按原事实处理。
    claim_id uuid,
    -- 关联领取代次；取值：正整数，可空，与 claim_id 同时为空或同时非空，由组合外键核验，旧纪元拒绝。
    epoch bigint,
    -- 事件类型；取值：非空文本，必填，由任务协调契约校验，不落敏感全文。
    event_type text NOT NULL,
    -- 执行阶段；取值：最多 128 字符，可空，进度事件按当前租约与纪元条件写入，不以空串代替未知。
    stage varchar(128),
    -- 脱敏进度事实，边界清晰且有版本与大小限制；取值：jsonb 对象或 NULL，最多 65536 字节，不存模型／工具正文、凭据或成果字节。
    progress_snapshot jsonb,
    -- 业务审批关联稳定引用；取值：最多 256 字符，可空，审批决议由审批权威在线校验，不复制审批事实。
    approval_ref varchar(256),
    -- 业务发生时点，接口统一 UTC；取值：timestamptz，必填，与记录时点分列，不以伪造日期代替未知。
    occurred_at timestamptz NOT NULL,
    -- 事实登记时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填，追加事实不强加 updated_at。
    recorded_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_events PRIMARY KEY (environment_ref, tenant_id, task_id, attempt_id, event_seq),
    CONSTRAINT fk_events_task FOREIGN KEY (environment_ref, tenant_id, task_id)
        REFERENCES task_runtime.tasks (environment_ref, tenant_id, task_id),
    CONSTRAINT fk_events_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT fk_events_claim_epoch FOREIGN KEY (environment_ref, tenant_id, claim_id, epoch)
        REFERENCES task_runtime.claims (environment_ref, tenant_id, claim_id, epoch),
    CONSTRAINT ck_events_seq CHECK (event_seq >= 1),
    CONSTRAINT ck_events_epoch CHECK (epoch IS NULL OR epoch >= 1),
    CONSTRAINT ck_events_claim_pair CHECK ((claim_id IS NULL AND epoch IS NULL) OR (claim_id IS NOT NULL AND epoch IS NOT NULL)),
    CONSTRAINT ck_events_snapshot CHECK (progress_snapshot IS NULL OR jsonb_typeof(progress_snapshot) = 'object'),
    CONSTRAINT ck_events_refs CHECK (event_type <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.events IS '任务运行库拥有的有序任务事件；以当前尝试、领取、纪元、持有者和租约条件写入，原子推进任务快照及事件序号，旧纪元拒绝';

CREATE INDEX idx_events_scope_recorded
    ON task_runtime.events (environment_ref, tenant_id, task_id, recorded_at, event_seq);

CREATE TABLE task_runtime.results (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 关联领取标识，同 claim_id 最多一条回执；取值：原生 uuid，必填，与 epoch 构成组合外键，旧纪元不得上报。
    claim_id uuid NOT NULL,
    -- 关联领取代次；取值：正整数，必填，与 claim_id 共同核验当前执行资格。
    epoch bigint NOT NULL,
    -- 所属根任务稳定引用；取值：原生 uuid，必填，成功前核验成果回执并按原任务核对。
    task_id uuid NOT NULL,
    -- 所属尝试稳定引用；取值：原生 uuid，必填，上报成功不等于接纳成功终态。
    attempt_id uuid NOT NULL,
    -- 原报告键，持久处理的报告只按原键与原报文读回；取值：最多 256 字符，必填，同键异参按 409002 拒绝。
    report_key varchar(256) NOT NULL,
    -- 结果种类；取值：SUCCEEDED 或 FAILED，必填，成功须附非空确切 Ref 集，仅 FAILED 传六位 failure_code。
    result_kind text NOT NULL,
    -- 成果回执稳定引用；取值：最多 512 字符，可空，SUCCEEDED 必填；工作流另核对引擎回执，不存成果字节或证明全文。
    result_ref varchar(512),
    -- 非空确切 Ref 集，边界清晰且有版本与大小限制；取值：jsonb 对象或 NULL，最多 65536 字节，SUCCEEDED 必填，不藏业务唯一键或凭据。
    result_ref_set jsonb,
    -- 失败码；取值：6 位大写字母或数字，可空，仅 FAILED 必填，不以零值代替未知。
    failure_code varchar(6),
    -- 成果保护回执稳定引用；取值：最多 256 字符，可空，接纳决定另表登记，不复制账本。
    artifact_receipt_ref varchar(256),
    -- 引擎原运行终态回执稳定引用；取值：最多 256 字符，可空，WORKFLOW 接纳须核对，不替引擎写运行状态。
    engine_receipt_ref varchar(256),
    -- 计量／成果核对水位；取值：非负 bigint，可空，由任务协调契约校验，未知不补造零值。
    reconciliation_watermark bigint,
    -- 业务发生时点，接口统一 UTC；取值：timestamptz，必填，与记录时点分列。
    occurred_at timestamptz NOT NULL,
    -- 事实登记时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填，失租不恢复旧写权。
    recorded_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_results PRIMARY KEY (environment_ref, tenant_id, claim_id),
    CONSTRAINT uk_results_report_key UNIQUE (environment_ref, tenant_id, report_key),
    CONSTRAINT fk_results_claim_epoch FOREIGN KEY (environment_ref, tenant_id, claim_id, epoch)
        REFERENCES task_runtime.claims (environment_ref, tenant_id, claim_id, epoch),
    CONSTRAINT fk_results_task FOREIGN KEY (environment_ref, tenant_id, task_id)
        REFERENCES task_runtime.tasks (environment_ref, tenant_id, task_id),
    CONSTRAINT fk_results_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT ck_results_kind CHECK (result_kind IN ('SUCCEEDED', 'FAILED')),
    CONSTRAINT ck_results_success CHECK (
        (result_kind = 'SUCCEEDED' AND result_ref IS NOT NULL AND result_ref_set IS NOT NULL AND failure_code IS NULL)
        OR (result_kind = 'FAILED' AND failure_code IS NOT NULL AND result_ref_set IS NULL)
    ),
    CONSTRAINT ck_results_failure_code CHECK (failure_code IS NULL OR failure_code ~ '^[0-9A-Z]{6}$'),
    CONSTRAINT ck_results_ref_set CHECK (result_ref_set IS NULL OR jsonb_typeof(result_ref_set) = 'object'),
    CONSTRAINT ck_results_watermark CHECK (reconciliation_watermark IS NULL OR reconciliation_watermark >= 0),
    CONSTRAINT ck_results_refs CHECK (report_key <> '' AND epoch >= 1 AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.results IS '任务运行库拥有的执行结果回执；同领取最多一条，成功须有成果回执与确切 Ref 集，工作流另核对引擎回执，上报成功不等于接纳成功终态';

CREATE INDEX idx_results_attempt_recorded
    ON task_runtime.results (environment_ref, tenant_id, attempt_id, recorded_at, claim_id);

-- C · 工作流派发授权、运行绑定与成果接纳决定 -----------------------------------

CREATE TABLE task_runtime.workflow_version_dispatches (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 所属尝试稳定引用，仅工作流尝试登记；取值：原生 uuid，必填，与作用域构成组合外键。
    attempt_id uuid NOT NULL,
    -- 原命令键，Start 不换键、不登记别名；取值：最多 256 字符，必填，取消／恢复应答丢失按原键查证。
    command_key varchar(256) NOT NULL,
    -- 命令种类，与原键共同构成业务唯一键；取值：START／CANCEL／RECOVER，必填，由工作流派发契约校验。
    command_kind text NOT NULL,
    -- 原决定稳定引用；取值：最多 256 字符，必填，RECORDED 须对照原任务、尝试、运行、决定、命令种类与期望纪元。
    decision_ref varchar(256) NOT NULL,
    -- 期望纪元，对账时核对；取值：正整数，必填，旧纪元不得提交新命令。
    expected_epoch bigint NOT NULL,
    -- 确切工作流／封存版本稳定引用；取值：最多 512 字符，必填，不存工作流定义 DSL 或生效准入门禁。
    workflow_version_ref varchar(512) NOT NULL,
    -- 派发授权稳定引用；取值：最多 256 字符，可空，由工作流定义与引擎权威在线校验。
    dispatch_grant_ref varchar(256),
    -- 对账状态；取值：RECORDED／UNKNOWN／NOOP／REJECTED，必填，UNKNOWN 或仅剩已提交墓碑不补记回执或触发新命令。
    reconciliation_state text NOT NULL,
    -- 对账水位；取值：非负 bigint，可空，由对账契约校验，不以零值代替未知。
    reconciliation_watermark bigint,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    -- 有效变更更新时点；取值：timestamptz，默认当前时点，必填，人工结案不改变命令事实或对账状态。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_workflow_version_dispatches PRIMARY KEY (environment_ref, tenant_id, attempt_id, command_kind, command_key),
    CONSTRAINT fk_workflow_version_dispatches_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT ck_workflow_version_dispatches_kind CHECK (command_kind IN ('START', 'CANCEL', 'RECOVER')),
    CONSTRAINT ck_workflow_version_dispatches_state CHECK (reconciliation_state IN ('RECORDED', 'UNKNOWN', 'NOOP', 'REJECTED')),
    CONSTRAINT ck_workflow_version_dispatches_watermark CHECK (reconciliation_watermark IS NULL OR reconciliation_watermark >= 0),
    CONSTRAINT ck_workflow_version_dispatches_refs CHECK (expected_epoch >= 1 AND command_key <> '' AND decision_ref <> '' AND workflow_version_ref <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.workflow_version_dispatches IS '任务运行库拥有的工作流原命令坐标、决定引用与派发授权；Start 不换键，UNKNOWN 或墓碑不补记回执，不替引擎宣告命令已提交';

CREATE INDEX idx_workflow_version_dispatches_reconcile
    ON task_runtime.workflow_version_dispatches (environment_ref, tenant_id, reconciliation_state, updated_at, attempt_id);

CREATE TABLE task_runtime.workflow_run_bindings (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 引擎运行标识 run_id，不是任务 ID；取值：最多 256 字符，必填，与原尝试绑定唯一，不改写 Engine 终态。
    run_id varchar(256) NOT NULL,
    -- 所属尝试稳定引用；取值：原生 uuid，必填，与作用域构成组合外键。
    attempt_id uuid NOT NULL,
    -- 原绑定键；取值：最多 256 字符，必填，正常绑定或原回执丢失后补绑定使用同一键，不换键补发。
    binding_key varchar(256) NOT NULL,
    -- 原绑定回执稳定引用；取值：最多 512 字符，可空，回执丢失按原键查证，不以空串代替未知。
    receipt_ref varchar(512),
    -- 协调快照六坐标，边界清晰且有版本与大小限制；取值：jsonb 对象，必填，最多 65536 字节，不藏业务唯一键或凭据。
    coordination_snapshot jsonb NOT NULL,
    -- 原证明纪元，与当前接纳围栏分别核验；取值：正整数，可空，不能把新纪元写入原证明。
    proof_epoch bigint,
    -- 原证明稳定引用；取值：最多 512 字符，可空，由成果／引擎权威在线校验，不存证明全文。
    proof_ref varchar(512),
    -- 根接纳截止边界，绑定事务内持久化且不可延长；取值：timestamptz，可空，接口统一 UTC，早于远程取证。
    accept_before timestamptz,
    -- 当前消费时点；取值：timestamptz，可空，原记录缺失或冲突保持待核对，不以伪造日期代替未知。
    consumed_at timestamptz,
    -- 记录创建时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填。
    created_at timestamptz DEFAULT now() NOT NULL,
    -- 有效变更更新时点；取值：timestamptz，默认当前时点，必填，由写入方随有效变更更新。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_workflow_run_bindings PRIMARY KEY (environment_ref, tenant_id, run_id, attempt_id),
    CONSTRAINT uk_workflow_run_bindings_key UNIQUE (environment_ref, tenant_id, binding_key),
    CONSTRAINT fk_workflow_run_bindings_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT ck_workflow_run_bindings_snapshot CHECK (jsonb_typeof(coordination_snapshot) = 'object'),
    CONSTRAINT ck_workflow_run_bindings_proof_epoch CHECK (proof_epoch IS NULL OR proof_epoch >= 1),
    CONSTRAINT ck_workflow_run_bindings_refs CHECK (run_id <> '' AND binding_key <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.workflow_run_bindings IS '任务运行库拥有的引擎运行与原尝试绑定；run_id 不代替 task_id，accept_before 在绑定事务内持久化，不替引擎写运行状态';

CREATE INDEX idx_workflow_run_bindings_attempt
    ON task_runtime.workflow_run_bindings (environment_ref, tenant_id, attempt_id, created_at, run_id);

CREATE TABLE task_runtime.acceptance_decisions (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 接纳决定稳定标识 acceptance_id，服务端生成并与原结果命令幂等绑定；取值：原生 uuid，必填，重放不改写已完成终态。
    acceptance_id uuid NOT NULL,
    -- 所属根任务稳定引用；取值：原生 uuid，必填，与作用域构成组合外键。
    task_id uuid NOT NULL,
    -- 所属尝试稳定引用；取值：原生 uuid，必填，与作用域构成组合外键，关旧决定与写成功互斥。
    attempt_id uuid NOT NULL,
    -- 引擎运行稳定引用；取值：最多 256 字符，可空，与 attempt_id 构成组合外键到原运行绑定，WORKFLOW 用途必填。
    run_id varchar(256),
    -- 原执行纪元；取值：正整数，可空，与当前接纳围栏分别核验，不能把新纪元写入原证明。
    epoch bigint,
    -- 成果用途；取值：非空文本，必填，由成果接纳契约校验，不以空串代替未知用途。
    purpose text NOT NULL,
    -- 原证明稳定引用；取值：最多 512 字符，可空，ACCEPTED 必填，由成果权威在线校验，不存证明全文。
    proof_ref varchar(512),
    -- 原证明纪元；取值：正整数，可空，与 epoch 分列核验。
    proof_epoch bigint,
    -- 确切版本与 Ref 集，边界清晰且有版本与大小限制；取值：jsonb 对象或 NULL，最多 65536 字节，不藏业务唯一键或凭据。
    version_refs jsonb,
    -- 成果保护稳定引用；取值：最多 256 字符，可空，与 hold_ref 由成果域精确版本保护回执给出。
    hold_ref varchar(256),
    -- 原保护回执稳定引用；取值：最多 256 字符，可空，ACCEPTED 必填，未持有确定回执不得成功。
    protection_receipt_ref varchar(256),
    -- 原绑定稳定引用；取值：最多 256 字符，可空，与 closure_ref 一并同事务保存以便追溯，不复制账本。
    binding_ref varchar(256),
    -- 闭合稳定引用；取值：最多 256 字符，可空，CLOSED_WITHOUT_ACCEPTANCE 时按原围栏核验。
    closure_ref varchar(256),
    -- 计量快照摘要，含可信读取水位；取值：sha256: 加 64 位小写十六进制，共 71 字符，可空，ACCEPTED 必填，不存账本正文。
    metering_snapshot_digest varchar(71),
    -- 接纳决定；取值：ACCEPTED 或 CLOSED_WITHOUT_ACCEPTANCE，必填，关旧决定与写成功互斥。
    decision text NOT NULL,
    -- 决定时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填，重放不因证据过期改写已完成终态。
    decided_at timestamptz DEFAULT now() NOT NULL,
    -- 事实登记时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填，追加事实不强加 updated_at。
    recorded_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_acceptance_decisions PRIMARY KEY (environment_ref, tenant_id, acceptance_id),
    CONSTRAINT uk_acceptance_decisions_attempt_purpose UNIQUE (environment_ref, tenant_id, task_id, attempt_id, purpose),
    CONSTRAINT fk_acceptance_decisions_task FOREIGN KEY (environment_ref, tenant_id, task_id)
        REFERENCES task_runtime.tasks (environment_ref, tenant_id, task_id),
    CONSTRAINT fk_acceptance_decisions_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT fk_acceptance_decisions_run FOREIGN KEY (environment_ref, tenant_id, run_id, attempt_id)
        REFERENCES task_runtime.workflow_run_bindings (environment_ref, tenant_id, run_id, attempt_id),
    CONSTRAINT ck_acceptance_decisions_decision CHECK (decision IN ('ACCEPTED', 'CLOSED_WITHOUT_ACCEPTANCE')),
    CONSTRAINT ck_acceptance_decisions_accepted CHECK (
        decision <> 'ACCEPTED' OR (proof_ref IS NOT NULL AND protection_receipt_ref IS NOT NULL AND metering_snapshot_digest IS NOT NULL)
    ),
    CONSTRAINT ck_acceptance_decisions_digest CHECK (metering_snapshot_digest IS NULL OR metering_snapshot_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT ck_acceptance_decisions_version_refs CHECK (version_refs IS NULL OR jsonb_typeof(version_refs) = 'object'),
    CONSTRAINT ck_acceptance_decisions_epoch CHECK (epoch IS NULL OR epoch >= 1),
    CONSTRAINT ck_acceptance_decisions_proof_epoch CHECK (proof_epoch IS NULL OR proof_epoch >= 1),
    CONSTRAINT ck_acceptance_decisions_refs CHECK (purpose <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.acceptance_decisions IS '任务运行库拥有的成果接纳决定；无任务写锁时取精确版本保护回执，本库短事务核对后原子保存终态与原绑定／闭合引用／计量快照摘要，不复制账本、不重复关门';

CREATE INDEX idx_acceptance_decisions_attempt
    ON task_runtime.acceptance_decisions (environment_ref, tenant_id, attempt_id, decided_at, acceptance_id);

-- D · 后台执行位与分层公平 -----------------------------------------------------

CREATE TABLE task_runtime.background_execution_slots (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 每登记对应唯一预留执行位 slot_ref；取值：最多 256 字符，必填，与领取、容量占用及公平预记同一事务原子锁定。
    slot_ref varchar(256) NOT NULL,
    -- 所属根任务稳定引用；取值：原生 uuid，必填，与作用域构成组合外键。
    task_id uuid NOT NULL,
    -- 所属尝试稳定引用；取值：原生 uuid，必填，与作用域构成组合外键。
    attempt_id uuid NOT NULL,
    -- 关联领取标识；取值：原生 uuid，必填，与 epoch 构成组合外键，同 run_key 只占位一次。
    claim_id uuid NOT NULL,
    -- 关联领取代次；取值：正整数，必填，旧执行代次不得提交或释放新执行位。
    epoch bigint NOT NULL,
    -- 原登记稳定引用；取值：最多 256 字符，必填，领取事务锁定原 registration_ref 与 revision，登记停用或到期不撤销已独立授权的收口资格。
    registration_ref varchar(256) NOT NULL,
    -- 原登记修订；取值：正整数，必填，与契约档、slot_ref 一同锁定，不以当前部署切换改绑在途执行位。
    registration_revision bigint NOT NULL,
    -- 契约档；取值：PILOT 或 P0_BG_TARGET_V1，必填，不是新的幂等命名空间。
    contract_profile text NOT NULL,
    -- 共享容量池；取值：最多 256 字符，必填，平台账号单模型 BACKGROUND 首期限定，不由领取次数推导容量。
    capacity_pool varchar(256) NOT NULL,
    -- 轻重档；取值：LIGHT 或 HEAVY，必填，与 attempts.tier 快照一致，不反改在途档位。
    tier text NOT NULL,
    -- 占位时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填，执行后校正从此刻到可靠释放采集。
    occupied_at timestamptz DEFAULT now() NOT NULL,
    -- 可信停止／回收证据稳定引用；取值：最多 512 字符，可空，RELEASED 必填；租约到期、Pod 删除受理或节点失联不提前释放。
    release_evidence_ref varchar(512),
    -- 执行位释放时点；取值：timestamptz，可空，接口统一 UTC，释放未确认标未决、不当完成样本。
    released_at timestamptz,
    -- 执行后校正：占用时长；取值：bigint 毫秒（_ms），可空且非负，RELEASED 必填，只用于后续任务档位校正。
    duration_ms bigint,
    -- 执行后校正：调用次数；取值：非负整数，可空，RELEASED 必填，不转写 Token 预算或收费账本。
    call_count integer,
    -- 执行后校正：重试次数；取值：非负整数，可空，RELEASED 必填。
    retry_count integer,
    -- 执行后校正：实际并发占位；取值：非负整数，可空，RELEASED 必填，与容量池和轻重档一并解释。
    actual_concurrency integer,
    -- 执行后校正：结果；取值：非空文本，可空，RELEASED 必填，由后台调度契约校验，不以空串代替未知。
    calibration_result text,
    -- 执行后校正样本，边界清晰且有版本与大小限制；取值：jsonb 对象或 NULL，最多 65536 字节，不藏业务唯一键或凭据。
    calibration_snapshot jsonb,
    -- 有效变更更新时点；取值：timestamptz，默认当前时点，必填，占位与释放是同一行的两个生命周期阶段。
    updated_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_background_execution_slots PRIMARY KEY (environment_ref, tenant_id, slot_ref),
    CONSTRAINT uk_background_execution_slots_run_key UNIQUE (environment_ref, tenant_id, claim_id, epoch),
    CONSTRAINT fk_background_execution_slots_claim FOREIGN KEY (environment_ref, tenant_id, claim_id, epoch)
        REFERENCES task_runtime.claims (environment_ref, tenant_id, claim_id, epoch),
    CONSTRAINT fk_background_execution_slots_task FOREIGN KEY (environment_ref, tenant_id, task_id)
        REFERENCES task_runtime.tasks (environment_ref, tenant_id, task_id),
    CONSTRAINT fk_background_execution_slots_attempt FOREIGN KEY (environment_ref, tenant_id, attempt_id)
        REFERENCES task_runtime.attempts (environment_ref, tenant_id, attempt_id),
    CONSTRAINT ck_background_execution_slots_profile CHECK (contract_profile IN ('PILOT', 'P0_BG_TARGET_V1')),
    CONSTRAINT ck_background_execution_slots_tier CHECK (tier IN ('LIGHT', 'HEAVY')),
    CONSTRAINT ck_background_execution_slots_release CHECK (
        (released_at IS NULL AND release_evidence_ref IS NULL AND calibration_result IS NULL)
        OR (released_at IS NOT NULL AND release_evidence_ref IS NOT NULL AND calibration_result IS NOT NULL
            AND duration_ms IS NOT NULL AND call_count IS NOT NULL AND retry_count IS NOT NULL AND actual_concurrency IS NOT NULL)
    ),
    CONSTRAINT ck_background_execution_slots_calibration CHECK (
        (duration_ms IS NULL OR duration_ms >= 0) AND (call_count IS NULL OR call_count >= 0)
        AND (retry_count IS NULL OR retry_count >= 0) AND (actual_concurrency IS NULL OR actual_concurrency >= 0)
        AND (calibration_snapshot IS NULL OR jsonb_typeof(calibration_snapshot) = 'object')
    ),
    CONSTRAINT ck_background_execution_slots_refs CHECK (
        slot_ref <> '' AND registration_ref <> '' AND registration_revision >= 1 AND capacity_pool <> ''
        AND epoch >= 1 AND environment_ref <> '' AND tenant_id <> ''
    )
);

COMMENT ON TABLE task_runtime.background_execution_slots IS '任务运行库拥有的预留执行位占位与可信释放证据，执行后校正样本并入占位→释放同一行；只有可信停止／回收证据才释放，租约到期不提前释放';

CREATE INDEX idx_background_execution_slots_registration
    ON task_runtime.background_execution_slots (environment_ref, tenant_id, registration_ref, registration_revision, occupied_at, slot_ref);

CREATE INDEX idx_background_execution_slots_pending_release
    ON task_runtime.background_execution_slots (environment_ref, tenant_id, occupied_at, slot_ref)
    WHERE released_at IS NULL;

CREATE TABLE task_runtime.background_fairness_usage (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出。
    tenant_id varchar(160) NOT NULL,
    -- 公平层级；取值：ORG／PROJECT／USER，必填，组织 → 项目 → 用户分层加权，不只按用户层判定。
    level text NOT NULL,
    -- 使用方稳定引用；取值：最多 256 字符，必填，与层级、环境、租户构成作用域，不复制身份档案。
    subject_ref varchar(256) NOT NULL,
    -- 稳定事件键，预记／校正／结清各一条且同领取不重复预记；取值：最多 256 字符，必填，由后台调度契约给出。
    event_key varchar(256) NOT NULL,
    -- 上级层级稳定引用；取值：最多 256 字符，可空，用于分层加权，空闲或新组从所属同级当前公平基线参与。
    parent_ref varchar(256),
    -- 归一化权重；取值：numeric(12,6)，严格大于 0，必填，与策略版本绑定，不用领取次数替代资源用量。
    normalized_weight numeric(12, 6) NOT NULL,
    -- 公平策略修订；取值：正整数，必填，重启不清零，修订切换由后台调度契约校验。
    policy_revision bigint NOT NULL,
    -- 本事件后的分层加权虚拟运行时间进度；取值：bigint 毫秒（_ms），非负，必填，当前进度按稳定排序取最新一行，不原地改写历史。
    virtual_runtime_ms bigint NOT NULL,
    -- 事实种类；取值：PRERECORD／CORRECTION／SETTLE，必填，领取时预记、运行中定期校正、释放时按实际占用结清。
    usage_kind text NOT NULL,
    -- 预算修订稳定引用；取值：正整数，必填，与计量快照摘要分列，不作为 Token 预算或收费账本。
    budget_revision bigint NOT NULL,
    -- 事件与消费水位；取值：非负 bigint，必填，由调度契约校验，不以零值代替未知。
    watermark bigint NOT NULL,
    -- 业务发生时点，接口统一 UTC；取值：timestamptz，必填，与记录时点分列。
    occurred_at timestamptz NOT NULL,
    -- 事实登记时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填，追加事实不强加 updated_at。
    recorded_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_background_fairness_usage PRIMARY KEY (environment_ref, tenant_id, level, subject_ref, event_key),
    CONSTRAINT ck_background_fairness_usage_level CHECK (level IN ('ORG', 'PROJECT', 'USER')),
    CONSTRAINT ck_background_fairness_usage_kind CHECK (usage_kind IN ('PRERECORD', 'CORRECTION', 'SETTLE')),
    CONSTRAINT ck_background_fairness_usage_weight CHECK (normalized_weight > 0),
    CONSTRAINT ck_background_fairness_usage_progress CHECK (virtual_runtime_ms >= 0 AND watermark >= 0),
    CONSTRAINT ck_background_fairness_usage_revision CHECK (policy_revision >= 1 AND budget_revision >= 1),
    CONSTRAINT ck_background_fairness_usage_refs CHECK (subject_ref <> '' AND event_key <> '' AND environment_ref <> '' AND tenant_id <> '')
);

COMMENT ON TABLE task_runtime.background_fairness_usage IS '任务运行库拥有的分层加权虚拟运行时间进度与预记／校正／结清去重事实；领取时预记、释放时结清，与执行位占位同事务提交，重启不清零、不用于 Token 预算';

CREATE INDEX idx_background_fairness_usage_current
    ON task_runtime.background_fairness_usage (environment_ref, tenant_id, level, subject_ref, occurred_at, event_key);

CREATE INDEX idx_background_fairness_usage_kind
    ON task_runtime.background_fairness_usage (environment_ref, tenant_id, usage_kind, recorded_at, event_key);

-- 租户作用域 RLS：事务内由受信服务上下文设置 control_plane.tenant_id；GUC 缺失或为空时策略返回 false（失败关闭）。
-- FORCE 使表所有者与迁移角色同样受策略约束；迁移／授权发布角色由责任域按需配置 BYPASSRLS 或显式 GUC，运行环境与泳道仍由查询条件与应用判权保证。

ALTER TABLE task_runtime.configs ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.configs FORCE ROW LEVEL SECURITY;
CREATE POLICY p_configs_tenant ON task_runtime.configs
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.previews ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.previews FORCE ROW LEVEL SECURITY;
CREATE POLICY p_previews_tenant ON task_runtime.previews
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.tasks ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.tasks FORCE ROW LEVEL SECURITY;
CREATE POLICY p_tasks_tenant ON task_runtime.tasks
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.attempts ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.attempts FORCE ROW LEVEL SECURITY;
CREATE POLICY p_attempts_tenant ON task_runtime.attempts
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.operations ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.operations FORCE ROW LEVEL SECURITY;
CREATE POLICY p_operations_tenant ON task_runtime.operations
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.claims ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.claims FORCE ROW LEVEL SECURITY;
CREATE POLICY p_claims_tenant ON task_runtime.claims
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.events ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.events FORCE ROW LEVEL SECURITY;
CREATE POLICY p_events_tenant ON task_runtime.events
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.results ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.results FORCE ROW LEVEL SECURITY;
CREATE POLICY p_results_tenant ON task_runtime.results
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.workflow_version_dispatches ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.workflow_version_dispatches FORCE ROW LEVEL SECURITY;
CREATE POLICY p_workflow_version_dispatches_tenant ON task_runtime.workflow_version_dispatches
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.workflow_run_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.workflow_run_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY p_workflow_run_bindings_tenant ON task_runtime.workflow_run_bindings
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.acceptance_decisions ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.acceptance_decisions FORCE ROW LEVEL SECURITY;
CREATE POLICY p_acceptance_decisions_tenant ON task_runtime.acceptance_decisions
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.background_execution_slots ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.background_execution_slots FORCE ROW LEVEL SECURITY;
CREATE POLICY p_background_execution_slots_tenant ON task_runtime.background_execution_slots
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));

ALTER TABLE task_runtime.background_fairness_usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_runtime.background_fairness_usage FORCE ROW LEVEL SECURITY;
CREATE POLICY p_background_fairness_usage_tenant ON task_runtime.background_fairness_usage
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));
