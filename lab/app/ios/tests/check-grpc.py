#!/usr/bin/env python3
"""Run the production NIO gRPC adapter against actual loopback HTTP/2 peers.

macOS protocol acceptance, not an iOS-device run. TLS uses an untrusted local
certificate only to prove that production system verification rejects it.
"""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

here = Path(__file__).resolve().parent
package = here.parent / 'Networking'
package_lock = json.loads((package / 'Package.resolved').read_text())['pins']
app_lock = json.loads((here.parent / 'ViloxLab.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved').read_text())['pins']
assert package_lock == app_lock, 'standalone and Xcode SPM pins differ'
with tempfile.TemporaryDirectory(prefix='vilox-grpc-') as directory:
    directory = Path(directory)
    key, cert = directory / 'key.pem', directory / 'cert.pem'
    subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1',
                    '-subj', '/CN=localhost', '-addext', 'subjectAltName=DNS:localhost,IP:127.0.0.1',
                    '-addext', 'extendedKeyUsage=serverAuth', '-addext', 'keyUsage=digitalSignature,keyEncipherment',
                    '-keyout', str(key), '-out', str(cert)], check=True, capture_output=True)
    peer = subprocess.Popen([shutil.which('node'), str(here / 'grpc-peer.cjs'), str(key), str(cert)],
                            stdout=subprocess.PIPE, text=True)
    try:
        ports = json.loads(peer.stdout.readline())
        print('Real loopback HTTP/2 peers:', ports, flush=True)
        env = dict(os.environ, LAB_GRPC_TEST_ORIGIN=ports['origin'], LAB_GRPC_TEST_TLS=ports['tls'])
        subprocess.run(['swift', 'test', '--package-path', str(package), '--force-resolved-versions'], env=env, check=True)
    finally:
        peer.terminate()
        peer.wait(timeout=10)
