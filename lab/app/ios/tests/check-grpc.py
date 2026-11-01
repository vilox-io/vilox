#!/usr/bin/env python3
"""Run the production NIO gRPC adapter against actual loopback HTTP/2 peers.

macOS protocol acceptance, not an iOS-device run. A real Go Lab fixture issues
one ephemeral CA; production clients verify its chain and exact hostname.
"""
import json
import importlib.util
import os
from pathlib import Path
import shutil
import ssl
import subprocess
import tempfile

here = Path(__file__).resolve().parent
package = here.parent / 'Networking'
package_lock = json.loads((package / 'Package.resolved').read_text())['pins']
app_lock = json.loads((here.parent / 'ViloxLab.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved').read_text())['pins']
assert package_lock == app_lock, 'standalone and Xcode SPM pins differ'
with tempfile.TemporaryDirectory(prefix='vilox-grpc-') as directory:
    directory = Path(directory)
    server_binary = directory / 'lab-server'
    subprocess.run(['go', 'build', '-o', str(server_binary), '.'], cwd=here.parents[2] / 'server', check=True)
    server = subprocess.Popen([str(server_binary), '--addr', '127.0.0.1:0', '--fixture-tls-addr', '127.0.0.1:0',
        '--fixture-tls-directory', str(directory / 'material'), '--fixture-tls-ip', '127.0.0.1'], stdout=subprocess.PIPE, text=True)
    peer = None
    try:
        fixture = json.loads(server.stdout.readline())
        spec = importlib.util.spec_from_file_location('production_lab_preparation', here.parents[2] / 'prepare.py')
        preparation = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(preparation)
        fixture_path = directory / 'material/receipt.json'
        live, context, receipt_hash = preparation.read_tls_fixture(fixture_path, fixture['httpOrigins'][0], fixture['instance'])
        assert preparation.probe_tls_fixture(live, context, fixture['httpOrigins'][0]) == fixture['tlsOrigins'][0]

        class EngineFixture:
            workspace = 'fixture-workspace'
            def __init__(self, allowed_tls=True):
                self.calls = []
                self.allowed_tls = allowed_tls
            def call(self, method, params, request_id=None):
                self.calls.append(method)
                if method == 'workspace.list':
                    return [{'workspaceId': self.workspace, 'backendOrigins': fixture['httpOrigins'] +
                             (fixture['tlsOrigins'] if self.allowed_tls else [])}]
                if method == 'device.readiness':
                    return {'deviceId': 'explicit-ios', 'platform': 'ios', 'kind': 'simulator'}
                if method in ('device.route.create', 'device.route.close'):
                    return {'routeId': params['routeId'], 'workspaceId': self.workspace, 'deviceId': 'explicit-ios',
                            'hostOrigin': fixture['httpOrigins'][0], 'deviceOrigin': fixture['httpOrigins'][0],
                            'kind': 'direct', 'proofRef': 'fixture-route-proof',
                            'state': 'closed' if method.endswith('close') else 'ready'}
                raise AssertionError('unexpected preparation operation: ' + method)

        engine = EngineFixture()
        def consume(path, config, receipt):
            assert config['labPreparation']['devices']['explicit-ios']['deviceOrigin'] == fixture['httpOrigins'][0]
            assert config['tlsFixture']['devices']['explicit-ios']['origin'] == fixture['tlsOrigins'][0]
            assert config['tlsFixture']['instance'] == fixture['instance']
            assert config['tlsFixture']['receiptSha256'] == receipt_hash
            return 0
        preparation.prepared(engine, fixture['httpOrigins'][0], ['explicit-ios'], {}, {}, directory / 'prepared.json',
                             consume, tls_fixture_receipt=fixture_path)
        assert engine.calls.count('device.route.create') == engine.calls.count('device.route.close') == 1
        denied = EngineFixture(allowed_tls=False)
        try:
            preparation.prepared(denied, fixture['httpOrigins'][0], ['explicit-ios'], {}, {}, directory / 'denied.json',
                                 consume, tls_fixture_receipt=fixture_path)
            raise AssertionError('unauthorized TLS origin accepted')
        except ValueError as error:
            assert 'authorized' in str(error)
        assert 'device.route.create' not in denied.calls
        subprocess.run([shutil.which('node'), str(here / 'check-fixture-launch.mjs'),
                        str(directory / 'material/receipt.json')], check=True)
        # A different real CA for the negative chain test, never installed.
        other = subprocess.Popen([str(server_binary), '--addr', '127.0.0.1:0', '--fixture-tls-addr', '127.0.0.1:0',
            '--fixture-tls-directory', str(directory / 'other'), '--fixture-tls-ip', '127.0.0.1'], stdout=subprocess.PIPE, text=True)
        try:
            other_fixture = json.loads(other.stdout.readline())
        finally:
            other.terminate()
            other.wait(timeout=10)
        wrong_context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        wrong_context.load_verify_locations(cafile=str(directory / 'other/ca.pem'))
        try:
            preparation.probe_tls_fixture(fixture, wrong_context, fixture['httpOrigins'][0])
            raise AssertionError('wrong fixture CA accepted')
        except ssl.SSLCertVerificationError:
            pass
        wrong_leaf = dict(fixture, leafSha256='0' * 64)
        try:
            preparation.probe_tls_fixture(wrong_leaf, context, fixture['httpOrigins'][0])
            raise AssertionError('wrong leaf receipt accepted')
        except ValueError as error:
            assert 'certificate' in str(error)
        print('Production TLS preparation: explicit frozen origins/CA, wrong CA/leaf rejection, authorization before route effects: passed.', flush=True)
        key, cert = directory / 'material/server-key.pem', directory / 'material/server.pem'
        peer = subprocess.Popen([shutil.which('node'), str(here / 'grpc-peer.cjs'), str(key), str(cert)],
                                stdout=subprocess.PIPE, text=True)
        ports = json.loads(peer.stdout.readline())
        print('Real loopback HTTP/2 peers:', ports, 'fixture:', {key: fixture[key] for key in ('instance', 'pid', 'caSha256', 'httpOrigins', 'tlsOrigins')}, flush=True)
        env = dict(os.environ, LAB_GRPC_TEST_ORIGIN=ports['origin'], LAB_GRPC_TEST_TLS=ports['tls'],
            LAB_GRPC_TEST_CA_FILE=str(directory / 'material/ca.der'), LAB_GRPC_TEST_CA_HASH=fixture['caSha256'],
            LAB_GRPC_TEST_WRONG_CA_FILE=str(directory / 'other/ca.der'), LAB_GRPC_TEST_WRONG_CA_HASH=other_fixture['caSha256'],
            LAB_GRPC_TEST_BACKEND_HTTP=fixture['httpOrigins'][0], LAB_GRPC_TEST_BACKEND_TLS=fixture['tlsOrigins'][0],
            LAB_GRPC_TEST_BACKEND_INSTANCE=fixture['instance'])
        subprocess.run(['swift', 'test', '--package-path', str(package), '--force-resolved-versions'], env=env, check=True)
    finally:
        if peer is not None:
            peer.terminate()
            peer.wait(timeout=10)
        server.terminate()
        server.wait(timeout=10)
