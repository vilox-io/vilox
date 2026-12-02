#!/usr/bin/env python3
"""Collect and execute one exact Lab draft through the Engine operator socket."""
import argparse
import http.client
import json
import math
from pathlib import Path
import socket
import sys
import time
import uuid


class RPCError(RuntimeError):
    def __init__(self, code, method, request_id, data=None):
        detail = code if data is None else code + ' ' + json.dumps(data)[:2000]
        super().__init__(detail)
        self.code, self.method, self.request_id, self.data = code, method, request_id, data


class DeadlineExceeded(RuntimeError):
    pass


class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, path):
        super().__init__('localhost', timeout=120)
        self.path = path

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.path)


class Engine:
    def __init__(self, path, workspace):
        self.path, self.workspace = path, workspace

    def call(self, method, params, request_id=None):
        request_id = request_id or f'{time.time_ns() // 1_000_000}:{uuid.uuid4().hex}'
        body = json.dumps({'method': method, 'workspaceId': self.workspace,
                           'requestId': request_id, 'params': params}).encode()
        connection = UnixHTTPConnection(self.path)
        try:
            connection.request('POST', '/rpc', body, {'Content-Type': 'application/json'})
            response = connection.getresponse()
            value = json.loads(response.read())
        finally:
            connection.close()
        if not isinstance(value, dict):
            raise RPCError('LAB_ENGINE_RESPONSE_INVALID', method, request_id)
        if value.get('error'):
            failure = value['error']
            if not isinstance(failure, dict) or not isinstance(failure.get('code'), str) or not failure['code']:
                raise RPCError('LAB_ENGINE_RESPONSE_INVALID', method, request_id)
            raise RPCError(failure['code'], method, request_id, failure.get('data'))
        if not 200 <= response.status < 300 or 'result' not in value:
            raise RPCError('LAB_ENGINE_RESPONSE_INVALID', method, request_id)
        return value['result']


def filter_ids(path):
    if path is None:
        return None
    values = json.loads(path.read_text())
    if (not isinstance(values, list) or not values
            or any(not isinstance(value, str) or not value for value in values)
            or len(values) != len(set(values))):
        raise ValueError('Lab filter must contain a nonempty list of unique test IDs')
    return values


def coverage_targets(engine, devices):
    targets = []
    for device_id in devices:
        device = engine.call('device.readiness', {'deviceId': device_id})
        if (not isinstance(device, dict) or device.get('deviceId') != device_id
                or device.get('platform') not in ('android', 'ios', 'harmony')
                or device.get('kind') not in ('simulator', 'physical')):
            raise ValueError('selected Lab device has no exact platform/runtime coverage')
        targets.append({'platform': device['platform'], 'runtimeKind': device['kind'],
                        'requiredDeviceId': device_id})
    return targets


def selected_manifest(collected, test_ids):
    manifest = collected.get('manifest')
    if not isinstance(manifest, list) or any(
            not isinstance(test, dict) or not isinstance(test.get('testId'), str)
            or not test['testId'] or not isinstance(test.get('file'), str) or not test['file']
            for test in manifest):
        raise ValueError('Engine did not return the collected Lab manifest')
    if test_ids is None:
        return manifest
    wanted = set(test_ids)
    selected = [test for test in manifest if test['testId'] in wanted]
    if {test['testId'] for test in selected} != wanted:
        missing = sorted(wanted - {test['testId'] for test in manifest})
        raise ValueError(f'The selected Lab test IDs are not in the collected definition: {missing}')
    return selected


def wait_for_seal(engine, run_id, deadline):
    while True:
        status = engine.call('run.status', {'runId': run_id})
        if not isinstance(status, dict) or status.get('runId') != run_id:
            raise ValueError('Engine did not return the exact Lab run')
        if status.get('sealedAt'):
            return status
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            try:
                engine.call('run.cancel', {'runId': run_id})
            except (RPCError, OSError, ValueError, http.client.HTTPException) as error:
                print(f'run.cancel failed: {error}', file=sys.stderr)
            raise DeadlineExceeded(f'LAB_RUN_DEADLINE: {run_id}')
        time.sleep(min(1, remaining))


