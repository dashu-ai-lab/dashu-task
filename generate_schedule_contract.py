#!/usr/bin/env python3
"""由计划调度 API 附件 §1、§3、§5 和任务协调 API 附件 §交接增量生成候选。"""
import argparse
import json
import re
from urllib.parse import urlsplit

import yaml

from check_task_api import CONTROL, DOCS, ROOT, by_id, load, mark_action_review

SCHEDULE_DOC = (DOCS / '模块附件' / '任务中心' / '大树计划调度模块 API 接口详细设计 V1.0（评审稿）.md')

ID = {'type': 'string', 'minLength': 1, 'maxLength': 128, 'pattern': '^[A-Za-z0-9_.:-]+$'}
SHORT = {'type': 'string', 'minLength': 1, 'maxLength': 256}
TEXT = {**SHORT, 'maxLength': 4096}
TIME = {'type': 'string', 'format': 'date-time', 'pattern': 'Z$'}
POS = {'type': 'integer', 'minimum': 1, 'maximum': 9007199254740991}
REF = {'$ref': '#/components/schemas/Ref'}
ETAG = {'type': 'string', 'pattern': '^"[!#-~]+"$'}
JSON = 'application/json'


def enum(*values):
    return {'type': 'string', 'enum': list(values)}


def nullable(schema):
    return {'anyOf': [schema, {'type': 'null'}]}


def obj(fields, required=None, **kwargs):
    return dict(type='object', properties=fields, required=list(fields) if required is None else required,
                additionalProperties=False, **kwargs)


def ref(name):
    return {'$ref': '#/components/schemas/' + name}


def collection(item):
    return {'type': 'array', 'items': ref(item), 'maxItems': 100, 'uniqueItems': True}


def page(item):
    return obj({'items': collection(item), 'next_cursor': nullable({'type': 'string', 'minLength': 1})})


def condition(field, value, then, otherwise):
    return {'if': {'properties': {field: {'const': value}}}, 'then': then, 'else': otherwise}


def param(name, where, schema, required=False):
    return {'name': name, 'in': where, 'required': required, 'schema': schema}


def header(schema):
    return {'required': True, 'schema': schema}


def error(codes):
    return {'description': '按公共约定读取平台错误码；依赖未知不伪造事实。',
            'headers': headers(), 'content': {JSON: {'schema': obj({
                'code': {'type': 'integer', 'enum': codes}, 'message': TEXT, 'data': {'type': 'null'},
            })}}}


def headers():
    return {'X-Request-ID': header(SHORT), 'Cache-Control': header({'const': 'no-store'})}


def fixture_examples(paths):
    blocks = re.findall(r'```http\n([^`]+)```', SCHEDULE_DOC.read_text(encoding='utf-8'))
    seen = set()
    for block in blocks:
        request, code, response = re.split(r'^HTTP (\d{3})\s*$', block, maxsplit=1, flags=re.M)
        method, uri = request.splitlines()[0].split()[:2]
        raw_path = urlsplit(uri).path.removeprefix('/internal/v1')
        matches = [item[method.lower()] for path, item in paths.items() if method.lower() in item
                   and re.fullmatch(re.sub(r'\\\{[^}]+\\\}', '[^/]+', re.escape(path)), raw_path)]
        if len(matches) != 1:
            raise ValueError(f'调度报文匹配失败：{method} {uri}')
        op = matches[0]
        name = op['operationId']
        if name in seen:
            raise ValueError(f'调度固定成功报文重复：{name}')
        seen.add(name)
        assert_fixture_idempotency(op, request, uri)
        for line in request.splitlines():
            if line.startswith('{'):
                op['requestBody']['content'][JSON]['example'] = json.loads(line)
        for line in response.splitlines():
            if line.startswith('{'):
                op['responses'][code]['content'][JSON]['example'] = json.loads(line)
        if name == 'acceptScheduledTask':
            accepted = op['responses'][code]['content'][JSON]['example']['data']
            location = re.search(r'^Location: (\S+)$', response, re.M)
            if code != '202' or not location or location[1] != f'/internal/v1/task-operations/{accepted["operation_id"]}':
                raise ValueError('A08 固定报文的 Location 必须指向原操作')
    expected = {op['operationId'] for methods in paths.values() for op in methods.values()}
    if seen != expected:
        raise ValueError(f'调度附件固定成功报文缺失：{sorted(expected - seen)}')


def assert_fixture_idempotency(op, request, uri):
    key = next((p for p in op['parameters'] if p['name'] == 'Idempotency-Key'), None)
    if key is None:
        return
    schema = key['schema']
    values = re.findall(r'^Idempotency-Key:[ \t]*([^\n]+)$', request, re.M | re.I)
    if (len(values) != 1 or not schema['minLength'] <= len(values[0]) <= schema['maxLength']
            or not re.fullmatch(schema['pattern'], values[0])):
        raise ValueError(f'调度固定报文幂等键不符合共享约定：{uri}')


