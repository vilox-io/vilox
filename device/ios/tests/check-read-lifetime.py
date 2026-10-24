#!/usr/bin/env python3
"""Exercise the production NativeServer over local TCP without XCTest/devices."""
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

HERE = Path(__file__).resolve().parent
RUNNER = HERE.parent / 'Runner'
WAIT = 15  # Harness deadlock guard, never a production read/action budget.


class Server:
    def __init__(self, binary):
        with socket.socket() as reserved:
            reserved.bind(('127.0.0.1', 0))
            self.port = reserved.getsockname()[1]
        self.process = subprocess.Popen([str(binary), str(self.port)], stdin=subprocess.PIPE,
                                        stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, bufsize=1)
        self.events = queue.Queue()
        self.pending = []
        self.command_id = 0
        self.diagnostics = []
        threading.Thread(target=self.read_output, daemon=True).start()
        threading.Thread(target=self.read_diagnostics, daemon=True).start()
        self.wait('ready')

    def read_output(self):
        for line in self.process.stdout:
            self.events.put(json.loads(line))
        self.events.put({'event': 'process-ended', 'code': self.process.poll()})

    def read_diagnostics(self):
        for line in self.process.stderr:
            self.diagnostics.append(line.rstrip())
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
        if event:
            return self.wait(event, id=marker)
        return marker

    def request(self, method, half_close=False, headers=()):
        client = socket.create_connection(('127.0.0.1', self.port), WAIT)
        body = json.dumps({'controllerBinding': 'controller', 'epoch': 'epoch',
                           'operation': 'tap', 'params': {}}).encode()
        extra = ''.join(f'{header}\r\n' for header in headers)
        client.sendall(f'POST /v1/{method} HTTP/1.1\r\nHost: localhost\r\nContent-Length: {len(body)}\r\n{extra}\r\n'.encode() + body)
        if half_close:
            client.shutdown(socket.SHUT_WR)
        return client

    @staticmethod
    def abort(client):
        # A real TCP RST, not a synthetic NWConnection state or fixture callback.
        client.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack('ii', 1, 0))
        client.close()

    @staticmethod
    def response(client):
        with client:
            chunks = []
            while part := client.recv(65536):
                chunks.append(part)
        raw = b''.join(chunks)
        header, body = raw.split(b'\r\n\r\n', 1)
        assert header.startswith(b'HTTP/1.1 200 OK\r\n'), raw
        length = int(next(line.split(b':', 1)[1] for line in header.split(b'\r\n') if line.lower().startswith(b'content-length:')))
        assert len(body) == length, raw
        return json.loads(body)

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
    for method in ('observe', 'candidate', 'app-context'):
        before = server.counts()['reads']
        client = server.request(method)
        server.wait('controller-checked')
        result = server.response(client)
        assert result.get('captureSeq') == '1' if method != 'app-context' else result.get('epoch') == 'epoch'
        server.drain_main()
        assert server.counts()['reads'] == before + 1
        total += 1

        # FIN is only a peer write-close; responding must remain legal.
        before = server.counts()['reads']
        client = server.request(method, half_close=True)
        server.wait('controller-checked')
        server.wait('NATIVE_READ_PEER_WRITE_CLOSED')
        server.response(client)
        server.drain_main()
        assert server.counts()['reads'] == before + 1
        total += 1

        before = server.counts()['reads']
        server.command('hold-main', 'main-held')
        client = server.request(method)
        server.wait('controller-checked')
        server.abort(client)
        server.wait('NATIVE_READ_CANCELLED_QUEUED')
        server.command('release-main')
        server.drain_main()
        assert server.counts()['reads'] == before, 'disconnected queued read reached executor'
        total += 1

        before = server.counts()['reads']
        server.command('slow-next-read')
        client = server.request(method)
        server.wait('controller-checked')
        server.wait('read-start', method=method, count=before + 1)
        server.abort(client)
        server.wait('NATIVE_READ_CANCELLED_ACTIVE')
        # Cancellation must not pretend the synchronous call has completed.
        assert server.counts()['reads'] == before + 1
        server.command('release-read')
        server.wait('read-end', method=method, count=before + 1)
        server.drain_main()
        assert server.counts()['reads'] == before + 1, 'active read was repeated'
        total += 1

    declaration = ('X-Vilox-Read-Lifetime: connection',)
    for method in ('observe', 'candidate', 'app-context'):
        before = server.counts()['reads']
        client = server.request(method, headers=declaration)
        server.wait('controller-checked')
        server.response(client)
        server.drain_main()
        assert server.counts()['reads'] == before + 1
        total += 1

        # Complete request plus write-close must be dropped, regardless of
        # whether Network delivers FIN with the body or in the next receive.
        before = server.counts()['reads']
        server.command('hold-main', 'main-held')
        client = server.request(method, half_close=True, headers=declaration)
        server.wait('controller-checked')
        server.wait('NATIVE_READ_CANCELLED_QUEUED')
        with client:
            assert client.recv(1) == b'', 'abandoned read received a response'
        server.command('release-main')
        server.drain_main()
        assert server.counts()['reads'] == before
        total += 1

        before = server.counts()['reads']
        server.command('slow-next-read')
        client = server.request(method, headers=declaration)
        server.wait('controller-checked')
        server.wait('read-start', method=method, count=before + 1)
        client.shutdown(socket.SHUT_WR)
        server.wait('NATIVE_READ_CANCELLED_ACTIVE')
        with client:
            assert client.recv(1) == b'', 'abandoned active read sent a response'
        server.command('release-read')
        server.wait('read-end', method=method, count=before + 1)
        server.drain_main()
        assert server.counts()['reads'] == before + 1, 'active read replayed'
        total += 1

        for headers in (('X-Vilox-Read-Lifetime: unknown',),
                        ('X-Vilox-Read-Lifetime: connection', 'x-vilox-read-lifetime: connection')):
            before = server.counts()['reads']
            client = server.request(method, headers=headers)
            with client:
                assert client.recv(1) == b'', 'invalid declaration accepted'
            server.drain_main()
            assert server.counts()['reads'] == before
            total += 1

    # Cancellation belongs to one connection, never to the main/read lane.
    before = server.counts()['reads']
    server.command('hold-main', 'main-held')
    discarded = server.request('observe', headers=declaration)
    server.wait('controller-checked')
    kept = server.request('app-context')
    server.wait('controller-checked')
    discarded.shutdown(socket.SHUT_WR)
    server.wait('NATIVE_READ_CANCELLED_QUEUED')
    discarded.close()
    server.command('release-main')
    assert server.response(kept)['epoch'] == 'epoch'
    server.drain_main()
    assert server.counts()['reads'] == before + 1
    total += 1

    # A disconnected response never revokes an already admitted input.
    before = server.counts()['inputs']
    server.command('hold-main', 'main-held')
    client = server.request('input')
    server.wait('input-admitted')
    server.abort(client)
    server.command('release-main')
    server.wait('input-start')
    server.wait('input-settled')
    server.drain_main()
    assert server.counts()['inputs'] == before + 1
    total += 1
    before = server.counts()['inputs']
    server.command('hold-main', 'main-held')
    client = server.request('input', half_close=True, headers=(
        'X-Vilox-Read-Lifetime: connection', 'x-vilox-read-lifetime: unknown'))
    server.wait('input-admitted')
    server.command('release-main')
    assert server.response(client)['state'] == 'settled_ok'
    server.wait('input-start')
    server.wait('input-settled')
    server.drain_main()
    assert server.counts()['inputs'] == before + 1
    total += 1
    return total


