#!/usr/bin/env python3
"""隔离假引擎（Qoder v4 P1）：握手+核心 API，全部数据本地内存，零真实外网。"""
import json, os, sys, time, threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

DATA_DIR = sys.argv[sys.argv.index('--data-dir') + 1] if '--data-dir' in sys.argv else os.environ.get('IPCHECK_DATA_DIR', '/tmp')
PORT = int(os.environ.get('IPCHECK_FAKE_PORT', '8888'))

# A10 修改：跟踪本次运行期间新创建的任务数量（不受预置历史影响）
NEW_RUNS_COUNT = 0

NOW = '2026-11-08T01:00:00+08:00'
NODES = [
    {'id': 'node-hk', 'subscriptionId': 'sub-1', 'name': '香港-01', 'protocol': 'ss', 'host': 'hk.example.com', 'port': 8388, 'transport': '', 'tls': True, 'hasCredential': True, 'region': 'HK', 'createdAt': NOW, 'updatedAt': NOW},
    {'id': 'node-jp', 'subscriptionId': 'sub-1', 'name': '日本-02', 'protocol': 'vmess', 'host': 'jp.example.com', 'port': 443, 'transport': 'ws', 'tls': True, 'hasCredential': True, 'region': 'JP', 'createdAt': NOW, 'updatedAt': NOW},
    {'id': 'node-us', 'subscriptionId': 'sub-1', 'name': '美国-03', 'protocol': 'trojan', 'host': 'us.example.com', 'port': 8443, 'transport': '', 'tls': True, 'hasCredential': True, 'region': 'US', 'createdAt': NOW, 'updatedAt': NOW},
]
SUB = {'id': 'sub-1', 'name': '冒烟订阅', 'kind': 'paste', 'enabled': True, 'nodeCount': 3, 'createdAt': NOW, 'updatedAt': NOW}
EVIDENCE = lambda ms, ip: {'status': 'ok', 'latencyMs': ms, 'ip': ip, 'httpStatus': 200}

def node_result(n, ms):
    return {'nodeId': n['id'], 'nodeName': n['name'], 'protocol': n['protocol'], 'status': 'ok',
            'exitIp': EVIDENCE(ms, '203.0.113.7'), 'google': EVIDENCE(ms, '203.0.113.7'),
            'ai': {'chatgpt': EVIDENCE(300, ''), 'claude': EVIDENCE(280, ''), 'gemini': EVIDENCE(260, '')},
            'streaming': {'netflix': EVIDENCE(400, ''), 'youtube': {'status': 'restricted', 'latencyMs': 350}},
            'purity': EVIDENCE(300, ''),
            'purityFacts': {'datacenterAsn': {'status': 'miss'}, 'dnsbl': {'status': 'miss'}, 'abuse': {'status': 'miss'}, 'regCountry': {'status': 'miss'}},
            'torExit': {'status': 'miss'},
            'speed': {'status': 'ok', 'latencyMs': 900, 'mbps': 42.5},
            'drift': {'previousExitIp': '203.0.113.6', 'changed': False, 'message': '与上次检查一致'},
            'durationMs': 900}

RESULTS = [node_result(n, 120 + i * 30) for i, n in enumerate(NODES)]

def write_export(content):
    """把导出正文真的落到隔离数据目录（0600），让窗口链能核对文件而不只是看提示。"""
    directory = os.path.join(DATA_DIR, 'exports')
    os.makedirs(directory, mode=0o700, exist_ok=True)
    path = os.path.join(directory, EXPORT_RECORD['fileName'])
    with open(path, 'w', encoding='utf-8') as handle:
        handle.write(content)
    os.chmod(path, 0o600)
    return path
