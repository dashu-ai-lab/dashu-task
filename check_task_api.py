#!/usr/bin/env python3
"""同步任务线规的共享约束，并按方案主分册检查宿主接口清单。"""
import argparse
import copy
import json
import re
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent
WORKSPACE = ROOT.parent
CONTROL = WORKSPACE / 'dashu-control-panel'
DOCS = WORKSPACE / 'dashu-document' / '03-接口协议' / '02-服务 API 分册'
CATALOG = DOCS / '大树任务中心 API 接口详细设计-正式版-V1.0.md'
IDENTITY_PEER_FILE = WORKSPACE / 'dashu-identity' / 'openapi.workflow-input-identity-target.yaml'
METHODS = {'get', 'post', 'patch', 'put', 'delete'}
COORDINATION = ROOT / 'openapi.task-coordination-v1-review.yaml'
RUNTIME = ROOT / 'openapi.runtime-config-v1-review.yaml'
DEBUG = ROOT / 'openapi.workflow-debug-target.v1.yaml'
HANDOFF = CONTROL / 'openapi.control-v2-handoff-review.yaml'
WORKER_TARGET = ROOT / 'openapi.worker-task-background-target-v1-review.yaml'
METERING_HANDOFF = ROOT / 'openapi.task-metering-handoff-v1-review.yaml'
TASK_HOST = 'dashu-task'
LEGACY = {'listTaskArtifacts', 'readDifyNodeExecutionBinding', 'readAutonomousDifyDispatch',
          'checkAutonomousDifyNodeAuthorization'}
SHARED_COORDINATION = ('TaskInput', 'TaskPreview', 'TaskSubmit', 'Task', 'TaskOperation', 'Claim',
                       'TaskEvent', 'ClaimEvent', 'TaskAccepted', 'RuntimeResourceSelection')


# 评审编号只用于追溯，不参与授权；不得按路径顺序重新编号。
ACTION_REVIEWS = {
    'createSchedulePlan': 'A01', 'listSchedulePlans': 'A02', 'getSchedulePlan': 'A03',
    'updateSchedulePlan': 'A04', 'changeSchedulePlanState': 'A05', 'listScheduleOccurrences': 'A06',
    'reconcileScheduleOccurrence': 'A07', 'acceptScheduledTask': 'A08',
    'acceptWorkflowDebugRun': 'A09', 'authorizeWorkflowRuntime': 'A10',
    'checkWorkflowDebugAdmission': 'A11', 'readWorkflowDebugInputs': 'A12',
    'readWorkflowReleaseInput': 'A13', 'getArtifactAcceptanceDecision': 'A14',
}
REVIEW_FIELD = 'x-permission-review-id'


def mark_action_review(op):
    name = op['operationId']
    if name in ACTION_REVIEWS:
        op[REVIEW_FIELD] = ACTION_REVIEWS[name]
        op['x-permission-action-status'] = 'JOINT_REGISTRATION_REQUIRED'


def load(path):
    return yaml.safe_load(path.read_text(encoding='utf-8'))


def operations(spec):
    for path, item in spec['paths'].items():
        for method, op in item.items():
            if method in METHODS:
                yield method, path, op


def by_id(spec):
    return {op['operationId']: op for _, _, op in operations(spec)}


def body(op):
    return op['requestBody']['content']['application/json']


def synchronize(target, spec, coordination):
    current, public = by_id(spec), by_id(target)
    for name in ('Claim', 'ClaimEvent', 'TaskOperation'):
        spec['components']['schemas'][name] = copy.deepcopy(target['components']['schemas'][name])
    for local, canonical in [('renewClaim', 'renewClaim'), ('completeClaim', 'completeClaim'),
                             ('renewWorkerClaim', 'renewClaim'), ('completeWorkerClaim', 'completeClaim')]:
        if local in current:
            body(current[local])['schema'] = copy.deepcopy(body(public[canonical])['schema'])
            if canonical == 'completeClaim':
                content = body(current[local])
                samples = list(content.get('examples', {}).values())
                for wrapper in samples + [{'value': content.get('example', {})}]:
                    example = wrapper.get('value', {})
                    if example.get('outcome') != 'FAILED':
                        example.pop('failure_code', None)
    event = current['listTaskEvents']
    event['responses']['409'] = copy.deepcopy(public['listTaskEvents']['responses']['409'])
    event['x-request-query-requirements'] = copy.deepcopy(public['listTaskEvents']['x-request-query-requirements'])
    spec['components']['schemas']['TaskEvent'] = copy.deepcopy(target['components']['schemas']['TaskEvent'])
    success = current['cancelTask']['responses']['200']['content']['application/json']['schema']
    canonical = public['cancelTask']['responses']['200']['content']['application/json']['schema']
    success['properties']['data'] = copy.deepcopy(canonical['properties']['data'])
    if coordination:
        for name, field in [('TaskInput', 'runtime_resources'), ('TaskPreview', 'allowed_execution_modes')]:
            local_props = spec['components']['schemas'][name]['properties']
            canonical = target['components']['schemas'][name]['properties'][field]
            if field == 'runtime_resources':
                # 私有分册保留自己的选择项组件引用，只同步约束。
                local_props[field].update({key: copy.deepcopy(value) for key, value in canonical.items()
                                           if key != 'items'})
            else:
                local_props[field] = copy.deepcopy(canonical)
        schemas = spec['components']['schemas']
        for name in ('TaskSubmit', 'RuntimeConfigRef', 'TemplateVersion'):
            schemas[name] = copy.deepcopy(target['components']['schemas'][name])
        align_worker_access(spec, current)
        align_coordination_decision_handoff(spec, current)
        for keyword in ('if', 'then'):
            schemas['TaskInput'][keyword] = copy.deepcopy(target['components']['schemas']['TaskInput'][keyword])
        event['description'] = public['listTaskEvents']['description']
        align_coordination_operations(current, public, schemas)
        align_read_candidates(spec, public, target['components']['schemas'])
        align_acceptance_decision(current, schemas)
        for method, path, op in list(operations(spec)):
            if op['operationId'] in LEGACY:
                del spec['paths'][path][method]
                if not set(spec['paths'][path]) & METHODS:
                    del spec['paths'][path]
        for scheme in ('nodeRecovery', 'autonomousAppDispatchRead'):
            spec['components']['securitySchemes'].pop(scheme, None)


WORKER_OPERATIONS = ('claimNextBackgroundTask', 'readWorkerClaim', 'renewWorkerClaim',
                     'recordWorkerClaimEvent', 'completeWorkerClaim')
RUNTIME_COORDINATES = ['task_id', 'attempt_id', 'claim_id', 'epoch']
IDENTITY_INPUT_REVIEW = '../../access/dashu-identity/openapi.workflow-input-identity-target.yaml'


def align_worker_access(spec, current):
    spec['components']['securitySchemes']['workerWorkloadMTLS'] = {
        'type': 'mutualTLS', 'description': 'TLS 1.3；验证 Worker 工作负载并核对短期凭据的证书绑定。',
    }
    for name in WORKER_OPERATIONS:
        op = current[name]
        op['security'] = [{'workerRuntime': [], 'workerWorkloadMTLS': []}]
        op['parameters'] = [p for p in op['parameters']
                            if not (p['in'] == 'header' and p['name'].lower() == 'x-task-delegation')]
        op['x-request-header-requirements'] = {'forbidden': ['X-Task-Delegation']}
        note = ' 必须同时使用 Worker mTLS 与绑定该证书的短期 Bearer，禁止 X-Task-Delegation。'
        if note not in op['description']:
            op['description'] += note


def align_coordination_decision_handoff(spec, current):
    # 身份正式协议 §3.4.3a 只覆盖已确认的 BACKGROUND 员工提交分支。
    spec['components']['securitySchemes']['taskBffWorkloadMTLS'] = {
        'type': 'mutualTLS', 'description': '登记的控制面提交工作负载直连身份；仅用于下述条件规则。',
    }
    start = current['startTask']
    start['x-task-review-decision'] = 'C01'
    start['x-request-header-requirements'] = {
        'when': {'body-pointer': '/submission/input/execution_mode', 'const': 'BACKGROUND'},
        'required': ['Authorization', 'X-Task-Delegation'],
        'security': [{'taskBff': [], 'taskBffWorkloadMTLS': []}],
        'credential-action': 'BACKGROUND_TASK_SUBMIT',
        'allow-other-credential-fallback': False,
    }
    header = next(p for p in start['parameters'] if p['name'] == 'X-Task-Delegation')
    header['description'] = ('BACKGROUND 员工分支必填；使用 Identity 成对签发的受众限定提交凭据。'
                             '其他分支仍须验证可信员工上下文，不因头可选而允许服务身份代办。')
    pull = current['claimNextBackgroundTask']
    pull['x-task-review-decision'] = 'C02'
    # 机器索引标识联评边界，不声明不存在的窗外查证 API 或正式保留时长。
    pull['x-worker-claim-recovery-review'] = {
        'reference': 'C02.1', 'status': 'JOINT_REVIEW_REQUIRED',
        'window-outside-write-replay': 'FORBIDDEN',
        'known-claim-coordinates': 'readWorkerClaim',
        'key-only-inquiry': 'TASK_AUTHORITY_REVIEW_ONLY',
        'key-only-inquiry-operation-registered': False,
        'replay-window-registration': 'PENDING',
        'instance-continuity-registration': 'PENDING',
        'sign-off-reference': 'C02.2',
        'sign-off-gates': {key: 'PENDING' for key in ('C02-I', 'C02-T', 'C02-Q')},
    }
    note = (' 确知本轮空才使用新键；历史回执不证明当前可执行。合法请求体固定为空对象，'
            '不把格式错误、凭据轮换或当前队列变化解释成同键异参。')
    if note not in pull['description']:
        pull['description'] += note
    for name in ('completeClaim', 'completeWorkerClaim'):
        op = current[name]
        op['x-task-review-decision'] = 'C03'
        actor = ('仅 BFF 代获准原设备' if name == 'completeClaim' else '仅受管原 Worker 实例')
        op['description'] = (
            f'{actor}。首次上报须验证当前有效尝试、领取、纪元及现时权限；结果和成果证据独立核验。'
            '旧纪元不新写；已持久结果按原坐标、原键原报文、现时查证权限恢复，'
            '不因历史领取失效而把获准查证误当成新上报，也不复活领取；无权或权威未知时不返回回执。'
            '同一作用域、同键异参 409002。持久处理回执不证明终态，外部事实未决按任务状态规则核对；'
            '不以 outcome 推导任务状态、成果可见或计量结清。'
            '获准读取最新状态应另查任务权威，不把新尝试快照冒充原回执。')
        if name == 'completeWorkerClaim':
            op['description'] += ' 必须同时使用 Worker mTLS 与绑定该证书的短期 Bearer，禁止 X-Task-Delegation。'


def align_acceptance_decision(current, schemas):
    op = current['getArtifactAcceptanceDecision']
    mark_action_review(op)
    op['x-task-freeze-status'] = 'JOINT_REVIEW_REQUIRED'
    op['description'] = (
        '仅成果服务专用工作负载按原 acceptance_id 只读查证；不回调成果域、不写任务状态。'
        'UNKNOWN、不可见或超时不能证明关闭。仅匹配原持久终态、完整绑定及版本全集才可解除保护，'
        '不授予删除或读取权限。关闭决定的空 hold_ref 仅适用于未取得回执的永久关闭与迟到保护。')
    headers = [copy.deepcopy(p) for p in current['listTaskSourceMaterials']['parameters']
               if p.get('name') in ('traceparent', 'tracestate', 'X-Request-ID')]
    op['parameters'] = [p for p in op['parameters'] if p.get('in') == 'path'] + headers
    for response in op['responses'].values():
        response['headers']['tracestate'] = {'required': False, 'schema': {'type': 'string'}}
    content = op['responses']['200']['content']['application/json']
    content.pop('example', None)
    content['examples'] = acceptance_decision_examples(CATALOG.read_text(encoding='utf-8'))
    fact = schemas['AcceptanceDecisionFact']['properties']
    for key in ('source_kind', 'purpose'):
        fact[key]['type'] = 'string'
    fact['decided_at']['pattern'] = r'^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,6}0*)?Z$'


def acceptance_decision_examples(text):
    blocks = re.findall(r'<!-- a14-response-examples -->\n```json\n(.*?)\n```', text, re.S)
    if len(blocks) != 1:
        raise ValueError('A14 固定报文区必须唯一')
    samples = json.loads(blocks[0])
    examples = {sample['data']['status'].lower(): {'value': sample} for sample in samples}
    if len(samples) != 3 or set(examples) != {'unknown', 'accepted', 'closed_without_acceptance'}:
        raise ValueError('A14 固定报文须覆盖且仅覆盖三种原决定状态')
    return examples


