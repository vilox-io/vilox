"""Controlled material-copy checks only: no Go/npm/native build or real Engine."""
from pathlib import Path
import contextlib
import hashlib
import io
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
        (runtime / 'native/vilox-fixture.apk').write_bytes(b'controlled fixture APK, never installed')
        manifest = {'version': version, 'protocolVersion': '1.0.0', 'development': True,
                    'sourceTreeSha256': source_hash, 'sourceAfterSha256': source_hash,
                    'sourceStable': True, 'missing': [], 'nodeVersion': 'controlled-fixture',
                    'androidBuildProof': {'sourceHash': native_hash, 'schemaHash': schema_hash,
                      'apkSha256': prepare.plugin_bundle.digest(runtime / 'native/vilox-device.apk'),
                      'fixtureSha256': prepare.plugin_bundle.digest(runtime / 'native/vilox-fixture.apk')},
                    'files': build.file_inventory(runtime)}
        (runtime / 'manifest.json').write_text(json.dumps(manifest))
        metadata = plugin / '.codex-plugin'
        metadata.mkdir()
        (metadata / 'plugin.json').write_text(json.dumps({'name': 'vilox', 'version': version}))
        (metadata / 'installation.json').write_text(json.dumps({'runtime': str(runtime),
            'manifestSha256': prepare.plugin_bundle.digest(runtime / 'manifest.json')}))
        (plugin / '.mcp.json').write_text(json.dumps({'mcpServers': {'vilox-rune': {
            'command': str(runtime / 'bin/vilox'), 'args': ['mcp']}}}))
        return plugin

    def prepared(self, plugin, destination):
        with contextlib.redirect_stdout(io.StringIO()):
            return prepare.prepare_runtime(plugin, destination)

    def test_copy_is_byte_identical_and_complete(self):
        plugin = self.plugin()
        destination = self.folder / 'prepared-runtime'
        material, receipt = self.prepared(plugin, destination)
        self.assertEqual(build.file_inventory(plugin / 'runtime'), build.file_inventory(destination))
        self.assertEqual((destination / 'manifest.json').read_bytes(), material.manifest_bytes)
        self.assertFalse(receipt['runtimeRecompiled'])
        self.assertFalse(receipt['runtimeManifestRewritten'])
        self.assertEqual(prepare.verify_cli(destination, material.manifest), material.cli)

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
