"""Exercise the actual independent Hub payload without a runtime/device install."""
from pathlib import Path
import copy
import json
import os
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'packaging'))
import hub as delivery
import plugin


class HubMaterialTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temporary = tempfile.TemporaryDirectory(prefix='vilox-hub-delivery-test-')
        cls.folder = Path(cls.temporary.name) / 'hub'
        cls.before = delivery.SOURCES.manifest()
        cls.version = delivery.read_json(ROOT / '.codex-plugin/plugin.json')['version']
        try:
            cls.receipt = delivery.build_component(cls.folder, cls.before, cls.version, 'hub-delivery-test')
        except BaseException:
            cls.temporary.cleanup()
            raise

    @classmethod
    def tearDownClass(cls):
        cls.temporary.cleanup()

    def test_real_binary_identity_and_public_material_are_from_the_single_product_source(self):
        manifest = delivery.read_json(self.folder / 'release-manifest.json')
        self.assertEqual(self.receipt['binaryIdentity'], delivery.identity_expectation(manifest))
        self.assertEqual(manifest['version'], self.version)
        self.assertEqual(manifest['sourceTreeSha256'], self.before['sourceTreeSha256'])
        self.assertEqual(manifest['schemaHash'], delivery.digest(ROOT / 'contracts/hub.schema.json'))
        self.assertIn('contracts/hub.schema.json', {x['path'] for x in self.before['files']})
        self.assertEqual(set(manifest['localPackages']), delivery.PUBLIC_PACKAGES)
        self.assertTrue(set(manifest['compileInputs']) <= {x['path'] for x in self.before['files']})
        self.assertFalse(any('bilibili' in p or 'netplane' in p or p.endswith('_test.go') for p in manifest['compileInputs']))
        self.assertEqual(manifest['commands'], ['version', 'serve', 'agent', 'rpc'])
        self.assertFalse(any((self.folder / name).exists() for name in ('build', 'engine', 'runtime', 'worker', 'node', 'extensions')))
        self.assertEqual(self.receipt['loopbackSmoke']['status'], 'not_requested')
        self.assertTrue(all(self.receipt[key] is False for key in ('installed', 'backgroundServiceStarted', 'productionSigned', 'notarized')))
        sbom = delivery.read_json(self.folder / 'compliance/sbom.json')
        self.assertTrue(sbom['technicalInventoryComplete'])
        self.assertFalse(sbom['unresolved'])
        actual = {(d['Path'], d['Version']) for d in manifest['goBuildInfo']['Deps']}
        inventoried = {(d['name'], d['version']) for d in sbom['components']}
        self.assertTrue(actual <= inventoried)
        sums = {d['Path']: d['Sum'] for d in manifest['goBuildInfo']['Deps']}
        self.assertTrue(all(d['moduleSum'] == sums[d['name']] for d in sbom['components'] if d['name'] in sums))
        self.assertFalse(any('bilibili' in d['name'] or d['name'] == 'node' for d in sbom['components']))

    def test_explicit_real_loopback_rpc_smoke_closes_only_the_owned_hub(self):
        receipt = delivery.verify(self.folder, smoke=True)
        smoke = receipt['loopbackSmoke']
        self.assertEqual(smoke['status'], 'passed')
        self.assertTrue(smoke['sameRequestSameResult'])
        self.assertTrue(smoke['originalReceiptReadBack'])
        self.assertTrue(smoke['ownedServiceStopped'])
        self.assertEqual(smoke['serviceExitCode'], 0)
        self.assertFalse(smoke['engineOrDeviceUsed'])
        self.assertFalse(smoke['externalNotificationSent'])
        self.assertFalse(receipt['backgroundServiceStarted'])

    def test_hash_changed_or_extra_public_payload_is_rejected_before_any_execution(self):
        binary = self.folder / 'bin/vilox-hub'
        with binary.open('r+b') as stream:
            first = stream.read(16)
            stream.seek(0)
            stream.write(b'X' * len(first))
        try:
            with patch.object(delivery.subprocess, 'check_output') as executed:
                with self.assertRaisesRegex(ValueError, 'hash/size or file set differs'):
                    delivery.verify(self.folder)
                executed.assert_not_called()
        finally:
            with binary.open('r+b') as stream:
                stream.write(first)
        extra = self.folder / 'unexpected-business-package.txt'
        extra.write_text('not a public runtime payload')
        try:
            with patch.object(delivery.subprocess, 'check_output') as executed:
                with self.assertRaisesRegex(ValueError, 'file set differs'):
                    delivery.verify(self.folder)
                executed.assert_not_called()
        finally:
            extra.unlink()

    def test_manifest_cannot_claim_another_version_target_or_installed_hub(self):
        path = self.folder / 'release-manifest.json'
        original = path.read_bytes()
        manifest = json.loads(original)
        for mutation in ('version', 'target', 'installed'):
            with self.subTest(field=mutation):
                changed = copy.deepcopy(manifest)
                if mutation == 'version':
                    changed['version'] = '9.9.9'
                elif mutation == 'target':
                    changed['target']['goos'] = 'linux' if manifest['target']['goos'] != 'linux' else 'darwin'
                else:
                    changed['installed'] = True
                delivery.write_json(path, changed)
                try:
                    with self.assertRaisesRegex(ValueError, 'identity differs|target or build mode differs|must not claim'):
                        delivery.verify(self.folder)
                finally:
                    path.write_bytes(original)

    def test_real_cross_build_metadata_does_not_fabricate_runtime_acceptance(self):
        _, host = delivery.go_environment()
        goos = 'linux' if host['GOHOSTOS'] == 'darwin' else 'darwin'
        folder = Path(self.temporary.name) / 'cross'
        before = delivery.SOURCES.manifest()
        try:
            receipt = delivery.build_component(folder, before, self.version, 'hub-cross-test', target=goos + '/amd64')
            self.assertEqual(receipt['target'], {'goos': goos, 'goarch': 'amd64'})
            self.assertEqual(receipt['binaryIdentity'], 'not_executed_foreign_target')
            with self.assertRaisesRegex(ValueError, 'foreign-target'):
                delivery.verify(folder, smoke=True)
        finally:
            if folder.exists():
                delivery.shutil.rmtree(folder)