def align_coordination_operations(current, public, schemas):
    cancel = current['cancelTask']
    cancel['description'] = public['cancelTask']['description'] + (
        ' 按当前尝试围栏处理；断链、租约到期或取消受理都不是可信停止证据，'
        '也不证明在途调用未执行或用量为零。')
    cancel_data = cancel['responses']['200']['content']['application/json']['example']['data']
    cancel_data.update(status='RECONCILING', stage='CANCEL_REQUESTED')

    renewal = copy.deepcopy(schemas['Claim'])
    renewal['description'] = ('后台当前领取与本次服务端决定。CANCEL 不延长租约、不是取消终态；'
                              '不改变 Identity 颁发的身份凭据。')
    renewal['properties']['next_action'] = {'type': 'string', 'enum': ['CONTINUE', 'CANCEL']}
    renewal['required'].append('next_action')
    schemas['WorkerClaimRenewal'] = renewal
    op = current['renewWorkerClaim']
    op['description'] = (
        '仅原 Worker 实例可对 BACKGROUND 当前尝试续租。服务端核验当前有效持有权、epoch、'
        '有效期和权限；旧纪元 409001，撤权 403001，不续签身份凭据。'
        'CONTINUE 表示已续租，CANCEL 表示停止且不延长；同键重放仍复验当前事实，'
        '当前 CANCEL 优先于历史 CONTINUE，不能复活旧领取；同键异参 409002。'
        '未知回执用原键原报文查证，不换键。')
    content = op['responses']['200']['content']['application/json']
    content['schema']['properties']['data'] = {'$ref': '#/components/schemas/WorkerClaimRenewal'}
    sample = content.pop('example', None)
    if sample is None:
        sample = content['examples']['continue']['value']
    content['examples'] = {
        decision.lower(): {'value': dict(sample, data=dict(sample['data'], next_action=decision))}
        for decision in ('CONTINUE', 'CANCEL')
    }

    flow = current['startFlow']
    flow['description'] = flow['description'].replace(
        '新模板使用大树 Workflow Engine 的确切发布定义与获批节点运行配置。',
        '目标协议只使用大树 Workflow Engine 的确切发布定义与获批节点运行配置。',
    ).replace('Dify 仅按已批准的存量绑定运行，不自动回退。',
              '历史兼容另行评审，不通过本入口回退。')
    for name in list(schemas):
        if 'Dify' in name:
            schemas.pop(name)

    # P0-BG 是部署能力范围，不把后续扩展误写成通用 TaskInput 的限制。
    schemas['P0BackgroundTaskInput'] = {
        'description': 'P0-BG 只允许单模型、空运行资源选集。锁定配置和实际准入亦需验证。',
        'allOf': [{'$ref': '#/components/schemas/WorkerTaskInput'},
                  {'properties': {'runtime_resources': {'maxItems': 0}}}],
    }
    p0_pull = copy.deepcopy(schemas['WorkerPullResult'])
    p0_pull['description'] = 'P0-BG 领取；获领只返回单模型配置和空资源选集，空轮询保持三个 null。'
    granted = next(branch for branch in p0_pull['oneOf'] if '$ref' in branch['properties']['claim'])
    granted['properties']['input'] = {'$ref': '#/components/schemas/P0BackgroundTaskInput'}
    schemas['P0WorkerPullResult'] = p0_pull
    note = ' P0-BG 只发放单模型、runtime_resources=[] 的任务，不启用插件、MCP、Skill 或内置工具。'
    claim = current['claimNextBackgroundTask']
    claim.pop('x-p0-bg-input-schema', None)
    if note not in claim['description']:
        claim['description'] += note
    rsp = claim['responses']['200']['content']['application/json']
    rsp['schema']['properties']['data'] = {'$ref': '#/components/schemas/P0WorkerPullResult'}
    rsp['examples']['claimed']['value']['data']['input']['runtime_resources'] = []


def align_read_candidates(spec, public, canonical):
    schemas = spec['components']['schemas']
    for name in ('Material', 'MaterialList', 'Budget'):
        schemas[name] = copy.deepcopy(canonical[name])
    headers = [copy.deepcopy(p) for p in spec['paths']['/task-drafts/preview']['post']['parameters']
               if p['in'] == 'header']
    for header in headers:
        if header['name'] == 'X-Task-Delegation':
            header.update(required=True, description='员工代办必填；验证独立受众、主体与委托链。')
    source = public['listTaskMaterials']
    material = reader_candidate('listTaskSourceMaterials', '列出任务来源材料分片', 'material.list',
                                source, headers, (400, 401, 403, 404, 429, 500, 502, 503, 504))
    material['x-public-consumer'] = '/api/v2/task-materials'
    material['x-joint-review-decisions'] = ['R1', 'R2']
    material['parameters'] += [copy.deepcopy(p) for p in source['parameters'] if p['in'] == 'query']
    material['description'] = (
        '仅返回任务来源登记为可选、且对当前员工有权的不可变材料版本；'
        '不扫描任务历史，不复制知识或成果目录，不签发读票据。'
        'project_ref 仅收窄已授权项目，q 仅匹配获权材料显示名称；'
        '游标锁定来源水位、稳定顺序和主体/范围/筛选，每页重验权限。'
        '分片或权限不可判定时返回错误，不伪造成功空页；跨源聚合由 BFF 负责。')
    material['responses']['200'] = copy.deepcopy(source['responses']['200'])
    material['responses']['200']['description'] = '仅任务来源分片，不代表全部获准材料。'
    spec['paths']['/task-materials'] = {'get': material}

    preview = public['previewTask']
    quota = reader_candidate('checkTaskQuota', '普通任务只读额度预检', 'task.preview',
                             preview, headers, (400, 401, 403, 404, 429, 500, 502, 503, 504))
    quota['x-joint-review-decisions'] = ['R3', 'R4']
    quota['description'] = (
        '仅普通任务 OPEN_TASK/REQUIREMENT；复用已验证员工范围及任务预览输入，'
        '由任务中心读取权威主体、资源配置、执行上限和费率并计算估算，计量 `/task-budget-checks` '
        '复核账户覆盖和账本；不接受调用方自报额度、费率、估算或组织归属。'
        '仅在现有计量契约可逐资源表达正数单单位估算且收到计量业务状态时返回 200 Budget；'
        'UNKNOWN 或 INSUFFICIENT 均阻断受理。全免费或零额覆盖无法证明时不得进入成功分支；'
        '不支持场景的拒绝映射待联合确认。权威依赖不可用不改写成余额不足或虚构估算。'
        '不保存预览凭证、不建任务、不预占、不授权物理发送；不替代受理复核和调用时原子准入。')
    preview_input = body(preview)['example']['input']
    quota['requestBody'] = {'required': True, 'content': {'application/json': {
        'schema': {'type': 'object', 'additionalProperties': False, 'required': ['input'],
                   'properties': {'input': {'$ref': '#/components/schemas/TaskInput'}}},
        'example': {'input': copy.deepcopy(preview_input)},
    }}}
    success = copy.deepcopy(preview['responses']['200'])
    success['description'] = '只读预算快照；不代表预占、任务受理或执行许可。'
    content = success['content']['application/json']
    # 仅本候选对齐计量的正数预检；不修改公开 Budget 的可表达范围。
    content['schema']['properties']['data'] = {'allOf': [
        {'$ref': '#/components/schemas/Budget'},
        {'properties': {'estimated_units': {'not': {'pattern': r'^0(\.0+)?$'}}}},
    ]}
    sample_budget = content.pop('example')['data']['budget']
    content['examples'] = {
        state.lower(): {'value': {'code': 0, 'message': 'success', 'data': dict(sample_budget, status=state)}}
        for state in ('AVAILABLE', 'INSUFFICIENT', 'UNKNOWN')
    }
    quota['responses']['200'] = success
    spec['paths']['/quota-prechecks'] = {'post': quota}


def reader_candidate(operation_id, summary, action, backbone, headers, statuses):
    return {
        'operationId': operation_id, 'summary': summary,
        'tags': ['任务与成果'], 'security': [{'taskBff': []}],
        'x-permission-action': action, 'x-task-freeze-status': 'JOINT_REVIEW_REQUIRED',
        'parameters': copy.deepcopy(headers),
        'responses': {str(s): copy.deepcopy(backbone['responses'][str(s)]) for s in statuses},
    }


def synchronize_runtime(spec, canonical):
    spec['paths'].pop('/autonomous-dify-node-authorization-checks', None)
    op = spec['paths']['/non-task-runtime-config-checks']['post']
    op['description'] = ('仅身份或受管网关专用受众。只处理 INTERACTIVE：核验原设备、平台会话、'
                         '会话状态、锁定版本、截止、绑定代次、具体工具和当前权限；'
                         '不创建领取、不授权物理发送、不缓存或升级配置。')
    body(op).get('examples', {}).pop('dify', None)
    op['responses']['200']['content']['application/json']['examples'].pop('dify', None)
    schemas = spec['components']['schemas']
    for name in ('RuntimeConfigResolutionInput', 'EffectiveRuntimeConfig'):
        schemas[name]['properties']['engine']['enum'] = ['HARNESS']
    for name in ('RuntimeConfigResolutionInput', 'InteractiveResolutionInput', 'EffectiveRuntimeConfig'):
        schemas[name]['properties']['runtime_resources'] = copy.deepcopy(
            canonical['TaskInput']['properties']['runtime_resources'])
    ops = by_id(spec)
    ops['readEffectiveRuntimeConfig']['x-request-query-requirements'] = {
        'discriminator': 'phase', 'cases': {
            'CONFIRM': {'forbidden': RUNTIME_COORDINATES},
            'EXECUTE': {'required': RUNTIME_COORDINATES},
        },
    }
    resolver = ops['resolveRuntimeConfig']
    resolver['description'] = resolver['description'].replace(
        'Dify模板节点只可从服务端锁定模板读入，不能把此接口变成桌面任意选模型入口。', '')
    spec['components']['securitySchemes'].pop('autonomousAppVerifier', None)
    schemas['NonTaskExecutionContext'] = {'$ref': '#/components/schemas/InteractiveExecutionContext'}
    result = schemas['NonTaskConfigCheckResult']
    if 'oneOf' in result:
        schemas['NonTaskConfigCheckResult'] = result['oneOf'][0]
    for name in list(schemas):
        if 'Dify' in name:
            schemas.pop(name)


# 逻辑调用方仅供联评，不是 Identity audience 字符串或运行时授权配置。
WORKFLOW_CALLERS = {
    'DISPATCH': 'Engine', 'DISPATCH_FACT_READ': 'Engine', 'COMMAND_DECISION_VERIFY': 'Engine',
    'VERSION_READ': 'Definition', 'EXECUTION_READ': 'Definition',
    'ISSUE': 'Identity', 'EXCHANGE': 'Identity', 'VERIFY': 'Identity',
}
INPUT_READERS = {'readWorkflowDebugInputs': 'DEBUG', 'readWorkflowReleaseInput': 'RELEASE'}


def align_input_identity_review(spec):
    # 对端联评快照，不是任务中心路由。沿用 Identity §3.4.2a 双字段请求，禁止自报受众。
    schemas = spec['components']['schemas']
    ident = {'type': 'string', 'minLength': 1, 'maxLength': 128, 'pattern': '^[A-Za-z0-9_.:-]+$'}
    thumbprint = {'type': 'string', 'minLength': 64, 'maxLength': 64, 'pattern': '^[0-9a-f]{64}$'}
    fields = {'input_bearer': {'type': 'string', 'minLength': 43, 'maxLength': 43, 'writeOnly': True,
                              'pattern': '^[A-Za-z0-9_-]{42}[AEIMQUYcgkosw048]$'},
              'certificate_thumbprint': thumbprint}
    schemas['InputIdentityPeerRequest'] = {'type': 'object', 'additionalProperties': False,
                                           'required': list(fields), 'properties': fields}
    data = {key: copy.deepcopy(ident) for key in ('tenant_id', 'environment_ref', 'engine_ref', 'audience')}
    data.update(certificate_thumbprint=copy.deepcopy(thumbprint),
                expires_at={'type': 'string', 'format': 'date-time', 'pattern': r'(Z|\+00:00)$'})
    result = {'type': 'object', 'required': list(data), 'properties': data, 'additionalProperties': False}
    for status, code in [('200', 0), ('400', 400001), ('403', 403001), ('503', 503002)]:
        props = {'code': {'type': 'integer', 'const': code}, 'message': {'type': 'string'},
                 'data': result if code == 0 else {'type': 'null'}}
        schemas['InputIdentityPeer' + status] = {'type': 'object', 'additionalProperties': False,
                                                'required': list(props), 'properties': props}
    for name, purpose in INPUT_READERS.items():
        by_id(spec)[name]['x-review-identity-verification'] = {
            'status': 'JOINT_REVIEW_REQUIRED', 'authority': 'Identity', 'method': 'POST',
            'authoritative-review-contract': IDENTITY_INPUT_REVIEW,
            'path': '/internal/v1/identity/workflow-input-verifications',
            'purpose-profile': purpose, 'profile-source': 'registered-task-client-mTLS',
            'request-max-bytes': 4096, 'max-credential-lifetime-seconds': 300,
            'request-schema': '#/components/schemas/InputIdentityPeerRequest',
            'response-schemas': {status: '#/components/schemas/InputIdentityPeer' + status
                                 for status in ('200', '400', '403', '503')},
            'cache-control': 'no-store', 'audience-registration': 'PENDING',
        }


