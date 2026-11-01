#!/usr/bin/env python3
"""Production v2 HTTP + session tests over real local TCP; no XCTest/device I/O."""
from pathlib import Path
import json
import queue
import shutil
import socket
import struct
import subprocess
import tempfile
import threading
import time
import uuid

HERE = Path(__file__).resolve().parent
IOS = HERE.parent
ROOT = IOS.parent.parent
WAIT = 15  # Harness deadlock guard, never a production read/action timeout.


class Server:
    def __init__(self, binary):
        self.process = subprocess.Popen([str(binary), '0', str(ROOT / 'contracts/generated/native-schema.json')],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, bufsize=1)
        self.events = queue.Queue()
        self.pending = []
        self.command_id = 0
        self.sequence = 0
        self.diagnostics = []
        threading.Thread(target=self.read_output, daemon=True).start()
        threading.Thread(target=self.read_diagnostics, daemon=True).start()
        self.port = self.wait('ready')['port']
        self.session_id = self.call('hello', {'deviceId': 'device'})['session']['sessionId']

    def read_output(self):
        for line in self.process.stdout:
            self.events.put(json.loads(line))
        self.events.put({'event': 'process-ended', 'code': self.process.poll()})

    def read_diagnostics(self):
        for line in self.process.stderr:
            self.diagnostics.append(line.rstrip())
            if 'stage=native.enqueued' in line and 'requestId=drain-' in line:
                self.events.put({'event': 'input-enqueued'})
            for name in ('NATIVE_READ_CANCELLED_QUEUED', 'NATIVE_READ_CANCELLED_ACTIVE',
                         'NATIVE_READ_PEER_WRITE_CLOSED'):
                if name in line:
                    self.events.put({'event': name})

    def wait(self, event, **fields):
        def matches(value):
            return value['event'] == event and all(value.get(k) == v for k, v in fields.items())
        for index, value in enumerate(self.pending):
            if matches(value):
                return self.pending.pop(index)
        deadline = time.monotonic() + WAIT
        while True:
            value = self.events.get(timeout=max(0, deadline - time.monotonic()))
            if matches(value):
                return value
            if value['event'] == 'process-ended':
                raise AssertionError(f'server exited: {value}; {self.diagnostics}')
            self.pending.append(value)

    def command(self, command, event='command'):
        self.command_id += 1
        marker = self.command_id
        self.process.stdin.write(json.dumps({'id': marker, 'command': command}) + '\n')
        self.process.stdin.flush()
        return self.wait(event, id=marker) if event else marker

    def native_command(self):
        self.sequence += 1
        return {'protocolVersion': '2.0.0', 'requestId': str(uuid.uuid4()), 'sessionId': self.session_id,
                'sequence': str(self.sequence), 'operation': 'launch', 'params': {'app': 'dev.vilox.demo'}}

    def request(self, method, value=None, half_close=False, headers=()):
        if value is None:
            value = self.native_command() if method == 'execute' else {'sessionId': self.session_id}
            if method == 'observe': value['projection'] = 'combined'
            if method == 'candidate': value['fields'] = ['id', 'text', 'visible', 'keyboardVisible']
        client = socket.create_connection(('127.0.0.1', self.port), WAIT)
        body = json.dumps(value).encode()
        extra = ''.join(f'{header}\r\n' for header in headers)
        client.sendall(f'POST /v2/{method} HTTP/1.1\r\nConnection: close\r\nContent-Length: {len(body)}\r\n{extra}\r\n'.encode() + body)
        if half_close:
            client.shutdown(socket.SHUT_WR)
        return client

    @staticmethod
    def abort(client):
        client.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack('ii', 1, 0))
        client.close()

    @staticmethod
    def response(client, status=200):
        with client:
            chunks = []
            while part := client.recv(65536):
                chunks.append(part)
        raw = b''.join(chunks)
        header, body = raw.split(b'\r\n\r\n', 1)
        assert header.startswith(f'HTTP/1.1 {status} '.encode()), raw
        length = int(next(line.split(b':', 1)[1] for line in header.split(b'\r\n') if line.lower().startswith(b'content-length:')))
        assert len(body) == length, raw
        return json.loads(body)

    def call(self, method, value=None, status=200):
        return self.response(self.request(method, value), status)

    def wait_running(self):
        deadline = time.monotonic() + WAIT
        while True:
            if self.call('session/status')['state'] == 'running':
                return
            assert time.monotonic() < deadline, 'request never entered actual session'
            time.sleep(.005)

    def counts(self):
        return self.command('counts', 'counts')

    def drain_main(self):
        self.command('barrier', 'barrier')

    def close(self):
        self.process.stdin.close()
        self.process.wait(timeout=WAIT)
        assert self.process.returncode == 0, self.diagnostics


