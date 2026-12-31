-- 大树材料授权库空库基线（评审稿，非冻结）：逻辑库 material-authority / 库名与 Schema task_material。
-- 文件名统一为 schema.sql；代码目录按库名 task_material/ 隔离，即 ./database/{库名}/schema.sql（相对模块代码根），为 2026-12-29 最终裁决的唯一现行口径、不再变更。
-- 依据：大树总体技术方案 V3.5 §2/§9/§11/§11.1、大树任务中心服务技术方案-正式版-V1.0 §1/§2/§3.1/§6、大树任务中心 API 接口详细设计-正式版-V1.0 与任务协调模块附件 §6.1（仅稳定引用、有效期与撤权语义）、数据库设计规范 V1.1 §1–§7，以及 openspec/changes/dashu-task/design.md 的 5 组 14 张首版目标表裁决（本库 1 张）。
-- `dashu-ai-services` 仓与统一 database/ 根已不存在；统一根 <库名>.sql 正式入口、13 份基线名与 check_layout.py 的 SCHEMAS/SERVICES/expected/extra 登记／跨仓改造清单一并废弃，只作历史对照。
-- 本文件标「评审稿，非冻结」：只含首版材料授权库 1 张表 access_facts；独立调度库 3 张、C02 轮询决定 1 张与 W1 止写／对账决定 2 张共 6 张候选默认关闭，不进入基线；不建任务材料关联表、task_read_grants／task_list_cursors 可重建读优化表或跨域镜像。
-- 方案 §3.1 明确 task_material.access_facts 不含任务 ID，不是任务材料关联表；任务事实另库 task_runtime，本文件内全部对象限于 task_material 单库 Schema，无跨库外键、JOIN、共享写账号或分布式事务。
-- 任务侧读角色与材料来源写角色分开配置，运行／迁移／授权发布角色分离；查询仍判断有效期与撤权水位，撤权后不复活已撤销授权，不把只读投影当实时验权权威。
-- 所有环境共用同一套结构口径，不按环境复制、派生或改写 DDL，不设 candidate/、_review/、评审索引或第二份基线 SQL；环境差异只在连接、账号、凭据与授权配置。
-- 每个字段正上方紧贴一行中文 -- 注释「含义和用途；取值：范围、单位、是否可空等」；COMMENT ON TABLE 保留但不替代行上注释；不以 COMMENT ON COLUMN 替代。
-- 作用域来自受信服务上下文的 environment_ref／tenant_id，不由请求体自报；任务表启用并强制 RLS，租户以事务作用域 control_plane.tenant_id 限定，连接池切换租户不残留上下文。
-- 摘要格式统一 sha256: 加 64 位小写十六进制；接口统一 UTC；不存材料正文、令牌、凭据、密钥或敏感全文日志。
-- 每个逻辑库独立执行；角色授权由责任域按需配置。仅用于全新空库，不执行历史迁移、不回填、不启用候选。TDB-Q1–TDB-Q5、TDB-G1–TDB-G3 仍为 GATE_PENDING，本文件不代表责任域联签、结构冻结或生产放行。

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

CREATE SCHEMA task_material;

SET default_tablespace = '';
SET default_table_access_method = heap;

-- E · 材料授权事实（本库只含 access_facts） -----------------------------------