def align_workflow_read_contract(spec):
    align_input_identity_review(spec)
    schemas = spec['components']['schemas']
    ops = by_id(spec)
    # OpenAPI 方案名只表达用途隔离，实际受众由 Identity 联签。
    spec['components']['securitySchemes']['WorkflowDebugInputBearer'] = {
        'type': 'http', 'scheme': 'bearer',
        'description': 'Engine DEBUG 输入读取专用身份；目标受众待联合登记，不得用于 RELEASE。',
    }
    ops['readWorkflowDebugInputs']['security'] = [{'WorkflowDebugInputBearer': [], 'WorkloadMTLS': []}]
    runtime = ops['authorizeWorkflowRuntime']
    runtime['x-review-phase-callers'] = dict(WORKFLOW_CALLERS)
    runtime['x-review-command-decision-sign-off'] = {
        'status': 'JOINT_REVIEW_REQUIRED',
        'gates': {gate: 'PENDING' for gate in ('A10-D', 'A10-V', 'A10-F')},
        'engine-read-back': 'getWorkflowRunDispatchReceipt',
    }
    runtime['description'] = (
        '按阶段专用受众、mTLS 与现时对象权限分别判定，禁止凭正文选择身份。'
        'DISPATCH 只准首次接纳；DISPATCH_FACT_READ 只读原事实，不授执行许可。'
        'COMMAND_DECISION_VERIFY 仅 Engine 专用受众核验已持久的原取消或恢复决定，不消费决定或签发执行许可。'
        'VERSION_READ 仅隔离历史迁移链，W1 不得回退；EXECUTION_READ 仅 VERSION，'
        '绑定后首次加载、重启及获准恢复重载均复核原绑定、当前纪元与期限，恢复使用新纪元。'
        '原派发有效期不决定现时读权。'
        '节点三阶段只准 Identity，分别核验原节点意图，不签令牌。新增阶段不披露缺失版本。')
    for name, purpose in INPUT_READERS.items():
        op = ops[name]
        op['x-review-input-purpose'] = purpose
        op['description'] = (
            f'仅 Engine 的 {purpose} 专用 INPUT_READ 身份和 mTLS；在线验真、按原快照判权，'
            '返回前复核当前尝试、状态、期限及撤权，失败不返回部分输入。禁止跨用途、转发员工委托或复用派发授权。')
        if purpose == 'DEBUG':
            op['description'] += ('当前档须带 run_id 与 execution_epoch，回显两项、双摘要及原持久契约档；'
                                  '仅 TARGET 回显原 scope，BASELINE 不合成范围；不回退旧请求。'
                                  '纯值请求 16 KiB、input_values 1 MiB 上限。')
        else:
            op['description'] += '仅已绑定运行，核对现时纪元、原版本和双摘要；未联签材料禁止读取。'
    # 原绑定的范围由持久契约档约束；同步不把 TARGET 要求写入 BASELINE。
    # 明确禁止跨用途字段；保留协议允许的可选响应扩展。
    schemas['ReleaseInputResult']['not'] = {'required': ['scope']}
    for name in ('VersionExecutionReadRequest', 'VersionExecutionReadResult'):
        schemas[name]['not'] = {'required': ['dispatch_grant_ref']}


def synchronize_debug(spec, canonical_operation):
    align_workflow_read_contract(spec)
    key = next(p for p in canonical_operation['parameters'] if p['name'] == 'Idempotency-Key')
    common = {'400': [400001, 400002, 400003], '403': [403001], '404': [404001, 404002],
              '409': [409001], '503': [503002, 503003]}
    response_templates = spec['components']['responses']
    template = response_templates['Error']
    template['description'] = '平台错误信封；各操作按 HTTP 状态收窄登记错误码。'
    generic = template['content']['application/json']['schema']
    generic['additionalProperties'] = False
    generic['properties']['code'].update(minimum=100000, maximum=999999)
    response_templates.pop('BearerUnauthorized', None)
    for _, _, op in operations(spec):
        name = op['operationId']
        mark_action_review(op)
        codes = dict(common)
        # Engine API W1 错误表：新增阶段及正式输入不披露缺失版本，不返回部分证据。
        if name in ('authorizeWorkflowRuntime', 'readWorkflowReleaseInput'):
            codes.update({'404': [404001], '500': [500001], '503': [503001, 503002, 503003, 503004]})
            for status in codes:
                op['responses'].setdefault(status, {})
        if name == 'acceptWorkflowDebugRun':
            codes['409'] = [409001, 409002]
            index = next(i for i, item in enumerate(op['parameters']) if item['name'] == 'Idempotency-Key')
            op['parameters'][index] = copy.deepcopy(key)
        if name == 'readWorkflowDebugInputs':
            # 当前档沿用 Engine §4.9A 的精确状态和共享响应；不要把引用重写为旧 DEBUG 错误表。
            codes = {}
        for status in set(op['responses']) & codes.keys():
            response = copy.deepcopy(template)
            response['description'] = '平台错误码：' + ' / '.join(map(str, codes[status]))
            shape = response['content']['application/json']['schema']
            shape['additionalProperties'] = False
            shape['properties']['code']['enum'] = codes[status]
            op['responses'][status] = response
        op['responses']['401'] = copy.deepcopy(canonical_operation['responses']['401'])


def workflow_local_ref(spec, reference):
    target = spec
    if not reference.startswith('#/components/'):
        raise ValueError(f'非本契约组件引用：{reference}')
    for piece in reference[2:].split('/'):
        target = target[piece.replace('~1', '/').replace('~0', '~')]
    return target


def workflow_conjuncts(spec, shape, refs=()):
    # 只沿同层 AND 约束找判别条件，不把 oneOf/if 或嵌套属性误当成本层必填。
    yield shape
    ref = shape.get('$ref')
    if ref:
        if ref in refs:
            raise ValueError(f'阶段定义循环引用：{ref}')
        yield from workflow_conjuncts(spec, workflow_local_ref(spec, ref), (*refs, ref))
    for part in shape.get('allOf', []):
        yield from workflow_conjuncts(spec, part, refs)


def workflow_discriminator(clauses, field):
    required = any(field in shape.get('required', []) for shape in clauses)
    constants = {shape['properties'][field]['const'] for shape in clauses
                 if 'const' in shape.get('properties', {}).get(field, {})}
    return next(iter(constants)) if required and len(constants) == 1 else None


def check_workflow_phases(spec, text):
    schemas = spec['components']['schemas']
    phases = set(WORKFLOW_CALLERS)
    ops = by_id(spec)
    if ops['authorizeWorkflowRuntime'].get('x-review-phase-callers') != WORKFLOW_CALLERS:
        return ['A10 调用方与阶段不匹配']
    errors = []
    row = next((line for line in text.splitlines() if line.startswith('| A10 |')), '')
    if any(f'`{phase}`' not in row for phase in phases):
        errors.append('A10 正文缺少工作流阶段')
    for name in ('WorkflowRuntimeAuthorization', 'WorkflowRuntimeEvidence'):
        actual = []
        for branch in schemas[name]['oneOf']:
            clauses = list(workflow_conjuncts(spec, branch))
            phase = workflow_discriminator(clauses, 'phase')
            actual.append(phase)
            if phase is None:
                errors.append(f'{name}：阶段未锁定为必填的唯一常量')
            if phase == 'EXECUTION_READ' and workflow_discriminator(clauses, 'read_kind') != 'VERSION':
                errors.append(f'{name}：现时读取未限定 VERSION')
        if len(actual) != len(phases) or set(actual) != phases:
            errors.append(f'A10 阶段缺失、重复或未登记：{name}')
    errors.extend(check_command_decision(spec))
    errors.extend(check_command_decision_signoff(ops['authorizeWorkflowRuntime'], text))
    return errors


def check_command_decision_signoff(op, text):
    review = op.get('x-review-command-decision-sign-off', {})
    gates = ('A10-D', 'A10-V', 'A10-F')
    errors = []
    if (review.get('status') != 'JOINT_REVIEW_REQUIRED' or review.get('gates') != dict.fromkeys(gates, 'PENDING')
            or review.get('engine-read-back') != 'getWorkflowRunDispatchReceipt'):
        errors.append('A10 命令决定联评索引缺失或提前解除门禁')
    for gate in gates:
        if text.count(f'| `{gate}` ') != 1:
            errors.append(f'A10 签认项缺失或重复：{gate}')
        for index in range(1, 4):
            if text.count(f'| `{gate}{index}` ') != 1:
                errors.append(f'A10 冻结反例缺失或重复：{gate}{index}')
    return errors


def check_command_decision(spec):
    op = by_id(spec)['authorizeWorkflowRuntime']
    expected = [{'ServiceBearer': [], 'WorkloadMTLS': []},
                {'WorkflowCommandDecisionBearer': [], 'WorkloadMTLS': []}]
    if op.get('security') != expected or op.get('x-review-command-decision-security') != (
        '仅 WorkflowCommandDecisionBearer 与 WorkloadMTLS 可用于 COMMAND_DECISION_VERIFY；该专用受众不允许其他阶段。'
    ):
        return ['A10 命令决定专用受众与阶段隔离不符']
    schemas = spec['components']['schemas']
    common = {'phase', 'kind', 'decision_ref', 'command_key', 'command_subject_ref', 'task_id',
              'attempt_id', 'run_id', 'expected_execution_epoch'}
    errors = []
    for name, extra in [('CommandDecisionRequest', set()),
                        ('CommandDecisionEvidence', {'policy_revision', 'checked_at', 'expires_at'})]:
        shape = schemas[name]
        clauses = list(workflow_conjuncts(spec, shape))
        required = {key for sub in clauses for key in sub.get('required', [])}
        fields = next((sub for sub in clauses if 'kind' in sub.get('properties', {})), {})
        if (required != common | extra or shape.get('unevaluatedProperties') is not False
                or fields.get('properties', {}).get('kind', {}).get('enum') != ['CANCEL', 'RESUME']
                or fields.get('if') != {'properties': {'kind': {'const': 'RESUME'}}}
                or fields.get('then') != {'required': ['checkpoint_id']}
                or fields.get('else') != {'not': {'required': ['checkpoint_id']}}):
            errors.append(f'A10 命令决定原坐标或取消/恢复检查点边界不符：{name}')
    return errors


def check_input_identity_review(spec):
    # 检查宿主引用、用途和报文，不把成功信封当成对象许可。
    errors = []
    schemas = spec['components']['schemas']
    ops = by_id(spec)
    for name, purpose in INPUT_READERS.items():
        review = ops[name].get('x-review-identity-verification', {})
        if (review.get('purpose-profile') != purpose or review.get('profile-source') != 'registered-task-client-mTLS'
                or review.get('audience-registration') != 'PENDING' or review.get('status') != 'JOINT_REVIEW_REQUIRED'
                or review.get('authority') != 'Identity' or review.get('method') != 'POST'
                or review.get('authoritative-review-contract') != IDENTITY_INPUT_REVIEW
                or review.get('path') != '/internal/v1/identity/workflow-input-verifications'
                or review.get('request-max-bytes') != 4096 or review.get('max-credential-lifetime-seconds') != 300
                or review.get('cache-control') != 'no-store'):
            errors.append(f'输入身份查证用途或联评门禁不符：{name}')
        if review.get('request-schema') != '#/components/schemas/InputIdentityPeerRequest':
            errors.append(f'输入身份查证请求引用不符：{name}')
        expected = {s: '#/components/schemas/InputIdentityPeer' + s for s in ('200', '400', '403', '503')}
        if review.get('response-schemas') != expected:
            errors.append(f'输入身份查证响应引用不符：{name}')
    for name, keys in [('InputIdentityPeerRequest', {'input_bearer', 'certificate_thumbprint'}),
                       ('InputIdentityPeer200', {'tenant_id', 'environment_ref', 'engine_ref',
                                                 'certificate_thumbprint', 'audience', 'expires_at'})]:
        shape = schemas[name]
        if name.endswith('200'):
            shape = shape['properties']['data']
        if (set(shape['required']) != keys or set(shape['properties']) != keys
                or shape.get('additionalProperties') is not False):
            errors.append(f'输入身份查证字段不符：{name}')
    peer_path = IDENTITY_PEER_FILE
    if not peer_path.is_file():
        return errors + ['缺少 Identity 工作流输入权威评审契约']
    peer = load(peer_path)['components']['schemas']
    for name in ('InputIdentityPeerRequest', *(f'InputIdentityPeer{s}' for s in ('200', '400', '403', '503'))):
        if schemas.get(name) != peer.get(name):
            errors.append(f'输入身份查证报文与 Identity 权威评审稿不一致：{name}')
    for status, code in [('200', 0), ('400', 400001), ('403', 403001), ('503', 503002)]:
        props = schemas['InputIdentityPeer' + status]['properties']
        if props['code'].get('const') != code or (code and props['data'] != {'type': 'null'}):
            errors.append(f'输入身份查证信封不符：{status}')
    return errors


