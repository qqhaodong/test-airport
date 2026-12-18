#!/usr/bin/env python3
"""增强假引擎：支持趋势数据和推荐明细。基于 a7-fake-engine.py，新增 /api/v1/trends 端点。"""
import json, os, sys, time, threading, datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse, parse_qs

DATA_DIR = sys.argv[sys.argv.index('--data-dir') + 1] if '--data-dir' in sys.argv else os.environ.get('IPCHECK_DATA_DIR', '/tmp')
PORT = int(os.environ.get('IPCHECK_FAKE_PORT', '0'))

NOW = '2026-11-08T01:00:00+08:00'
JOBS = {}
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
    directory = os.path.join(DATA_DIR, 'exports')
    os.makedirs(directory, mode=0o700, exist_ok=True)
    path = os.path.join(directory, EXPORT_RECORD['fileName'])
    with open(path, 'w', encoding='utf-8') as handle:
        handle.write(content)
    os.chmod(path, 0o600)
    return path

JOB2_RUNNING = {'id': 'fake-run-2', 'status': 'running', 'createdAt': NOW, 'startedAt': NOW,
                'total': 3, 'completed': 0, 'results': [], 'speedTest': True, 'runMode': 'incremental',
                'scope': {'kind': 'all'}, 'checkItems': ['ai', 'streaming', 'purity', 'speed'], 'trigger': 'manual', 'queuePosition': 0}
JOB2_DONE = {**JOB2_RUNNING, 'status': 'done', 'finishedAt': NOW, 'completed': 3, 'results': RESULTS}
JOB2_CREATED = False
RUN = {'id': 'fake-run-1', 'status': 'done', 'createdAt': NOW, 'startedAt': NOW, 'finishedAt': NOW,
       'total': 3, 'completed': 3, 'results': RESULTS, 'speedTest': True, 'runMode': 'incremental',
       'scope': {'kind': 'all'}, 'checkItems': ['ai', 'streaming', 'purity', 'speed'], 'trigger': 'manual'}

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

# 趋势数据：近 7 天延迟序列
def gen_trends():
    """生成 7 天延迟数据：每天3个节点，逐日升高 10ms（模拟变化）"""
    base_date = datetime.datetime.fromisoformat('2026-11-02T00:00:00+08:00')
    series = []
    for day_offset in range(7):
        day = base_date + datetime.timedelta(days=day_offset)
        iso_date = day.isoformat()
        for node_idx, node in enumerate(NODES):
            # 基础延迟 + 节点偏差 + 日期趋势（逐日增加 10ms）
            base_latency = 120 + node_idx * 30
            latency = base_latency + day_offset * 10
            series.append({
                'nodeId': node['id'],
                'nodeName': node['name'],
                'date': iso_date,
                'latencyMs': latency,
                'samples': 3,
            })
    return series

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
            for i, n in enumerate(NODES):
                job = {**base_job, 'status': 'running', 'completed': i, 'results': RESULTS[:i]}
                self.wfile.write(f'id: {i+1}\nevent: progress\ndata: {json.dumps({"id": i+1, "type": "progress", "job": job})}\n\n'.encode())
                self.wfile.flush()
                time.sleep(0.3)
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
        if p == '/api/v1/trends':
            # 新增：趋势数据端点
            query = parse_qs(urlparse(self.path).query)
            days = int(query.get('days', ['7'])[0])
            return self._json({'items': gen_trends()[-days*3:]})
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
                                'basis': [
                                    {'rule': 'datacenterAsn', 'type': 'pass', 'label': '数据中心 ASN', 'value': '无异常'},
                                    {'rule': 'dnsbl', 'type': 'pass', 'label': 'DNSBL', 'value': '未列名'},
                                    {'rule': 'abuse', 'type': 'pass', 'label': '滥用记录', 'value': '无'},
                                    {'rule': 'regCountry', 'type': 'pass', 'label': '注册国', 'value': '符合预期'},
                                    {'rule': 'portOpen', 'type': 'info', 'label': '开放端口', 'value': f'{22+i}'},
                                    {'rule': 'tor', 'type': 'pass', 'label': 'Tor 出口', 'value': '不是'},
                                ],
                                'deductions': [], 'unmeasured': [], 'breakdown': []},
                     'latencyMs': 120 + i * 30, 'mbps': 42.5, 'eligible': True, 'reasons': []}
                    for i, n in enumerate(NODES)], 'nonCandidates': [], 'explain': []}})
        if p == '/api/v1/exports/draft':
            return self._json(DRAFT)
        if p == '/api/v1/exports':
            return self._json({'items': [EXPORT_RECORD], 'total': 1})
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
            return self._json({'subscription': {**SUB, 'id': 'sub-1'}, 'imported': 3, 'duplicated': 0,
                               'issues': [], 'nodes': NODES, 'parsedKinds': {'ss': 1}, 'source': {'kind': 'paste'}}, 201)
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
        self.rfile.read(length)
        if p == '/api/v1/exports/draft':
            return self._json(DRAFT)
        return self._json({'error': {'code': 'NOT_FOUND'}}, 404)

if __name__ == '__main__':
    os.makedirs(DATA_DIR, exist_ok=True)
    server = ThreadingHTTPServer(('127.0.0.1', PORT), Handler)
    info = {'pid': os.getpid(), 'port': server.server_address[1], 'startedAt': NOW, 'version': '0.1.0-fake-enhanced', 'baseUrl': f'http://127.0.0.1:{server.server_address[1]}'}
    with open(os.path.join(DATA_DIR, 'engine.json'), 'w') as f:
        json.dump(info, f)
    print(f'fake engine on {info["port"]}', flush=True)
    server.serve_forever()
