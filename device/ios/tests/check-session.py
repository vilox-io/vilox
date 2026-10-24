#!/usr/bin/env python3
"""Run production session and canonical v2 framing/admission contracts locally."""
from pathlib import Path
import json
import socket
import subprocess
import tempfile
import importlib.util
spec = importlib.util.spec_from_file_location('native_lifetime', Path(__file__).with_name('check-read-lifetime.py'))
lifetime = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lifetime)
IOS = Path(__file__).resolve().parent.parent


def contracts(server):
    count = 0
    hello = server.call('hello', {'deviceId': 'device'})
    assert set(hello) == {'protocolVersion', 'deviceId', 'platform', 'session', 'capabilities'}
    assert hello['protocolVersion'] == '2.0.0' and hello['session']['state'] == 'idle'
    for field, value in [('protocolVersion', '1.0.0'), ('sequence', '0'), ('sequence', '01'),
                         ('sequence', '1e1'), ('sequence', 1), ('controllerBinding', 'old'),
                         ('epoch', '1'), ('payloadHash', 'a' * 64)]:
        command = server.native_command()
        command[field] = value
        result = server.call('execute', command, status=400)
        assert result == {'requestId': command['requestId'], 'sessionId': server.session_id,
                          'status': 'rejected', 'code': 'NATIVE_REQUEST_INVALID'}
        count += 1
    command = server.native_command()
    command['params']['unknown'] = True
    assert server.call('execute', command, status=400)['status'] == 'rejected'
    assert server.counts()['inputs'] == 0
    count += 1
    stale = server.native_command()
    stale['sessionId'] = 'other-session'
    assert server.call('execute', stale) == {'requestId': stale['requestId'], 'sessionId': 'other-session',
        'status': 'rejected', 'code': 'NATIVE_SESSION_CHANGED'}
    count += 1
    command = server.native_command()
    assert server.call('execute', command)['status'] == 'completed'
    assert server.call('execute', command)['code'] == 'NATIVE_SEQUENCE_REJECTED'
    assert server.counts()['inputs'] == 1
    count += 1
    # Multiple framed commands travel through one actual keep-alive connection.
    frames = [('hello', {'deviceId': 'device'}), ('session/status', {'sessionId': server.session_id}),
              ('execute', server.native_command())]
    wire = bytearray()
    for index, (method, value) in enumerate(frames):
        body = json.dumps(value).encode()
        close = 'Connection: close\r\n' if index == len(frames) - 1 else ''
        wire.extend(f'POST /v2/{method} HTTP/1.1\r\nContent-Length: {len(body)}\r\n{close}\r\n'.encode() + body)
    with socket.create_connection(('127.0.0.1', server.port), lifetime.WAIT) as client:
        client.sendall(wire[:3])
        client.sendall(wire[3:])
        reader = client.makefile('rb')
        results = []
        for index in range(len(frames)):
            assert reader.readline() == b'HTTP/1.1 200 OK\r\n'
            headers = {}
            while (line := reader.readline()) != b'\r\n':
                assert line
                key, value = line.decode().split(':', 1)
                headers[key.lower()] = value.strip()
            assert headers['connection'] == ('close' if index == len(frames) - 1 else 'keep-alive')
            results.append(json.loads(reader.read(int(headers['content-length']))))
        assert reader.read(1) == b''
    assert results[-1]['status'] == 'completed' and server.counts()['inputs'] == 2
    count += 1
    for endpoint in ['result', 'acknowledge', 'fence', 'journal', 'input']:
        assert server.call(endpoint, status=404)['code'] == 'NATIVE_ENDPOINT_UNKNOWN'
        count += 1
    with socket.create_connection(('127.0.0.1', server.port), lifetime.WAIT) as client:
        client.sendall(b'POST /v1/hello HTTP/1.1\r\nContent-Length: 21\r\nConnection: close\r\n\r\n{"deviceId":"device"}')
        assert lifetime.Server.response(client, status=404)['code'] == 'NATIVE_ENDPOINT_UNKNOWN'
    count += 1
    return count


with tempfile.TemporaryDirectory(prefix='vilox-native-session-') as directory:
    directory = Path(directory)
    binary = directory / 'session-check'
    sources = ['Runner/ExecutionSession.swift', 'Shared/JSONValue.swift', 'Shared/Generated.swift', 'tests/native-session.swift']
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', *[str(IOS / source) for source in sources],
                    '-o', str(binary)], check=True)
    subprocess.run([str(binary)], check=True)
    server = lifetime.Server(lifetime.build_server(directory))
    try:
        total = contracts(server)
    finally:
        server.close()
    print(f'Native v2 admission/framing: {total} real TCP checks passed; no XCTest/device execution')