def check_workflow_profiles(schemas):
    errors = []
    profile = {'enum': ['BASELINE', 'TARGET']}
    guard = schemas['ProfiledWorkflowBinding']
    if (set(guard['required']) != {'contract_profile', 'binding'}
            or guard['properties']['contract_profile'] != profile
            or guard['properties']['binding'] != {'$ref': '#/components/schemas/OriginalWorkflowBinding'}
            or guard.get('if') != {'properties': {'contract_profile': {'const': 'BASELINE'}}}
            or guard.get('then') != {'properties': {'binding': {'not': {'required': ['scope']}}}}
            or guard.get('else') != {'properties': {'binding': {
                'if': {'properties': {'purpose': {'const': 'DEBUG'}}}, 'then': {'required': ['scope']},
            }}}):
        errors.append('A10 原绑定档位选择或范围条件不符')
    for name in ('DispatchFactAuthorizationResult', 'VersionExecutionReadResult'):
        shape = schemas[name]
        if {'$ref': '#/components/schemas/ProfiledWorkflowBinding'} not in shape.get('allOf', []):
            errors.append(f'A10 原绑定未应用档位约束：{name}')
    dispatch = next((shape for shape in schemas['WorkflowRuntimeEvidence']['oneOf']
                     if shape.get('properties', {}).get('phase', {}).get('const') == 'DISPATCH'), {})
    if ('contract_profile' not in dispatch.get('required', [])
            or dispatch.get('properties', {}).get('contract_profile') != profile
            or dispatch.get('if') != {'properties': {'purpose': {'const': 'RELEASE'}}}
            or dispatch.get('then') != {'required': ['release_ref'], 'not': {'required': ['scope']}}
            or dispatch.get('else') != {'not': {'required': ['release_ref']},
                                        'if': {'properties': {'contract_profile': {'const': 'TARGET'}}},
                                        'then': {'required': ['scope']}, 'else': {'not': {'required': ['scope']}}}):
        errors.append('A10 派发回执未按原契约档区分范围')
    return errors


def check_workflow_read_contract(spec):
    schemas = spec['components']['schemas']
    ops = by_id(spec)
    errors = []
    binding = schemas['OriginalWorkflowBinding']
    if binding['else'] != {'not': {'required': ['release_ref']}} or binding['then'] != {
        'required': ['release_ref'], 'not': {'required': ['scope']},
    }:
        errors.append('A10 共用原绑定提前固化 DEBUG 范围或允许 RELEASE 范围')
    errors.extend(check_workflow_profiles(schemas))
    for name in ('VersionExecutionReadRequest', 'VersionExecutionReadResult'):
        shape = schemas[name]
        required = {'task_id', 'attempt_id', 'run_id', 'execution_epoch', 'workflow_id', 'version_id',
                    'engine_subject_ref', 'read_kind', 'phase'}
        if name.endswith('Result'):
            required.update({'binding', 'policy_revision', 'checked_at', 'expires_at'})
        if not required <= set(shape['required']) or shape.get('not') != {'required': ['dispatch_grant_ref']}:
            errors.append(f'A10 现时读取缺少绑定或允许旧派发凭据：{name}')
    for name, purpose in INPUT_READERS.items():
        op = ops[name]
        if op.get('x-review-input-purpose') != purpose:
            errors.append(f'输入用途不匹配：{name}')
        request = body(op)['schema']
        result = op['responses']['200']['content']['application/json']['schema']['properties']['data']
        if '$ref' in request:
            request = schemas[request['$ref'].split('/')[-1]]
        result = schemas[result['$ref'].split('/')[-1]]
        coords = {'phase', 'task_id', 'attempt_id', 'workflow_id', 'version_id', 'input_snapshot_ref',
                  'run_id', 'execution_epoch'}
        if purpose == 'RELEASE':
            props = result['properties']
            if props['purpose'].get('const') != purpose or props['material_refs'].get('maxItems') != 0:
                errors.append('A13 正式用途或纯值约束失效')
            extra = {'purpose', 'manifest_digest', 'definition_digest', 'material_refs'}
        else:
            extra = {'contract_profile', 'definition_digest', 'manifest_digest'}
            if (result['properties']['contract_profile'].get('enum') != ['BASELINE', 'TARGET']
                    or result.get('if') != {'properties': {'contract_profile': {'const': 'TARGET'}}}
                    or result.get('then') != {'required': ['scope']}
                    or result.get('else') != {'not': {'required': ['scope']}}
                    or 'scope' in result['required'] or 'material_refs' in result['properties']):
                errors.append('A12 纯值或契约档范围约束失效')
        if (set(request['required']) != coords or set(request['properties']) != coords
                or request.get('additionalProperties') is not False
                or not coords | extra | {'input_values'} <= set(result['required'])):
            errors.append(f'输入或回显坐标不匹配：{name}')
        for shape in (request, result):
            if shape['properties']['phase'].get('const') != 'INPUT_READ':
                errors.append(f'输入阶段错误：{name}')
    for name in (*INPUT_READERS, 'authorizeWorkflowRuntime'):
        op = ops[name]
        for status, response in op['responses'].items():
            if '$ref' in response:
                response = workflow_local_ref(spec, response['$ref'])
            cache = response.get('headers', {}).get('Cache-Control', {})
            if cache.get('schema', {}).get('const') != 'no-store' or cache.get('required') is not True:
                errors.append(f'{name} {status} 缺少必需的 no-store')
            if name == 'readWorkflowDebugInputs' and status == '409':
                fields = response['content']['application/json']['schema']['properties']
                if fields['code'] not in ({'const': 409001}, {'enum': [409001]}) or fields['data'] != {'type': 'null'}:
                    errors.append('A12 绑定冲突必须为 409001 且不返回输入')
        if any(p.get('name') == 'Idempotency-Key' for p in op.get('parameters', [])):
            errors.append(f'{name} 只读接口不得要求幂等键')
    return errors


# 只核对跨域评审契约；不写入对端文件，也不以这些规则替代服务身份验证。
VERSION_HEADERS = {
    'X-Workflow-Task-ID': 'task_id', 'X-Workflow-Attempt-ID': 'attempt_id',
    'X-Workflow-Run-ID': 'run_id', 'X-Workflow-Execution-Epoch': 'execution_epoch',
}
GRANT_HEADER = 'X-Workflow-Dispatch-Grant'
VIEW_HEADER = 'X-Workflow-Version-View'
VERSION_ROUTE = '/internal/v1/workflow-definitions/{workflow_id}/versions/{version_id}'
POLICY_PHASE = 'RECONCILIATION_POLICY_READ'


def schema_ref(name):
    return {'$ref': '#/components/schemas/' + name}


def exact_fields(actual, expected):
    return len(actual) == len(expected) and set(actual) == set(expected)


def closed_object(properties):
    return {'type': 'object', 'additionalProperties': False, 'required': list(properties),
            'properties': properties}


def check_version_headers(definition, task):
    op = by_id(definition)['getWorkflowVersion']
    # 活动路由只有五头；视图头不声明为参数，但必须在每个活动分支明确禁止。
    route = definition['paths'].get(VERSION_ROUTE, {})
    params = [workflow_local_ref(definition, p['$ref']) if '$ref' in p else p
              for p in route.get('parameters', []) + op.get('parameters', [])]
    errors = []
    if route.get('get') != op or 'requestBody' in op or any(p.get('in') == 'query' for p in params):
        errors.append('Definition 版本读取路径或只读请求不一致')
    for name in ('workflow_id', 'version_id'):
        path_params = [p for p in params if p.get('name') == name and p.get('in') == 'path']
        if (len(path_params) != 1 or path_params[0].get('required') is not True
                or path_params[0].get('schema') != schema_ref('UUID')):
            errors.append(f'Definition 版本读取路径坐标错误：{name}')
    params = [p for p in params if p.get('name', '').lower().startswith('x-workflow-')]
    headers = {p['name']: p for p in params}
    expected = set(VERSION_HEADERS) | {GRANT_HEADER}
    if set(headers) != expected or len(params) != len(expected):
        return errors + ['Definition 版本读取头缺失、重复或未登记（视图头不得进入活动参数）']
    if any(p.get('in') != 'header' or p.get('required') is not False for p in params):
        errors.append('版本读取头不得全局必填，须按调用方校验')
    schemas = task['components']['schemas']
    props = schemas['VersionExecutionReadRequest']['properties']
    for header, field in VERSION_HEADERS.items():
        shape = schemas[props[field]['$ref'].split('/')[-1]]
        if headers[header]['schema'] != {k: v for k, v in shape.items() if k != 'description'}:
            errors.append(f'执行坐标与任务中心不一致：{header}')
    if headers[GRANT_HEADER]['schema'] != {'type': 'string', 'minLength': 1, 'maxLength': 1024,
                                          'pattern': r'^[^\s,]+$'}:
        errors.append('Definition 历史 grant 头格式不一致')
    branches = op.get('x-request-header-requirements', {})
    rules = {'BFF': (set(), 'VersionEnvelope'), 'TASK_DEBUG_PROJECTION': (set(), 'DebugProjectionEnvelope'),
             'ENGINE_VERSION_READ': ({GRANT_HEADER}, 'EngineVersionEnvelope'),
             'ENGINE_EXECUTION_READ': (set(VERSION_HEADERS), 'EngineVersionEnvelope')}
    if set(branches) != set(rules):
        errors.append('Definition 活动版本读取分支不完整或治理视图提前激活')
    for name, (required, response) in rules.items():
        rule = branches.get(name, {})
        if (not exact_fields(rule.get('required', []), required)
                or not exact_fields(rule.get('forbidden', []), (expected - required) | {VIEW_HEADER})
                or rule.get('response') != response):
            errors.append(f'版本读取头组合或投影错误：{name}')
        if name.startswith('ENGINE_') and rule.get('forbidden-data-fields') != ['layout']:
            errors.append(f'Engine 读取不得返回布局：{name}')
    policy = op.get('x-execution-read-policy', {})
    if policy.get('W1') != 'ENGINE_EXECUTION_READ' or policy.get('historical-migration') != 'ENGINE_VERSION_READ':
        errors.append('Definition 当前执行与历史迁移读权分支不一致')
    errors.extend(check_version_response(definition, op))
    return errors


def check_version_response(definition, op):
    # Engine 是完整版本形状的严格子集，不能再放入 oneOf 造成重叠；
    # 活动响应联合仍为 BFF 版本/历史 DEBUG 投影，另按身份验证独立 Engine Schema。
    schemas = definition['components']['schemas']
    errors = []
    union = op['responses']['200']['content']['application/json']['schema']
    if union != {'oneOf': [schema_ref('VersionEnvelope'), schema_ref('DebugProjectionEnvelope')]}:
        errors.append('Definition 200 活动响应联合不符（禁止候选或重叠的 Engine 子集加入）')
    version = {'allOf': [schema_ref('Envelope'), {'properties': {'data': schema_ref('Version')}}]}
    if schemas.get('VersionEnvelope') != version:
        errors.append('Definition BFF 完整版本 Schema 引用错误')
    engine_base = schema_ref('VersionEnvelope')
    allowed = [{'allOf': [engine_base, {'properties': {'data': guard}}]} for guard in (
        {'not': {'required': ['layout']}}, {'type': 'object', 'properties': {'layout': False}},
    )]
    if schemas.get('EngineVersionEnvelope') not in allowed:
        errors.append('Definition EngineVersionEnvelope Schema 必须独立且禁止 data.layout（包括 null）')
    clauses = list(workflow_conjuncts(definition, schemas.get('Version', {})))
    required = {field for clause in clauses for field in clause.get('required', [])}
    fields = {field for clause in clauses for field in clause.get('properties', {})}
    if not {'dsl', 'dependency_manifest', 'engine_compatibility'} <= required or 'layout' in required or 'layout' not in fields:
        errors.append('Definition 完整版本数据缺少必要字段或布局不再可选')
    dependency = 'Dependency10' if 'Dependency10' in schemas else 'Dependency'
    projection = closed_object({
        'version': {'allOf': [schema_ref('VersionSummary'), {'properties': {'purpose': {'const': 'DEBUG'}}}]},
        'dependency_manifest': {'type': 'array', 'items': schema_ref(dependency)},
    })
    if schemas.get('DebugProjectionEnvelope') != {
        'allOf': [schema_ref('Envelope'), {'properties': {'data': projection}}],
    }:
        errors.append('Definition 历史 DEBUG 投影实际 Schema 错误')
    return errors


