#!/usr/bin/env python3
"""Production NativeServer + real SQLite/FenceFile + canonical validator on TCP.

Only the XCTest executor is controlled. No device or user journal is accessed.
"""
from pathlib import Path
import json
import socket
import sqlite3
import subprocess
import tempfile
import time
import uuid

HERE = Path(__file__).resolve().parent
IOS = HERE.parent
ROOT = IOS.parent.parent
WAIT = 10  # Test deadlock guard, never a product input timeout.


class Server:
    def __init__(self, binary, state):
        self.state = state
        with socket.socket() as reservation:
            reservation.bind(('127.0.0.1', 0))
            self.port = reservation.getsockname()[1]
        self.process = subprocess.Popen([str(binary), str(self.port), str(state), str(ROOT / 'contracts/schema.json')],
                                        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                        text=True, bufsize=1)
        deadline = time.monotonic() + WAIT
        while True:
            try:
                self.identity = self.request('hello', {'deviceId': 'device-test'})[1]['device']
                break
            except (OSError, ValueError):
                if self.process.poll() is not None or time.monotonic() >= deadline:
                    raise AssertionError(f'isolated native server did not start: {self.process.poll()}')
                time.sleep(.01)

    def request(self, method, value):
        body = json.dumps(value).encode()
        with socket.create_connection(('127.0.0.1', self.port), WAIT) as client:
            client.sendall(f'POST /v1/{method} HTTP/1.1\r\nContent-Length: {len(body)}\r\n\r\n'.encode() + body)
            raw = bytearray()
            while part := client.recv(65536):
                raw.extend(part)
        if not raw:
            return None, None
        head, body = bytes(raw).split(b'\r\n\r\n', 1)
        size = int(next(line.split(b':', 1)[1] for line in head.split(b'\r\n') if line.startswith(b'Content-Length:')))
        assert size == len(body)
        return int(head.split(b' ')[1]), json.loads(body)

    def command(self):
        identity = self.identity
        return {'protocolVersion': '1.0.0', 'inputId': str(uuid.uuid4()), 'payloadHash': 'a' * 64,
                **{key: identity[key] for key in ('controllerBinding', 'providerInstance', 'journalInstanceId', 'epoch')},
                'operation': 'tap', 'params': {'app': 'dev.vilox.demo', 'selector': {'nodeId': '1:0'}},
                'observation': {'captureSeq': '1', 'epoch': identity['epoch'],
                                'providerInstance': identity['providerInstance'], 'appContext': 'dev.vilox.demo',
                                'viewport': {'physicalSize': [100, 200], 'logicalSize': [100, 200],
                                             'transform': [1, 0, 0, 1, 0, 0], 'orientation': 'portrait'}}}

    def invalid(self):
        command = self.command()
        command['params']['unrecognized'] = True
        return command

    def proof(self):
        status, value = self.request('journal', {'controllerBinding': self.identity['controllerBinding']})
        assert status == 200
        return value

    def seed(self, command):
        self.process.stdin.write(json.dumps({'method': 'seed', 'command': command}) + '\n')
        self.process.stdin.flush()
        result = json.loads(self.process.stdout.readline())
        assert result['admitted'] is True

    def sql(self, sql):
        # This is only the harness's isolated temporary database, never Engine/device state.
        with sqlite3.connect(self.state / 'journal.sqlite') as db:
            db.execute(sql)

    def close(self):
        self.process.stdin.close()
        self.process.wait(timeout=WAIT)
        assert self.process.returncode == 0, self.process.stderr.read()


