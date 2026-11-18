"""Local protocol/lifecycle fixtures; no Engine runtime or device is contacted."""
import importlib.util
import json
import os
from pathlib import Path
import signal
import socketserver
import subprocess
import sys
import tempfile
import threading
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from unittest.mock import patch

SOURCE = Path(__file__).resolve().parents[2] / 'prepare.py'
spec = importlib.util.spec_from_file_location('lab_prepare', SOURCE)
prepare = importlib.util.module_from_spec(spec)
spec.loader.exec_module(prepare)


class Fixture:
    def __init__(self, directory):
        self.calls, self.routes = [], {}
        self.mode = ''
        self.run = None
        self.start_request = None
        self.start_response_error = None
        self.start_ledger_error = None
        self.start_ledger_pending = False
        self.closed_before_sealed = []
        self.started = threading.Event()
        self.instance = 'actual-http-process'
        self.devices = {'a': {'deviceId': 'a', 'platform': 'android', 'kind': 'physical'},
                        'h': {'deviceId': 'h', 'platform': 'harmony', 'kind': 'physical'},
                        'i': {'deviceId': 'i', 'platform': 'ios', 'kind': 'simulator'},
                        'physical': {'deviceId': 'physical', 'platform': 'ios', 'kind': 'physical'}}
        fixture = self

        class Backend(BaseHTTPRequestHandler):
            def do_GET(self):
                if fixture.mode == 'redirect-host':
                    self.send_response(302)
                    self.send_header('Location', '/not-the-preparation')
                    self.end_headers()
                    return
                data = json.dumps({'instance': fixture.instance}).encode()
                self.send_response(200)
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *_args):
                pass

        self.backend = ThreadingHTTPServer(('127.0.0.1', 0), Backend)
        self.origin = f'http://127.0.0.1:{self.backend.server_port}'
        self.backend_thread = threading.Thread(target=self.backend.serve_forever, daemon=True)
        self.backend_thread.start()

        class RPC(BaseHTTPRequestHandler):
            def do_POST(self):
                request = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
                fixture.calls.append(request)
                method, params = request['method'], request['params']
                error = None
                if method == 'device.readiness':
                    result = fixture.devices.get(params['deviceId'])
                    if result is None:
                        error = 'NOT_FOUND'
                elif method == 'device.route.create':
                    endpoint = params['hostOrigin'] if params['kind'] == 'direct' else f"http://127.0.0.1:{params.get('devicePort', 49152)}"
                    result = {'routeId': params['routeId'], 'workspaceId': request['workspaceId'],
                              'deviceId': params['deviceId'], 'hostOrigin': params['hostOrigin'],
                              'deviceOrigin': endpoint, 'kind': params['kind'], 'state': 'ready',
                              'proofRef': 'fixture-carrier-receipt:' + params['routeId']}
                    fixture.routes[params['routeId']] = result
                    if fixture.mode == 'unknown-create':
                        self.close_connection = True
                        return
                    if fixture.mode == 'wrong-owner':
                        result = {**result, 'routeId': 'neighbor-route'}
                elif method == 'device.route.close':
                    if fixture.run and not fixture.run.get('sealedAt'):
                        fixture.closed_before_sealed.append(params['routeId'])
                    result = fixture.routes.get(params['routeId'])
                    if result is None:
                        error = 'NOT_FOUND'
                    else:
                        result['state'] = 'unresolved' if fixture.mode == 'unknown-close-present' else 'closed'
                        if fixture.mode.startswith('unknown-close'):
                            self.close_connection = True
                            return
                elif method == 'device.route.get':
                    result = fixture.routes.get(params['routeId'])
                    if result is None:
                        error = 'NOT_FOUND'
                elif method == 'run.start':
                    fixture.start_request = request['requestId']
                    if fixture.mode in ('start-refused', 'unknown-start-refused'):
                        result = None
                        fixture.start_ledger_error = {'code': 'NOT_FOUND'}
                        error = 'NOT_FOUND'
                    else:
                        result = {'runId': 'exact-owned-run', 'workspaceId': request['workspaceId'],
                                  'definitionHash': params['definitionHash'], 'deviceIds': params['deviceIds'],
                                  'verdict': {'exitCode': 0}}
                        if fixture.mode not in ('active-run', 'unknown-start-complete', 'unknown-start-pending', 'cancel-unknown-active', 'cancel-unknown-settled') and not fixture.start_response_error:
                            result['sealedAt'] = 'fixture-sealed'
                        fixture.run = result
                        fixture.started.set()
                        if fixture.start_response_error:
                            error = fixture.start_response_error
                    if fixture.mode.startswith('unknown-start'):
                        self.close_connection = True
                        return
                elif method == 'request.status':
                    assert params == {'method': 'run.start', 'requestId': fixture.start_request}
                    if fixture.mode == 'unknown-start-pending' or fixture.start_ledger_pending:
                        result = {'status': 'pending', 'result': None}
                    elif fixture.start_ledger_error is not None:
                        result = {'status': 'complete', 'result': {'error': fixture.start_ledger_error}}
                    else:
                        result = {'status': 'complete', 'result': {'result': fixture.run}}
                elif method == 'run.status':
                    assert params['runId'] == fixture.run['runId']
                    result = fixture.run
                elif method == 'run.cancel':
                    assert params['runId'] == fixture.run['runId']
                    if fixture.mode != 'cancel-unknown-active':
                        fixture.run['sealedAt'] = 'fixture-cancelled-sealed'
                    result = fixture.run
                    if fixture.mode.startswith('cancel-unknown'):
                        self.close_connection = True
                        return
                elif method == 'case.collect':
                    result = {'definitionHash': 'frozen-fixture-definition'}
                elif method == 'case.freeze':
                    result = {'definitionHash': 'another-definition' if fixture.mode == 'freeze-mismatch' else params['collectionId']}
                else:
                    raise AssertionError(method)
                response = {'error': {'code': error}} if error else {'result': result}
                encoded = json.dumps(response).encode()
                self.send_response(200)
                self.send_header('Content-Length', str(len(encoded)))
                self.end_headers()
                self.wfile.write(encoded)

            def log_message(self, *_args):
                pass

        class UnixServer(socketserver.ThreadingMixIn, socketserver.UnixStreamServer):
            daemon_threads = True
        self.socket = str(directory / 'engine.operator')
        self.rpc = UnixServer(self.socket, RPC)
        self.rpc_thread = threading.Thread(target=self.rpc.serve_forever, daemon=True)
        self.rpc_thread.start()
        self.engine = prepare.Engine(self.socket, 'workspace')

    def stop(self):
        self.rpc.shutdown()
        self.backend.shutdown()
        self.rpc.server_close()
        self.backend.server_close()
        self.rpc_thread.join()
        self.backend_thread.join()

    def methods(self, method):
        return [request for request in self.calls if request['method'] == method]