def check_policy_review(definition, task):
    # D2 三份隔离扩展：只查机器形状和固定引用，不验证实际受众/时钟/运行授权。
    errors = []
    d = definition.get('x-w1-joint-review', {})
    t = task.get('x-w1-joint-review', {})
    for review in (d, t):
        if review.get('status') != 'candidate-not-enabled' or review.get('activePathUnchanged') is not True:
            errors.append('D2 治理候选未保持隔离状态')
    dr, tr = d.get('reviewOperation', {}), t.get('reviewOperation', {})
    if (dr.get('method'), dr.get('path'), dr.get('operationId')) != ('GET', VERSION_ROUTE, 'getWorkflowVersion'):
        errors.append('D2 Definition 治理候选路径错误')
    if (tr.get('method'), tr.get('path')) != ('POST', '/internal/v1/workflow-runtime-authorizations'):
        errors.append('D2 A10 治理候选路径错误')
    phases = [p for p in tr.get('phases', []) if p.get('phase') == POLICY_PHASE]
    if len(phases) != 1:
        return errors + ['D2 A10 治理候选阶段缺失或重复']
    # 固定 D2 精度与引用格式，避免三稿同向漂移时仅相互比较仍通过。
    ref = {'type': 'string', 'minLength': 1, 'maxLength': 128, 'pattern': '^[A-Za-z0-9_.:-]+$'}
    uuid = {'type': 'string', 'format': 'uuid'}
    epoch = {'type': 'string', 'pattern': '^[1-9][0-9]{0,18}$'}
    stamp = {'type': 'string', 'format': 'date-time',
             'pattern': '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}[.][0-9]{6}Z$'}
    digest = {'type': 'string', 'pattern': '^sha256:[0-9a-f]{64}$'}
    coordinates = {'task_id': ref, 'attempt_id': ref, 'run_id': uuid, 'execution_epoch': epoch,
                   'workflow_id': uuid, 'version_id': uuid}
    evidence = dict(coordinates, purpose={'type': 'string', 'enum': ['DEBUG', 'RELEASE']},
                    definition_digest=digest, manifest_digest=digest)
    request = dict(phase={'const': POLICY_PHASE}, caller_workload_id=ref, **coordinates)
    result = dict(request, **{k: v for k, v in evidence.items() if k not in coordinates},
                  policy_revision={'type': 'string', 'minLength': 1}, checked_at=stamp, expires_at=stamp)
    for name, expected in [('request', request), ('successData', result)]:
        if not same_acceptance_shape(phases[0].get(name), closed_object(expected), {}, {}):
            errors.append(f'D2 A10 治理原坐标、身份或有效期字段不符：{name}')
    headers = {header: coordinates[field] for header, field in VERSION_HEADERS.items()}
    headers[VIEW_HEADER] = {'const': 'RECONCILIATION_POLICY'}
    if (not same_acceptance_shape(dr.get('requiredHeaders'), headers, {}, {})
            or dr.get('forbiddenHeaders') != [GRANT_HEADER]):
        errors.append('D2 Definition 治理视图头、坐标或 grant 隔离错误')
    projection = dr.get('successData', {})
    path = {'type': 'array', 'minItems': 1, 'items': {'type': 'string', 'minLength': 1}}
    failure = {'type': 'string', 'enum': ['FAIL_SCOPE', 'FAIL_GRAPH', 'FOLLOW_BRANCH', 'RETRY', 'UNRESOLVED']}
    policies = {'type': 'array', 'items': closed_object({
        'node_path': path, 'failure_policy': closed_object({
            'rejected': failure, 'not_executed': failure,
            'max_retries': {'type': 'integer', 'minimum': 0, 'maximum': 9007199254740991},
        }), 'ancestor_policies': {'type': 'array', 'items': closed_object({
            'node_path': path, 'kind': {'type': 'string', 'enum': ['SUBGRAPH', 'JOIN', 'ITERATION', 'LOOP']},
            'on_child_failure': {'type': 'string', 'enum': ['FAIL_SCOPE', 'FAIL_GRAPH', 'CONTINUE', 'UNRESOLVED']},
        })},
    })}
    expected = dict(evidence, policy_schema_version={'const': '1.0'}, policies=policies,
                    checked_at=stamp, expires_at=stamp)
    if not same_acceptance_shape(projection, closed_object(expected), {}, {}):
        errors.append('D2 Definition 治理原坐标、双摘要、策略投影或有效期字段不符')
    # 截止取最早值和不刷新原时刻是语义约束，机器稿仅在说明中表达，非运行时证明。
    times = projection.get('properties', {})
    if (not all(term in times.get('checked_at', {}).get('description', '') for term in ('A10', '原样', '不因转发刷新'))
            or not all(term in times.get('expires_at', {}).get('description', '') for term in (
                'A10 expires_at', 'Definition 当前凭据和权限策略时限', 'W1-TEST-01', '5 秒', '最早值', '不得刷新',
            ))):
        errors.append('D2 Definition 治理证据原时刻或最早有效截止说明缺失')
    # 不把候选阶段/扩展引用接到活动 A10 请求或成功响应。
    op = by_id(task)['authorizeWorkflowRuntime']
    if (body(op)['schema'] != schema_ref('WorkflowRuntimeAuthorization')
            or op['responses']['200']['content']['application/json']['schema']['properties']['data']
            != schema_ref('WorkflowRuntimeEvidence')):
        errors.append('D2 A10 活动请求或响应引用错误')
    for name in ('WorkflowRuntimeAuthorization', 'WorkflowRuntimeEvidence'):
        branches = task['components']['schemas'][name]['oneOf']
        if any(workflow_discriminator(workflow_conjuncts(task, branch), 'phase') == POLICY_PHASE
               for branch in branches):
            errors.append(f'D2 A10 治理候选提前进入活动 Schema：{name}')
    return errors


def check_engine_binding(task, engine, profile):
    es = engine['components']['schemas']
    ts = task['components']['schemas']
    errors = []
    binding = es['OriginalBinding']
    own = copy.deepcopy(ts['OriginalWorkflowBinding'])
    if profile == 'TARGET':
        own['else']['required'] = ['scope']
    else:
        own['properties'].pop('scope')
        own['then'].pop('not')
    for key in ('required', 'if', 'then', 'else'):
        if binding.get(key) != own.get(key):
            errors.append(f'Engine {profile} 原绑定与任务中心不一致：{key}')
    if set(binding['properties']) != set(own['properties']):
        errors.append('Engine 原绑定字段集合不一致')
    for field in binding['properties'].keys() & own['properties'].keys():
        shapes = []
        for schemas, obj in ((es, binding), (ts, own)):
            shape = obj['properties'][field]
            if '$ref' in shape:
                shape = schemas[shape['$ref'].split('/')[-1]]
            shapes.append(shape)
        if shapes[0] != shapes[1]:
            errors.append(f'Engine 原绑定字段格式不一致：{field}')
    if es['DispatchFact']['then']['properties']['binding'].get('$ref') != '#/components/schemas/OriginalBinding':
        errors.append(f'Engine {profile} 已受理事实未引用原绑定')
    return errors


def check_workflow_peers(task):
    root = WORKSPACE
    engine = root / 'dashu-workflow-engine'
    errors = []
    for profile, tail in [('BASELINE', 'v1'), ('TARGET', 'target.v1')]:
        errors.extend(check_engine_binding(task, load(engine / f'openapi.workflow-engine.{tail}.yaml'), profile))
    for name in ('openapi.workflow-definition.v1.yaml', 'openapi.workflow-definition.target.v1.yaml'):
        definition = load(root / 'dashu-workflow-definition' / name)
        errors.extend(f'{name}：{error}' for error in check_version_headers(definition, task))
        errors.extend(f'{name}：{error}' for error in check_policy_review(definition, task))
    return errors


ACCEPTANCE_ROUTE = '/internal/v1/artifact-acceptance-decisions/{acceptance_id}'
HOLD_ROUTE = '/internal/v1/artifact-acceptance-holds/{acceptance_id}'


def check_acceptance_local(spec):
    errors = []
    op = by_id(spec)['getArtifactAcceptanceDecision']
    if op.get('security') != [{'artifactAcceptancePeer': [], 'artifactAcceptanceDecisionRead': []}]:
        errors.append('A14 必须同时使用成果服务 mTLS 和决定读取专用受众')
    schemes = spec['components']['securitySchemes']
    if (schemes.get('artifactAcceptancePeer', {}).get('type') != 'mutualTLS'
            or schemes.get('artifactAcceptanceDecisionRead', {}).get('type') != 'http'
            or schemes.get('artifactAcceptanceDecisionRead', {}).get('scheme') != 'bearer'):
        errors.append('A14 专用身份安全组件不符')
    if (op.get('x-contract-status') != 'JOINT_REVIEW_REQUIRED'
            or op.get('x-task-freeze-status') != 'JOINT_REVIEW_REQUIRED'
            or op.get('x-permission-action-status') != 'JOINT_REGISTRATION_REQUIRED'
            or 'x-permission-action' in op or 'requestBody' in op):
        errors.append('A14 联评门禁或只读报文错误')
    routes = [(m, spec['servers'][0]['url'].rstrip('/') + p) for m, p, candidate in operations(spec)
              if candidate.get('operationId') == 'getArtifactAcceptanceDecision']
    if routes != [('get', ACCEPTANCE_ROUTE)]:
        errors.append('A14 原决定活动路径错误')
    params = op['parameters']
    if not exact_fields([p['name'] for p in params], {'acceptance_id', 'traceparent', 'tracestate', 'X-Request-ID'}):
        errors.append('A14 请求头或路径参数错误')
    for param in params:
        if param['name'] == 'acceptance_id':
            if param.get('in') != 'path' or param.get('required') is not True or param.get('schema') != schema_ref('AcceptanceId'):
                errors.append('A14 原 acceptance_id 路径绑定错误')
        elif param.get('in') != 'header' or param.get('required') is not False:
            errors.append('A14 禁止 Query 或额外必需头')
    if set(op['responses']) != {'200', '400', '401', '403', '404', '409', '500', '503'}:
        errors.append('A14 状态分支不匹配')
    for status, response in op['responses'].items():
        cache = response['headers'].get('Cache-Control', {})
        if cache.get('schema', {}).get('const') != 'no-store' or cache.get('required') is not True:
            errors.append(f'A14 {status} 缺少 no-store')
    t = spec['components']['schemas']
    data = closed_object({'acceptance_id': schema_ref('AcceptanceId'),
                          'status': {'enum': ['UNKNOWN', 'ACCEPTED', 'CLOSED_WITHOUT_ACCEPTANCE']}, 'decision': {}})
    data['allOf'] = [
        {'if': {'properties': {'status': {'const': 'UNKNOWN'}}},
         'then': {'properties': {'decision': {'type': 'null'}}},
         'else': {'properties': {'decision': schema_ref('AcceptanceDecisionFact')}}},
        {'if': {'properties': {'status': {'const': 'ACCEPTED'}}},
         'then': {'properties': {'decision': {'properties': {'hold_ref': schema_ref('AcceptanceId')}}}}},
    ]
    envelope = closed_object({'code': {'type': 'integer', 'const': 0},
                              'message': {'type': 'string', 'const': 'success'},
                              'data': schema_ref('AcceptanceDecisionSnapshot')})
    if (t.get('AcceptanceDecisionSnapshot') != data
            or op['responses']['200']['content']['application/json']['schema'] != envelope):
        errors.append('A14 原活动决定状态或响应 Schema 错误（PENDING 候选不得提前激活）')
    identity = {'type': 'string', 'minLength': 1, 'maxLength': 128, 'pattern': '^[A-Za-z0-9_.:-]+$'}
    if t.get('AcceptanceId') != identity:
        errors.append('A14 原活动 ID 格式错误')
    fact = closed_object({
        'task_id': schema_ref('AcceptanceId'), 'attempt_id': schema_ref('AcceptanceId'),
        'source_kind': {'type': 'string', 'enum': ['WORKFLOW', 'BACKGROUND', 'LOCAL']},
        'purpose': {'type': 'string', 'enum': ['RELEASE', 'DEBUG']}, 'execution_id': schema_ref('AcceptanceId'),
        'epoch': {'type': 'string', 'pattern': '^[1-9][0-9]{0,18}$'}, 'proof_ref': schema_ref('AcceptanceId'),
        'version_ids': {'type': 'array', 'minItems': 1, 'maxItems': 100, 'uniqueItems': True, 'items': schema_ref('AcceptanceId')},
        'hold_ref': {'oneOf': [schema_ref('AcceptanceId'), {'type': 'null'}]},
        'decided_at': {'type': 'string', 'format': 'date-time',
                       'pattern': r'^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,6}0*)?Z$'},
    })
    fact['if'] = {'properties': {'source_kind': {'const': 'WORKFLOW'}}}
    fact['then'] = {'properties': {'execution_id': {'type': 'string', 'format': 'uuid',
                                                    'pattern': '^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$'}}}
    if not same_acceptance_shape(t.get('AcceptanceDecisionFact'), fact, t, t):
        errors.append('A14 原活动决定回显、来源或执行标识错误')
    if t.get('AcceptanceErrorFields') != {
        'type': 'object', 'required': ['code', 'message', 'data'],
        'properties': {'code': {'type': 'integer'}, 'message': {'type': 'string', 'minLength': 1}, 'data': {'type': 'null'}},
    }:
        errors.append('A14 错误信封必须无决定正文')
    for status, code in {'400': {'enum': [400001, 400002, 400003]}, '401': {'enum': [401001, 401002]},
                         '403': {'const': 403001}, '404': {'const': 404001}, '409': {'const': 409001},
                         '500': {'const': 500001}, '503': {'enum': [503001, 503002, 503003, 503004]}}.items():
        response = op['responses'].get(status, {})
        shape = response.get('content', {}).get('application/json', {}).get('schema')
        if shape != {'allOf': [schema_ref('AcceptanceErrorFields')], 'properties': {'code': code},
                     'unevaluatedProperties': False}:
            errors.append(f'A14 {status} 错误信封或错误码不符')
    content = op['responses']['200']['content']['application/json']
    if content.get('examples') != acceptance_decision_examples(CATALOG.read_text(encoding='utf-8')):
        errors.append('A14 原活动固定报文与目录不一致')
    errors.extend(check_acceptance_candidate(spec))
    return errors