def make_run(run_id, days_ago, completed=3):
    """生成指定日期的历史运行（用于 7 天趋势聚合）"""
    base = time.time()
    run_time = base - (days_ago * 86400)
    run_dt = time.strftime('%Y-%m-%dT%H:%M:%S+08:00', time.localtime(run_time))
    # 按天数变化延迟，模拟真实趋势
    results = [
        {**node_result(n, 120 + days_ago * 5 + i * 30), 'google': {**EVIDENCE(120 + days_ago * 5 + i * 30, '203.0.113.7')}}
        for i, n in enumerate(NODES)
    ]
    return {
        'id': run_id,
        'status': 'done' if completed == 3 else 'running',
        'createdAt': run_dt,
        'startedAt': run_dt,
        'finishedAt': run_dt if completed == 3 else None,
        'total': 3,
        'completed': completed,
        'results': results[:completed] if completed < 3 else results,
        'speedTest': True,
        'runMode': 'incremental',
        'scope': {'kind': 'all'},
        'checkItems': ['ai', 'streaming', 'purity', 'speed'],
        'trigger': 'manual'
    }

# 初始化 7 天历史 + 当前正在运行
HISTORY_RUNS = [make_run(f'fake-run-{6-i}', i, 3) for i in range(7)]  # 6-0 天前各一条已完成
JOB2_RUNNING = make_run('fake-run-current', 0, 0)  # 当前正在运行
JOB2_RUNNING['queuePosition'] = 0
JOB2_DONE = {**JOB2_RUNNING, 'status': 'done', 'finishedAt': NOW, 'completed': 3, 'results': RESULTS}
JOB2_CREATED = False
RUN = HISTORY_RUNS[0]  # 最早的历史运行

# JOBS 初始化为 7 天历史运行
JOBS = {run['id']: run for run in HISTORY_RUNS}

DEFAULT_SETTINGS = {
    'run': {'mihomoPath': '/usr/local/bin/mihomo', 'testPort': 7891, 'listenPortStart': 7900, 'nodeConcurrency': 4, 'connectTimeout': 10000, 'requestTimeout': 30000},
    'endpoints': {'google': 'https://www.google.com/generate_204', 'chatgpt': 'https://api.openai.com', 'claude': 'https://api.anthropic.com', 'gemini': 'https://generativelanguage.googleapis.com', 'speedTest': 'https://speedtest.example.com'},
    'scoring': {'aiMax': 40, 'latencyMax': 25, 'purityMax': 25, 'speedMax': 10},
    'data': {'ipCacheDays': 30, 'torListHours': 24},
    'security': {'lanAccess': False}
}
CURRENT_SETTINGS = {**DEFAULT_SETTINGS}

def make_settings_response():
    """按 SettingsResponse 契约返回完整结构"""
    return {
        'settings': CURRENT_SETTINGS,
        'defaults': DEFAULT_SETTINGS,
        'updatedAt': NOW,
        'pendingRestart': [],
        'recordedOnly': [],
        'scheduler': {
            'total': 0,
            'enabled': 0,
            'queued': 0,
            'running': False,
            'timezone': 'Asia/Shanghai',
            'misfireGraceSeconds': 60,
            'subscriptionTotal': 0,
            'subscriptionEnabled': 0
        },
        'security': {
            'listenAddr': '127.0.0.1',
            'tokenMasked': 'fake****token',
            'lanAccessApplied': False,
            'lanAccessSaved': False,
            'distributionRunning': False,
            'tokenNote': 'Demo token'
        },
        'stats': {
            'nodes': 3,
            'subscriptions': 1,
            'runs': len(JOBS),
            'schedules': 0,
            'dbBytes': 1024,
            'ipProfiles': 0
        }
    }

META = {'version': '0.1.0-fake', 'apiVersion': 'v1', 'platform': 'darwin', 'arch': 'arm64', 'goVersion': 'go1.26.2',
        'dev': False, 'startedAt': NOW, 'uptimeMs': 5000, 'state': 'ready',
        'capabilities': {'subscriptions': True, 'checks': True, 'trends': True, 'recommendations': True,
                          'exports': True, 'scheduler': False, 'distribution': False},
        'counts': {'subscriptions': 1, 'nodes': 3, 'runs': 0},
        'thresholds': {'aiMinAvailable': 2, 'aiTotal': 3, 'maxLatencyMs': 300, 'minPurity': 70, 'minSpeedMbps': 2},
        'runtime': {'dataDir': DATA_DIR, 'maxNodeConcurrency': 4}}