def checks(server):
    total = 0
    # Conditional native contracts must reject malformed packets before either
    # session admission or the SDK, including mutually exclusive gesture targets.
    before = server.counts()
    def tap():
        return {'protocolVersion': '2.0.0', 'requestId': str(uuid.uuid4()), 'sessionId': server.session_id,
                'sequence': '1', 'operation': 'tap',
                'params': {'app': 'dev.vilox.demo', 'selector': {'nodeId': '1:0'}},
                'observation': {'captureSeq': '1', 'sessionId': server.session_id,
                                'appContext': 'dev.vilox.demo', 'viewport': {}}}

    invalid = [tap()]
    for guard in ({'kind': 'selector'}, {'kind': 'snapshot', 'fields': []},
                  {'kind': 'selector', 'fields': ['id', 'id']}, {'kind': 'other'}):
        invalid.append({**tap(), 'targetGuard': guard})
    invalid.append({**tap(), 'operation': 'pinch', 'targetGuard': {'kind': 'snapshot'},
                    'params': {'app': 'dev.vilox.demo', 'scale': 2,
                               'selector': {'nodeId': '1:0'}, 'center': [10, 10]}})
    for command in invalid:
        server.call('execute', command, status=400)
        assert server.call('session/status')['state'] == 'idle'
        total += 1
    after = server.counts()
    assert (after['reads'], after['inputs']) == (before['reads'], before['inputs'])

    declaration = ('X-Vilox-Read-Lifetime: connection',)
    for method in ('observe', 'candidate', 'app-context'):
        for headers in ((), declaration):
            before = server.counts()['reads']
            result = server.response(server.request(method, headers=headers))
            assert result['sessionId'] == server.session_id
            assert result.get('captureSeq') == '1' if method != 'app-context' else result['appContext'] == 'dev.vilox.demo'
            server.drain_main()
            assert server.counts()['reads'] == before + 1
            total += 1

        # A received response is the handoff to the next operation: it must
        # never expose a still-owned SDK slot, even without a main-queue barrier.
        for _ in range(100):
            assert server.call(method)['sessionId'] == server.session_id
            assert server.call('session/status')['state'] == 'idle'
            total += 1

        # FIN is legal HTTP half-close unless connection lifetime was declared.
        before = server.counts()['reads']
        server.response(server.request(method, half_close=True))
        server.wait('NATIVE_READ_PEER_WRITE_CLOSED')
        server.drain_main()
        assert server.counts()['reads'] == before + 1
        total += 1

        for half_close in (False, True):
            before = server.counts()['reads']
            server.command('hold-main', 'main-held')
            client = server.request(method, headers=declaration)
            server.wait_running()
            if half_close:
                client.shutdown(socket.SHUT_WR)
            else:
                server.abort(client)
            server.wait('NATIVE_READ_CANCELLED_QUEUED')
            server.command('release-main')
            server.drain_main()
            client.close()
            assert server.counts()['reads'] == before, 'abandoned queued read reached SDK'
            total += 1

        before = server.counts()['reads']
        server.command('slow-next-read')
        client = server.request(method, headers=declaration)
        server.wait('read-start', method=method, count=before + 1)
        server.abort(client)
        server.wait('NATIVE_READ_CANCELLED_ACTIVE')
        # Status and stop remain responsive while the main SDK call is blocked.
        assert server.call('session/status')['state'] == 'running'
        assert server.call('session/stop')['state'] == 'stopping'
        assert server.call('session/open', status=400)['code'] == 'NATIVE_SESSION_NOT_STOPPED'
        server.command('release-read')
        server.wait('read-end', method=method, count=before + 1)
        server.drain_main()
        assert server.call('session/status')['state'] == 'stopped'
        old = server.session_id
        server.session_id = server.call('session/open')['session']['sessionId']
        server.sequence = 0
        assert server.session_id != old
        assert server.call('app-context', {'sessionId': old}, status=409)['code'] == 'NATIVE_OBSERVATION_SESSION_CHANGED'
        total += 1

        for headers in (('X-Vilox-Read-Lifetime: unknown',),
                        ('X-Vilox-Read-Lifetime: connection', 'x-vilox-read-lifetime: connection')):
            client = server.request(method, headers=headers)
            with client:
                assert client.recv(1) == b'', 'invalid declaration accepted'
            total += 1

    # A disconnected synchronous read still owns XCTest. A later mutation must
    # reach admission only after that same UI queue has drained the read.
    for method in ('observe', 'candidate', 'app-context'):
        before = server.counts()
        server.command('slow-next-read')
        reading = server.request(method, headers=declaration)
        server.wait('read-start', method=method, count=before['reads'] + 1)
        server.abort(reading)
        server.wait('NATIVE_READ_CANCELLED_ACTIVE')
        command = server.native_command()
        writing = server.request('execute', command, headers=('X-Vilox-Trace-ID: drain-' + method,))
        server.wait('input-enqueued')
        assert server.call('session/status')['state'] == 'running'
        server.command('release-read')
        result = server.response(writing)
        assert result['status'] == 'completed', ('read cancellation caused a later input to be rejected', result)
        server.drain_main()
        assert server.counts()['inputs'] == before['inputs'] + 1
        assert server.call('session/status')['state'] == 'idle'
        total += 1

    # Stop can overtake a mutation which is queued behind an abandoned read.
    # Releasing the read must not turn that unadmitted mutation into an effect.
    before = server.counts()
    server.command('slow-next-read')
    reading = server.request('observe', headers=declaration)
    server.wait('read-start', method='observe', count=before['reads'] + 1)
    server.abort(reading)
    server.wait('NATIVE_READ_CANCELLED_ACTIVE')
    command = server.native_command()
    writing = server.request('execute', command, headers=('X-Vilox-Trace-ID: drain-stop',))
    server.wait('input-enqueued')
    assert server.call('session/stop')['state'] == 'stopping'
    server.command('release-read')
    result = server.response(writing)
    assert result['status'] == 'rejected' and result['code'] == 'NATIVE_SESSION_STOPPING'
    server.drain_main()
    assert server.counts()['inputs'] == before['inputs']
    assert server.call('session/status')['state'] == 'stopped'
    server.session_id = server.call('session/open')['session']['sessionId']
    server.sequence = 0
    total += 1

    # Socket disappearance never revokes or duplicates a submitted SDK call.
    before = server.counts()['inputs']
    server.command('hold-input')
    command = server.native_command()
    client = server.request('execute', command)
    server.wait('input-start', requestId=command['requestId'])
    server.abort(client)
    assert server.call('session/status')['activeRequestId'] == command['requestId']
    assert server.call('execute', command)['code'] == 'NATIVE_SEQUENCE_REJECTED'
    assert server.call('session/stop')['state'] == 'stopping'
    assert server.call('session/open', status=400)['code'] == 'NATIVE_SESSION_NOT_STOPPED'
    server.command('release-input')
    server.wait('input-settled', requestId=command['requestId'])
    server.drain_main()
    assert server.counts()['inputs'] == before + 1
    assert server.call('session/status')['state'] == 'stopped'
    closed = server.counts()['closed']
    server.session_id = server.call('session/open')['session']['sessionId']
    server.sequence = 0
    assert server.counts()['closed'] == closed + 1
    total += 1

    # A callback that does not prove native cleanup cannot be reopened in place.
    server.command('uncertain-next-input')
    assert server.call('execute')['status'] == 'interrupted'
    assert server.call('session/status')['state'] == 'restart_required'
    assert server.call('session/stop')['state'] == 'restart_required'
    assert server.call('session/open', status=400)['code'] == 'NATIVE_SESSION_NOT_STOPPED'
    total += 1
    return total