def check_acceptance_candidate(spec):
    # WORKFLOW/RELEASE 的 PENDING、原截止与查证时刻只存在于隔离候选。
    review = spec.get('x-w1-joint-review', {})
    candidate = review.get('reviewOperation', {})
    errors = []
    if (review.get('status') != 'candidate-not-enabled' or review.get('activePathUnchanged') is not True
            or (candidate.get('method'), candidate.get('path')) != ('GET', ACCEPTANCE_ROUTE)):
        errors.append('A14 WORKFLOW 候选路径或隔离门禁错误')
    ref = {'type': 'string', 'minLength': 1}
    utc = {'type': 'string', 'format': 'date-time', 'pattern': 'Z$'}
    nullable_ref = {'anyOf': [ref, {'type': 'null'}]}
    original = {'task_id': ref, 'attempt_id': ref, 'source_kind': {'const': 'WORKFLOW'},
                'execution_id': {'type': 'string', 'format': 'uuid'},
                'epoch': {'type': 'string', 'pattern': '^[1-9][0-9]{0,18}$'}, 'purpose': {'const': 'RELEASE'},
                'proof_ref': ref, 'version_ids': {'type': 'array', 'items': {'type': 'string', 'format': 'uuid'},
                                                  'minItems': 1, 'maxItems': 1},
                'accept_before': utc}
    branches = []
    for status in ('UNKNOWN', 'PENDING', 'ACCEPTED', 'CLOSED_WITHOUT_ACCEPTANCE'):
        decision = {'type': 'null'} if status == 'UNKNOWN' else closed_object(dict(
            original, hold_ref=ref if status == 'ACCEPTED' else nullable_ref,
            decided_at={'type': 'null'} if status == 'PENDING' else utc))
        branches.append(closed_object({'acceptance_id': ref, 'checked_at': utc,
                                       'status': {'const': status}, 'decision': decision}))
    if not same_acceptance_shape(candidate.get('successData'), {'oneOf': branches}, {}, {}):
        errors.append('A14 WORKFLOW 候选原坐标/保护回显、状态或时间边界错误')
    return errors


def check_acceptance_contract(spec, artifact):
    # 完整 A0 存在时仍执行原跨来源对照；自身静态检查不依赖完整稿。
    errors = []
    a = artifact['components']['schemas']
    t = spec['components']['schemas']
    binding, decision = a['AcceptanceBinding'], t['AcceptanceDecisionFact']
    if set(decision['required']) != (set(binding['required']) - {'acceptance_id'}) | {'hold_ref', 'decided_at'}:
        errors.append('A14 决定未完整回显原保护坐标')
    for key in binding['required']:
        source = binding['properties'][key]
        target = t['AcceptanceId'] if key == 'acceptance_id' else decision['properties'][key]
        if not same_acceptance_shape(source, target, a, t):
            errors.append(f'A14 原保护与决定字段不一致：{key}')
    if not same_acceptance_shape(binding['then'], decision['then'], a, t):
        errors.append('A14 WORKFLOW 执行标识与成果域不一致')
    for name in ('acquireArtifactAcceptanceHold', 'getArtifactAcceptanceHold'):
        peer = by_id(artifact)[name]
        refs = {p.get('$ref') for p in peer['parameters']}
        if not {'#/components/parameters/Traceparent', '#/components/parameters/Tracestate'} <= refs:
            errors.append(f'{name} 缺少追踪头')
        if peer.get('x-contract-status') != 'JOINT_REVIEW_REQUIRED':
            errors.append(f'{name} 缺少联合评审门禁')
    return errors


def check_acceptance_w1_subset(spec, artifact):
    # 这份稿的 paths 为空，只有 WORKFLOW/RELEASE 单根 JSON 候选。
    # 仅对照接纳证据、保护写/读和 A14 原决定；不替代完整 A0 检查。
    errors = []
    review = artifact.get('x-workflow-w1-review', {})
    if (artifact.get('paths') != {} or review.get('status') != 'candidate-not-enabled'
            or review.get('scope') != 'WORKFLOW/RELEASE 单根 JSON'):
        errors.append('W1 成果子集范围或隔离门禁错误')
    ops = review.get('operations', [])
    expected = {
        'protectAcceptance': ('PUT', HOLD_ROUTE, schema_ref('ProtectAcceptance'), {'status': 200, 'data': schema_ref('Hold')}),
        'readAcceptanceHold': ('GET', HOLD_ROUTE, None, {'status': 200, 'data': schema_ref('Hold')}),
        'readCommitment': ('GET', '/internal/v1/artifact-commitments', None, {'status': 200, 'data-by-evidence-use': {
            'FACT': schema_ref('CommitmentFact'), 'ACCEPTANCE': schema_ref('AcceptanceEvidence'),
        }}),
    }
    for name, (method, path, request, response) in expected.items():
        entries = [op for op in ops if op.get('id') == name]
        if len(entries) != 1:
            errors.append(f'W1 成果候选路径缺失或重复：{name}')
            continue
        op = entries[0]
        if (op.get('method'), op.get('path'), op.get('request'), op.get('success')) != (method, path, request, response):
            errors.append(f'W1 成果候选路径或报文引用错误：{name}')
        if method == 'GET' and ('body' in op or 'request' in op):
            errors.append(f'W1 成果只读候选不得含正文：{name}')
        if name == 'readCommitment' and op.get('query') != schema_ref('CommitmentQuery'):
            errors.append('W1 FACT/ACCEPTANCE 读权查询引用错误')
        boundary = {'protectAcceptance': ('仅任务中心保护申请身份', 'A14', 'PENDING', '原截止'),
                    'readAcceptanceHold': ('仅任务中心原保护读身份', '原 ID', '不续期或重建'),
                    'readCommitment': ('独立专用读权', '关闭证据另外判权')}[name]
        if not all(term in op.get('precondition', '') for term in boundary):
            errors.append(f'W1 成果候选身份或前置状态边界错误：{name}')
    if not all(term in review.get('required-transport', '') for term in ('独立受众', 'Bearer', 'mTLS', '待联签')):
        errors.append('W1 成果候选独立受众与 mTLS 仍须联签')
    peer = review.get('peer-reads', {}).get('acceptance-decision', {})
    if (peer.get('route') != 'GET ' + ACCEPTANCE_ROUTE
            or peer.get('shape-owner') != '任务协调 A14 WORKFLOW 候选 successData；不复制到成果入口'
            or peer.get('before-hold') != 'PENDING 必须匹配原决定的证据、版本与 accept_before；UNKNOWN 不能代替'
            or peer.get('release-hold') != '仅精确匹配的 ACCEPTED 或 CLOSED_WITHOUT_ACCEPTANCE；PENDING、UNKNOWN、到期或错误不释放'):
        errors.append('W1 A14 权威引用、保护前置或释放状态边界错误')
    a = artifact['components']['schemas']
    ref, utc = {'type': 'string', 'minLength': 1}, {'type': 'string', 'format': 'date-time', 'pattern': 'Z$'}
    version_set = {'type': 'array', 'minItems': 1, 'maxItems': 1, 'items': {'type': 'string', 'format': 'uuid'}}
    protect = {'proof_ref': ref, 'evidence_ref': ref, 'retention_revision': ref,
               'version_ids': version_set, 'accept_before': utc}
    hold = {'acceptance_id': ref, 'hold_ref': ref, 'status': {'enum': ['HELD', 'RELEASED']},
            **{key: protect[key] for key in ('proof_ref', 'version_ids', 'accept_before')}}
    for name, fields in [('ProtectAcceptance', protect), ('Hold', hold)]:
        if not same_acceptance_shape(a.get(name), closed_object(fields), a, {}):
            errors.append(f'W1 成果保护请求或回执字段/状态错误：{name}')
    coordinates = {'task_id': ref, 'attempt_id': ref, 'source_kind': {'const': 'WORKFLOW'},
                   'execution_id': {'type': 'string', 'format': 'uuid'},
                   'epoch': {'type': 'string', 'pattern': '^[1-9][0-9]{0,18}$'}, 'purpose': {'const': 'RELEASE'}}
    if not same_acceptance_shape(a.get('FactCoordinates'), {
        'type': 'object', 'required': list(coordinates), 'properties': coordinates,
    }, a, {}):
        errors.append('W1 成果接纳证据 WORKFLOW/RELEASE 原坐标错误')
    evidence = {'allOf': [schema_ref('FactCoordinates'), {
        'required': ['proof', 'evidence_ref', 'version_ids', 'retention_revision', 'checked_at', 'expires_at'],
        'properties': {'proof': schema_ref('Proof'), 'evidence_ref': schema_ref('Ref'),
                       'version_ids': schema_ref('VersionSet'), 'retention_revision': schema_ref('Ref'),
                       'checked_at': schema_ref('Time'), 'expires_at': schema_ref('Time')},
    }], 'unevaluatedProperties': False}
    if a.get('AcceptanceEvidence') != evidence:
        errors.append('W1 ACCEPTANCE 证据原坐标、引用或有效期错误')
    query = {'allOf': [schema_ref('FactCoordinates'), {
        'required': ['evidence_use'], 'properties': {'evidence_use': {'enum': ['FACT', 'ACCEPTANCE']},
                                                    'proof_ref': schema_ref('Ref')},
        'if': {'properties': {'evidence_use': {'const': 'ACCEPTANCE'}}}, 'then': {'required': ['proof_ref']},
    }], 'unevaluatedProperties': False}
    if a.get('CommitmentQuery') != query:
        errors.append('W1 FACT 与 ACCEPTANCE 证据用途或原 proof_ref 边界错误')
    if not same_acceptance_shape(a.get('Proof', {}).get('properties', {}).get('proof_ref'), ref, a, {}):
        errors.append('W1 成果原证明引用格式错误')
    # 保护申请的 evidence_ref/retention_revision 属成果证据，不是 A14 明列回显。
    # 逐项比较实际共有字段；不将两边不同的 version_ids 值域当成已经签认的等价物。
    branches = spec.get('x-w1-joint-review', {}).get('reviewOperation', {}).get('successData', {}).get('oneOf', [])
    actual_hold = a.get('Hold', {}).get('properties', {})
    actual_coordinates = a.get('FactCoordinates', {}).get('properties', {})
    actual_protect = a.get('ProtectAcceptance', {}).get('properties', {})
    for branch in branches:
        props = branch.get('properties', {})
        status = props.get('status', {}).get('const')
        if not same_acceptance_shape(actual_hold.get('acceptance_id'), props.get('acceptance_id'), a, {}):
            errors.append(f'W1 A14 原 acceptance_id 回显不一致：{status}')
        if status == 'UNKNOWN':
            continue
        decision = props.get('decision', {}).get('properties', {})
        for field in coordinates:
            if not same_acceptance_shape(actual_coordinates.get(field), decision.get(field), a, {}):
                errors.append(f'W1 A14 原执行坐标回显不一致：{status}/{field}')
        for field in ('proof_ref', 'version_ids', 'accept_before'):
            if not same_acceptance_shape(actual_protect.get(field), decision.get(field), a, {}):
                errors.append(f'W1 A14 原保护字段待联签对齐：{status}/{field}')
        if status == 'ACCEPTED' and not same_acceptance_shape(actual_hold.get('hold_ref'), decision.get('hold_ref'), a, {}):
            errors.append('W1 A14 ACCEPTED 原 hold_ref 回显不一致')
    return errors


