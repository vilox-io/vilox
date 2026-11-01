#!/usr/bin/env python3
"""Benchmark receipt/analysis integration. No native device is contacted."""
import argparse
import base64
import copy
import hashlib
import http.server
import importlib.util
import json
from pathlib import Path
import tempfile
import threading
import unittest

DIRECTORY = Path(__file__).resolve().parent


def module(name):
    spec = importlib.util.spec_from_file_location(name, DIRECTORY / (name + '.py'))
    result = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(result)
    return result


run = module('run')
analyze = module('analyze')


def encoded(value):
    return json.dumps(value, separators=(',', ':'), allow_nan=False).encode()


def seal(report):
    original = {key: value for key, value in report.items() if key not in ('sealedPayloadBase64', 'manifestHash')}
    payload = encoded(original)
    return {**original, 'sealedPayloadBase64': base64.b64encode(payload).decode(),
            'manifestHash': hashlib.sha256(payload).hexdigest()}


class BenchmarkTests(unittest.TestCase):
    def fixture(self, directory):
        selected = run.plan(3, 1, 10000, ['tap'])
        source = {'path': 'fixture-source', 'sha256': 'd' * 64, 'bytes': 1}
        engine = {'runtimeId': 'runtime-fixture', 'payloadId': 'payload-fixture', 'schemaHash': 'a' * 64}
        device = {'deviceId': 'device-fixture', 'platformIdentityRef': 'fixture:physical', 'platform': 'ios',
                  'kind': 'simulator', 'osVersion': 'fixture-27', 'architectures': ['arm64']}
        metadata = {'label': 'fixture-not-device', 'workspace': {'workspaceId': 'workspace-fixture'},
                    'plan': selected, 'devicesBefore': [device], 'engineBefore': engine, 'engineAfter': engine,
                    'nativeIdentity': {'sourceHash': 'b' * 64, 'schemaHash': 'c' * 64},
                    'targetAppId': 'dev.vilox.lab', 'nativeBuildProof': source, 'appPackages': [source],
                    'entrySource': source, 'benchmarkSource': source, 'labHelper': source,
                    'attributionReceipts': [source], 'sampleEvidence': [], 'timingBoundary': 'fixture-SDK'}
        report = {'sealedAt': 'fixture-sealed', 'workspaceId': 'workspace-fixture',
                  'run': {'runId': 'run-fixture', 'definitionHash': 'def-fixture', 'verdict': {'exitCode': 1}},
                  'definition': {'manifest': [{'testId': 'test-fixture', 'title': 'bench.tap'}]},
                  'attempts': [{'attemptId': 'attempt-fixture', 'testId': 'test-fixture', 'deviceId': 'device-fixture',
                                'attachments': [], 'verdict': {'headline': 'fail', 'exitCode': 1}}],
                  'evidenceManifest': [], 'nativeInputs': []}
        for phase, index, status, latency in [('warmup', 0, 'passed', 5), ('measured', 0, 'passed', 10),
                                               ('measured', 1, 'failed', 500)]:
            sample = {'version': selected['version'], 'metric': 'tap', 'phase': phase, 'index': index,
                      'deviceId': 'device-fixture', 'clock': 'node:perf_hooks.performance', 'timeOriginMs': 1,
                      'startMs': index, 'operationMs': latency, 'validationMs': 2, 'status': status}
            raw = encoded(sample)
            evidence_id = 'ev-' + phase + str(index)
            path = directory / (evidence_id + '.json')
            path.write_bytes(raw)
            digest = hashlib.sha256(raw).hexdigest()
            name = f'bench-v1/tap/{phase}/{index}.json'
            report['evidenceManifest'].append({'evidenceId': evidence_id, 'hash': digest, 'size': str(len(raw)),
                'workspaceId': 'workspace-fixture', 'availability': 'available', 'truncated': False})
            report['attempts'][0]['attachments'].append({'evidenceId': evidence_id, 'name': name,
                                                       'contentType': 'application/json'})
            metadata['sampleEvidence'].append({'attemptId': 'attempt-fixture', 'name': name,
                'evidenceId': evidence_id, 'sha256': digest, 'path': str(path)})
        lifecycle = {'lifecycle': {'state': 'closed', 'run': {'runId': 'run-fixture', 'definitionHash': 'def-fixture'}}}
        for filename, value in [('metadata.json', metadata), ('report.json', seal(report)), ('lifecycle.json', lifecycle)]:
            (directory / filename).write_bytes(encoded(value))
        return metadata, report

    def test_explicit_plan_and_nearest_rank(self):
        for values in [(0, 0, 100, ['tap']), (1, -1, 100, ['tap']), (True, 0, 100, ['tap']),
                       (1, 0, 86400001, ['tap']), (1, 0, 100, ['tap', 'tap']), (1, 0, 100, [])]:
            with self.assertRaises(ValueError):
                run.plan(*values)
        self.assertEqual(analyze.distribution(list(range(1, 21)))['p95Ms'], 19)
        self.assertIsNone(analyze.distribution([])['p50Ms'])

    def test_failed_and_missing_samples_never_become_success(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            self.fixture(directory)
            result = analyze.analyze(directory)
            group = result['groups'][0]
            self.assertEqual((group['planned'], group['observed'], group['passed'], group['failed'], group['missing']),
                             (3, 2, 1, 1, 1))
            self.assertEqual(group['failureRateAmongObserved'], .5)
            self.assertEqual(group['successfulOperationLatency']['p95Ms'], 10)
            self.assertEqual(group['allObservedOperationLatency']['p95Ms'], 500)
            comparison = analyze.compare(result, result)
            self.assertFalse(comparison['comparable'])
            self.assertEqual(comparison['ratios'], [])

    def test_comparison_requires_same_device_app_workload_and_complete_samples(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            self.fixture(directory)
            before = analyze.analyze(directory)
            before['verdict'] = {'exitCode': 0}
            group = before['groups'][0]
            group.update({'observed': 3, 'passed': 3, 'failed': 0, 'missing': 0})
            group['successfulOperationLatency'] = analyze.distribution([10, 20, 30])
            after = copy.deepcopy(before)
            after['groups'][0]['successfulOperationLatency'] = analyze.distribution([5, 10, 15])
            result = analyze.compare(before, after)
            self.assertTrue(result['comparable'])
            self.assertEqual(result['ratios'][0]['beforeOverAfterP50'], 2)
            for key in ('device', 'app', 'plan', 'helper'):
                changed = copy.deepcopy(after)
                if key == 'device':
                    changed['devices'][0]['osVersion'] = 'different-OS'
                elif key == 'app':
                    changed['appPackages'][0]['sha256'] = 'e' * 64
                elif key == 'plan':
                    changed['plan']['iterations'] += 1
                else:
                    changed['labHelper']['sha256'] = 'e' * 64
                self.assertFalse(analyze.compare(before, changed)['comparable'])

    def test_bytes_report_projection_and_duplicate_indices_rejected(self):
        with tempfile.TemporaryDirectory() as temporary:
            directory = Path(temporary)
            metadata, report = self.fixture(directory)
            sample_path = Path(metadata['sampleEvidence'][0]['path'])
            original = sample_path.read_bytes()
            sample_path.write_bytes(original + b' ')
            with self.assertRaisesRegex(ValueError, 'bytes'):
                analyze.analyze(directory)
            sample_path.write_bytes(original)
            original_report = (directory / 'report.json').read_bytes()
            changed = json.loads(original_report)
            changed['attempts'][0]['verdict']['exitCode'] = 0
            (directory / 'report.json').write_bytes(encoded(changed))
            with self.assertRaisesRegex(ValueError, 'sealed payload'):
                analyze.analyze(directory)
            (directory / 'report.json').write_bytes(original_report)
            metadata['sampleEvidence'].append(metadata['sampleEvidence'][0])
            (directory / 'metadata.json').write_bytes(encoded(metadata))
            with self.assertRaisesRegex(ValueError, 'duplicate'):
                analyze.analyze(directory)

    def test_real_prepare_driver_collect_freeze_run_export_and_route_closure(self):
        class Server(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                if self.path != '/qa/preparation':
                    self.send_error(404)
                    return
                raw = encoded({'instance': 'fixture-server'})
                self.send_response(200)
                self.send_header('Content-Length', str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def log_message(self, *args):
                pass

        server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Server)
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            origin = 'http://127.0.0.1:' + str(server.server_port)
            with tempfile.TemporaryDirectory() as temporary:
                directory = Path(temporary)
                selected = run.plan(3, 1, 10000, ['tap'])
                self.fixture(directory)
                exported_metadata = json.loads((directory / 'metadata.json').read_text())
                report = json.loads((directory / 'report.json').read_text())
                native_proof = directory / 'native-proof.json'
                native_proof.write_bytes(encoded({'identity': {'sourceHash': 'a' * 64, 'schemaHash': 'b' * 64}}))
                materials = directory / 'fixture-package-and-cli'
                materials.write_bytes(b'fixture file, not a real native package')

                class Engine:
                    workspace = 'workspace-fixture'

                    def __init__(self):
                        self.calls = []

                    def call(self, method, params, request_id=None):
                        self.calls.append((method, copy.deepcopy(params), request_id))
                        if method == 'workspace.list':
                            return [{'workspaceId': self.workspace, 'root': str(run.LAB),
                                     'apps': {platform: 'dev.vilox.lab' for platform in ('ios', 'android', 'harmony')}}]
                        if method in ('device.diagnostics', 'device.readiness'):
                            return {'deviceId': 'device-fixture', 'platform': 'ios', 'kind': 'simulator', 'fenced': False,
                                    'readiness': {'program': {'status': 'ready'}}}
                        if method == 'engine.status':
                            return {'runtimeId': 'fixture-runtime', 'payloadId': 'fixture-payload', 'schemaHash': 'c' * 64}
                        if method in ('device.route.create', 'device.route.close'):
                            return {'routeId': params['routeId'], 'deviceId': 'device-fixture', 'workspaceId': self.workspace,
                                    'hostOrigin': origin, 'deviceOrigin': origin, 'kind': 'direct',
                                    'state': 'closed' if method.endswith('close') else 'ready', 'proofRef': 'fixture-proof'}
                        if method in ('case.collect', 'case.freeze'):
                            if method == 'case.collect':
                                self.entry = run.LAB / params['entryPoints'][0]
                                self.config = params['config']
                            return {'definitionHash': 'def-fixture'}
                        if method == 'run.start':
                            return {**report['run'], 'workspaceId': self.workspace, 'deviceIds': ['device-fixture'], 'sealedAt': 'fixture-sealed'}
                        if method == 'report.get':
                            return report
                        if method == 'evidence.read':
                            item = next(item for item in report['evidenceManifest'] if item['evidenceId'] == params['evidenceId'])
                            sample = next(item for item in exported_metadata['sampleEvidence'] if item['evidenceId'] == params['evidenceId'])
                            return {'item': item, 'base64': base64.b64encode(Path(sample['path']).read_bytes()).decode()}
                        raise AssertionError('unexpected method: ' + method)

                engine = Engine()
                args = argparse.Namespace(output=directory / 'result', iterations=3, warmup=1, case_timeout_ms=10000,
                    metric=['tap'], label='fixture-local-only', device='device-fixture', cli=materials,
                    native_proof=native_proof, app_package=materials, attribution_receipt=[materials],
                    host_origin=origin, lan_origin=[], device_port=[], settle_timeout=1)
                try:
                    self.assertEqual(run.execute(args, engine), 1)
                    summary = json.loads((args.output / 'summary.json').read_text())
                    self.assertEqual(summary['groups'][0]['failed'], 1)
                    self.assertEqual(summary['groups'][0]['missing'], 1)
                    self.assertEqual(engine.config['nativeBenchmark'], selected)
                    self.assertEqual([method for method, _, _ in engine.calls].count('run.start'), 1)
                    self.assertEqual([method for method, _, _ in engine.calls].count('case.freeze'), 1)
                    self.assertEqual([method for method, _, _ in engine.calls].count('device.route.close'), 1)
                    self.assertNotIn('run.cancel', [method for method, _, _ in engine.calls])
                    self.assertEqual(json.loads((args.output / 'lifecycle.json').read_text())['lifecycle']['state'], 'closed')
                finally:
                    if hasattr(engine, 'entry'):
                        engine.entry.unlink(missing_ok=True)
                        engine.entry.parent.rmdir()
        finally:
            server.shutdown()
            server.server_close()
            thread.join()


if __name__ == '__main__':
    unittest.main()
