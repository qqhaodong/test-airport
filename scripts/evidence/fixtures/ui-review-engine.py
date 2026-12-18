#!/usr/bin/env python3
"""UI 审查用隔离假引擎：在 a7 窗口链夹具之上补「设置 / 定时任务」只读数据。

为什么复用 a7 夹具而不是复制：a7 已经提供了节点、运行、推荐、导出、分发的
完整只读数据面，界面审查只需要再补设置页需要的那几个 GET。继承后行为与
`a7-fake-engine.py` 完全一致，避免两份夹具各说各话。

仍然只监听回环、零真实外网、零系统代理变更；数据全部在内存里。
用法：python3 ui-review-engine.py --data-dir <dir>
"""
import importlib.util
import json
import os
import sys
from urllib.parse import urlparse

BASE = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'a7-fake-engine.py')
_spec = importlib.util.spec_from_file_location('ui_review_fake_base', BASE)
if _spec is None or _spec.loader is None:
    raise SystemExit(f'无法加载基础夹具：{BASE}')
base = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(base)

NOW = base.NOW

APP_SETTINGS = {
    'run': {
        'mihomoPath': '/opt/mihomo/mihomo',
        'testPort': 17890,
        'listenPortStart': 17891,
        'nodeConcurrency': 4,
        'connectTimeout': 8000,
        'requestTimeout': 12000,
    },
    'endpoints': {
        'google': 'https://www.google.com/generate_204',
        'chatgpt': 'https://chat.openai.com/cdn-cgi/trace',
        'claude': 'https://claude.ai/cdn-cgi/trace',
        'gemini': 'https://gemini.google.com/generate_204',
        'speedTest': 'https://speed.cloudflare.com/__down?bytes=10000000',
    },
    'scoring': {'aiMax': 40, 'latencyMax': 25, 'purityMax': 25, 'speedMax': 10},
    'data': {'ipCacheDays': 7, 'torListHours': 12},
    'security': {'lanAccess': False},
}

SCHEDULER_STATE = {
    'total': 2,
    'enabled': 1,
    'queued': 0,
    'running': False,
    'nextRunAt': '2026-11-09T08:00:00+08:00',
    'timezone': 'Asia/Shanghai',
    'misfireGraceSeconds': 120,
    'lastResult': 'ok',
    'subscriptionTotal': 1,
    'subscriptionEnabled': 1,
    'subscriptionNextRunAt': '2026-11-08T09:00:00+08:00',
}

SCHEDULES = [
    {
        'id': 'sched-1',
        'name': '每日早间体检',
        'enabled': True,
        'cron': '0 8 * * *',
        'checkItems': ['ai', 'streaming', 'purity', 'speed'],
        'scope': 'all',
        'nextRunAt': '2026-11-09T08:00:00+08:00',
        'lastRunAt': '2026-11-08T08:00:00+08:00',
        'lastRunId': 'fake-run-1',
        'lastStatus': 'done',
        'misfireMerged': 0,
        'coverage': 3,
        'createdAt': NOW,
        'updatedAt': NOW,
    },
    {
        'id': 'sched-2',
        'name': '每周订阅刷新',
        'enabled': False,
        'cron': '30 6 * * 1',
        'checkItems': ['ai'],
        'scope': 'ai-available',
        'nextRunAt': '2026-11-09T06:30:00+08:00',
        'misfireMerged': 1,
        'coverage': 3,
        'createdAt': NOW,
        'updatedAt': NOW,
    },
]

SETTINGS_RESPONSE = {
    'settings': APP_SETTINGS,
    'defaults': APP_SETTINGS,
    'updatedAt': NOW,
    'pendingRestart': [],
    'recordedOnly': [],
    'scheduler': SCHEDULER_STATE,
    'security': {
        'listenAddr': '127.0.0.1:17800',
        'tokenMasked': '••••••••3f7a',
        'lanAccessApplied': False,
        'tokenNote': '令牌只在本机回环使用，不写入日志与导出文件。',
    },
    'stats': {
        'nodes': 3,
        'subscriptions': 1,
        'runs': 1,
        'schedules': 2,
        'dbBytes': 1_486_848,
        'ipProfiles': 3,
    },
}

SCHEDULES_RESPONSE = {'items': SCHEDULES, 'total': len(SCHEDULES), 'scheduler': SCHEDULER_STATE}


class Handler(base.Handler):
    def do_GET(self):  # noqa: N802 - BaseHTTPRequestHandler 约定
        path = urlparse(self.path).path
        if path == '/api/v1/settings':
            return self._json(SETTINGS_RESPONSE)
        if path == '/api/v1/settings/thresholds':
            return self._json(base.META['thresholds'])
        if path == '/api/v1/schedules':
            return self._json(SCHEDULES_RESPONSE)
        return super().do_GET()

    def do_PUT(self):  # noqa: N802
        path = urlparse(self.path).path
        length = int(self.headers.get('Content-Length') or 0)
        if length:
            self.rfile.read(length)
        if path == '/api/v1/settings':
            return self._json(SETTINGS_RESPONSE)
        if path == '/api/v1/settings/thresholds':
            return self._json(base.META['thresholds'])
        return super().do_PUT()


if __name__ == '__main__':
    data_dir = sys.argv[sys.argv.index('--data-dir') + 1] if '--data-dir' in sys.argv else os.environ.get(
        'IPCHECK_DATA_DIR', '/tmp'
    )
    port = int(os.environ.get('IPCHECK_FAKE_PORT', '0'))
    os.makedirs(data_dir, exist_ok=True)
    server = base.ThreadingHTTPServer(('127.0.0.1', port), Handler)
    info = {
        'pid': os.getpid(),
        'port': server.server_address[1],
        'startedAt': NOW,
        'version': '0.1.0-ui-review',
        'baseUrl': f'http://127.0.0.1:{server.server_address[1]}',
    }
    with open(os.path.join(data_dir, 'engine.json'), 'w', encoding='utf-8') as handle:
        json.dump(info, handle)
    print(f'ui-review fake engine on {info["port"]}', flush=True)
    server.serve_forever()