def same_acceptance_shape(left, right, a, t):
    def expand(value, schemas):
        if isinstance(value, list):
            return [expand(item, schemas) for item in value]
        if not isinstance(value, dict):
            return value
        if '$ref' in value:
            if not value['$ref'].startswith('#/components/schemas/'):
                raise ValueError('非本契约 Schema 引用')
            expanded = expand(schemas[value['$ref'].split('/')[-1]], schemas)
            if len(value) > 1 and set(value) - {'$ref', 'description'}:
                # 不忽略 JSON Schema 的 $ref 同级约束。
                return {'allOf': [expanded, expand({k: v for k, v in value.items() if k != '$ref'}, schemas)]}
            return expanded
        return {k: sorted(v) if k == 'required' else expand(v, schemas)
                for k, v in value.items() if k != 'description'}
    try:
        return expand(left, a) == expand(right, t)
    except (KeyError, ValueError, RecursionError):
        return False


def check_action_reviews(text, entries):
    rows = re.findall(r'^\| (A\d+) \| `([^`]+)` \|', text, re.M)
    expected = {(number, name) for name, number in ACTION_REVIEWS.items()}
    errors = []
    if len(rows) != len(expected) or set(rows) != expected:
        errors.append('§6 评审编号与操作不一致或重复')
    actual = []
    for name, op, auth in entries:
        number = op.get(REVIEW_FIELD)
        if number != ACTION_REVIEWS.get(name):
            errors.append(f'评审编号不匹配：{name}')
        if name not in ACTION_REVIEWS:
            continue
        actual.append((number, name))
        if 'x-permission-action' in op or op.get('x-permission-action-status') != 'JOINT_REGISTRATION_REQUIRED':
            errors.append(f'待登记动作被提前赋权或缺少门禁：{name}')
        if op.get('x-task-availability') == 'DEFERRED':
            errors.append(f'延期操作占用评审编号：{name}')
        if name in ('checkWorkflowDebugAdmission', 'readWorkflowDebugInputs', 'readWorkflowReleaseInput'):
            bearer = {'A11': 'DefinitionDebugEvidenceBearer', 'A12': 'WorkflowDebugInputBearer',
                      'A13': 'WorkflowReleaseInputBearer'}.get(number)
            if auth != [{bearer: [], 'WorkloadMTLS': []}]:
                errors.append(f'专用受众或 mTLS 不匹配：{name}')
    if len(actual) != len(expected) or set(actual) != expected:
        errors.append('机器评审索引缺项或重复')
    return errors


def check_coordination_index(spec, runtime):
    path = DOCS / '模块附件/任务中心/大树任务协调模块 API 接口详细设计 V1.0（评审稿）.md'
    text = path.read_text(encoding='utf-8')
    errors = []
    for file, contract in ((COORDINATION, spec), (RUNTIME, runtime)):
        prefix = f'| [{file.name}]('
        rows = [line for line in text.splitlines() if line.startswith(prefix)]
        listed = re.findall(r'`(GET|POST|PATCH|PUT|DELETE) ([^`]+)`', ''.join(rows))
        declared = {(method.upper(), route) for method, route, _ in operations(contract)}
        if len(rows) != 1 or sorted(listed) != sorted(declared):
            errors.append(f'协调附件索引不一致：{file.name}；缺项 {sorted(declared - set(listed))}；'
                          f'多列 {sorted(set(listed) - declared)}，含重复项时检查原表')
    return errors


def check_worker_claim_signoff(spec, text):
    op = by_id(spec)['claimNextBackgroundTask']
    review = op.get('x-worker-claim-recovery-review', {})
    gates = {'C02-I': 3, 'C02-T': 5, 'C02-Q': 4}
    errors = []
    if (review.get('sign-off-reference') != 'C02.2'
            or review.get('sign-off-gates') != dict.fromkeys(gates, 'PENDING')
            or review.get('key-only-inquiry-operation-registered') is not False):
        errors.append('C02.2 签认索引不一致或提前开放原键查证')
    for key, count in gates.items():
        if text.count(f'| `{key}` ') != 1:
            errors.append(f'C02.2 缺少唯一签认条目：{key}')
        actual = re.findall(rf'`{re.escape(key)}(\d+)`', text)
        if sorted(actual) != [str(index) for index in range(1, count + 1)]:
            errors.append(f'C02.2 冻结反例缺失或重复：{key}')
    return errors


def check_schedule_readback(spec, text):
    op = by_id(spec)['acceptScheduledTask']
    gate = op.get('x-review-receipt-readback', {})
    cases = ['A08-R1', 'A08-R2', 'A08-R3']
    if gate != {'id': 'A08-R', 'status': 'JOINT_REVIEW_REQUIRED', 'http-adapter': 'NOT_MOUNTABLE',
                'scenario-ids': cases} or any(text.count(f'| `{case}` ') != 1 for case in cases):
        return ['A08-R 授权读回门禁缺失、案例不一致或提前解除']
    success = op['responses'].get('202', {})
    if ('example' not in op['requestBody']['content']['application/json']
            or 'example' not in success.get('content', {}).get('application/json', {})):
        return ['A08 缺少固定请求或 202 回包']
    return []


def check_shared_task_projections(coordination, path, spec):
    shared = {
        'openapi.domain-projection-review.yaml': ('Task', 'TaskList', 'TaskAccepted', 'Ref', 'RuntimeConfigRef'),
        WORKER_TARGET.name: ('Task', 'Claim', 'TaskInput', 'Ref', 'RuntimeConfigRef', 'WorkerTaskInput',
                             'P0BackgroundTaskInput', 'RuntimeResourceSelection'),
        'openapi.schedule-review.yaml': ('TaskAccepted', 'Ref'),
        RUNTIME.name: ('RuntimeConfigRef', 'RuntimeResourceSelection', 'Ref'),
    }
    canonical = coordination['components']['schemas']
    actual = spec['components']['schemas']
    return [f'任务中心分档共享报文不一致：{path.name} / {name}'
            for name in shared.get(path.name, ()) if actual.get(name) != canonical[name]]


def check_schedule_display_headers(spec, text):
    errors = []
    prefix = spec['servers'][0]['url'].rstrip('/')
    routes = [(method.upper(), prefix + route, op) for method, route, op in operations(spec)]
    pending = None
    for block in re.findall(r'^```text\n(.*?)\n```', text, flags=re.M | re.S):
        head = block.split('\n\n', 1)[0].splitlines()
        if not head:
            continue
        first = head[0].split()
        if len(first) < 2:
            continue
        if first[0] in {method for method, _, _ in routes}:
            path = first[1].split('?', 1)[0]
            matches = [op for method, route, op in routes
                       if method == first[0] and re.fullmatch(re.sub(r'\\\{[^{}]+\\\}', r'[^/]+', re.escape(route)), path)]
            if len(matches) != 1:
                errors.append(f'计划展示请求未唯一匹配机器稿：{first[0]} {path}')
                pending = None
            else:
                pending = matches[0]
        elif first[0].startswith('HTTP/'):
            if pending is None:
                errors.append('计划展示响应缺原请求')
                continue
            status = first[1]
            response = pending.get('responses', {}).get(status)
            name = pending['operationId']
            pending = None
            if response is None:
                errors.append(f'计划展示响应状态未定义：{name} / {status}')
                continue
            headers = {line.split(':', 1)[0].lower(): line.split(':', 1)[1].strip()
                       for line in head[1:] if ':' in line}
            for key, definition in response.get('headers', {}).items():
                value = headers.get(key.lower())
                shape = definition.get('schema', {})
                if ((definition.get('required') and value is None)
                        or (value is not None and 'pattern' in shape and not re.search(shape['pattern'], value))
                        or (value is not None and 'const' in shape and value != shape['const'])):
                    errors.append(f'计划展示响应头缺失或非法：{name} / {key}')
    if pending is not None:
        errors.append(f'计划展示请求缺响应：{pending["operationId"]}')
    return errors


def catalog_inventory(text, errors):
    documented = {}
    section = None
    headings = {'## 2. ': '基础档', '### 2.1 ': 'Worker 目标档', '### 2.2 ': '计量交接'}
    for line in text.splitlines():
        if line.startswith('#'):
            section = next((group for heading, group in headings.items() if line.startswith(heading)), None)
        if not section:
            continue
        row = re.fullmatch(r'\| ([^|]+) \| `(GET|POST|PATCH|PUT|DELETE) (/internal/v1/[^`]+)` \| ([^|]+) \| `([^`]+)` \|', line)
        if not row:
            continue
        domain, method, route, status, name = row.groups()
        host = TASK_HOST if section == '基础档' else domain
        key = section, host, method.lower(), route
        if key in documented:
            errors.append(f'目录路径重复：{section} / {host} {method} {route}')
        documented[key] = domain, status, name
    return documented


def check_trace_headers(spec, route, op, required_names):
    # 参数可以在 Path Item 与 Operation 定义；后者对同名同位置参数覆盖。
    errors, headers = [], {}
    for parameters in (spec['paths'][route].get('parameters', []), op.get('parameters', [])):
        seen = set()
        for param in parameters:
            refs = set()
            while '$ref' in param:
                ref = param['$ref']
                prefix = '#/components/parameters/'
                target = spec.get('components', {}).get('parameters', {}).get(ref.removeprefix(prefix))
                if not ref.startswith(prefix) or ref in refs or not isinstance(target, dict):
                    errors.append(f'无效参数引用：{ref}')
                    break
                refs.add(ref)
                param = target
            if '$ref' in param or param.get('in') != 'header':
                continue
            name = param.get('name', '').lower()
            if name in seen and name in required_names:
                errors.append(f'追踪头重复：{name}')
            seen.add(name)
            headers[name] = param
    for name in sorted(required_names):
        if name not in headers or headers[name].get('required', False) is not False:
            errors.append(f'缺少可选追踪头：{name}')
    return errors


