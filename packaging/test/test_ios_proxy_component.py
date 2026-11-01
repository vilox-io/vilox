"""Build the frozen macOS component; never deploy or execute system writes."""
from pathlib import Path
import base64
import copy
import json
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'packaging'))
import plugin


class IOSProxyComponentDeliveryTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temporary = tempfile.TemporaryDirectory(prefix='vilox-ios-proxy-delivery-test-')
        cls.folder = Path(cls.temporary.name)
        cls.host = cls.folder / 'build/engine'
        cls.source = cls.host / 'internal/proxyroute/iospreparation'
        cls.source.mkdir(parents=True)
        for name in ('build.py', 'ProxyPreferences.swift'):
            shutil.copy2(ROOT / 'engine/internal/proxyroute/iospreparation' / name, cls.source / name)
        cls.runtime = cls.folder / 'runtime'
        try:
            cls.receipt = plugin.build_ios_proxy_component(cls.host, cls.runtime)
        except BaseException:
            cls.temporary.cleanup()
            raise

    @classmethod
    def tearDownClass(cls):
        cls.temporary.cleanup()

    def test_actual_frozen_source_build_is_universal_signed_and_path_independent(self):
        path = self.runtime / self.receipt['path']
        self.assertEqual(self.receipt, plugin.read_json(self.runtime / 'native/macos-proxy-component.json'))
        self.assertEqual(set(self.receipt), {'path', 'sha256', 'sourceHash', 'architectures',
                                           'minimumMacOS', 'signature', 'systemWriteExecuted'})
        self.assertEqual(self.receipt['path'], 'native/vilox-proxy-preferences')
        self.assertEqual(self.receipt['sha256'], plugin.digest(path))
        self.assertEqual(self.receipt['sourceHash'], plugin.digest(self.source / 'ProxyPreferences.swift'))
        self.assertEqual(self.receipt['sourceHash'], plugin.digest(ROOT / 'engine/internal/proxyroute/iospreparation/ProxyPreferences.swift'))
        self.assertEqual(set(self.receipt['architectures']), {'arm64', 'x86_64'})
        self.assertEqual(self.receipt['minimumMacOS'], '13.0')
        self.assertEqual(self.receipt['signature'], 'ad-hoc')
        self.assertIs(self.receipt['systemWriteExecuted'], False)
        self.assertNotIn(str(self.folder), json.dumps(self.receipt))
        observed = subprocess.check_output(['/usr/bin/lipo', '-archs', str(path)], text=True).split()
        self.assertEqual(set(observed), set(self.receipt['architectures']))
        subprocess.run(['/usr/bin/codesign', '--verify', '--strict', '--all-architectures', str(path)], check=True)
        for arch in observed:
            load = subprocess.check_output(['/usr/bin/otool', '-arch', arch, '-l', str(path)], text=True)
            self.assertIn('minos 13.0', load)

    def test_delivered_component_reads_actual_proxy_shape_and_generates_qr_without_writes(self):
        path = self.runtime / self.receipt['path']
        before = json.loads(subprocess.check_output([str(path), 'read'], text=True))
        self.assertTrue(before['hostId'])
        self.assertIn('primaryRoutes', before)
        self.assertIn('primaryServices', before)
        self.assertIn('effectiveProxies', before)
        self.assertEqual(sorted({route['serviceId'] for route in before['primaryRoutes']}), before['primaryServices'])
        output = subprocess.check_output([str(path), 'qr'], input=b'{"url":"https://fixture.invalid/plan-only"}')
        png = base64.b64decode(json.loads(output)['png'], validate=True)
        self.assertTrue(png.startswith(b'\x89PNG\r\n\x1a\n'))
        after = json.loads(subprocess.check_output([str(path), 'read'], text=True))
        self.assertEqual(after, before)

    def test_receipt_cannot_claim_other_bytes_sources_path_arch_or_system_write(self):
        component = self.runtime / self.receipt['path']
        base = {**self.receipt, 'sourceSha256': self.receipt['sourceHash'], 'path': str(component.resolve())}
        del base['sourceHash']
        receipt_path = self.runtime / 'native/macos-proxy-component.json'
        original = receipt_path.read_bytes()
        for field, value in (
                ('path', '/different/build/location'), ('sha256', '0' * 64),
                ('sourceSha256', '0' * 64), ('architectures', ['arm64']),
                ('architectures', ['arm64', 'arm64']), ('minimumMacOS', '14.0'),
                ('signature', 'production-signed'), ('systemWriteExecuted', True),
                ('systemWriteExecuted', 0), ('extra', 'not part of the receipt')):
            with self.subTest(field=field, value=value):
                invalid = copy.deepcopy(base)
                invalid[field] = value
                with patch.object(plugin.subprocess, 'check_output', return_value=json.dumps(invalid)) as build:
                    with self.assertRaisesRegex(SystemExit, 'build receipt differs'):
                        plugin.build_ios_proxy_component(self.host, self.runtime)
                    self.assertEqual(build.call_count, 1)
                    self.assertEqual(build.call_args.args[0], [
                        'python3', str(self.source / 'build.py'), '--output', str(component)])
                self.assertEqual(receipt_path.read_bytes(), original)

    def test_packaged_writer_uses_public_authorization_and_rejects_unapproved_swap(self):
        path = self.runtime / self.receipt['path']
        for arch in self.receipt['architectures']:
            symbols = subprocess.check_output(['/usr/bin/nm', '-arch', arch, '-u', str(path)], text=True)
            for symbol in ('_AuthorizationCreate', '_AuthorizationCopyRights', '_AuthorizationFree',
                           '_SCPreferencesCreateWithAuthorization'):
                self.assertIn(symbol, symbols)
            linked = subprocess.check_output(['/usr/bin/otool', '-arch', arch, '-L', str(path)], text=True)
            self.assertIn('/SystemConfiguration.framework/', linked)
            self.assertIn('/Security.framework/', linked)
        before = json.loads(subprocess.check_output([str(path), 'read'], text=True))
        # No approval envelope: the packaged production endpoint must reject
        # before touching Security Server or the system preferences writer.
        rejected = json.loads(subprocess.check_output([str(path), 'swap'], input=b'{}'))
        self.assertEqual(rejected, {'outcome': 'rejected', 'code': 'IOS_PROXY_AUTHORIZATION_INVALID'})
        after = json.loads(subprocess.check_output([str(path), 'read'], text=True))
        self.assertEqual(after, before)


if __name__ == '__main__':
    unittest.main()