CREATE TABLE task_material.access_facts (
    -- 可信部署环境引用，用于环境隔离与作用域组合键；取值：最多 256 字符，必填，由受信服务上下文给出，不接受请求体自报。
    environment_ref varchar(256) NOT NULL,
    -- 可信租户标识，与环境构成隔离作用域；取值：最多 160 字符，必填，由受信服务上下文给出，RLS 按事务作用域限定本列。
    tenant_id varchar(160) NOT NULL,
    -- 材料来源事实稳定标识；取值：原生 uuid，必填，服务端生成，追加事实不原地改写历史。
    fact_id uuid NOT NULL,
    -- 材料来源稳定引用；取值：最多 512 字符，必填，由材料权威在线校验，不存材料正文或对象文件。
    material_source_ref varchar(512) NOT NULL,
    -- 授权发布代次，与材料版本、生效边界共同约束事实；取值：正整数，必填，撤权不覆盖已提交代次。
    publication_generation bigint NOT NULL,
    -- 材料版本稳定引用；取值：最多 256 字符，可空，确切版本由材料权威核验，不以空串代替未知。
    material_version varchar(256),
    -- 材料规范化摘要，用于版本验真；取值：sha256: 加 64 位小写十六进制，共 71 字符，可空，排除凭据与诊断头。
    material_digest varchar(71),
    -- 事实种类；取值：GRANTED 或 REVOKED，必填，撤权以追加事实表达，不原地改已授权行。
    fact_kind text NOT NULL,
    -- 生效边界，接口统一 UTC；取值：timestamptz，必填，查询仍判断有效期，不以伪造日期代替未知。
    effective_at timestamptz NOT NULL,
    -- 失效边界，接口统一 UTC；取值：timestamptz，可空，严格大于生效边界；可空表示未设上限，由材料契约校验，不以零值代替未知。
    expires_at timestamptz,
    -- 撤权时点，接口统一 UTC；取值：timestamptz，可空，仅 REVOKED 非空，撤权传播后不复活已撤销授权。
    revoked_at timestamptz,
    -- 撤权与删除传播水位；取值：非负 bigint，默认 0，必填，由材料契约校验，未确认传播不按固定 TTL 清理。
    revocation_watermark bigint DEFAULT 0 NOT NULL,
    -- 业务发生时点，接口统一 UTC；取值：timestamptz，必填，与登记时点分列。
    occurred_at timestamptz NOT NULL,
    -- 事实登记时点，接口统一 UTC；取值：timestamptz，默认当前时点，必填，追加事实不强加 updated_at。
    recorded_at timestamptz DEFAULT now() NOT NULL,
    CONSTRAINT pk_access_facts PRIMARY KEY (environment_ref, tenant_id, fact_id),
    CONSTRAINT uk_access_facts_source_generation UNIQUE (environment_ref, tenant_id, material_source_ref, publication_generation, fact_kind),
    CONSTRAINT ck_access_facts_kind CHECK (fact_kind IN ('GRANTED', 'REVOKED')),
    CONSTRAINT ck_access_facts_period CHECK (expires_at IS NULL OR expires_at > effective_at),
    CONSTRAINT ck_access_facts_digest CHECK (material_digest IS NULL OR material_digest ~ '^sha256:[0-9a-f]{64}$'),
    CONSTRAINT ck_access_facts_revoked CHECK (
        (fact_kind = 'GRANTED' AND revoked_at IS NULL) OR (fact_kind = 'REVOKED' AND revoked_at IS NOT NULL)
    ),
    CONSTRAINT ck_access_facts_refs CHECK (
        material_source_ref <> '' AND publication_generation >= 1 AND revocation_watermark >= 0
        AND environment_ref <> '' AND tenant_id <> ''
    )
);

COMMENT ON TABLE task_material.access_facts IS '材料授权库拥有的材料来源事实、授权发布代次、有效期与撤权传播水位；不含任务 ID、不是任务材料关联表，任务侧读角色与材料来源写角色分开，撤权不复活已撤销授权';

CREATE INDEX idx_access_facts_scope_effective
    ON task_material.access_facts (environment_ref, tenant_id, effective_at, expires_at, fact_id);

CREATE INDEX idx_access_facts_revocation
    ON task_material.access_facts (environment_ref, tenant_id, revocation_watermark, revoked_at, fact_id);

ALTER TABLE task_material.access_facts ENABLE ROW LEVEL SECURITY;
ALTER TABLE task_material.access_facts FORCE ROW LEVEL SECURITY;
CREATE POLICY p_access_facts_tenant ON task_material.access_facts
    USING (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160))
    WITH CHECK (tenant_id = nullif(current_setting('control_plane.tenant_id', true), '')::varchar(160));