EXPORT_PREVIEW = 'proxies:\n  - name: "香港-01"\n    type: ss\n    server: hk.example.com\n    port: 8388\n    password: "<YOUR_PASSWORD>"\nmixed-port: 7890\n'
DRAFT = {'template': 'minimal', 'placeholder': True, 'nodeIds': ['node-hk'], 'mixedPort': 7890, 'sortByScore': True}
EXPORT_RECORD = {'id': 'fake-exp-1', 'createdAt': NOW, 'template': 'minimal', 'nodeCount': 1,
                 'credentialMode': 'placeholder', 'fileName': 'ipcheck-20261108-0100.yaml',
                 'validatedAt': NOW, 'nodeIds': ['node-hk'], 'mixedPort': 7890, 'sortByScore': True,
                 'nodes': ['node-hk']}
EXIT_HISTORY = {'nodeId': 'node-hk', 'current': {'nodeId': 'node-hk', 'runId': 'fake-run-1', 'exitIp': '203.0.113.7', 'checkedAt': NOW},
                'previous': None, 'changed': False, 'message': '', 'items': []}

class Handler(BaseHTTPRequestHandler):
    def _cors(self):
        self.send_header('Access-Control-Allow-Origin', '*')
        self.send_header('Access-Control-Allow-Methods', 'GET, POST, PUT, PATCH, DELETE, OPTIONS')
        self.send_header('Access-Control-Allow-Headers', 'Authorization, Content-Type')
    def _json(self, payload, status=200):
        body = json.dumps(payload).encode()
        self.send_response(status)
        self.send_header('Content-Type', 'application/json')
        self._cors()
        self.send_header('Content-Length', str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def do_OPTIONS(self):
        self.send_response(204)
        self._cors()
        self.send_header('Content-Length', '0')
        self.end_headers()
    def log_message(self, *a):
        pass
    def do_GET(self):
        p = urlparse(self.path).path
        if p == '/healthz':
            return self._json({'ok': True})
        if p == '/api/v1/meta':
            meta = {**META, 'counts': {**META['counts'], 'runs': len(JOBS)}}
            return self._json(meta)
        if p == '/api/v1/subscriptions':
            return self._json({'items': [SUB], 'total': 1})
        if p == '/api/v1/nodes':
            return self._json({'items': NODES, 'total': 3, 'matched': 3})
        if p.startswith('/api/v1/nodes/') and p.endswith('/exit-history'):
            return self._json(EXIT_HISTORY)
        if p.startswith('/api/v1/nodes/'):
            node = next((n for n in NODES if n['id'] == p.rsplit('/', 1)[-1]), None)
            return self._json(node) if node else self._json({'error': {'code': 'NOT_FOUND'}}, 404)
        if p == '/api/v1/runs':
            jobs = [JOBS[k] for k in sorted(JOBS)]
            return self._json({'items': jobs, 'total': len(jobs)})
        if p.startswith('/api/v1/runs/') and p.endswith('/events'):
            rid = p.split('/')[4]
            base_job = JOBS.get(rid)
            self.send_response(200)
            self.send_header('Content-Type', 'text/event-stream')
            self.send_header('Cache-Control', 'no-cache, no-transform')
            self.send_header('Connection', 'keep-alive')
            self._cors()
            self.end_headers()
            # A10 修改：支持可控暂停在 running 状态
            pause_at_running = os.environ.get('IPCHECK_FAKE_PAUSE_RUNNING') == 'true'
            # 使用 NEW_RUNS_COUNT 判断：第一个新建任务（首检引导）不暂停，第二个及以后的任务暂停
            should_pause_this_run = pause_at_running and NEW_RUNS_COUNT >= 2
            for i, n in enumerate(NODES):
                job = {**base_job, 'status': 'running', 'completed': i, 'results': RESULTS[:i]}
                self.wfile.write(f'id: {i+1}\nevent: progress\ndata: {json.dumps({"id": i+1, "type": "progress", "job": job})}\n\n'.encode())
                self.wfile.flush()
                time.sleep(0.3)
                # A10: 在第二个及以后新建任务的第一个节点完成后暂停60秒
                if should_pause_this_run and i == 0:
                    time.sleep(60)
            done_job = {**base_job, 'status': 'done', 'finishedAt': NOW, 'completed': len(NODES), 'results': RESULTS}
            JOBS[rid] = done_job
            self.wfile.write(f'id: 99\nevent: finished\ndata: {json.dumps({"id": 99, "type": "finished", "job": done_job})}\n\n'.encode())
            self.wfile.flush()
            return
        if p.startswith('/api/v1/runs/'):
            rid = p.rsplit('/', 1)[-1]
            return self._json(JOBS.get(rid) or {'error': {'code': 'NOT_FOUND'}}, 200 if rid in JOBS else 404)
        if p == '/api/v1/runs/events-probe':
            return self._json({})
        if p == '/api/v1/recommendations':
            if not JOBS:
                return self._json({'hasRun': False, 'report': {'generatedAt': NOW, 'thresholds': META['thresholds'], 'evaluated': 0, 'eligible': 0, 'candidates': [], 'nonCandidates': [], 'explain': []}})
            latest = JOBS[max(JOBS)]
            return self._json({'hasRun': True, 'runId': latest['id'], 'report': {
                'generatedAt': NOW, 'runId': latest['id'], 'thresholds': META['thresholds'],
                'evaluated': 3, 'eligible': 3, 'candidates': [
                    {'nodeId': n['id'], 'nodeName': n['name'], 'protocol': n['protocol'],
                     'exitIp': '203.0.113.7', 'rank': i + 1, 'total': 90 - i,
                     'ai': {'label': 'AI', 'score': 40, 'max': 40, 'measured': True, 'detail': 'AI 全通 3/3'},
                     'latency': {'label': '延迟', 'score': 25, 'max': 25, 'measured': True, 'detail': ''},
                     'purityDimension': {'label': '纯净', 'score': 25, 'max': 25, 'measured': True, 'detail': ''},
                     'speed': {'label': '速度', 'score': 10, 'max': 10, 'measured': True, 'detail': ''},
                     'purity': {'score': 90 - i, 'finalScore': 90 - i, 'measured': True, 'available': True, 'limited': False,
                                'rating': '干净', 'ratingKey': 'clean', 'ipType': 'residential', 'ipTypeLabel': '住宅 IP',
                                'basis': [], 'deductions': [], 'unmeasured': [], 'breakdown': []},
                     'latencyMs': 120 + i * 30, 'mbps': 42.5, 'eligible': True, 'reasons': []}
                    for i, n in enumerate(NODES)], 'nonCandidates': [], 'explain': []}})
        if p == '/api/v1/exports/draft':
            return self._json(DRAFT)
        if p == '/api/v1/exports':
            return self._json({'items': [EXPORT_RECORD], 'total': 1})
        if p == '/api/v1/settings':
            return self._json(make_settings_response())
        if p == '/api/v1/trends':
            # 返回 7 天 × 3 节点 = 21 条趋势记录（demo 数据）
            base_date = 20261102  # 2026-11-02
            trends = []
            for day_offset in range(7):
                for idx, node in enumerate(NODES):
                    date = base_date + day_offset
                    trends.append({
                        'date': str(date),
                        'nodeId': node['id'],
                        'nodeName': node['name'],
                        'purity': 90 - day_offset * 2 + idx * 0.5,
                        'latencyMs': 120 + day_offset * 10 + idx * 30,
                        'mbps': 40.0 + day_offset * 1.2 - idx * 0.3,
                        'aiScore': 85 + day_offset * 1 - idx * 2,
                        'streamingScore': 80 + day_offset * 0.5 + idx * 1,
                        'checkedAt': f'2026-11-{str(day_offset + 2).zfill(2)}T12:00:00+08:00'
                    })
            return self._json({'items': trends, 'total': len(trends)})
        if p == '/api/v1/distribution':
            return self._json({'running': False, 'token': 'fake-token', 'portShifted': False, 'authorization': {'authorized': False, 'placeholder': True, 'expiresAt': NOW, 'revoked': False}})
        if p == '/api/v1/pulls' or p == '/api/v1/distribution/pulls':
            return self._json({'items': [], 'total': 0, 'retentionDays': 30})
        return self._json({'error': {'code': 'NOT_FOUND', 'message': p}}, 404)
    def do_POST(self):
        p = urlparse(self.path).path
        length = int(self.headers.get('Content-Length') or 0)
        body = self.rfile.read(length) if length else b'{}'
        if p == '/api/v1/subscriptions':
            # 修正账目语义：sourceCount = imported + duplicated + skipped
            # 场景：3 条样本来源，全部成功导入，0 重复，0 跳过
            return self._json({'subscription': {**SUB, 'id': 'sub-1'}, 'sourceCount': 3, 'imported': 3, 'duplicated': 0,
                               'parsedDuplicates': 0, 'storedDuplicates': 0, 'skipped': 0, 'accountingDegraded': False,
                               'sourceKinds': {'ss': 1, 'vmess': 1, 'trojan': 1},
                               'issues': [], 'nodes': NODES, 'parsedKinds': {'ss': 1, 'vmess': 1, 'trojan': 1}, 'source': {'kind': 'paste'}}, 201)
        if p == '/api/v1/exports/preview':
            return self._json({'content': EXPORT_PREVIEW, 'valid': True, 'validationError': None,
                               'warnings': [], 'nodes': 1, 'mixedPort': 7890})
        if p == '/api/v1/exports':
            path = write_export(EXPORT_PREVIEW)
            return self._json({'record': EXPORT_RECORD, 'content': EXPORT_PREVIEW, 'fileName': EXPORT_RECORD['fileName'],
                               'path': path, 'fileMode': '0600', 'dirMode': '0700'}, 201)
        if p == '/api/v1/exports/save':
            path = write_export(EXPORT_PREVIEW)
            return self._json({'fileName': EXPORT_RECORD['fileName'], 'path': path,
                               'fileMode': '0600', 'dirMode': '0700'}, 201)
        if p == '/api/v1/exports/draft':
            return self._json(DRAFT)
        if p == '/api/v1/runs':
            try:
                spec = json.loads(body or b'{}')
            except Exception:
                spec = {}
            # A10 修改：增加新建任务计数
            global NEW_RUNS_COUNT
            NEW_RUNS_COUNT += 1
            job_id = f'fake-run-{len(JOBS) + 1}'
            running = {**JOB2_RUNNING, 'id': job_id,
                       'scope': spec.get('scope') or {'kind': 'manual'},
                       'checkItems': spec.get('checkItems') or ['ai', 'streaming', 'purity'],
                       'speedTest': bool(spec.get('speedTest')),
                       'runMode': spec.get('runMode') or 'incremental',
                       'trigger': 'manual'}
            JOBS[job_id] = running
            return self._json(running, 202)
        return self._json({'error': {'code': 'NOT_FOUND', 'message': p}}, 404)
    def do_PATCH(self):
        length = int(self.headers.get('Content-Length') or 0)
        self.rfile.read(length)
        return self._json({'ok': True})
    def do_PUT(self):
        p = urlparse(self.path).path
        length = int(self.headers.get('Content-Length') or 0)
        body = self.rfile.read(length) if length else b'{}'
        if p == '/api/v1/settings':
            try:
                # 全量覆盖（不是深度合并）
                new_settings = json.loads(body)
                global CURRENT_SETTINGS
                CURRENT_SETTINGS = new_settings
                return self._json(make_settings_response())
            except Exception as e:
                return self._json({'error': {'code': 'BAD_REQUEST', 'message': str(e)}}, 400)
        if p == '/api/v1/exports/draft':
            return self._json(DRAFT)
        return self._json({'error': {'code': 'NOT_FOUND'}}, 404)

if __name__ == '__main__':
    os.makedirs(DATA_DIR, exist_ok=True)
    server = ThreadingHTTPServer(('127.0.0.1', PORT), Handler)
    info = {'pid': os.getpid(), 'port': server.server_address[1], 'startedAt': NOW, 'version': '0.1.0-fake', 'baseUrl': f'http://127.0.0.1:{server.server_address[1]}'}
    with open(os.path.join(DATA_DIR, 'engine.json'), 'w') as f:
        json.dump(info, f)
    print(f'fake engine on {info["port"]}', flush=True)
    server.serve_forever()