def contract():
    public = load(CONTROL / 'openapi.control-v2-target.yaml')
    published = public['components']['schemas']
    headers_by_name = {p['name']: p for p in by_id(public)['startTask']['parameters'] if p['in'] == 'header'}
    state, kind = enum('ENABLED', 'DISABLED'), enum('CRON', 'EVENT')
    base = dict(name=SHORT, cron=SHORT, timezone=SHORT, event_rule_ref=ID, target_ref=REF,
                input_ref=REF, missed_policy=enum('SKIP', 'FIRE_ONCE'), authorization_ref=ID)
    cron_fields = {key: value for key, value in base.items() if key != 'event_rule_ref'}
    create = obj(dict(kind={'type': 'string', 'const': 'CRON'}, **cron_fields))
    plan_fields = {**base, **{k: nullable(base[k]) for k in ('cron', 'timezone', 'event_rule_ref')}}
    plan = obj(dict(plan_id=ID, kind=kind, state=state, generation=POS, next_fire_at=nullable(TIME), **plan_fields),
               allOf=[condition('kind', 'CRON', {'properties': {'cron': SHORT, 'timezone': SHORT,
                                                                'event_rule_ref': {'type': 'null'}}},
                                {'properties': {'cron': {'type': 'null'}, 'timezone': {'type': 'null'},
                                                'event_rule_ref': ID}})])
    occ = obj(dict(occurrence_id=ID, plan_id=ID, generation=POS, scheduled_at=TIME, event_id=nullable(ID),
                   state=enum('PENDING', 'DISPATCHING', 'ACCEPTED', 'SKIPPED', 'BLOCKED', 'UNKNOWN'),
                   task_id=nullable(ID), operation_id=nullable(ID)),
              allOf=[condition('state', 'ACCEPTED', {'properties': {'task_id': ID, 'operation_id': ID}}, {})])
    schemas = dict(Ref=published['Ref'], TaskAccepted=published['TaskAccepted'], SchedulePlan=plan,
                   SchedulePlanPage=page('SchedulePlan'), Occurrence=occ, OccurrencePage=page('Occurrence'),
                   ScheduleOccurrenceAcceptance=obj(dict(event_id=ID, occurrences=collection('Occurrence'))))
    schemas['CreatedSchedulePlan'] = {'allOf': [ref('SchedulePlan'), {'properties': {
        'kind': {'const': 'CRON'}, 'state': {'const': 'DISABLED'}, 'generation': {'const': 1},
        'next_fire_at': {'type': 'null'},
    }}]}
    paths = {}
    paging = [param('cursor', 'query', {'type': 'string', 'minLength': 1}),
              param('limit', 'query', {**POS, 'maximum': 100, 'default': 50})]

    def op(method, path, name, output, note, *, data=None, params=(), roles=('planBff',),
           status=200, location=None, conditional=False, etag=False):
        request = [param(key, 'path', ID, True) for key in re.findall(r'\{([^}]+)\}', path)] + list(params)
        request.append(headers_by_name['traceparent'])
        response = {'description': '持久受理或返回当前获准事实；不是执行完成。', 'headers': headers(),
                    'content': {JSON: {'schema': obj(dict(code={'const': 0}, message={'const': 'success'},
                                                            data=ref(output)))}}}
        if location:
            response['headers']['Location'] = header({'type': 'string', 'description': location})
        if etag:
            response['headers']['ETag'] = header(ETAG)
        codes = {400: [400001, 400002, 400003], 401: [401001, 401002], 403: [403001], 404: [404001],
                 429: [429001, 429002], 500: [500001], 503: [503001, 503002, 503003, 503004], 504: [504001]}
        if method != 'get':
            request.append(headers_by_name['Idempotency-Key'])
            codes[409] = [409001, 409002]
        if conditional:
            request.append(param('If-Match', 'header', ETAG, True))
            codes[412] = [412001]
        responses = {str(status): response, **{str(k): error(v) for k, v in sorted(codes.items())}}
        responses['401']['headers']['WWW-Authenticate'] = header(SHORT)
        responses['405'] = {'description': '方法不支持，无正文。',
                            'headers': {**headers(), 'Allow': header(SHORT)}}
        value = dict(operationId=name, description=note, parameters=request, responses=responses,
                     security=[{role: [], 'workloadMTLS': []} for role in roles])
        mark_action_review(value)
        if data is not None:
            value['requestBody'] = {'required': True, 'content': {JSON: {'schema': data}}}
        paths.setdefault(path, {})[method] = value

    op('post', '/schedule-plans', 'createSchedulePlan', 'CreatedSchedulePlan',
       '核验当前授权和生效目标；初始 DISABLED，generation=1，next_fire_at=null，不创建任务。'
       '首期仅 CRON；EVENT 字段是延期候选，不能在首期创建或启用。',
       data=create, status=201, location='/internal/v1/schedule-plans/{plan_id}')
    op('get', '/schedule-plans', 'listSchedulePlans', 'SchedulePlanPage', '按当前权限逐页读取。',
       params=[param('state', 'query', state), *paging])
    op('get', '/schedule-plans/{plan_id}', 'getSchedulePlan', 'SchedulePlan', '读取当前修订。', etag=True)
    op('patch', '/schedule-plans/{plan_id}', 'updateSchedulePlan', 'SchedulePlan',
       '首期只修改 CRON；核验原计划 kind 及合并后的触发条件，旧发生不复用。',
       data=obj(cron_fields, [], minProperties=1), conditional=True, etag=True)
    op('post', '/schedule-plans/{plan_id}/state-changes', 'changeSchedulePlanState', 'SchedulePlan',
       '首期仅启用 CRON；停用先提交则旧发生不得取得资格，资格先提交只归入原在途交接。'
       '停用后不重发旧代次，未知按原键查证，不取消已受理任务。',
       data=obj(dict(state=state, reason=TEXT)), conditional=True, etag=True)
    op('get', '/schedule-plans/{plan_id}/occurrences', 'listScheduleOccurrences', 'OccurrencePage',
       '按发生时间分页；未知任务 ID 不代表未发生。', roles=('planBff', 'planOps'),
       params=[param('from', 'query', TIME, True), param('to', 'query', TIME, True), *paging])
    op('post', '/schedule-event-occurrences', 'recordScheduleEvent', 'ScheduleOccurrenceAcceptance',
       '延期候选：首期不注册、不接收外部 EVENT。后续核对集成权威事件及当前匹配规则；'
       '按原事件唯一键去重。', roles=('verifiedEventSource',),
       data=obj(dict(connection_ref=ID, event_id=ID, event_rule_ref=ID,
                     event_digest={'type': 'string', 'pattern': '^sha256:[a-f0-9]{64}$'}, occurred_at=TIME)))
    op('post', '/schedule-occurrences/{occurrence_id}/reconciliations', 'reconcileScheduleOccurrence',
       'Occurrence', '只按原受理键查证，不新建发生或任务。', roles=('planOps', 'scheduleCoordinator'),
       data=obj(dict(reason=TEXT)))
    op('post', '/scheduled-task-acceptances', 'acceptScheduledTask', 'TaskAccepted',
       '进程内端口优先；核验原发生资格、业务委托、发布及额度。'
       'A08-R 待联签：Location 不授读权；跨宿主适配在原发生键只读查证及授权闭环确认前不挂载。',
       roles=('scheduleCoordinator',), status=202, location='/internal/v1/task-operations/{operation_id}',
       data=obj(dict(plan_id=ID, generation=POS, occurrence_id=ID, occurrence_key=ID, target_ref=REF,
                     input_ref=REF, authorization_ref=ID)))
    paths['/scheduled-task-acceptances']['post']['x-review-receipt-readback'] = {
        'id': 'A08-R', 'status': 'JOINT_REVIEW_REQUIRED', 'http-adapter': 'NOT_MOUNTABLE',
        'scenario-ids': ['A08-R1', 'A08-R2', 'A08-R3'],
    }
    paths['/schedule-event-occurrences']['post']['x-task-availability'] = 'DEFERRED'
    security = {name: {'type': 'http', 'scheme': 'bearer', 'description': description} for name, description in {
        'planBff': 'BFF 代获准员工；可信员工与计划范围必须在线核验。',
        'planOps': '获准运维身份；按操作与作用域核验。',
        'verifiedEventSource': '集成服务核验后的事件专用身份。',
        'scheduleCoordinator': '计划调度专用身份，不是员工代理。',
    }.items()}
    security['workloadMTLS'] = {'type': 'mutualTLS'}
    fixture_examples(paths)
    return {'openapi': '3.1.0', 'info': {'title': '大树任务中心计划调度 API（评审候选）', 'version': '1.0.0-review',
            'description': '继承计划调度 API 附件；未冻结实际受众配置，未注册路由。'},
            'servers': [{'url': '/internal/v1'}], 'paths': paths,
            'components': {'schemas': schemas, 'securitySchemes': security}}


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check', action='store_true')
    args = parser.parse_args()
    output = ROOT / 'openapi.schedule-review.yaml'
    content = yaml.safe_dump(contract(), allow_unicode=True, sort_keys=False, width=140)
    if args.check:
        if output.read_text(encoding='utf-8') != content:
            parser.exit(1, '计划调度契约产物未同步\n')
    else:
        output.write_text(content, encoding='utf-8')
    print('计划调度候选：9 项（含协调交接），不注册路由。')