GO_CANCEL_CLIENT = r"""package main
import (
    "bufio"
    "context"
    "encoding/json"
    "errors"
    "fmt"
    "io"
    "net/http"
    "os"
    "strings"
)
func main() {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()
    body := strings.NewReader(`{"controllerBinding":"controller","epoch":"epoch"}`)
    req, err := http.NewRequestWithContext(ctx, "POST", os.Args[1], body)
    if err != nil { panic(err) }
    if len(os.Args) > 2 { req.Header.Set("X-Vilox-Read-Lifetime", os.Args[2]) }
    client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
    done := make(chan error, 1)
    go func() {
        response, err := client.Do(req)
        if err == nil { _, err = io.Copy(io.Discard, response.Body); response.Body.Close() }
        done <- err
    }()
    if !bufio.NewScanner(os.Stdin).Scan() { panic("missing cancel control") }
    cancel()
    err = <-done
    if !errors.Is(err, context.Canceled) { panic(fmt.Sprintf("unexpected result: %v", err)) }
    json.NewEncoder(os.Stdout).Encode(map[string]string{"result":"context-canceled"})
}
"""


def go_http_cancel_boundary(server, binary):
    # Observe the real Go transport result and the real server's read-close
    # callback before releasing main. FIN does not prove loss of response interest.
    before = server.counts()['reads']
    server.command('hold-main', 'main-held')
    client = subprocess.Popen([str(binary), f'http://127.0.0.1:{server.port}/v1/observe'],
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    try:
        server.wait('controller-checked')
        out, err = client.communicate('cancel\n', timeout=WAIT)
        assert client.returncode == 0, err
        assert json.loads(out)['result'] == 'context-canceled'
        server.wait('NATIVE_READ_PEER_WRITE_CLOSED')
        assert server.counts()['reads'] == before
    finally:
        if client.poll() is None:
            client.kill()
            client.wait(timeout=WAIT)
        server.command('release-main')
    server.wait('read-end', method='observe', count=before + 1)
    server.drain_main()
    assert server.counts()['reads'] == before + 1
    return 'Without declaration, Go cancellation delivered only FIN; queued read remains permitted'


def go_http_connection_lifetime(server, binary):
    total = 0
    for active in (False, True):
        before = server.counts()['reads']
        if active:
            server.command('slow-next-read')
        else:
            server.command('hold-main', 'main-held')
        client = subprocess.Popen([str(binary), f'http://127.0.0.1:{server.port}/v1/observe', 'connection'],
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            server.wait('controller-checked')
            if active:
                server.wait('read-start', method='observe', count=before + 1)
            out, err = client.communicate('cancel\n', timeout=WAIT)
            assert client.returncode == 0, err
            assert json.loads(out)['result'] == 'context-canceled'
            server.wait('NATIVE_READ_CANCELLED_ACTIVE' if active else 'NATIVE_READ_CANCELLED_QUEUED')
        finally:
            if client.poll() is None:
                client.kill()
                client.wait(timeout=WAIT)
            server.command('release-read' if active else 'release-main')
        if active:
            server.wait('read-end', method='observe', count=before + 1)
        server.drain_main()
        assert server.counts()['reads'] == before + int(active)
        total += 1
    return total


with tempfile.TemporaryDirectory(prefix='vilox-native-read-lifetime-') as directory:
    binary = Path(directory) / 'check'
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', str(RUNNER / 'NativeServer.swift'),
                    str(RUNNER / 'NativeReadError.swift'), str(HERE / 'native-read-lifetime.swift'),
                    '-framework', 'Foundation', '-framework', 'Network', '-framework', 'CryptoKit',
                    '-o', str(binary)], check=True)
    go = shutil.which('go')
    if not go:
        raise SystemExit('Go is required for the real net/http cancellation boundary check')
    go_source = Path(directory) / 'cancel-client.go'
    go_source.write_text(GO_CANCEL_CLIENT)
    go_binary = Path(directory) / 'cancel-client'
    subprocess.run([go, 'build', '-o', str(go_binary), str(go_source)], check=True)
    server = Server(binary)
    try:
        total = checks(server)
        boundary = go_http_cancel_boundary(server, go_binary)
        total += go_http_connection_lifetime(server, go_binary)
    finally:
        server.close()
    print(f'Native read lifetime checks passed: {total}')
    print(f'Observed boundary: {boundary}')