def summarize(details, manifest):
    matrix = details.get('matrix')
    if not isinstance(matrix, list):
        raise ValueError('Engine did not return the Lab run matrix')
    file_by_test = {test['testId']: test['file'] for test in manifest}
    counts = {}
    for test in manifest:
        counts.setdefault(test['file'], {'file': test['file'], 'pass': 0, 'fail': 0, 'skip': 0})
    failures = []
    for cell in matrix:
        if not isinstance(cell, dict):
            raise ValueError('Engine returned an invalid Lab run matrix')
        test_id = cell.get('testId')
        file = file_by_test.get(test_id)
        if file is None:
            raise ValueError('Lab run matrix contains a test outside the collected manifest')
        verdict = cell.get('verdict')
        if not isinstance(verdict, dict):
            raise ValueError('Engine returned a Lab matrix cell without a verdict')
        reasons = verdict.get('reasons') if isinstance(verdict.get('reasons'), list) else []
        if cell.get('applicable') is False or cell.get('status') == 'skip':
            counts[file]['skip'] += 1
        elif verdict.get('headline') == 'pass':
            counts[file]['pass'] += 1
        else:
            counts[file]['fail'] += 1
            failures.append({'file': file, 'testId': test_id, 'title': cell.get('title'),
                             'reasons': reasons})
    files = list(counts.values())
    total = {name: sum(row[name] for row in files) for name in ('pass', 'fail', 'skip')}
    return files, failures, total


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--engine-socket', required=True)
    parser.add_argument('--workspace', required=True)
    parser.add_argument('--device', required=True, action='append')
    parser.add_argument('--entry-point', required=True, action='append')
    parser.add_argument('--filter-file', type=Path)
    parser.add_argument('--output', required=True, type=Path)
    parser.add_argument('--deadline-seconds', type=float, default=3600)
    args = parser.parse_args()
    if not math.isfinite(args.deadline_seconds) or args.deadline_seconds <= 0:
        parser.error('--deadline-seconds must be positive')
    output = args.output.resolve()
    if output.exists():
        parser.error('--output must not exist')
    try:
        test_ids = filter_ids(args.filter_file)
        engine = Engine(args.engine_socket, args.workspace)
        engine.call('workspace.update', {
            'backendOrigins': ['http://127.0.0.1:8787', 'https://127.0.0.1:9443'],
            'networkEnvironment': {'hostsOverrides': {'lab.vilox.test': '127.0.0.1'}},
        })
        targets = coverage_targets(engine, args.device)
        config = {'run': {'testIds': test_ids}} if test_ids is not None else {}
        collected = engine.call('case.collect', {'entryPoints': args.entry_point, 'config': config})
        if (not isinstance(collected, dict) or not isinstance(collected.get('definitionHash'), str)
                or not collected['definitionHash']):
            raise ValueError('Engine did not return the collected Lab definition')
        definition = collected['definitionHash']
        manifest = selected_manifest(collected, test_ids)
        params = {'definitionHash': definition, 'deviceIds': args.device, 'kind': 'draft',
                  'coverageTargets': targets}
        if test_ids is not None:
            params['testIds'] = test_ids
        started = engine.call('run.start', params)
        if not isinstance(started, dict) or not isinstance(started.get('runId'), str) or not started['runId']:
            raise ValueError('Engine did not return the started Lab run')
        run_id = started['runId']
        status = wait_for_seal(engine, run_id, time.monotonic() + args.deadline_seconds)
        verdict = status.get('verdict')
        if not isinstance(verdict, dict):
            raise ValueError('Engine did not return the sealed Lab verdict')
        details = engine.call('run.details', {'runId': run_id})
        if not isinstance(details, dict):
            raise ValueError('Engine did not return the Lab run details')
        files, failures, total = summarize(details, manifest)
        for row in files:
            print(f"{row['file']} pass={row['pass']} fail={row['fail']} skip={row['skip']}")
        print(f"TOTAL pass={total['pass']} fail={total['fail']} skip={total['skip']}")
        for failure in failures:
            print(f"{failure['file']} {failure['testId']} {failure['title']} "
                  + '; '.join(str(reason) for reason in failure['reasons']))
        output.write_text(json.dumps({'runId': run_id, 'definitionHash': definition,
                                      'verdict': verdict, 'files': files, 'failures': failures},
                                     indent=2) + '\n')
        return 0 if verdict.get('headline') == 'pass' else 1
    except DeadlineExceeded as error:
        print(error, file=sys.stderr)
        return 2
    except (OSError, ValueError, RPCError, http.client.HTTPException) as error:
        print(error, file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
