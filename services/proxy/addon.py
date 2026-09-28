"""One immutable device/run proxy scope. Requires Python 3.12 and pinned mitmproxy.
No legacy bmitmproxy service or device-control APIs are used here.
"""
import asyncio
import base64
import hashlib
import json
import os
import time
from pathlib import Path
from urllib.parse import urlsplit, parse_qs
from mitmproxy import ctx, http

MAX_BODY = 8 * 1024 * 1024

class ScopedProxy:
    def __init__(self):
        self.config = json.loads(Path(os.environ['MTEST_PROXY_CONFIG']).read_text())
        if self.config.get('version') != 1:
            raise ValueError('Unsupported proxy configuration')
        self.scope = self.config['scope']
        if not all(isinstance(self.scope.get(k), str) and self.scope[k] for k in ('deviceId', 'runId', 'attemptId')):
            raise ValueError('Proxy scope must include device, run and attempt')
        self.rules = self.config.get('rules', [])
        if len({r['id'] for r in self.rules}) != len(self.rules):
            raise ValueError('Duplicate rule IDs')
        for r in self.rules:
            if not r.get('host') or not r.get('method') or not r.get('path', '').startswith('/'):
                raise ValueError('Mock requires explicit host, method and path')
            if r['kind'] not in ('respond', 'json.patch', 'grpc.patch'):
                raise ValueError('Unsupported mock kind')
            if r['kind'] == 'respond':
                raw = base64.b64decode(r.get('bodyBase64', ''), validate=True)
                if len(raw) > MAX_BODY or not 200 <= r.get('status', 200) <= 599:
                    raise ValueError('Invalid local response body or status')
            if r['kind'] != 'respond' and not isinstance(r.get('patches'), list):
                raise ValueError('Patch rule requires operations')
            if r['kind'] == 'grpc.patch' and not self.config.get('schemaPath'):
                raise ValueError('PB patch requires local schema')
        self.directory = Path(self.config['directory'])
        self.directory.mkdir(parents=True, exist_ok=True, mode=0o700)
        (self.directory / 'blobs').mkdir(exist_ok=True, mode=0o700)
        self.rules_hash = hashlib.sha256(json.dumps(self.rules, sort_keys=True, separators=(',', ':')).encode()).hexdigest()
        self.events = os.fdopen(os.open(self.directory / 'events.jsonl', os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), 'w')
        self.sequence = 0
        self.codec = None
        self.codec_lock = asyncio.Lock()
        self.schema_hash = None

    def emit(self, kind, **data):
        self.sequence += 1
        value = dict(version=1, sequence=self.sequence, kind=kind, at=time.time(), scope=self.scope, ruleSetHash=self.rules_hash, **data)
        try:
            self.events.write(json.dumps(value, ensure_ascii=False) + '\n')
            self.events.flush()
        except Exception:
            ctx.master.shutdown()
            raise

    def blob(self, data):
        if data is None:
            return dict(available=False, reason='streamed-or-unavailable')
        if len(data) > MAX_BODY:
            return dict(available=False, reason='body-limit', bytes=len(data))
        digest = hashlib.sha256(data).hexdigest()
        target = self.directory / 'blobs' / digest
        try:
            with os.fdopen(os.open(target, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), 'wb') as f:
                f.write(data)
        except FileExistsError:
            pass
        return dict(available=True, sha256=digest, bytes=len(data))

    async def codec_call(self, operation, **params):
        async with self.codec_lock:
            if self.codec is None or self.codec.returncode is not None:
                raise RuntimeError('Codec unavailable')
            request_id = str(time.monotonic_ns())
            message = dict(version=1, id=request_id, operation=operation, **params)
            self.codec.stdin.write(json.dumps(message).encode()+b'\n')
            await self.codec.stdin.drain()
            try:
                line = await asyncio.wait_for(self.codec.stdout.readline(), timeout=5)
            except Exception:
                self.codec.kill()
                raise
            result = json.loads(line)
            if result.get('id') != request_id or not result.get('ok'):
                raise RuntimeError(result.get('error', 'Codec response mismatch'))
            return result

    async def running(self):
        args = [self.config['codecPath']]
        if self.config.get('schemaPath'):
            args += ['--schema', self.config['schemaPath']]
        self.codec = await asyncio.create_subprocess_exec(*args, stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.DEVNULL, limit=24*1024*1024)
        result = await self.codec_call('health')
        self.schema_hash = result.get('schemaHash')
        self.emit('ready', schemaHash=self.schema_hash, capabilities={'http': True, 'grpcUnaryPatch': bool(self.schema_hash), 'grpcStreamingPatch': False, 'http3': False})
        ready = self.directory / 'ready.json'
        with os.fdopen(os.open(ready, os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600), 'w') as f:
            json.dump(dict(scope=self.scope, ruleSetHash=self.rules_hash, schemaHash=self.schema_hash, pid=os.getpid()), f)

    def matching(self, flow):
        parsed = urlsplit(flow.request.pretty_url)
        query = parse_qs(parsed.query, keep_blank_values=True)
        return [r for r in self.rules if r['host'] == flow.request.host and r['method'] == flow.request.method and r['path'] == parsed.path and all(query.get(k) == v for k, v in r.get('query', {}).items())]

    def request(self, flow: http.HTTPFlow):
        self.emit('request', flowId=flow.id, method=flow.request.method, url=flow.request.pretty_url,
                  headers=list(flow.request.headers.items(multi=True)), body=self.blob(flow.request.raw_content))
        rules = self.matching(flow)
        if len(rules) > 1:
            flow.response = http.Response.make(502, b'MTest: ambiguous mock rules')
            self.emit('mock_error', flowId=flow.id, error='ambiguous rules')
            return
        if not rules:
            return
        rule = rules[0]
        flow.metadata['mtest_rule'] = rule['id']
        if rule['kind'] == 'respond':
            body = base64.b64decode(rule.get('bodyBase64', ''), validate=True)
            if len(body) > MAX_BODY:
                raise ValueError('Mock response exceeds body limit')
            flow.response = http.Response.make(rule.get('status', 200), body, rule.get('headers', {'content-type': 'application/json'}))
            self.emit('mock_hit', flowId=flow.id, ruleId=rule['id'], local=True, body=self.blob(body))

    def responseheaders(self, flow: http.HTTPFlow):
        self.emit('response_headers', flowId=flow.id, status=flow.response.status_code, headers=list(flow.response.headers.items(multi=True)))

    async def response(self, flow: http.HTTPFlow):
        original = self.blob(flow.response.raw_content)
        rule_id = flow.metadata.get('mtest_rule')
        rule = next((r for r in self.rules if r['id'] == rule_id), None)
        if rule and rule['kind'] != 'respond':
            try:
                body = flow.response.content
                if body is None or len(body) > MAX_BODY:
                    raise ValueError('Cannot patch streamed or oversized response')
                params = dict(body=base64.b64encode(body).decode(), patches=rule['patches'])
                if rule['kind'] == 'grpc.patch':
                    if rule.get('schemaHash') != self.schema_hash:
                        raise ValueError('Mock schema hash mismatch')
                    params.update(schemaHash=self.schema_hash, method=rule['path'], encoding=flow.response.headers.get('grpc-encoding', ''))
                result = await self.codec_call('patch.unary' if rule['kind'] == 'grpc.patch' else 'json.patch', **params)
                flow.response.content = base64.b64decode(result.get('body', ''), validate=True)
                self.emit('mock_hit', flowId=flow.id, ruleId=rule['id'], local=False, original=original, body=self.blob(flow.response.raw_content))
            except Exception as error:
                self.emit('mock_error', flowId=flow.id, ruleId=rule['id'], original=original, error=str(error))
                flow.response = http.Response.make(502, b'MTest mock failed; inspect evidence')
        self.emit('response', flowId=flow.id, status=flow.response.status_code, headers=list(flow.response.headers.items(multi=True)),
                  trailers=list(flow.response.trailers.items(multi=True)) if flow.response.trailers else [], body=self.blob(flow.response.raw_content),
                  captureComplete=flow.response.raw_content is not None and len(flow.response.raw_content) <= MAX_BODY)

    def error(self, flow):
        self.emit('flow_error', flowId=flow.id, error=str(flow.error))

    def websocket_message(self, flow):
        message = flow.websocket.messages[-1]
        self.emit('websocket', flowId=flow.id, fromClient=message.from_client, body=self.blob(message.content))

    def done(self):
        if self.codec and self.codec.returncode is None:
            self.codec.terminate()
        self.emit('stopped')
        self.events.close()

addons = [ScopedProxy()]