def check(binary, base):
    count = 0
    def opened(name):
        return Server(binary, base / name)

    server = opened('new-input')
    try:
        command = server.invalid()
        before = server.proof()
        status, refusal = server.request('input', command)
        assert status == 400
        expected = {'code': 'NATIVE_INPUT_NOT_ADMITTED', 'method': 'input',
                    **{key: command[key] for key in ('inputId', 'payloadHash', 'controllerBinding', 'epoch',
                                                     'providerInstance', 'journalInstanceId', 'operation')}}
        assert refusal == expected
        assert server.proof() == before, 'validation refusal mutated the journal'
        count += 1
        for field in ('controllerBinding', 'providerInstance', 'journalInstanceId', 'epoch'):
            command = server.invalid()
            command[field] = 'wrong'
            status, refusal = server.request('input', command)
            assert status == 400 and refusal == {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'}
            assert server.proof() == before
            count += 1
        for field, value in [('protocolVersion', '2'), ('inputId', ''), ('inputId', 'x' * 201),
                             ('payloadHash', 'g' * 64), ('operation', '')]:
            command = server.invalid()
            command[field] = value
            status, refusal = server.request('input', command)
            assert status == 400 and refusal == {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'}
            count += 1
    finally:
        server.close()

    server = opened('prior-input')
    try:
        prior = server.command()
        server.seed(prior)
        before = server.proof()
        command = server.invalid()
        command['inputId'] = prior['inputId']
        assert server.request('input', command) == (400, {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'})
        assert server.proof() == before
        count += 1
    finally:
        server.close()
    server = opened('prior-input')  # New provider still cannot call a historical ID new.
    try:
        command = server.invalid()
        command['inputId'] = prior['inputId']
        assert command['providerInstance'] != prior['providerInstance']
        assert server.request('input', command) == (400, {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'})
        assert server.request('input', server.invalid())[1]['code'] == 'NATIVE_INPUT_NOT_ADMITTED'
        count += 1
    finally:
        server.close()

    for name, fault in [('unreadable-journal', 'DROP TABLE inputs'),
                        ('invalid-row', "UPDATE inputs SET body='{'"),
                        ('unreadable-events', 'DROP TABLE events')]:
        server = opened(name)
        try:
            if name == 'invalid-row':
                server.seed(server.command())
            server.sql(fault)
            assert server.request('input', server.invalid()) == (400, {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'})
            count += 1
        finally:
            server.close()

    server = opened('admission-history-corrupt')
    try:
        server.seed(server.command())
        server.sql("UPDATE events SET body='{}' WHERE kind='admitted'")
        assert server.request('input', server.invalid()) == (400, {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'})
        count += 1
        server.sql("DELETE FROM events WHERE kind='admitted'")
        assert server.request('input', server.invalid()) == (400, {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'})
        count += 1
    finally:
        server.close()

    for name, field, replacement in [('empty-object', None, None), ('missing-journal', 'journalInstanceId', None),
                                      ('wrong-journal', 'journalInstanceId', str(uuid.uuid4())),
                                      ('wrong-provider', 'providerInstance', str(uuid.uuid4())),
                                      ('wrong-id', 'inputId', 'other-id'), ('wrong-hash', 'payloadHash', 'b' * 64)]:
        server = opened(name)
        try:
            server.seed(server.command())
            with sqlite3.connect(server.state / 'journal.sqlite') as db:
                raw = json.loads(db.execute('SELECT body FROM inputs').fetchone()[0])
                if field is None:
                    raw = {}
                elif replacement is None:
                    del raw[field]
                else:
                    raw[field] = replacement
                db.execute('UPDATE inputs SET body=?', (json.dumps(raw),))
            assert server.request('input', server.invalid()) == (400, {'code': 'NATIVE_REQUEST_INVALID', 'method': 'input'}), name
            count += 1
        finally:
            server.close()

    server = opened('admission-failure')
    try:
        server.sql('DROP TABLE events')
        assert server.request('input', server.command()) == (None, None), 'admission exception promised no admission'
        count += 1
    finally:
        server.close()

    server = opened('execution-failure')
    try:
        command = server.command()
        status, value = server.request('input', command)
        assert status == 200 and value['outcome'] == 'unknown' and 'code' not in value
        proof = server.proof()
        assert len(proof['entries']) == 1
        assert proof['entries'][0]['inputId'] == command['inputId']
        assert proof['entries'][0]['outcome'] == 'in_flight', 'executor failure manufactured a terminal row'
        count += 1
    finally:
        server.close()
    return count


with tempfile.TemporaryDirectory(prefix='vilox-native-input-rejection-') as directory:
    root = Path(directory)
    binary = root / 'check'
    sources = ['Runner/NativeServer.swift', 'Runner/NativeReadError.swift', 'Shared/JSONValue.swift',
               'Shared/FenceFile.swift', 'Shared/Journal.swift', 'Shared/JournalDigest.swift', 'Shared/NativeIdentity.swift']
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', *[str(IOS / source) for source in sources],
                    str(HERE / 'native-input-rejection.swift'), '-o', str(binary)], check=True)
    print(f'Native input rejection: {check(binary, root)} real TCP/SQLite boundary checks passed; no device execution')
