"""Controlled material-copy checks only: no Go/npm/native build or real Engine."""
from pathlib import Path
import contextlib
import hashlib
import io
import importlib.util
import json
import os
import plistlib
import shutil
import stat
import sys
import tempfile
import unittest
from unittest.mock import patch
import zipfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'packaging'))
import prepare
import build

INSTALL_SPEC = importlib.util.spec_from_file_location('vilox_install_service', ROOT / 'packaging/install-service.py')
install_service = importlib.util.module_from_spec(INSTALL_SPEC)
INSTALL_SPEC.loader.exec_module(install_service)

CHECKS = ROOT / '.checks/package-material-tests'


def remove_writable(path):
    for directory, _, _ in os.walk(path):
        p = Path(directory)
        p.chmod(stat.S_IMODE(p.stat().st_mode) | stat.S_IWUSR)
    shutil.rmtree(path)


class MaterialTests(unittest.TestCase):
    def setUp(self):
        CHECKS.mkdir(parents=True, exist_ok=True)
        self.folder = Path(tempfile.mkdtemp(prefix='controlled-', dir=CHECKS))
        self.addCleanup(remove_writable, self.folder)

    def plugin(self, source_hash=None):
        plugin = self.folder / 'plugin'
        runtime = plugin / 'runtime'
        source_hash = source_hash or prepare.source_manifest()['sourceTreeSha256']
        version = json.loads((ROOT / 'desktop/package.json').read_text())['version']
        schema = (ROOT / 'contracts/schema.json').read_bytes()
        schema_hash = hashlib.sha256(schema).hexdigest()
        native_hash = 'b' * 64
        identity = {'version': version, 'sourceTreeSha256': source_hash,
                    'protocolVersion': '1.0.0', 'schemaHash': schema_hash}
        cli = '''#!/usr/bin/env python3
import json,sys
identity = %s
if sys.argv[1:]==['version']:
 print(json.dumps(identity));raise SystemExit()
assert sys.argv[1:]==['mcp']
for line in sys.stdin:
 request=json.loads(line)
 result={'serverInfo':{'name':'controlled-fixture','version':identity['version']}} if request['method']=='initialize' else {'tools':[{'name':x} for x in ['workspace_select','workspace_list','studio_status']]}
 print(json.dumps({'jsonrpc':'2.0','id':request['id'],'result':result}),flush=True)
''' % repr(identity)
        values = {'bin/vilox': cli.encode(), 'bin/viloxd': b'controlled fixture, never executed',
                  'node/bin/node': b'controlled fixture, never executed',
                  'worker/dist/runner.js': b'// controlled fixture',
                  'worker/dist/index.js': b'// controlled fixture',
                  'worker/dist/runtime.json': b'{}', 'native/scrcpy-server': b'controlled fixture',
                  'web/index.html': b'<!doctype html><main>Controlled Studio fixture</main>',
                  'web/assets/app.js': b'// controlled browser fixture',
                  'compliance/NOTICE.txt': b'Controlled fixture only',
                  'compliance/sbom.json': b'{"unresolved":[]}'}
        for name, raw in values.items():
            path = runtime / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(raw)
        (runtime / 'bin/vilox').chmod(0o755)
        with zipfile.ZipFile(runtime / 'native/vilox-device.apk', 'w') as archive:
            archive.writestr('classes.dex', (native_hash + schema_hash).encode())
            archive.writestr('assets/schema.json', schema)
        (runtime / 'native/vilox-demo.apk').write_bytes(b'controlled fixture APK, never installed')
        manifest = {'version': version, 'protocolVersion': '1.0.0', 'development': True,
                    'sourceTreeSha256': source_hash, 'sourceAfterSha256': source_hash,
                    'sourceStable': True, 'missing': [], 'nodeVersion': 'controlled-fixture',
                    'androidBuildProof': {'sourceHash': native_hash, 'schemaHash': schema_hash,
                      'sourceTreeSha256': source_hash,
                      'apkSha256': prepare.plugin_bundle.digest(runtime / 'native/vilox-device.apk'),
                      'demoSha256': prepare.plugin_bundle.digest(runtime / 'native/vilox-demo.apk')},
                    'files': build.file_inventory(runtime)}
        metadata = plugin / '.codex-plugin'
        metadata.mkdir()
        shutil.copy2(ROOT / '.codex-plugin/plugin.json', metadata / 'plugin.json')
        shutil.copytree(ROOT / 'skills', plugin / 'skills')
        for name in ['LICENSE', 'NOTICE']:
            shutil.copy2(ROOT / name, plugin / name)
        manifest['pluginFiles'] = prepare.plugin_bundle.plugin_inventory(plugin)
        (runtime / 'manifest.json').write_text(json.dumps(manifest))
        prepare.plugin_bundle.configure_entry(plugin, runtime)
        return plugin

    def prepared(self, plugin, destination):
        with contextlib.redirect_stdout(io.StringIO()):
            return prepare.prepare_runtime(plugin, destination)

    def test_studio_embeds_verified_frontend_without_an_independent_build(self):
        build.verify_frontend_config({'build': {'frontendDist': 'resources/runtime/web'}})
        for config in [
            {},
            {'build': {'frontendDist': '../dist'}},
            {'build': {'frontendDist': 'https://example.test/studio'}},
            {'build': {'frontendDist': 'resources/runtime/web', 'beforeBuildCommand': 'npm run build'}},
        ]:
            with self.assertRaisesRegex(RuntimeError, 'without a second frontend build'):
                build.verify_frontend_config(config)

    def application(self, plugin):
        app = self.folder / 'Vilox Studio.app'
        runtime = app / 'Contents/Resources/runtime'
        shutil.copytree(plugin / 'runtime', runtime)
        version = json.loads((runtime / 'manifest.json').read_text())['version']
        with (app / 'Contents/Info.plist').open('wb') as stream:
            plistlib.dump({'CFBundleIdentifier': 'dev.vilox.studio',
                          'CFBundleShortVersionString': version}, stream)
        return app

    def test_copy_is_byte_identical_and_complete(self):
        plugin = self.plugin()
        destination = self.folder / 'prepared-runtime'
        material, receipt = self.prepared(plugin, destination)
        self.assertEqual(build.file_inventory(plugin / 'runtime'), build.file_inventory(destination))
        self.assertEqual((destination / 'manifest.json').read_bytes(), material.manifest_bytes)
        self.assertFalse(receipt['runtimeRecompiled'])
        self.assertFalse(receipt['runtimeManifestRewritten'])
        self.assertEqual(prepare.verify_cli(destination, material.manifest), material.cli)

    def test_browser_assets_are_required_even_with_consistent_inventory(self):
        plugin = self.plugin()
        runtime = plugin / 'runtime'
        (runtime / 'web/index.html').unlink()
        manifest = json.loads((runtime / 'manifest.json').read_text())
        manifest['files'] = build.file_inventory(runtime)
        manifest['files'].pop('manifest.json', None)
        with self.assertRaisesRegex(SystemExit, 'Required payload missing: web/index.html'):
            prepare.plugin_bundle.verify_runtime(runtime, manifest)

    def test_service_plan_starts_browser_with_exact_verified_runtime(self):
        plugin = self.plugin()
        output = self.folder / 'service.plist'
        with contextlib.redirect_stdout(io.StringIO()):
            prepare.plugin_bundle.service_plan(plugin, output)
        agent = plistlib.loads(output.read_bytes())
        args = agent['ProgramArguments']
        runtime = plugin / 'runtime'
        self.assertEqual(args[0], str(runtime / 'bin/viloxd'))
        self.assertEqual(args[args.index('--web-listen') + 1], '127.0.0.1:5123')
        self.assertEqual(args[args.index('--web-assets') + 1], str(runtime / 'web'))
        self.assertEqual(args[args.index('--payload-manifest') + 1], str(runtime / 'manifest.json'))

    def test_app_service_uses_same_browser_and_runtime_options_as_plugin_plan(self):
        plugin = self.plugin()
        app = self.application(plugin)
        home = self.folder / 'isolated-home'
        output = self.folder / 'service.plist'
        with patch.object(Path, 'home', return_value=home), contextlib.redirect_stdout(io.StringIO()):
            prepare.plugin_bundle.service_plan(plugin, output)
        plugin_args = plistlib.loads(output.read_bytes())['ProgramArguments']
        runtime = app / 'Contents/Resources/runtime'
        expected = [item.replace(str(plugin / 'runtime'), str(runtime)) for item in plugin_args]
        self.assertEqual(install_service.service_arguments(app, home / 'Library/Application Support/dev.vilox.studio'), expected)

    def test_app_service_rejects_missing_or_changed_browser_before_installing(self):
        app = self.application(self.plugin())
        runtime = app / 'Contents/Resources/runtime'
        home = self.folder / 'isolated-home'
        manifest_path = runtime / 'manifest.json'
        manifest = json.loads(manifest_path.read_text())
        (runtime / 'web/index.html').unlink()
        manifest['files'].pop('web/index.html')
        manifest_path.write_text(json.dumps(manifest))
        with patch.object(Path, 'home', return_value=home), patch.object(install_service.subprocess, 'run') as run:
            with self.assertRaisesRegex(SystemExit, 'Required payload missing: web/index.html'):
                install_service.install(app)
            run.assert_not_called()
        self.assertFalse(home.exists())
        (runtime / 'web/index.html').write_bytes(b'changed browser build')
        manifest['files']['web/index.html'] = {'size': 1, 'sha256': '0' * 64}
        manifest_path.write_text(json.dumps(manifest))
        with self.assertRaisesRegex(SystemExit, 'hash/size mismatch: web/index.html'):
            install_service.service_arguments(app, home)

    def test_app_service_rejects_unstable_source_and_mismatched_bundle(self):
        app = self.application(self.plugin())
        path = app / 'Contents/Resources/runtime/manifest.json'
        manifest = json.loads(path.read_text())
        manifest['sourceAfterSha256'] = '0' * 64
        path.write_text(json.dumps(manifest))
        with self.assertRaisesRegex(ValueError, 'unstable bundled runtime source'):
            install_service.service_arguments(app, self.folder / 'state')
        manifest['sourceAfterSha256'] = manifest['sourceTreeSha256']
        path.write_text(json.dumps(manifest))
        with (app / 'Contents/Info.plist').open('wb') as stream:
            plistlib.dump({'CFBundleIdentifier': 'dev.other.app', 'CFBundleShortVersionString': manifest['version']}, stream)
        with self.assertRaisesRegex(ValueError, 'App identity/version differs'):
            install_service.service_arguments(app, self.folder / 'state')

    def test_app_service_does_not_overwrite_existing_agent_or_dangling_link(self):
        home = self.folder / 'isolated-home'
        path = home / 'Library/LaunchAgents/dev.vilox.studio.plist'
        path.parent.mkdir(parents=True)
        path.write_text('user-owned existing agent')
        with patch.object(Path, 'home', return_value=home), patch.object(install_service.subprocess, 'run') as run:
            with self.assertRaisesRegex(SystemExit, 'Existing LaunchAgent'):
                install_service.install(self.folder / 'does-not-need-to-exist.app')
            self.assertEqual(path.read_text(), 'user-owned existing agent')
            path.unlink()
            path.symlink_to(self.folder / 'absent-agent')
            with self.assertRaisesRegex(SystemExit, 'Existing LaunchAgent'):
                install_service.install(self.folder / 'does-not-need-to-exist.app')
            self.assertTrue(path.is_symlink())
            run.assert_not_called()

    def test_app_service_installation_is_explicit_and_uses_verified_bundle(self):
        app = self.application(self.plugin())
        home = self.folder / 'isolated-home'
        with patch.object(Path, 'home', return_value=home), patch.object(install_service.subprocess, 'run') as run, contextlib.redirect_stdout(io.StringIO()):
            install_service.install(app)
        path = home / 'Library/LaunchAgents/dev.vilox.studio.plist'
        agent = plistlib.loads(path.read_bytes())
        self.assertEqual(agent['ProgramArguments'], install_service.service_arguments(app, home / 'Library/Application Support/dev.vilox.studio'))
        self.assertEqual(stat.S_IMODE(path.stat().st_mode), 0o600)
        run.assert_called_once_with(['launchctl', 'bootstrap', 'gui/' + str(os.getuid()), str(path)], check=True)

    def test_stale_source_is_rejected_without_replacing_previous_runtime(self):
        plugin = self.plugin('0' * 64)
        destination = self.folder / 'prepared-runtime'
        destination.mkdir()
        (destination / 'previous').write_text('preserve')
        with self.assertRaisesRegex(RuntimeError, 'current authoritative source'):
            self.prepared(plugin, destination)
        self.assertEqual((destination / 'previous').read_text(), 'preserve')

    def test_copy_corruption_is_rejected_before_promotion(self):
        plugin = self.plugin()
        destination = self.folder / 'prepared-runtime'
        destination.mkdir()
        (destination / 'previous').write_text('preserve')
        original = shutil.copytree
        def corrupted(source, target, *args, **kwargs):
            result = original(source, target, *args, **kwargs)
            if Path(source) == plugin / 'runtime':
                (Path(target) / 'bin/viloxd').write_bytes(b'corrupted copy')
            return result
        with patch.object(prepare.shutil, 'copytree', corrupted):
            with self.assertRaisesRegex(SystemExit, 'hash/size mismatch'):
                self.prepared(plugin, destination)
        self.assertEqual((destination / 'previous').read_text(), 'preserve')

    def test_source_change_during_copy_is_rejected_before_promotion(self):
        plugin = self.plugin()
        frozen = prepare.source_manifest()
        changed = False
        original = shutil.copytree
        destination = self.folder / 'prepared-runtime'
        destination.mkdir()
        (destination / 'previous').write_text('preserve')
        def copied(source, target, *args, **kwargs):
            nonlocal changed
            result = original(source, target, *args, **kwargs)
            if Path(source) == plugin / 'runtime':
                changed = True
            return result
        def current():
            return {**frozen, 'sourceTreeSha256': 'e' * 64} if changed else frozen
        with patch.object(prepare.shutil, 'copytree', copied), patch.object(prepare, 'source_manifest', current):
            with self.assertRaisesRegex(RuntimeError, 'source changed'):
                self.prepared(plugin, destination)
        self.assertEqual((destination / 'previous').read_text(), 'preserve')

    def test_readonly_material_can_be_repeated_without_changing_source(self):
        plugin = self.plugin()
        runtime = plugin / 'runtime'
        for path in runtime.rglob('*'):
            path.chmod(0o555 if path.is_dir() or path.name == 'vilox' else 0o444)
        runtime.chmod(0o555)
        before = build.file_inventory(runtime)
        destination = self.folder / 'prepared-runtime'
        self.prepared(plugin, destination)
        self.prepared(plugin, destination)
        self.assertEqual(before, build.file_inventory(runtime))
        self.assertEqual(before, build.file_inventory(destination))
        self.assertEqual(stat.S_IMODE(runtime.stat().st_mode), 0o555)

    def test_application_uses_exact_runtime_and_rejects_extra_files(self):
        plugin = self.plugin()
        with contextlib.redirect_stdout(io.StringIO()):
            material = prepare.checked_plugin(plugin)
        app = self.folder / 'Vilox Studio.app'
        resources = app / 'Contents/Resources'
        resources.mkdir(parents=True)
        shutil.copytree(plugin / 'runtime', resources / 'runtime')
        with (app / 'Contents/Info.plist').open('wb') as stream:
            plistlib.dump({'CFBundleIdentifier': 'dev.vilox.studio', 'CFBundleName': 'Vilox Studio',
                           'CFBundleShortVersionString': material.manifest['version']}, stream)
        self.assertEqual(build.verify_application(app, material), material.cli)
        (resources / 'runtime/unlisted').write_text('not in the canonical material')
        with self.assertRaisesRegex(SystemExit, 'unlisted payload files'):
            build.verify_application(app, material)

    def test_unit_overlay_cannot_reach_real_application_build(self):
        overlay = (ROOT / 'desktop/src-tauri/tauri.unit.conf.json').read_text()
        with patch.dict(os.environ, {'TAURI_CONFIG': overlay}), patch.object(build.subprocess, 'run') as run:
            with self.assertRaisesRegex(ValueError, 'base Tauri configuration'):
                build.build_candidate(self.folder / 'plugin', self.folder / 'candidate')
            run.assert_not_called()
        self.assertFalse((self.folder / 'candidate').exists())

    def test_missing_manifest_cannot_reach_real_application_build(self):
        plugin = self.folder / 'plugin'
        plugin.mkdir()
        with patch.object(build.subprocess, 'run') as run:
            with self.assertRaises(FileNotFoundError):
                build.build_candidate(plugin, self.folder / 'candidate')
            run.assert_not_called()
        failure = json.loads((self.folder / 'candidate/build-error.json').read_text())
        self.assertFalse(failure['installable'])

    def test_relative_plugin_cannot_reach_build_commands(self):
        with patch.object(build.subprocess, 'run') as run:
            with self.assertRaisesRegex(ValueError, 'absolute path'):
                build.build_candidate(Path('relative-plugin'), self.folder / 'candidate')
            run.assert_not_called()
        failure = json.loads((self.folder / 'candidate/build-error.json').read_text())
        self.assertFalse(failure['installable'])


if __name__ == '__main__':
    unittest.main()
