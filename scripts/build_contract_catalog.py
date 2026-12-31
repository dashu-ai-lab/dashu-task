#!/usr/bin/env python3
"""逐操作契约目录（TKCA-01／D3）：从主分册 §2 与 8 个静态检查坐标生成可复验目录。

目录只作静态登记，不改正式文档、不注册路由、不生成生产客户端，不作责任域联签、
真实联验或生产放行证据。`--check` 复验 74 项宿主操作、58 项基础档机器覆盖、
8 个坐标、四类契约标注与联合评审未冻结标记、11 组候选开关，以及
`P0_BG_TARGET_V1` 五项同路径同 operationId 不计第二条注册。
"""

from __future__ import annotations

import argparse
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))
import check_task_api as api  # noqa: E402

CATALOG = ROOT / 'docs' / 'contract-catalog.md'
GATES = ROOT / 'internal' / 'task-coordinator' / 'gates.go'
IN_HOUSE = sorted(ROOT.glob('openapi.*.yaml'))
COORDINATES = [*IN_HOUSE, api.HANDOFF]
DOC_LINK = ('<../../../dashu-document/03-接口协议/02-服务 API 分册/'
            '大树任务中心 API 接口详细设计-正式版-V1.0.md>')
HOST_COUNT = 74
BASE_COUNT = 58
WORKER_COUNT = 5
METERING_COUNT = 11
COORDINATE_COUNT = 8
FOUR_CLASSES = ('原评审迁移', '新私有候选', '公开投影候选', '兼容／延期评估')
UNFROZEN_MARK = '联合评审未冻结'
OTHER_MARK = '其他评审／交接登记'
NO_SWITCH = '—'
# 逐操作候选开关只取 gates.go 已登记 ID；台账级门禁不逐行绑定。
CANDIDATE_BY_GROUP = {'Worker 目标档': 'WORKER_TARGET_V1', '计量交接': 'METERING_HANDOFF_11'}
CANDIDATE_BY_OPERATION = {
    'checkTaskQuota': 'QUOTA_PRECHECK',
    'listTaskSourceMaterials': 'MATERIAL_PROJECTION',
    'getArtifactAcceptanceDecision': 'A14_FREEZE',
    'acceptScheduledTask': 'A08_R',
}
WORKFLOW_STATUSES = ('交接增量候选', 'Definition 专用只读门禁候选',
                     'W1 正式发布输入只读候选，待联合登记')


def annotation_class(status: str) -> str:
    """把主分册原始契约状态归一为四类标注与冻结标记，不改写原始状态文本。"""
    if status in FOUR_CLASSES:
        return status
    if status.startswith(UNFROZEN_MARK):
        return UNFROZEN_MARK
    if '兼容' in status or '延期' in status:
        return FOUR_CLASSES[3]
    return OTHER_MARK


def candidate_for(group: str, name: str, status: str) -> str:
    """按契约档、操作与状态取候选开关；无逐行绑定时返回 `—`。"""
    if group in CANDIDATE_BY_GROUP:
        return CANDIDATE_BY_GROUP[group]
    if name in CANDIDATE_BY_OPERATION:
        return CANDIDATE_BY_OPERATION[name]
    if status == FOUR_CLASSES[1]:
        return 'SCHEDULE_ACTIONS_8'
    if status in WORKFLOW_STATUSES:
        return 'WORKFLOW_DEBUG_5'
    return NO_SWITCH


def machine_coordinates() -> tuple[dict, dict, list[str]]:
    """解析 8 个坐标，返回目录行来源、坐标统计与差错。"""
    errors, sources, stats = [], {}, {}
    for path in COORDINATES:
        if not path.is_file():
            errors.append(f'静态检查坐标缺失：{path}')
            continue
        spec = api.load(path)
        prefix = spec.get('servers', [{'url': ''}])[0]['url'].rstrip('/')
        group = {api.WORKER_TARGET: 'Worker 目标档', api.METERING_HANDOFF: '计量交接'}.get(path, '基础档')
        hits, operations = 0, list(api.operations(spec))
        for method, route, op in operations:
            host = op.get('x-owner', '') if path == api.METERING_HANDOFF else api.TASK_HOST
            key = group, host, method, prefix + route
            if key not in DOCUMENTED:
                continue
            hits += 1
            if key in sources:
                errors.append(f'目录行被多个机器坐标覆盖：{key}')
            if DOCUMENTED[key][2] != op['operationId']:
                errors.append(f'机器坐标 operationId 与主分册不一致：{key}')
            sources[key] = path.name
        stats[path.name] = (group, len(operations), hits)
    return sources, stats, errors


