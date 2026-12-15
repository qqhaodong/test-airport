#!/usr/bin/env python3
"""Native window matrix fixture: add one credential-free row for edit-modal checks."""
import importlib.util
import json
import os
import sys
from http.server import ThreadingHTTPServer
from urllib.parse import urlparse

BASE_PATH = os.path.join(os.path.dirname(os.path.abspath(__file__)), 'ui-review-engine.py')
SPEC = importlib.util.spec_from_file_location('native_window_base', BASE_PATH)
if SPEC is None or SPEC.loader is None:
    raise SystemExit('无法加载 UI 矩阵回环 fixture')
BASE = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(BASE)

EDIT_SUBSCRIPTION = {
    'id': 'keyboard-check-sub',
    'name': '键盘校验订阅',
    'kind': 'paste',
    'enabled': True,
    'nodeCount': 0,
    'createdAt': BASE.NOW,
    'updatedAt': BASE.NOW,
}


class Handler(BASE.Handler):
    def do_GET(self):  # noqa: N802 - BaseHTTPRequestHandler protocol name
        if urlparse(self.path).path == '/api/v1/subscriptions':
            return self._json({'items': [BASE.base.SUB, EDIT_SUBSCRIPTION], 'total': 2})
        return super().do_GET()


if __name__ == '__main__':
    data_dir = sys.argv[sys.argv.index('--data-dir') + 1] if '--data-dir' in sys.argv else os.environ['IPCHECK_DATA_DIR']
    os.makedirs(data_dir, exist_ok=True)
    server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    info = {'pid': os.getpid(), 'port': server.server_address[1], 'baseUrl': f'http://127.0.0.1:{server.server_address[1]}'}
    with open(os.path.join(data_dir, 'engine.json'), 'x', encoding='utf-8') as handshake:
        json.dump(info, handshake)
    server.serve_forever()
