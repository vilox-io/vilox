#!/usr/bin/env python3
"""Run the production NIO gRPC adapter against actual loopback HTTP/2 peers.

macOS protocol acceptance, not an iOS-device run. A real Go Lab fixture issues
one ephemeral CA; production clients verify its chain and exact hostname.
"""
import base64
import hashlib
import http.client
import json
import os
from pathlib import Path
import shutil
import ssl
import subprocess
import tempfile
from urllib.parse import urlsplit


def fixture_context(fixture):
    certificate = base64.b64decode(fixture['caDerBase64'], validate=True)
    if not certificate or hashlib.sha256(certificate).hexdigest() != fixture['caSha256']:
        raise ValueError('TLS fixture CA hash mismatch')
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    context.check_hostname = True
    context.verify_mode = ssl.CERT_REQUIRED
    context.load_verify_locations(cadata=ssl.DER_cert_to_PEM_cert(certificate))
    if context.get_ca_certs(binary_form=True) != [certificate]:
        raise ValueError('TLS fixture anchor must be one complete CA certificate')
    return context


def probe_tls_fixture(fixture, context, control_origin):
    if control_origin not in fixture['httpOrigins']:
        raise ValueError('TLS fixture control origin is not explicit in the receipt')
    matching = [entry for entry in fixture['tlsOrigins']
                if urlsplit(entry).hostname == urlsplit(control_origin).hostname]
    if len(matching) != 1:
        raise ValueError('TLS fixture requires one explicit endpoint for this control host')
    endpoint = matching[0]
    parsed = urlsplit(endpoint)
    connection = http.client.HTTPSConnection(parsed.hostname, parsed.port or 443, context=context, timeout=10)
    try:
        connection.request('GET', '/qa/preparation')
        peer = connection.sock.getpeercert(binary_form=True)
        response = connection.getresponse()
        value = json.loads(response.read())
        if (response.status != 200 or hashlib.sha256(peer).hexdigest() != fixture['leafSha256']
                or value.get('instance') != fixture['instance'] or value.get('tlsFixture') != fixture):
            raise ValueError('TLS fixture live certificate/server identity mismatch')
    finally:
        connection.close()
    return endpoint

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
        context = fixture_context(fixture)
        assert probe_tls_fixture(fixture, context, fixture['httpOrigins'][0]) == fixture['tlsOrigins'][0]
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
            probe_tls_fixture(fixture, wrong_context, fixture['httpOrigins'][0])
            raise AssertionError('wrong fixture CA accepted')
        except ssl.SSLCertVerificationError:
            pass
        wrong_leaf = dict(fixture, leafSha256='0' * 64)
        try:
            probe_tls_fixture(wrong_leaf, context, fixture['httpOrigins'][0])
            raise AssertionError('wrong leaf receipt accepted')
        except ValueError as error:
            assert 'certificate' in str(error)
        print('Production TLS fixture: explicit origins/CA and wrong CA/leaf rejection: passed.', flush=True)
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
