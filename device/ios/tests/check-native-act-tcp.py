#!/usr/bin/env python3
"""Production Act HTTP/session ledger over TCP; only the SDK is controlled."""
from pathlib import Path
import copy
import importlib.util
import tempfile
import uuid

here = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('native_lifetime', here / 'check-read-lifetime.py')
lifetime = importlib.util.module_from_spec(spec)
spec.loader.exec_module(lifetime)

def checks(server):
    count = 0
    def action():
        server.sequence += 1
        return {'protocolVersion': '2.0.0', 'actionId': str(uuid.uuid4()), 'sessionId': server.session_id,
                'sequence': str(server.sequence), 'app': 'dev.vilox.demo', 'action': {'kind': 'tap'},
                'target': {'selector': {'id': 'target'}}, 'timeoutMs': 10000}
    def query(request, wait=0):
        return {'sessionId': request['sessionId'], 'actionId': request['actionId'], 'waitMs': wait}

    first = action()
    assert server.call('act/query', query(first)) == {'actionId': first['actionId'], 'status': 'unknown'}
    count += 1
    server.command('hold-input')
    lost = server.request('act', first)
    server.wait('input-start', requestId=first['actionId'])
    duplicate = server.request('act', first)
    conflict = copy.deepcopy(first)
    conflict['timeoutMs'] += 1
    rejected = server.call('act', conflict)
    assert rejected['failure'] == 'INVALID_REQUEST' and rejected['effect'] == 'not_applied'
    assert server.call('act/query', query(first)) == {'actionId': first['actionId'], 'status': 'running'}
    assert server.call('act/query', query(first, 1)) == {'actionId': first['actionId'], 'status': 'running'}
    busy = action()
    assert server.call('act', busy)['failure'] == 'SESSION_BUSY'
    assert server.counts()['inputs'] == 1
    waiting = server.request('act/query', query(first, 10000))
    server.abort(lost)
    server.command('release-input')
    result = server.response(duplicate)
    assert result['effect'] == 'applied' and 'failure' not in result
    reconciled = server.response(waiting)
    assert reconciled == {'actionId': first['actionId'], 'status': 'finished', 'result': result}
    assert server.call('act', first) == result
    assert server.call('act', busy)['failure'] == 'SESSION_BUSY'
    assert server.counts()['inputs'] == 1
    count += 11

    # A result remains available after more than 256 later actions. Reuse of
    # the old ID/sequence can never be interpreted as permission to inject.
    for _ in range(260):
        request = action()
        receipt = server.call('act', request)
        assert receipt['actionId'] == request['actionId'] and receipt['effect'] == 'applied'
        count += 1
    assert server.call('act/query', query(first))['result'] == result
    assert server.call('act', first) == result
    assert server.counts()['inputs'] == 261
    count += 3

    server.command('hold-input')
    stopping = action()
    pending = server.request('act', stopping)
    server.wait('input-start', requestId=stopping['actionId'])
    assert server.call('session/stop')['state'] == 'stopping'
    assert server.call('act/query', query(stopping))['status'] == 'running'
    denied = action()
    assert server.call('act', denied)['failure'] == 'SESSION_STOPPING'
    server.command('release-input')
    stopped = server.response(pending)
    assert stopped['effect'] == 'applied' and stopped['failure'] == 'CANCELLED'
    assert server.call('session/status')['state'] == 'stopped'
    assert server.call('act', stopping) == stopped
    assert server.call('act/query', query(stopping))['result'] == stopped
    old_session = server.session_id
    server.session_id = server.call('session/open')['session']['sessionId']
    assert server.session_id != old_session
    assert server.call('act/query', {'sessionId': server.session_id, 'actionId': first['actionId']})['status'] == 'unknown'
    assert server.call('act', first)['failure'] == 'SESSION_CHANGED'
    count += 10
    return count

with tempfile.TemporaryDirectory(prefix='vilox-ios-act-tcp-') as directory:
    server = lifetime.Server(lifetime.build_server(Path(directory)))
    try:
        count = checks(server)
    finally:
        server.close()
    print(f'iOS Act ledger/framing: {count} real TCP checks passed; no XCTest/device execution')