def check_acceptance_peers(spec, changes, errors, blockers):
    # 稿件随 OpenSpec 变更归档移动，按活跃目录与归档目录定位，不绑定具体归档日期。
    a0_name = 'artifact-service.openapi.draft.yaml'
    a0_active = changes / 'implement-unified-artifact-service' / a0_name
    a0_candidates = [p for p in [a0_active, *sorted((changes / 'archive').glob('*/' + a0_name))]
                     if p.is_file()]
    if len(a0_candidates) > 1:
        errors.append('A0 成果 OpenAPI 评审稿不唯一，需确认权威稿：'
                      + '、'.join(str(p) for p in a0_candidates))
        artifact = None
    elif not a0_candidates:
        blockers.append(f'A0 成果 OpenAPI 缺失，仍阻止冻结：{a0_active}')
        artifact = None
    else:
        artifact = a0_candidates[0]
    if artifact is not None:
        a0 = load(artifact)
        errors.extend(check_acceptance_contract(spec, a0))
        ledger = a0.get('x-coverage-ledger')
        if ledger != 'api.md' or not artifact.with_name('api.md').is_file():
            errors.append('A0 覆盖台账缺失或引用错误')
        gaps = a0.get('x-unfrozen-coverage', {})
        if (a0.get('x-contract-status') != 'JOINT_REVIEW_REQUIRED' or a0.get('x-default-enabled') is not False
                or not gaps or any(gap.get('status') != 'UNFROZEN' or gap.get('enabled') is not False
                                   for gap in gaps.values())):
            errors.append('A0 评审隔离门禁或未冻结台账标记不符；不能以评审文件证明完整冻结')
        blockers.append('A0 已有评审稿但未全域冻结：' + '、'.join(gaps)
                        + '；待成果等权威联签、完整线规及真实联验')
    # W1 对照与 A0 通用报文对照解决不同问题，不能互相替代。
    # 稿件随 OpenSpec 变更归档移动，按活跃目录与归档目录定位，不绑定具体归档日期。
    w1_name = 'openapi.artifact-workflow-w1-review.yaml'
    w1_active = changes / 'workflow-engine-api' / w1_name
    w1_candidates = [p for p in [w1_active, *sorted((changes / 'archive').glob('*/' + w1_name))]
                     if p.is_file()]
    if len(w1_candidates) == 1:
        subset_errors = check_acceptance_w1_subset(spec, load(w1_candidates[0]))
        errors.extend(subset_errors)
        print(f'W1 单根 JSON / WORKFLOW A14 隔离候选静态对照：{len(subset_errors)} 项差异；不代表联签或全域覆盖。')
    elif w1_candidates:
        errors.append('W1 成果子集评审稿不唯一，需确认权威稿：'
                      + '、'.join(str(p) for p in w1_candidates))
    else:
        errors.append(f'W1 成果子集评审稿缺失：{w1_active}')


def inventory(public, matrix=False):
    found, errors, blockers, entries = {}, [], [], []
    text = CATALOG.read_text(encoding='utf-8')
    documented = catalog_inventory(text, errors)
    public_projection = {op.get('x-target-private-operation'): public.get('servers', [{'url': '/api/v2'}])[0]['url'] + p
                         for _, p, op in operations(public) if op.get('x-target-private-operation')}
    # 原路径用于匹配目录，规范化模板用于识别同宿主路由冲突（重命名路径变量不能规避）。
    mount_slots, archive_slots = {}, {}
    operation_ids = set()
    coordination = load(COORDINATION)
    for path in sorted(ROOT.glob('openapi.*.yaml')):
        spec = load(path)
        errors.extend(check_shared_task_projections(coordination, path, spec))
        group = {WORKER_TARGET: 'Worker 目标档', METERING_HANDOFF: '计量交接'}.get(path, '基础档')
        if path == COORDINATION:
            errors.extend(check_acceptance_local(spec))
            changes = WORKSPACE / 'openspec' / 'changes'
            check_acceptance_peers(spec, changes, errors, blockers)
            errors.extend(check_coordination_index(spec, load(RUNTIME)))
            errors.extend(check_worker_claim_signoff(spec, text))
            blockers.append('C02 原轮询/窗外查证仍待 C02-I、C02-T、C02-Q 签认，不开放原键查证')
        if path.name == 'openapi.schedule-review.yaml':
            errors.extend(check_schedule_readback(spec, text))
            schedule_doc = DOCS / '模块附件/任务中心/大树计划调度模块 API 接口详细设计 V1.0（评审稿）.md'
            errors.extend(check_schedule_display_headers(spec, schedule_doc.read_text(encoding='utf-8')))
            blockers.append('A08-R 跨宿主 HTTP 适配不得挂载：原发生查证与 Location 授权读回待联合签认')
        if path == WORKER_TARGET:
            profile = spec.get('x-contract-profile', {})
            if (spec.get('x-review-status') != 'JOINT_REVIEW_REQUIRED' or profile.get('value') != 'P0_BG_TARGET_V1'
                    or profile.get('requestField') is not False):
                errors.append('Worker 目标档隔离或联签标记错误')
            target_ops = by_id(spec)
            expected_ids = {'claimNextBackgroundTask', 'readCurrentTaskExecutionBinding', 'readEffectiveRuntimeConfig',
                            'completeWorkerClaim', 'checkWorkerRuntimeAuthorization'}
            if target_ops.keys() != expected_ids:
                errors.append('Worker 目标档操作范围发生变化，须核对五项同路由替位')
            claim_gate = target_ops.get('claimNextBackgroundTask', {}).get('x-worker-claim-admission-target', {})
            if claim_gate.get('status') != 'JOINT_REVIEW_REQUIRED':
                errors.append('Worker 目标档首次领取联签门禁缺失')
            blockers.append('Worker P0_BG_TARGET_V1 五项共用基础路径，不并挂、不回退，仍待联签和在线验证')
        if path == METERING_HANDOFF:
            metering_auth = spec.get('x-p0-bg-authorization', {})
            if (spec.get('x-activation-status') != 'INTEGRATION_REQUIRED' or metering_auth.get('default') != 'DENY'
                    or spec.get('x-permission-action-status') != 'JOINT_REGISTRATION_REQUIRED'):
                errors.append('P0-BG 计量交接失去默认拒绝、权限登记或集成门禁')
        if path == DEBUG:
            errors.extend(check_workflow_phases(spec, text))
            errors.extend(check_workflow_read_contract(spec))
            errors.extend(check_input_identity_review(spec))
            errors.extend(check_workflow_peers(spec))
        prefix = spec.get('servers', [{'url': ''}])[0]['url'].rstrip('/')
        pending_actions = []
        for method, route, op in operations(spec):
            full_path, name = prefix + route, op['operationId']
            host = op.get('x-owner', '') if path == METERING_HANDOFF else TASK_HOST
            key = group, host, method, full_path
            address = f'{group} / {host} {method.upper()} {full_path}'
            slot = host, method, re.sub(r'\{[^{}]+\}', '{}', full_path)
            slots = archive_slots if path == WORKER_TARGET else mount_slots
            if slot in slots:
                errors.append(f'同宿主路径冲突：{address} 与 {slots[slot][0]}')
            else:
                slots[slot] = address, group, full_path, name
            id_key = group, host, name
            if id_key in operation_ids:
                errors.append(f'同档宿主 operationId 重复：{address} / {name}')
            operation_ids.add(id_key)
            auth = op.get('security', spec.get('security', []))
            roles = ' 或 '.join(' + '.join(branch) for branch in auth)
            _, status, listed_name = documented.get(key, ('', '', None))
            if listed_name is not None and listed_name != name:
                errors.append(f'目录 operationId 不匹配：{address}（{listed_name} != {name}）')
            action = op.get('x-permission-action')
            if not action and '不纳入首期' not in status:
                pending_actions.append(name)
            if op.get('x-task-availability') == 'DEFERRED' and '不纳入首期' not in status:
                errors.append(f'延期范围与目录不一致：{address}')
            trace_names = {'traceparent'}
            if path == METERING_HANDOFF:
                trace_names.update(('tracestate', 'x-request-id'))
                policy = metering_auth.get('operations', {}).get(name, {})
                if (host not in {TASK_HOST, 'dashu-metering', 'model-gateway-adapter'}
                        or policy.get('audience_host') != host or not policy.get('allowed_callers')
                        or not policy.get('object_scope') or policy.get('mode') not in {'HISTORICAL', 'CURRENT_FACT', 'LIVE_TASK'}):
                    errors.append(f'计量交接责任宿主或授权对象不一致：{address} / {name}')
                if 'x-permission-action' in op or op.get('x-permission-action-status', 'JOINT_REGISTRATION_REQUIRED') != 'JOINT_REGISTRATION_REQUIRED':
                    errors.append(f'计量交接提前赋权：{address} / {name}')
            errors.extend(f'{issue}：{address}' for issue in check_trace_headers(spec, route, op, trace_names))
            if group == '基础档':
                entries.append((name, op, auth))
            review = op.get(REVIEW_FIELD, '')
            label = action or ('首期排除' if '不纳入首期' in status else f'{review} 待联合登记'.strip())
            found[key] = path.name, name, roles, label
            if op.get('x-public-consumer') and group == '基础档':
                public_projection[f'{method.upper()} {full_path}'] = op['x-public-consumer'] + '（多源聚合）'
            marked = op.get('x-task-freeze-status') == 'JOINT_REVIEW_REQUIRED'
            documented_gate = '联合评审未冻结' in status
            if marked != documented_gate:
                errors.append(f'目录与机器评审标记不一致：{address}')
            elif marked:
                blockers.append(f'有评审契约、仍阻止冻结：{address}')
        if pending_actions:
            blockers.append(f'权限动作待联合登记（{len(pending_actions)} 项）：{path.name}：' + '、'.join(pending_actions))
    for slot, (address, _, full_path, name) in archive_slots.items():
        base = mount_slots.get(slot)
        if not base or base[1:] != ('基础档', full_path, name):
            errors.append(f'Worker 目标档没有同宿主同路径同 operationId 的基础档替位：{address} / {name}')
    errors.extend(check_action_reviews(text, entries))
    for label, missing in [('无机器契约', documented.keys() - found.keys()), ('目录未登记', found.keys() - documented.keys())]:
        for group, host, method, path in sorted(missing):
            errors.append(f'{label}：{group} / {host} {method.upper()} {path}')
    if matrix:
        print('| 契约档 / 接收宿主 | 私有操作 | 方案模块 / 状态 | 公开投影 | OpenAPI / 操作 | 身份 / 动作 | 实际联验 |')
        print('|---|---|---|---|---|---|---|')
        for (group, host, method, path), (domain, status, _) in documented.items():
            key = f'{method.upper()} {path}'
            file, op, roles, action = found.get((group, host, method, path), ('缺契约', '—', '—', '—'))
            public_path = public_projection.get(key, '—') if group == '基础档' else '—'
            evidence = '待附挂载及正常/拒绝/重放/撤权/未知恢复证据'
            if '不纳入首期' in status:
                evidence = '首期排除；待兼容裁决'
            elif '联合评审未冻结' in status or group != '基础档':
                evidence = '有评审报文；待责任域联签及真实联验'
            print(f'| {group} / {host} | `{key}` | {domain} / {status} | {public_path} | {file} / {op} | {roles} / {action} | {evidence} |')
    counts = '；'.join(f'{group} {sum(key[0] == group for key in documented)}/{sum(key[0] == group for key in found)} 项'
                      for group in ('基础档', 'Worker 目标档', '计量交接'))
    print(f'目录/OpenAPI：{counts}；合计 {len(documented)}/{len(found)} 项，不等于挂载数。', flush=True)
    return errors, blockers


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--sync', action='store_true', help='同步任务中心 API 正式版；控制面联合稿只检查，不部署路由')
    parser.add_argument('--matrix', action='store_true', help='输出逐操作的契约与联验矩阵')
    args = parser.parse_args()
    public = load(CONTROL / 'openapi.control-v2-target.yaml')
    errors, peer_differences = [], []
    for path in (COORDINATION, RUNTIME, DEBUG, HANDOFF):
        old = load(path)
        new = copy.deepcopy(old)
        if path == RUNTIME:
            synchronize_runtime(new, public['components']['schemas'])
        elif path == DEBUG:
            synchronize_debug(new, by_id(public)['startTask'])
        else:
            synchronize(public, new, path == COORDINATION)
        if old != new:
            if path == HANDOFF:
                fields = [name for name in ('Claim', 'ClaimEvent', 'TaskOperation', 'TaskEvent')
                          if old['components']['schemas'].get(name) != new['components']['schemas'].get(name)]
                suffix = '：' + '、'.join(fields) if fields else ''
                peer_differences.append(f'{path.name} 共享线规未同步{suffix}；控制面责任域维护（只读检查）')
            elif args.sync:
                path.write_text(yaml.safe_dump(new, allow_unicode=True, sort_keys=False, width=140), encoding='utf-8')
            else:
                errors.append(f'共享线规未同步：{path.name}')
        if path == COORDINATION:
            canonical = public['components']['schemas']
            actual = (new if args.sync else old)['components']['schemas']
            errors.extend(f'协调与公开共享报文不一致：{name}' for name in SHARED_COORDINATION
                          if canonical[name] != actual.get(name))
    inventory_errors, blockers = inventory(public, args.matrix)
    errors.extend(inventory_errors)
    # 门禁已移交实施／验收阶段，作为 GATE_PENDING 独立打印，不计入静态失败。
    report = (f'任务中心静态差异（{len(errors)} 项）', *errors,
              f'对端静态差异（{len(peer_differences)} 项）', *peer_differences,
              f'门禁待办 GATE_PENDING（{len(blockers)} 组，已移交实施／验收，不计入静态失败）', *blockers)
    if errors or peer_differences:
        parser.exit(1, '\n'.join(report) + '\n')
    print('\n'.join(report))


if __name__ == '__main__':
    main()