def build_server(directory):
    binary = directory / 'check'
    sources = ['Runner/NativeServer.swift', 'Runner/ExecutionSession.swift', 'Runner/NativeReadError.swift',
               'Shared/JSONValue.swift', 'Shared/Generated.swift', 'tests/native-read-lifetime.swift']
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', *[str(IOS / source) for source in sources],
                    '-framework', 'Foundation', '-framework', 'Network', '-o', str(binary)], check=True)
    return binary


if __name__ == '__main__':
    with tempfile.TemporaryDirectory(prefix='vilox-native-read-lifetime-') as directory:
        binary = build_server(Path(directory))
        stopped = subprocess.run([str(binary), 'lifecycle', str(ROOT / 'contracts/generated/native-schema.json')],
                                 capture_output=True, text=True, timeout=WAIT, check=True)
        assert json.loads(stopped.stdout)['event'] == 'lifecycle-passed', stopped.stdout
        server = Server(binary)
        try:
            total = checks(server)
            # An occupied explicit port must surface the listener's real bind
            # failure, rather than pretending that startup was completed.
            conflict = subprocess.run([str(binary), str(server.port), str(ROOT / 'contracts/generated/native-schema.json')],
                                      capture_output=True, text=True, timeout=WAIT)
            failure = json.loads(conflict.stdout)
            assert conflict.returncode == 1 and failure['event'] == 'startup-failed', (conflict.returncode, failure)
            assert '48' in failure['message'], failure  # Darwin EADDRINUSE.
            total += 1
        finally:
            server.close()
        print(f'Native v2 read/session lifetime: {total} real TCP checks passed; no XCTest/device execution')
