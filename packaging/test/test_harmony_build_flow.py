"""Exercise real build orchestration in temporary trees; never invoke an SDK or Engine."""
from pathlib import Path
import contextlib
import hashlib
import io
import json
import runpy
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch
import zipfile

ROOT = Path(__file__).resolve().parents[2]
BRIDGES = tuple('device/harmony/entry/src/main/resources/rawfile/vilox-uitest-bridge-' + abi + '.so'
                for abi in ('arm64', 'x86_64'))


class HarmonyBuildFlowTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix='vilox-harmony-build-flow-')
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        for name in ('build-harmony.py', 'verify-local.py', 'source-manifest.py'):
            self.write('scripts/' + name, (ROOT / 'scripts' / name).read_bytes())
        self.write('desktop/src-tauri/tauri.unit.conf.json', b'{}')
        self.write('fixtures/cases/demo.vilox.ts', b'author case source')
        self.write('contracts/generated/native-source-manifest.json',
                   json.dumps({'harmony': {'sourceHash': 'a' * 64}}).encode())
        self.write('contracts/generated/manifest.json', json.dumps({'schemaHash': 'b' * 64}).encode())
        self.write('device/harmony/uitest/uitest_bridge.cpp', b'controlled bridge input')
        self.write('contracts/generated/native-schema.json', b'{"protocolVersion":"2.0.0"}')

    def write(self, name, data):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
        return path

    def execute(self, script, arguments, command):
        with patch.object(sys, 'argv', [script, *arguments]), \
                patch.object(subprocess, 'run', side_effect=command), \
                contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(io.StringIO()):
            with self.assertRaises(SystemExit) as stopped:
                runpy.run_path(str(self.root / 'scripts' / script), run_name='__main__')
        return stopped.exception.code

    def verification(self, *, native=True, idle_exit=0, generation_exit=0,
                     generation_drift=False, frozen_drift=False):
        calls = []

        def command(args, **kwargs):
            calls.append(list(args))
            if '--check-idle' in args:
                return SimpleNamespace(returncode=idle_exit)
            if '--bridge-only' in args:
                self.assertFalse(list(self.root.glob('.checks/verification/run-*/source-before.json')))
                self.write(BRIDGES[0], b'generated arm64 bridge')
                if generation_exit == 0:
                    self.write(BRIDGES[1], b'generated x86_64 bridge')
                if generation_drift:
                    self.write('fixtures/cases/demo.vilox.ts', b'concurrently changed author source')
                return SimpleNamespace(returncode=generation_exit)
            if args[:2] == ['npm', 'test']:
                before = next(self.root.glob('.checks/verification/run-*/source-before.json'))
                frozen = json.loads(before.read_text())
                if native:
                    by_path = {entry['path']: entry for entry in frozen['files']}
                    for name in BRIDGES:
                        self.assertEqual(by_path[name]['sha256'], hashlib.sha256((self.root / name).read_bytes()).hexdigest())
                if frozen_drift:
                    self.write(BRIDGES[0], b'unexpected frozen bridge change')
            return SimpleNamespace(returncode=0)

        code = self.execute('verify-local.py', ['--native-builds'] if native else [], command)
        reports = list(self.root.glob('.checks/verification/run-*/results.json'))
        self.assertEqual(len(reports), 1)
        report = json.loads(reports[0].read_text())
        return code, report, calls, reports[0].parent

    def test_generation_is_after_idle_and_before_freeze_and_frozen_haps_only_check(self):
        code, report, calls, output = self.verification()
        self.assertEqual(code, 0)
        self.assertIn('--check-idle', calls[0])
        self.assertEqual(calls[1], ['python3', 'scripts/build-harmony.py', '--bridge-only'])
        self.assertTrue(report['sourceFrozen'])
        self.assertTrue(report['sourceUnchanged'])
        self.assertTrue(report['success'])
        before = json.loads((output / 'source-preparation-before.json').read_text())
        after = json.loads((output / 'source-preparation-after.json').read_text())
        frozen = json.loads((output / 'source-before.json').read_text())
        self.assertNotEqual(before['sourceTreeSha256'], after['sourceTreeSha256'])
        self.assertEqual(frozen, after)
        guard = next(row for row in report['results'] if row['name'] == 'harmony-bridge-inputs')
        self.assertEqual(guard['changedPaths'], sorted(BRIDGES))
        self.assertEqual(guard['unexpectedChangedPaths'], [])
        haps = [args for args in calls if 'scripts/build-harmony.py' in args and '--bridge-only' not in args]
        self.assertEqual(len(haps), 3)
        for args in haps:
            self.assertEqual('--check-bridge' in args, 'fixtures/harmony' not in args)
        self.assertIn(['python3', '-m', 'unittest', 'discover', '-s', 'packaging/test',
                       '-p', 'test_*.py'], calls)

    def test_busy_runtime_stops_before_generation_and_all_builds(self):
        code, report, calls, output = self.verification(idle_exit=23)
        self.assertEqual(code, 1)
        self.assertEqual(len(calls), 1)
        self.assertFalse(report['sourceFrozen'])
        self.assertFalse(report['success'])
        self.assertTrue(report['blockedBeforeBuild'])
        self.assertFalse((output / 'source-preparation-before.json').exists())
        self.assertFalse(any((self.root / name).exists() for name in BRIDGES))

    def test_failed_generation_preserves_receipts_and_never_starts_checks_or_haps(self):
        code, report, calls, output = self.verification(generation_exit=17)
        self.assertEqual(code, 1)
        self.assertEqual(len(calls), 2)
        self.assertFalse(report['sourceFrozen'])
        self.assertFalse(report['success'])
        self.assertEqual(report['results'][1]['exitCode'], 17)
        self.assertTrue((output / 'source-preparation-before.json').is_file())
        self.assertTrue((output / 'source-preparation-after.json').is_file())
        self.assertFalse(json.loads((self.root / '.checks/verification/latest.json').read_text())['success'])

    def test_author_source_drift_during_generation_cannot_be_swallowed_by_refreezing(self):
        code, report, calls, output = self.verification(generation_drift=True)
        self.assertEqual(code, 1)
        self.assertEqual(len(calls), 2)
        self.assertFalse(report['sourceFrozen'])
        self.assertFalse(report['success'])
        guard = report['results'][-1]
        self.assertEqual(guard['name'], 'harmony-bridge-inputs')
        self.assertEqual(guard['exitCode'], 1)
        self.assertEqual(guard['unexpectedChangedPaths'], ['fixtures/cases/demo.vilox.ts'])
        self.assertNotEqual(guard['sourceBeforeSha256'], guard['sourceAfterSha256'])
        self.assertTrue((output / 'source-preparation-before.json').is_file())

    def test_frozen_bridge_change_remains_in_full_source_identity_and_fails_acceptance(self):
        code, report, _, output = self.verification(frozen_drift=True)
        self.assertEqual(code, 1)
        self.assertTrue(report['sourceFrozen'])
        self.assertFalse(report['sourceUnchanged'])
        self.assertFalse(report['success'])
        self.assertTrue(all(row['exitCode'] == 0 for row in report['results']))
        before = json.loads((output / 'source-before.json').read_text())
        after = json.loads((output / 'source-after.json').read_text())
        old = next(row for row in before['files'] if row['path'] == BRIDGES[0])
        new = next(row for row in after['files'] if row['path'] == BRIDGES[0])
        self.assertNotEqual(old['sha256'], new['sha256'])

    def test_non_native_verification_does_not_require_or_generate_sdk_material(self):
        code, report, calls, _ = self.verification(native=False)
        self.assertEqual(code, 0)
        self.assertTrue(report['sourceUnchanged'])
        self.assertFalse(any('scripts/build-harmony.py' in args for args in calls))

    def build_command(self, calls, *, compiler_failure=None, stale_abc=False, stale_bridge=None):
        def command(args, **kwargs):
            calls.append(list(args))
            if str(args[0]).endswith('-clang++'):
                abi = 'arm64' if 'aarch64-' in str(args[0]) else 'x86_64'
                self.assertTrue(kwargs['check'])
                if abi == compiler_failure:
                    raise subprocess.CalledProcessError(19, args)
                self.assertIn('-DVILOX_NATIVE_SOURCE_SHA256="' + 'a' * 64 + '"', args)
                Path(args[args.index('-o') + 1]).write_bytes(self.bridge_bytes(abi))
            else:
                self.assertTrue(str(args[0]).endswith('/hvigorw'))
                project = Path(kwargs['cwd'])
                target = next(arg.removeprefix('module=entry@') for arg in args if str(arg).startswith('module=entry@'))
                artifact = project / ('entry/build/default/outputs/' + target + '/entry-' + target + '-unsigned.hap')
                artifact.parent.mkdir(parents=True, exist_ok=True)
                with zipfile.ZipFile(artifact, 'w') as archive:
                    archive.writestr('ets/modules.abc', b'compiled bytecode')
                    archive.writestr('resources/rawfile/schema.json', b'stale contract' if stale_abc else (self.root / 'contracts/generated/native-schema.json').read_bytes())
                    for abi in ['arm64', 'x86_64']:
                        data = self.bridge_bytes(abi)
                        if stale_bridge == abi:
                            data += b'stale embedded copy'
                        archive.writestr('resources/rawfile/vilox-uitest-bridge-' + abi + '.so', data)
            return SimpleNamespace(returncode=0)
        return command

    @staticmethod
    def bridge_bytes(abi):
        return ('compiled bridge ' + abi + ' source ' + 'a' * 64).encode() + b'\0'

    def test_bridge_only_generates_both_abis_without_hap_or_device_commands(self):
        calls = []
        self.assertEqual(self.execute('build-harmony.py', ['--bridge-only'], self.build_command(calls)), 0)
        self.assertEqual(len(calls), 2)
        for name, abi in zip(BRIDGES, ('arm64', 'x86_64')):
            self.assertEqual((self.root / name).read_bytes(), self.bridge_bytes(abi))

    def test_independent_default_and_test_hap_builds_still_generate_bridges(self):
        for target in ('default', 'ohosTest'):
            calls = []
            self.assertEqual(self.execute('build-harmony.py', ['--target', target], self.build_command(calls)), 0)
            self.assertEqual(len(calls), 3)
            for name, abi in zip(BRIDGES, ('arm64', 'x86_64')):
                self.assertEqual((self.root / name).read_bytes(), self.bridge_bytes(abi))

    def test_frozen_check_uses_temporary_build_and_never_replaces_existing_material(self):
        for name, abi in zip(BRIDGES, ('arm64', 'x86_64')):
            self.write(name, self.bridge_bytes(abi))
        identities = [(self.root / name).stat().st_ino for name in BRIDGES]
        calls = []
        self.assertEqual(self.execute('build-harmony.py', ['--check-bridge'], self.build_command(calls)), 0)
        self.assertEqual(len(calls), 3)
        self.assertEqual(identities, [(self.root / name).stat().st_ino for name in BRIDGES])

    def test_bridge_only_check_verifies_both_abis_without_writing_or_building_a_hap(self):
        for name, abi in zip(BRIDGES, ('arm64', 'x86_64')):
            self.write(name, self.bridge_bytes(abi))
        identities = [(self.root / name).stat().st_ino for name in BRIDGES]
        calls = []
        self.assertEqual(self.execute('build-harmony.py', ['--bridge-only', '--check-bridge'], self.build_command(calls)), 0)
        self.assertEqual(len(calls), 2)
        self.assertEqual(identities, [(self.root / name).stat().st_ino for name in BRIDGES])
        self.write(BRIDGES[1], b'stale x86_64 bridge')
        calls = []
        self.assertEqual(self.execute('build-harmony.py', ['--bridge-only', '--check-bridge'], self.build_command(calls)),
                         'Frozen Harmony UiTest bridge differs: x86_64')
        self.assertEqual(len(calls), 2)
        self.assertEqual((self.root / BRIDGES[1]).read_bytes(), b'stale x86_64 bridge')

    def test_missing_or_stale_frozen_bridge_fails_before_hap_without_repairing_source(self):
        for present in (False, True):
            with self.subTest(present=present):
                for name in BRIDGES:
                    (self.root / name).unlink(missing_ok=True)
                if present:
                    self.write(BRIDGES[0], b'stale bridge source')
                calls = []
                code = self.execute('build-harmony.py', ['--check-bridge'], self.build_command(calls))
                self.assertEqual(code, 'Frozen Harmony UiTest bridge differs: arm64')
                self.assertEqual(len(calls), 1)
                self.assertEqual((self.root / BRIDGES[0]).exists(), present)
                if present:
                    self.assertEqual((self.root / BRIDGES[0]).read_bytes(), b'stale bridge source')
                self.assertFalse((self.root / BRIDGES[1]).exists())

    def test_compiler_failure_cannot_continue_to_hap(self):
        calls = []
        with self.assertRaises(subprocess.CalledProcessError) as failed:
            self.execute('build-harmony.py', ['--bridge-only'], self.build_command(calls, compiler_failure='x86_64'))
        self.assertEqual(failed.exception.returncode, 19)
        self.assertEqual(len(calls), 2)

    def test_frozen_check_rejects_symlink_material_and_generation_replaces_only_the_link(self):
        target = self.write('external/arm64.so', self.bridge_bytes('arm64'))
        link = self.root / BRIDGES[0]
        link.parent.mkdir(parents=True, exist_ok=True)
        link.symlink_to(target)
        calls = []
        code = self.execute('build-harmony.py', ['--check-bridge'], self.build_command(calls))
        self.assertEqual(code, 'Frozen Harmony UiTest bridge differs: arm64')
        self.assertTrue(link.is_symlink())
        self.assertEqual(len(calls), 1)
        self.assertEqual(self.execute('build-harmony.py', ['--bridge-only'], self.build_command([])), 0)
        self.assertFalse(link.is_symlink())
        self.assertEqual(link.read_bytes(), self.bridge_bytes('arm64'))
        self.assertEqual(target.read_bytes(), self.bridge_bytes('arm64'))

    def test_packaged_execution_contract_is_required_after_build(self):
        calls = []
        code = self.execute('build-harmony.py', [], self.build_command(calls, stale_abc=True))
        self.assertEqual(code, 'Built Harmony package has a different execution contract')

    def test_matching_bytecode_cannot_hide_a_stale_packaged_bridge(self):
        for abi in ['arm64', 'x86_64']:
            with self.subTest(abi=abi):
                code = self.execute('build-harmony.py', [], self.build_command([], stale_bridge=abi))
                self.assertEqual(code, 'Built Harmony HAP contains a stale UiTest bridge: ' + abi)

    def test_bridge_modes_cannot_target_the_demo_project(self):
        for args in (['--project', 'fixtures/harmony', '--bridge-only'],
                     ['--project', 'fixtures/harmony', '--check-bridge'],
                     ['--project', 'fixtures/harmony', '--bridge-only', '--check-bridge']):
            calls = []
            self.assertEqual(self.execute('build-harmony.py', args, self.build_command(calls)), 2)
            self.assertEqual(calls, [])


if __name__ == '__main__':
    unittest.main()