def gate_ids() -> set[str]:
    """从代码侧登记源读取 11 组候选 ID，避免脚本内复制一份清单。"""
    text = GATES.read_text(encoding='utf-8')
    return set(re.findall(r'CandidateID = "([A-Z0-9_]+)"', text))


def p0_bg_substitution(errors: list[str]) -> list[str]:
    """核对 Worker 五项与基础档同方法、同路径、同 operationId 的替位关系。"""
    worker, base = {}, {}
    for (group, _, method, path), (_, _, name) in DOCUMENTED.items():
        if group == 'Worker 目标档':
            worker.setdefault((method, path), []).append(name)
        elif group == '基础档':
            base.setdefault((method, path), []).append(name)
    pairs = [(method, path, names[0]) for (method, path), names in worker.items() if len(names) == 1]
    for method, path, name in pairs:
        if base.get((method, path)) != [name]:
            errors.append(f'P0_BG_TARGET_V1 五项缺少同路径同 operationId 的基础档替位：{method} {path}')
    if len(pairs) != WORKER_COUNT or len(base) != BASE_COUNT:
        errors.append('P0_BG_TARGET_V1 五项被计作第二条注册或基础档注册数变化')
    return [(method.upper(), path, name) for method, path, name in sorted(pairs)]


def render(sources: dict, stats: dict, switches: set[str], checks: list[str]) -> tuple[str, list[str]]:
    """生成目录文本；同时返回可复验差错。"""
    errors = list(checks)
    if len(DOCUMENTED) != HOST_COUNT or len(sources) != HOST_COUNT:
        errors.append(f'宿主目录或机器覆盖不是 {HOST_COUNT} 项：{len(DOCUMENTED)}/{len(sources)}')
    for group, expected in (('基础档', BASE_COUNT), ('Worker 目标档', WORKER_COUNT), ('计量交接', METERING_COUNT)):
        actual = sum(key[0] == group for key in DOCUMENTED)
        if actual != expected:
            errors.append(f'{group} 目录行数不是 {expected} 项：{actual}')
    if sum(key[0] == '基础档' and key in sources for key in DOCUMENTED) != BASE_COUNT:
        errors.append('基础档机器覆盖不是 58 项')
    if len(COORDINATES) != COORDINATE_COUNT or len(stats) != COORDINATE_COUNT:
        errors.append(f'静态检查坐标不是 {COORDINATE_COUNT} 个：{len(stats)}')
    classes = {name: 0 for name in (*FOUR_CLASSES, UNFROZEN_MARK, OTHER_MARK)}
    rows, used = [], set()
    for number, (key, (_, status, name)) in enumerate(sorted(DOCUMENTED.items()), 1):
        group, host, method, path = key
        switch = candidate_for(group, name, status)
        used.add(switch)
        classes[annotation_class(status)] += 1
        if switch != NO_SWITCH and switch not in switches:
            errors.append(f'候选开关未登记在 gates.go：{switch}')
        rows.append(f'| {number} | {method.upper()} | `{path}` | `{name}` | {status} | '
                    f'`{switch}` | {group} / {host} | `{sources.get(key, "缺机器契约")}` |')
    for name in (*FOUR_CLASSES, UNFROZEN_MARK):
        if not classes[name]:
            errors.append(f'标注缺失：{name}')
    unused = switches - used - {NO_SWITCH}
    substitutions = p0_bg_substitution(errors)
    lines = [
        '# 逐操作契约目录（TKCA-01／D3）',
        '',
        f'本目录由 `scripts/build_contract_catalog.py` 从[主分册 §2／§2.1／§2.2]({DOC_LINK}) 与 '
        '7 份仓内 openapi 机器稿＋控制面交接稿共 8 个静态检查坐标生成，未改写任何正式文档或机器稿。'
        '契约状态以主分册原文为权威口径；目录登记、静态一致性、实际装配与协议冻结分层标注，互不提级。'
        '单一私有 HTTP 监听，目录行不等于路由已挂载、契约已冻结或现场验收通过。',
        '',
        f'- {HOST_COUNT} 项宿主操作：基础档 {BASE_COUNT}（机器覆盖 {BASE_COUNT}）、'
        f'Worker 目标档 {WORKER_COUNT}、计量交接 {METERING_COUNT}；不为模块配置独立地址。',
        '- 四类契约标注：' + '、'.join(f'{name} {classes[name]} 项' for name in FOUR_CLASSES)
        + f'；`{UNFROZEN_MARK}` 冻结标记 {classes[UNFROZEN_MARK]} 项，{OTHER_MARK} {classes[OTHER_MARK]} 项。',
        '- 候选开关 ID 与 `internal/task-coordinator/gates.go`／`docs/gate-pending.md` 的 11 组一致，'
        f'状态恒为 `GATE_PENDING`、默认关闭；`{NO_SWITCH}` 表示该行不单独绑定候选开关，仍受台账约束。',
        '- 台账级门禁不逐行绑定：' + '、'.join(f'`{name}`' for name in sorted(unused)) + '。',
        f'- `P0_BG_TARGET_V1` 五项与基础档有意共用方法、路径和 `operationId`，是独立评审的替位稿，'
        f'不计作第二条注册；基础档唯一注册数仍为 {BASE_COUNT}，不并挂双处理器、不按报文形状切档。',
        '- 静态差异为 0 或机器覆盖齐全只证明目录自洽，不注册候选路由、不生成生产客户端，'
        '不作责任域联签、真实联验或生产放行证据。',
        '- 复验：`python3 scripts/build_contract_catalog.py --check`。',
        '',
        '## 8 个静态检查坐标',
        '',
        '| # | 坐标 | 归属 | 操作数 | 覆盖目录行 |',
        '|---|---|---|---|---|',
    ]
    for number, (file, (group, total, hits)) in enumerate(stats.items(), 1):
        owner = '控制面交接稿（只读对齐，不部署路由）' if file == api.HANDOFF.name else '仓内机器稿'
        lines.append(f'| {number} | `{file}` | {owner} / {group} | {total} | {hits} |')
    lines += [
        '',
        '控制面交接稿为 `/api/v2` 公开投影坐标，不对应私有目录行；其 `x-target-private-operation` '
        '只作只读对齐，不新增公开方法、路径或操作标识。',
        '',
        f'## {HOST_COUNT} 项宿主操作',
        '',
        '| # | 方法 | 路径 | operationId | 契约状态 | 候选开关 | 契约档 / 接收宿主 | 机器坐标 |',
        '|---|---|---|---|---|---|---|---|',
        *rows,
        '',
        '## `P0_BG_TARGET_V1` 五项替位（不计第二条注册）',
        '',
        *[f'- `{method} {path}` · `{name}`：与基础档同方法、同路径、同 `operationId`。'
          for method, path, name in substitutions],
        '',
        '## 分层标注与门禁移交',
        '',
        '- 目录登记：本表与 `check_task_api.py` 的目录自洽结论只属最低证据等级。',
        '- 静态一致性：8 坐标字段对照，不等于装配、联签或真实联验。',
        '- 实际装配：`cmd/task-host` 单一组合根按 BFF／Worker 分面选择，候选不注册。',
        '- 协议冻结：11 组 `GATE_PENDING` 与 25 项权限动作仍待联合登记，见 `docs/gate-pending.md`。',
    ]
    return '\n'.join(lines) + '\n', errors


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check', action='store_true', help='重新解析来源并复验已生成目录')
    args = parser.parse_args()
    global DOCUMENTED
    inventory_errors = []
    DOCUMENTED = api.catalog_inventory(api.CATALOG.read_text(encoding='utf-8'), inventory_errors)
    sources, stats, coordinate_errors = machine_coordinates()
    switches = gate_ids()
    if len(switches) != api_gate_group_count():
        coordinate_errors.append('gates.go 候选 ID 组数与台账不一致')
    text, errors = render(sources, stats, switches, inventory_errors + coordinate_errors)
    if errors:
        parser.exit(1, '目录复验失败：\n' + '\n'.join(errors) + '\n')
    if args.check:
        actual = CATALOG.read_text(encoding='utf-8')
        if actual != text:
            expected_lines, actual_lines = text.splitlines(), actual.splitlines()
            diffs = [f'{i}: {a!r} != {b!r}' for i, (a, b) in enumerate(zip(expected_lines, actual_lines), 1)
                     if a != b]
            if len(expected_lines) != len(actual_lines):
                diffs.append(f'行数不同：{len(actual_lines)} != {len(expected_lines)}')
            parser.exit(1, '目录与来源不一致：\n' + '\n'.join(diffs[:20]) + '\n')
        print(f'逐操作契约目录复验通过：{HOST_COUNT} 项宿主操作、{BASE_COUNT} 项基础档机器覆盖、'
              f'{COORDINATE_COUNT} 个静态检查坐标；四类标注与 `{UNFROZEN_MARK}` 标记齐全，'
              f'{WORKER_COUNT} 项 P0_BG_TARGET_V1 不计第二条注册。')
    else:
        CATALOG.write_text(text, encoding='utf-8')
        print(f'已生成 {CATALOG.relative_to(ROOT)}：{HOST_COUNT} 行目录、{COORDINATE_COUNT} 个坐标。')


def api_gate_group_count() -> int:
    """取代码侧门禁组数常量，避免脚本再写一份数字。"""
    text = GATES.read_text(encoding='utf-8')
    match = re.search(r'const gateGroupCount = (\d+)', text)
    return int(match.group(1)) if match else -1


if __name__ == '__main__':
    main()