class HubAssemblyTests(unittest.TestCase):
    def test_actual_hub_production_graph_has_pure_client_but_no_engine_store_or_evidence(self):
        environment, _ = delivery.go_environment('host')
        packages = delivery.go_packages(ROOT / 'engine', environment)
        local = {package['ImportPath'] for package in packages if package.get('Module', {}).get('Main')}
        self.assertEqual(local, delivery.PUBLIC_PACKAGES)
        self.assertIn('dev.vilox/engine/internal/client', local)
        self.assertNotIn('dev.vilox/engine/internal/store', local)
        self.assertNotIn('dev.vilox/engine/internal/evidence', local)

    def test_actual_go_graph_rejects_store_and_evidence_transitively_through_public_client(self):
        # These are real Go imports, not mocked go-list JSON. Adding a permitted
        # client helper must never admit its future private Engine dependencies.
        for forbidden in ('store', 'evidence'):
            with self.subTest(package=forbidden), tempfile.TemporaryDirectory(prefix='vilox-hub-private-closure-') as temporary:
                engine = Path(temporary)
                (engine / 'go.mod').write_text('module dev.vilox/engine\n\ngo 1.26.0\n')
                main = engine / 'cmd/vilox-hub/main.go'
                main.parent.mkdir(parents=True)
                main.write_text('package main\nimport _ "dev.vilox/engine/internal/client"\nfunc main() {}\n')
                client = engine / 'internal/client/client.go'
                client.parent.mkdir(parents=True)
                client.write_text('package client\nimport _ "dev.vilox/engine/internal/' + forbidden + '"\n')
                private = engine / ('internal/' + forbidden + '/private.go')
                private.parent.mkdir(parents=True)
                private.write_text('package ' + forbidden + '\n')
                environment, _ = delivery.go_environment('host')
                with self.assertRaisesRegex(ValueError, 'outside the public component closure: dev.vilox/engine/internal/' + forbidden):
                    delivery.go_packages(engine, environment)

    def test_actual_go_graph_rejects_an_internal_business_dependency(self):
        with tempfile.TemporaryDirectory(prefix='vilox-hub-business-closure-') as temporary:
            engine = Path(temporary)
            (engine / 'go.mod').write_text('module dev.vilox/engine\n\ngo 1.26.0\n')
            main = engine / 'cmd/vilox-hub/main.go'
            main.parent.mkdir(parents=True)
            main.write_text('package main\nimport _ "dev.vilox/engine/internal/netplane/bilibili"\nfunc main() {}\n')
            business = engine / 'internal/netplane/bilibili/business.go'
            business.parent.mkdir(parents=True)
            business.write_text('package bilibili\nconst BusinessOnly = "isolated forbidden package fixture"\n')
            environment, _ = delivery.go_environment('host')
            with self.assertRaisesRegex(ValueError, 'outside the public component closure'):
                delivery.go_packages(engine, environment)

    def test_plugin_assembly_is_explicit_and_does_not_change_installation_commands(self):
        for include in (False, True):
            args = ['plugin.py', 'build', '--output', '/unused-owned-output'] + (['--include-hub'] if include else [])
            with patch.object(sys, 'argv', args), patch.object(plugin, 'build') as build:
                plugin.main()
                build.assert_called_once_with(Path('/unused-owned-output'), None, include_hub=include)

    def test_missing_or_changed_compile_input_does_not_get_an_invented_source_identity(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            original = root / 'source.go'
            original.write_text('package original')
            inventory = {'engine/input.go': {'sha256': delivery.digest(original), 'bytes': original.stat().st_size}}
            original.write_text('package replacement')
            with self.assertRaisesRegex(ValueError, 'source changed'):
                delivery.checked_copy(original, root / 'copy.go', 'engine/input.go', inventory)
            self.assertFalse((root / 'copy.go').exists())
            with self.assertRaisesRegex(ValueError, 'not inventoried'):
                delivery.checked_copy(original, root / 'copy.go', 'engine/absent.go', inventory)

    def test_changed_global_source_retains_failed_build_receipt_and_never_installs(self):
        with tempfile.TemporaryDirectory() as temporary:
            output = Path(temporary) / 'candidate'
            before = {'sourceTreeSha256': 'a' * 64, 'files': []}
            after = {'sourceTreeSha256': 'b' * 64, 'files': []}
            with patch.object(delivery.SOURCES, 'manifest', side_effect=[before, after, after]), \
                    patch.object(delivery, 'build_component', return_value={'installed': False}), \
                    patch.object(delivery, 'loopback_smoke') as started:
                with self.assertRaisesRegex(ValueError, 'Source changed'):
                    delivery.build(output, 'host')
                started.assert_not_called()
            receipt = delivery.read_json(output / 'build-receipt.json')
            self.assertEqual(receipt['status'], 'source_changed_rebuild_required')
            self.assertFalse(receipt['sourceStable'])
            self.assertFalse(receipt['installed'])
            self.assertEqual(delivery.read_json(output / 'build-error.json')['sourceAfterSha256'], after['sourceTreeSha256'])

    def test_no_toolchain_or_module_downloads_are_enabled(self):
        with patch.dict(os.environ, {'GOTOOLCHAIN': 'auto', 'GOPROXY': 'https://not-used.invalid', 'GOOS': 'windows'}):
            environment, host = delivery.go_environment('host')
        self.assertEqual(environment['GOTOOLCHAIN'], 'local')
        self.assertEqual(environment['GOPROXY'], 'off')
        self.assertEqual(environment['GOSUMDB'], 'off')
        self.assertEqual(environment['GOWORK'], 'off')
        self.assertEqual(environment['GOOS'], host['GOHOSTOS'])


if __name__ == '__main__':
    unittest.main()