class PreparationTests(unittest.TestCase):
    def setUp(self):
        self.directory_context = tempfile.TemporaryDirectory(prefix='lab-routes-')
        self.directory = Path(self.directory_context.name)
        self.fixture = Fixture(self.directory)
        self.output = self.directory / 'prepared.json'

    def tearDown(self):
        self.fixture.stop()
        self.assertFalse(self.fixture.closed_before_sealed, 'routes were retired while the formal run remained active')
        self.directory_context.cleanup()

    def run_prepared(self, devices=None, consumer=lambda *_: 0, **kwargs):
        return prepare.prepared(self.fixture.engine, self.fixture.origin, devices or ['a'],
                                kwargs.pop('lan_origins', {}), kwargs.pop('device_ports', {}),
                                self.output, consumer, **kwargs)

    def receipt(self):
        return json.loads(self.output.read_text())

    def test_actual_http_instance_and_unix_rpc_own_all_routes_until_consumer_exits(self):
        def consume(path, config, _receipt):
            self.assertEqual(path, self.output)
            self.assertEqual(config['labPreparation']['serverInstance'], self.fixture.instance)
            self.assertEqual(set(config['labPreparation']['devices']), {'a', 'h', 'i'})
            self.assertFalse(self.fixture.methods('device.route.close'))
            for value in config['labPreparation']['devices'].values():
                self.assertEqual(self.fixture.routes[value['routeId']]['state'], 'ready')
                self.assertTrue(value['proofRef'])
            return 17
        self.assertEqual(self.run_prepared(['a', 'h', 'i'], consume), 17)
        self.assertEqual(len(self.fixture.methods('device.route.create')), 3)
        self.assertEqual(len(self.fixture.methods('device.route.close')), 3)
        self.assertEqual(self.receipt()['lifecycle']['state'], 'closed')
        for request in self.fixture.calls:
            self.assertEqual(request['workspaceId'], 'workspace')
            self.assertRegex(request['requestId'], r'^\d+:[0-9a-f]{32}$')

    def test_failed_neighbor_stops_consumption_and_closes_only_created_owner(self):
        with self.assertRaisesRegex(prepare.RPCError, 'NOT_FOUND'):
            self.run_prepared(['a', 'missing'], lambda *_: self.fail('invalid route reached consumer'))
        creates, closes = self.fixture.methods('device.route.create'), self.fixture.methods('device.route.close')
        self.assertEqual(len(creates), 1)
        self.assertEqual(len(closes), 1)
        self.assertEqual(creates[0]['params']['routeId'], closes[0]['params']['routeId'])
        self.assertEqual(self.receipt()['lifecycle']['state'], 'closed')

    def test_cancelled_consumer_finally_closes_each_owned_route(self):
        def cancelled(*_):
            raise KeyboardInterrupt()
        with self.assertRaises(KeyboardInterrupt):
            self.run_prepared(['a', 'h'], cancelled)
        self.assertEqual(len(self.fixture.methods('device.route.close')), 2)
        self.assertEqual(self.receipt()['lifecycle']['state'], 'closed')

    def run_suite(self, **kwargs):
        return self.run_prepared(consumer=lambda path, config, receipt:
                                prepare.collect_and_run(self.fixture.engine, ['forms.vilox.ts'],
                                                        ['a'], path, config, receipt), **kwargs)

    def test_exact_collected_and_frozen_definition_starts_one_formal_engine_run(self):
        self.assertEqual(self.run_suite(), 0)
        collect = self.fixture.methods('case.collect')[0]['params']
        self.assertEqual(collect['entryPoints'], ['forms.vilox.ts'])
        self.assertEqual(collect['config'], self.receipt()['collectionConfig'])
        self.assertEqual(self.fixture.methods('case.freeze')[0]['params'], {'collectionId': 'frozen-fixture-definition'})
        start = self.fixture.methods('run.start')
        self.assertEqual(len(start), 1)
        self.assertEqual(start[0]['params'], {'definitionHash': 'frozen-fixture-definition', 'deviceIds': ['a']})
        self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'sealed')
        self.assertEqual(self.receipt()['lifecycle']['state'], 'closed')
        self.assertFalse(self.fixture.methods('run.cancel'))

    def test_freeze_mismatch_does_not_start_run_and_closes_prepared_route(self):
        self.fixture.mode = 'freeze-mismatch'
        with self.assertRaisesRegex(ValueError, 'exact prepared Lab definition'):
            self.run_suite()
        self.assertFalse(self.fixture.methods('run.start'))
        self.assertEqual(len(self.fixture.methods('device.route.close')), 1)

    def test_failed_start_intent_persistence_dispatches_no_run_and_closes_routes(self):
        real_write = prepare.write_receipt
        def write(path, receipt):
            if receipt['lifecycle'].get('run', {}).get('state') == 'starting':
                raise OSError('start journal unavailable')
            return real_write(path, receipt)
        with patch.object(prepare, 'write_receipt', write):
            with self.assertRaisesRegex(OSError, 'start journal unavailable'):
                self.run_suite()
        self.assertFalse(self.fixture.methods('run.start'))
        self.assertEqual(len(self.fixture.methods('device.route.close')), 1)
        self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'not_started')

    def test_confirmed_start_refusal_closes_routes_without_cancel_or_unknown_query(self):
        self.fixture.mode = 'start-refused'
        with self.assertRaises(prepare.RPCError) as failure:
            self.run_suite()
        self.assertEqual(failure.exception.code, 'NOT_FOUND')
        self.assertFalse(failure.exception.unknown)
        self.assertEqual(len(self.fixture.methods('run.start')), 1)
        self.assertFalse(self.fixture.methods('request.status'))
        self.assertFalse(self.fixture.methods('run.cancel'))
        self.assertEqual(len(self.fixture.methods('device.route.close')), 1)
        self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'start_rejected')
        self.assertEqual(self.receipt()['lifecycle']['run']['startError'], 'NOT_FOUND')
        self.assertEqual(self.receipt()['lifecycle']['state'], 'closed')

    def test_lost_start_response_with_confirmed_ledger_refusal_closes_routes(self):
        self.fixture.mode = 'unknown-start-refused'
        with self.assertRaises(prepare.RPCError) as failure:
            self.run_suite()
        self.assertEqual(failure.exception.code, 'NOT_FOUND')
        self.assertFalse(failure.exception.unknown)
        self.assertEqual(len(self.fixture.methods('run.start')), 1)
        self.assertEqual(len(self.fixture.methods('request.status')), 1)
        self.assertFalse(self.fixture.methods('run.cancel'))
        self.assertEqual(len(self.fixture.methods('device.route.close')), 1)
        self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'start_rejected')
        self.assertEqual(self.receipt()['lifecycle']['run']['startError'], 'NOT_FOUND')
        self.assertEqual(self.receipt()['lifecycle']['state'], 'closed')

    def test_post_dispatch_rpc_errors_remain_unknown_and_retain_routes(self):
        for code in prepare.UNKNOWN_RPC_CODES:
            with self.subTest(code=code):
                self.output = self.directory / (code + '.json')
                self.fixture.calls.clear()
                self.fixture.start_response_error = code
                self.fixture.start_ledger_pending = True
                with self.assertRaisesRegex(RuntimeError, 'LAB_RUN_UNSETTLED'):
                    self.run_suite()
                self.assertEqual(len(self.fixture.methods('run.start')), 1)
                self.assertEqual(len(self.fixture.methods('request.status')), 1)
                self.assertFalse(self.fixture.methods('run.cancel'))
                self.assertFalse(self.fixture.methods('device.route.close'))
                self.assertEqual(self.receipt()['lifecycle']['state'], 'unresolved')
                self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'starting')
                self.assertEqual(self.receipt()['lifecycle']['run']['startError'], code)

    def test_ledger_unknown_or_malformed_error_does_not_prove_start_refusal(self):
        for index, error in enumerate([*({'code': code} for code in prepare.UNKNOWN_RPC_CODES), {'code': ''}, {'code': 42}]):
            with self.subTest(error=error):
                self.output = self.directory / ('ledger-error-' + str(index) + '.json')
                self.fixture.calls.clear()
                self.fixture.mode = 'unknown-start-complete'
                self.fixture.start_ledger_error = error
                with self.assertRaisesRegex(RuntimeError, 'LAB_RUN_UNSETTLED'):
                    self.run_suite()
                self.assertEqual(len(self.fixture.methods('run.start')), 1)
                self.assertEqual(len(self.fixture.methods('request.status')), 1)
                self.assertFalse(self.fixture.methods('run.cancel'))
                self.assertFalse(self.fixture.methods('device.route.close'))
                self.assertEqual(self.receipt()['lifecycle']['state'], 'unresolved')
                self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'starting')

    def test_unknown_start_is_read_once_never_replayed_and_exact_run_is_settled(self):
        self.fixture.mode = 'unknown-start-complete'
        with self.assertRaises(prepare.RPCError):
            self.run_suite()
        self.assertEqual(len(self.fixture.methods('run.start')), 1)
        self.assertEqual(len(self.fixture.methods('request.status')), 1)
        self.assertEqual(len(self.fixture.methods('run.cancel')), 1)
        self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'sealed')
        self.assertEqual(len(self.fixture.methods('device.route.close')), 1)
        methods = [request['method'] for request in self.fixture.calls]
        self.assertLess(methods.index('run.status'), methods.index('device.route.close'))

    def test_pending_unknown_start_retains_locator_and_all_route_closures(self):
        self.fixture.mode = 'unknown-start-pending'
        with self.assertRaisesRegex(RuntimeError, 'LAB_RUN_UNSETTLED'):
            self.run_suite()
        self.assertEqual(len(self.fixture.methods('run.start')), 1)
        self.assertEqual(len(self.fixture.methods('request.status')), 1)
        self.assertFalse(self.fixture.methods('run.cancel'))
        self.assertFalse(self.fixture.methods('device.route.close'))
        self.assertEqual(self.receipt()['lifecycle']['state'], 'unresolved')
        self.assertEqual(self.receipt()['lifecycle']['run']['startRequestId'], self.fixture.start_request)
        self.assertTrue(all(route['state'] == 'ready' for route in self.fixture.routes.values()))

    def test_lost_cancel_is_never_replayed_and_only_sealed_run_releases_routes(self):
        for mode, sealed in [('cancel-unknown-settled', True), ('cancel-unknown-active', False)]:
            with self.subTest(mode=mode):
                self.fixture.mode = mode
                self.output = self.directory / (mode + '.json')
                self.fixture.calls.clear()
                with patch.object(prepare.time, 'sleep', side_effect=InterruptedError('caller cancelled')):
                    expected = InterruptedError if sealed else RuntimeError
                    with self.assertRaises(expected):
                        self.run_suite(settle_timeout=0)
                self.assertEqual(len(self.fixture.methods('run.cancel')), 1)
                self.assertEqual(len(self.fixture.methods('device.route.close')), 1 if sealed else 0)
                self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'sealed' if sealed else 'cancel_pending')

    def test_unknown_create_is_not_replayed_and_exact_id_is_closed_by_engine(self):
        self.fixture.mode = 'unknown-create'
        with self.assertRaisesRegex(prepare.RPCError, 'LAB_ENGINE_RPC_UNCONFIRMED'):
            self.run_prepared(consumer=lambda *_: self.fail('unknown preparation reached consumer'))
        self.assertEqual(len(self.fixture.methods('device.route.create')), 1)
        self.assertEqual(len(self.fixture.methods('device.route.close')), 1)
        intent = self.receipt()['lifecycle']['routes'][0]
        self.assertEqual(intent['create'], 'unknown')
        self.assertEqual(intent['route']['state'], 'closed')

    def test_unknown_close_is_queried_once_and_never_resends_remove(self):
        for mode, closed in [('unknown-close-absent', True), ('unknown-close-present', False)]:
            with self.subTest(mode=mode):
                self.fixture.mode = mode
                self.output = self.directory / (mode + '.json')
                if closed:
                    self.run_prepared()
                else:
                    with self.assertRaisesRegex(RuntimeError, 'LAB_ROUTE_CLOSURE_UNCONFIRMED'):
                        self.run_prepared()
                creates = self.fixture.methods('device.route.create')
                route_id = creates[-1]['params']['routeId']
                self.assertEqual(sum(call['params']['routeId'] == route_id for call in self.fixture.methods('device.route.close')), 1)
                self.assertEqual(sum(call['params']['routeId'] == route_id for call in self.fixture.methods('device.route.get')), 1)
                self.assertEqual(self.receipt()['lifecycle']['state'], 'closed' if closed else 'unresolved')

    def test_wrong_route_identity_never_becomes_launch_configuration(self):
        self.fixture.routes['neighbor-route'] = {'state': 'ready'}
        self.fixture.mode = 'wrong-owner'
        with self.assertRaisesRegex(ValueError, 'exact ready route owner'):
            self.run_prepared(consumer=lambda *_: self.fail('wrong owner reached consumer'))
        self.assertEqual(self.fixture.routes['neighbor-route']['state'], 'ready')
        self.assertNotEqual(self.fixture.methods('device.route.close')[0]['params']['routeId'], 'neighbor-route')

    def test_physical_ios_requires_explicit_nonloopback_lan_and_same_process(self):
        with self.assertRaisesRegex(ValueError, 'explicit LAN'):
            self.run_prepared(['physical'])
        self.output = self.directory / 'lan.json'
        with self.assertRaisesRegex(ValueError, 'different Lab server'):
            self.run_prepared(['physical'], lan_origins={'physical': 'https://192.0.2.1:49321'},
                              read_instance=lambda address: self.fixture.instance if address == self.fixture.origin else 'other')
        self.assertFalse(self.fixture.methods('device.route.create'))

    def test_server_process_replacement_during_setup_prevents_consumer_and_closes(self):
        def instance(_address):
            return 'replacement' if self.fixture.methods('device.route.create') else 'original'
        with self.assertRaisesRegex(ValueError, 'process changed'):
            self.run_prepared(read_instance=instance, consumer=lambda *_: self.fail('replaced server reached consumer'))
        self.assertEqual(len(self.fixture.methods('device.route.close')), 1)

    def test_redirecting_preparation_endpoint_is_not_an_instance_receipt(self):
        self.fixture.mode = 'redirect-host'
        with self.assertRaises(Exception) as failure:
            self.run_prepared()
        self.assertIn('302', str(failure.exception))
        self.assertFalse(self.fixture.methods('device.route.create'))

    def test_existing_output_is_never_overwritten(self):
        self.output.write_text('earlier-owner-proof')
        with self.assertRaisesRegex(ValueError, 'already exists'):
            self.run_prepared()
        self.assertEqual(self.output.read_text(), 'earlier-owner-proof')
        self.assertFalse(self.fixture.methods('device.route.create'))

    def test_receipt_write_failure_does_not_skip_cleanup_of_neighbors(self):
        real_write = prepare.write_receipt
        def write(path, receipt):
            if any(value.get('close') for value in receipt['lifecycle']['routes']):
                raise OSError('local disk unavailable')
            return real_write(path, receipt)
        with patch.object(prepare, 'write_receipt', write):
            with self.assertRaisesRegex(RuntimeError, 'CLOSURE_UNCONFIRMED'):
                self.run_prepared(['a', 'h'])
        self.assertEqual(len(self.fixture.methods('device.route.close')), 2)
        self.assertTrue(all(route['state'] == 'closed' for route in self.fixture.routes.values()))

    def test_real_sigterm_settles_owned_engine_run_before_closing_routes(self):
        self.fixture.mode = 'active-run'
        process = subprocess.Popen([sys.executable, str(SOURCE), '--engine-socket', self.fixture.socket,
                                    '--workspace', 'workspace', '--host-origin', self.fixture.origin,
                                    '--device', 'a', '--output', str(self.output), '--entry-point', 'forms.vilox.ts'],
                                   stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, start_new_session=True)
        try:
            self.assertTrue(self.fixture.started.wait(5), 'formal Engine run did not start')
            process.send_signal(signal.SIGTERM)
            _stdout, stderr = process.communicate(timeout=5)
            self.assertEqual(process.returncode, 1, stderr)
            self.assertEqual(len(self.fixture.methods('run.start')), 1)
            self.assertEqual(len(self.fixture.methods('run.cancel')), 1)
            self.assertEqual(len(self.fixture.methods('device.route.close')), 1)
            self.assertEqual(self.receipt()['lifecycle']['state'], 'closed')
            self.assertEqual(self.receipt()['lifecycle']['run']['state'], 'sealed')
            methods = [request['method'] for request in self.fixture.calls]
            self.assertLess(methods.index('run.status'), methods.index('device.route.close'))
        finally:
            if process.poll() is None:
                process.kill()
                process.wait()
            process.stdout.close()
            process.stderr.close()


if __name__ == '__main__':
    unittest.main()
