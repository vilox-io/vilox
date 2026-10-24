"""Read-only process checks and controlled signing/build commands; no real signing."""
from pathlib import Path
import ast
import contextlib
import ctypes
import hashlib
import io
import json
import os
import plistlib
import shutil
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'packaging'))
import build
import local_signing
import plugin


def mapped(path, pid=1234, identity=None):
    path = Path(path)
    info = path.stat() if identity is None else None
    device, inode = identity or (info.st_dev, info.st_ino)
    return (f'p{pid}\0\nftxt\0D0x{device:x}\0i{inode}\0'.encode()
            + b'n' + os.fsencode(path) + b'\0\n')


class LocalSigningTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='vilox-controlled-signing-')
        self.addCleanup(self.temp.cleanup)
        self.folder = Path(self.temp.name)
        self.addCleanup(patch.stopall)
        patch.object(local_signing.sys, 'platform', 'darwin').start()
        self.other = self.file('other/vilox-engine')

    def file(self, name, raw=b'controlled file, never executed'):
        path = self.folder / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(raw)
        return path

    def binaries(self):
        return [self.file('candidate/' + name) for name in ('vilox-engine', 'vilox', 'vilox-dev-bridge')]

    def inventory(self, raw=None, stderr=b''):
        return subprocess.CompletedProcess([], 0, raw or mapped(self.other), stderr)

    def test_last_active_binary_rejects_batch_before_any_signing(self):
        paths = self.binaries()
        before = [path.read_bytes() for path in paths]
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(mapped(paths[-1]))) as run:
            with self.assertRaisesRegex(RuntimeError, 'in use by process 1234'):
                local_signing.sign_binaries(paths[0].parent, 'explicit-test-identity')
        self.assertEqual(len(run.call_args_list), 1)
        self.assertEqual(run.call_args.args[0][0], '/usr/sbin/lsof')
        self.assertEqual(before, [path.read_bytes() for path in paths])

    def test_hardlink_alias_is_rejected_by_kernel_file_identity(self):
        candidate = self.file('candidate/vilox-engine')
        alias = self.folder / 'other-name'
        alias.hardlink_to(candidate)
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(mapped(alias))):
            with self.assertRaisesRegex(RuntimeError, 'in use by process'):
                local_signing.require_idle([candidate])

    def test_same_canonical_path_rejects_an_older_mapped_inode(self):
        candidate = self.file('candidate/vilox-engine')
        info = candidate.stat()
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(
                mapped(candidate, identity=(info.st_dev, info.st_ino + 100)))):
            with self.assertRaisesRegex(RuntimeError, 'in use by process'):
                local_signing.require_idle([candidate])

    def test_missing_candidate_still_rejects_mapped_old_path(self):
        candidate = self.folder / 'missing/vilox-engine'
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(
                mapped(candidate, identity=(42, 99)))):
            with self.assertRaisesRegex(RuntimeError, 'in use by process'):
                local_signing.require_idle([candidate])

    def test_canonical_alias_and_escaped_filename_are_rejected(self):
        candidate = self.file('candidate/\u6d4b\u8bd5/vilox-engine')
        alias = self.folder / 'alias'
        alias.symlink_to(candidate.parent, target_is_directory=True)
        info = candidate.stat()
        raw = mapped(alias / candidate.name, identity=(info.st_dev, info.st_ino + 100))
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(raw)):
            with self.assertRaisesRegex(RuntimeError, 'in use by process'):
                local_signing.require_idle([candidate])
        encoded = os.fsencode(candidate)
        escaped = b''.join(bytes([byte]) if byte < 128 else f'\\x{byte:02x}'.encode() for byte in encoded)
        raw = mapped(candidate, identity=(info.st_dev, info.st_ino + 100)).replace(encoded, escaped)
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(raw)):
            with self.assertRaisesRegex(RuntimeError, 'in use by process'):
                local_signing.require_idle([candidate])

    def test_new_candidates_and_sibling_prefix_are_not_blocked_by_names(self):
        paths = self.binaries()
        sibling = self.file('candidate-old/vilox-engine')
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(mapped(sibling))):
            local_signing.require_idle(paths)
            local_signing.require_idle(directories=[paths[0].parent])

    def test_target_tree_rejects_nested_app_runtime_and_external_hardlink(self):
        root = self.folder / 'target'
        binary = self.file('target/debug/bundle/macos/Vilox Studio.app/Contents/Resources/runtime/bin/vilox-engine')
        for running in [binary, self.folder / 'external-runtime']:
            if not running.exists():
                running.hardlink_to(binary)
            with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(mapped(running))):
                with self.assertRaisesRegex(RuntimeError, 'in use by process'):
                    local_signing.require_idle(directories=[root])

    def test_query_errors_timeout_warnings_and_malformed_output_fail_closed(self):
        candidate = self.file('candidate/vilox-engine')
        for error in [FileNotFoundError('controlled missing lsof'),
                      subprocess.TimeoutExpired('controlled-lsof', 15),
                      subprocess.CalledProcessError(1, 'controlled-lsof')]:
            with self.subTest(error=type(error).__name__), patch.object(local_signing.subprocess, 'run', side_effect=error):
                with self.assertRaisesRegex(RuntimeError, 'Cannot verify'):
                    local_signing.require_idle([candidate])
        bad = [b'', mapped(self.other)[:-2], mapped(self.other).replace(b'ftxt', b'fmem'),
               mapped(self.other).replace(b'\0i', b'\0z'), mapped(self.other).replace(b'\0n/', b'\0nrelative/')]
        for raw in bad:
            with self.subTest(raw=raw), patch.object(local_signing.subprocess, 'run',
                    return_value=subprocess.CompletedProcess([], 0, raw, b'')):
                with self.assertRaises(RuntimeError):
                    local_signing.require_idle([candidate])
        with patch.object(local_signing.subprocess, 'run', return_value=self.inventory(stderr=b'controlled warning')):
            with self.assertRaisesRegex(RuntimeError, 'incomplete'):
                local_signing.require_idle([candidate])

    def test_query_cannot_authorize_a_concurrent_replacement(self):
        candidate = self.file('candidate/vilox-engine')
        def replaced(*args, **kwargs):
            replacement = self.file('replacement')
            replacement.replace(candidate)
            return self.inventory()
        with patch.object(local_signing.subprocess, 'run', side_effect=replaced):
            with self.assertRaisesRegex(RuntimeError, 'changed during'):
                local_signing.require_idle([candidate])

    def test_signing_failure_propagates_without_signing_later_files(self):
        paths = self.binaries()
        calls = []
        def command(args, **kwargs):
            calls.append(args)
            if args[0] == '/usr/sbin/lsof':
                return self.inventory()
            raise subprocess.CalledProcessError(1, args)
        with patch.object(local_signing.subprocess, 'run', side_effect=command):
            with self.assertRaises(subprocess.CalledProcessError):
                local_signing.sign_binaries(paths[0].parent, 'explicit-test-identity')
        self.assertEqual(len(calls), 2)
        self.assertEqual(calls[-1][-1], str(paths[0]))

    def test_common_identity_and_receipt_hash_describe_signed_bytes(self):
        paths = self.binaries()
        def command(args, **kwargs):
            if args[0] == '/usr/sbin/lsof':
                return self.inventory()
            self.assertTrue(kwargs['check'])
            if '--force' in args:
                Path(args[-1]).write_bytes(b'controlled signed bytes')
            output = ('TeamIdentifier=CONTROLLED\ndesignated => identifier "dev.vilox.studio" '
                      'and anchor apple generic\n')
            return subprocess.CompletedProcess(args, 0, '', output)
        with patch.object(local_signing.subprocess, 'run', side_effect=command):
            receipts = local_signing.sign_binaries(paths[0].parent, 'explicit-test-identity')
        self.assertEqual(len({row['designatedRequirement'] for row in receipts}), 1)
        for receipt, path in zip(receipts, paths):
            self.assertEqual(receipt['sha256'], hashlib.sha256(path.read_bytes()).hexdigest())

    def test_outer_app_signing_does_not_resign_or_modify_runtime(self):
        app = self.folder / 'Vilox Studio.app'
        self.file('Vilox Studio.app/Contents/Info.plist', plistlib.dumps({'CFBundleIdentifier': local_signing.PRODUCT_ID}))
        runtime = [self.file('Vilox Studio.app/Contents/Resources/runtime/bin/' + name) for name in ('vilox-engine', 'vilox')]
        before = [path.read_bytes() for path in runtime]
        commands = []
        def command(args, **kwargs):
            commands.append(args)
            if args[0] == '/usr/sbin/lsof':
                return self.inventory()
            if '-R' in args and not args[args.index('-R') + 1].startswith('=identifier '):
                # codesign interprets an unprefixed requirement as a filename.
                # This previously let controlled command tests miss the actual
                # App packaging failure after the outer signature succeeded.
                raise subprocess.CalledProcessError(1, args)
            return subprocess.CompletedProcess(args, 0, '',
                'TeamIdentifier=CONTROLLED\ndesignated => identifier "dev.vilox.studio" and anchor apple generic\n')
        with patch.object(local_signing.subprocess, 'run', side_effect=command):
            local_signing.sign_app(app, 'explicit-test-identity')
        self.assertEqual([args[-1] for args in commands if '--force' in args], [str(app)])
        self.assertEqual(before, [path.read_bytes() for path in runtime])


class SigningPipelineTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix='vilox-controlled-pipeline-')
        self.addCleanup(self.temp.cleanup)
        self.folder = Path(self.temp.name)

    def test_plugin_signing_failure_precedes_manifest_and_build_success(self):
        root = self.folder / 'source'
        for name in ['.codex-plugin', 'skills', 'engine', 'contracts', 'scripts']:
            (root / name).mkdir(parents=True)
        (root / 'contracts/generate.py').write_text("import pathlib,sys\nassert sys.argv[1:]==['--check']\npathlib.Path('freshness-checked').write_text('checked')\n")
        (root / 'scripts/build-harmony.py').write_text("import sys\nassert sys.argv[1:]==['--bridge-only','--check-bridge']\n")
        (root / '.codex-plugin/plugin.json').write_text('{"version":"controlled"}')
        for name in ['.mcp.json', 'LICENSE', 'NOTICE']:
            (root / name).write_text('controlled fixture')
        output = self.folder / 'candidate'
        commands = []
        real_run = plugin.run
        def compile_fixture(args, **kwargs):
            commands.append(args)
            if args[0] == 'python3':
                return real_run(args, **kwargs)
            self.assertTrue((root / 'freshness-checked').is_file())
            destination = Path(args[args.index('-o') + 1])
            destination.write_bytes(b'controlled unsigned binary')
        with patch.object(plugin, 'ROOT', root), patch.object(plugin.SOURCES, 'manifest',
                return_value={'sourceTreeSha256': 'controlled'}), patch.object(plugin, 'run', side_effect=compile_fixture), \
                patch.object(plugin, 'sign_binaries', side_effect=RuntimeError('controlled signing failure')):
            with self.assertRaisesRegex(RuntimeError, 'controlled signing failure'):
                plugin.build(output, 'explicit-test-identity')
        self.assertEqual(len(commands), 4)
        self.assertEqual(commands[0], ['python3', root / 'contracts/generate.py', '--check'])
        self.assertEqual(commands[1], ['python3', root / 'scripts/build-harmony.py', '--bridge-only', '--check-bridge'])
        self.assertFalse((output / 'plugin/runtime/manifest.json').exists())
        self.assertFalse((output / 'build-receipt.json').exists())
        # This pipeline invariant also prevents signed bytes being excluded from
        # the canonical payload inventory if later build stages are reordered.
        function = next(node for node in ast.parse((ROOT / 'packaging/plugin.py').read_text()).body
                        if isinstance(node, ast.FunctionDef) and node.name == 'build')
        def line_of(call_name):
            return min(node.lineno for node in ast.walk(function) if isinstance(node, ast.Call)
                       and isinstance(node.func, ast.Name) and node.func.id == call_name)
        manifest = next(node.lineno for node in ast.walk(function) if isinstance(node, ast.Call)
                        and isinstance(node.func, ast.Name) and node.func.id == 'write_json'
                        and node.args and ast.unparse(node.args[0]) == "runtime / 'manifest.json'")
        hashes = next(node.lineno for node in ast.walk(function) if isinstance(node, ast.Assign)
                      and any(isinstance(target, ast.Name) and target.id == 'files' for target in node.targets))
        self.assertLess(line_of('sign_binaries'), hashes)
        self.assertLess(hashes, manifest)

    def verification_binary_phase(self, failure=None):
        source = ast.parse((ROOT / 'scripts/verify-local.py').read_text())
        block = next(node for node in source.body if isinstance(node, ast.If)
                     and isinstance(node.test, ast.Call) and isinstance(node.test.func, ast.Name)
                     and node.test.func.id == 'all')
        commands = []
        def controlled(name, command, *args):
            commands.append((name, command))
            return {'exitCode': 1 if name == failure else 0}
        scope = {'ROOT': self.folder, 'results': [{'exitCode': 0}], 'run': controlled,
                 'args': SimpleNamespace(sign_identity='explicit-test-identity')}
        # Run only this production orchestration block with a command recorder;
        # never execute verify-local, its prerequisite builds, or any command.
        exec(compile(ast.Module(body=[block], type_ignores=[]), '<controlled-binary-phase>', 'exec'), scope)
        return commands

    def test_active_engine_stops_verification_before_all_builds_and_native_commands(self):
        body = ast.parse((ROOT / 'scripts/verify-local.py').read_text()).body
        start = next(index for index, node in enumerate(body) if isinstance(node, ast.Expr)
                     and isinstance(node.value, ast.Call) and node.value.args
                     and isinstance(node.value.args[0], ast.Call) and node.value.args[0].args
                     and isinstance(node.value.args[0].args[0], ast.Constant)
                     and node.value.args[0].args[0].value == 'studio-runtime-idle')
        commands, receipts = [], []
        def controlled(name, command, *args):
            commands.append((name, command))
            return {'exitCode': 1}
        def finish(**kwargs):
            receipts.append(kwargs)
            return 1
        scope = {'ROOT': self.folder, 'results': [], 'run': controlled, 'finish': finish,
                 'args': SimpleNamespace(sign_identity='explicit-test-identity', native_builds=True)}
        with self.assertRaises(SystemExit) as stopped:
            exec(compile(ast.Module(body=body[start:], type_ignores=[]), '<controlled-verification-gate>', 'exec'), scope)
        self.assertEqual(stopped.exception.code, 1)
        self.assertEqual([name for name, _ in commands], ['studio-runtime-idle'])
        self.assertEqual(receipts, [{'blocked_before_build': True}])

    def test_rejected_preflight_writes_an_explicit_failure_receipt(self):
        body = ast.parse((ROOT / 'scripts/verify-local.py').read_text()).body
        finish = next(node for node in body if isinstance(node, ast.FunctionDef) and node.name == 'finish')
        output = self.folder / 'receipt'
        output.mkdir()
        frozen = {'sourceTreeSha256': 'controlled-source'}
        scope = {'OUT': output, 'BASE': self.folder, 'before': frozen,
                 'source': SimpleNamespace(manifest=lambda: frozen), 'json': json,
                 'results': [{'name': 'studio-runtime-idle', 'exitCode': 1}]}
        exec(compile(ast.Module(body=[finish], type_ignores=[]), '<controlled-receipt>', 'exec'), scope)
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(scope['finish'](blocked_before_build=True), 1)
        receipt = json.loads((output / 'results.json').read_text())
        latest = json.loads((self.folder / 'latest.json').read_text())
        self.assertTrue(receipt['blockedBeforeBuild'])
        self.assertFalse(receipt['success'])
        self.assertFalse(latest['success'])
        self.assertEqual(receipt['results'], scope['results'])
        self.assertEqual(latest['report'], str(output / 'results.json'))

    def test_verify_local_idle_failure_blocks_build_signing_and_smoke(self):
        commands = self.verification_binary_phase('studio-binaries-idle')
        self.assertEqual([name for name, _ in commands], ['studio-binaries-idle'])
        self.assertIn('--check-idle', commands[0][1])
        self.assertIn(str(self.folder / 'dist'), commands[0][1])

    def test_verify_local_signing_failure_blocks_smoke_and_success_order_is_explicit(self):
        self.assertEqual([name for name, _ in self.verification_binary_phase('studio-signing')],
                         ['studio-binaries-idle', 'studio-binaries', 'studio-signing'])
        self.assertEqual([name for name, _ in self.verification_binary_phase()],
                         ['studio-binaries-idle', 'studio-binaries', 'studio-signing', 'end-to-end', 'parallel-cancel'])

    def build_fixture(self, idle_error=None, signing_error=None):
        root = self.folder / 'source'
        frontend = root / 'desktop/src-tauri/resources/runtime/web'
        frontend.mkdir(parents=True)
        (frontend / 'index.html').write_text('controlled frontend')
        (frontend.parents[2] / 'tauri.conf.json').write_text(json.dumps({'build': {'frontendDist': 'resources/runtime/web'}}))
        compliance = root / 'dist/compliance'
        compliance.mkdir(parents=True)
        (compliance / 'sbom.json').write_text('{"technicalInventoryComplete":true,"unresolved":[]}')
        selected = root / 'selected-plugin'
        (selected / 'runtime/web').mkdir(parents=True)
        shutil.copy2(frontend / 'index.html', selected / 'runtime/web/index.html')
        material = SimpleNamespace(plugin=selected, manifest_bytes=b'controlled manifest')
        frozen = {'sourceTreeSha256': 'controlled-source'}
        calls = []
        def command(args, **kwargs):
            calls.append(args)
            if args[0] == 'npm':
                app = root / 'desktop/src-tauri/target/debug/bundle/macos/Vilox Studio.app'
                shutil.copytree(compliance, app / 'Contents/Resources/compliance')
            return subprocess.CompletedProcess(args, 0)
        with contextlib.ExitStack() as stack:
            for name, value in [('ROOT', root), ('source_manifest', lambda: frozen),
                                ('checked_plugin', lambda *args: material),
                                ('prepare_runtime', lambda *args, **kwargs: (material, {})),
                                ('require_unchanged', lambda *args: frozen), ('verify_material', lambda *args: None),
                                ('verify_application', lambda *args: {})]:
                stack.enter_context(patch.object(build, name, value))
            stack.enter_context(patch.dict(os.environ, {}, clear=True))
            stack.enter_context(patch.object(build.subprocess, 'run', side_effect=command))
            idle = stack.enter_context(patch.object(build, 'require_idle', side_effect=idle_error))
            stack.enter_context(patch.object(build, 'sign_app', side_effect=signing_error))
            expected = idle_error or signing_error
            with self.assertRaisesRegex(type(expected), str(expected)), contextlib.redirect_stdout(io.StringIO()):
                build.build_candidate(selected, root / 'receipt', 'explicit-test-identity')
        failure = json.loads((root / 'receipt/build-error.json').read_text())
        self.assertFalse(failure['installable'])
        self.assertFalse((root / 'receipt/build-receipt.json').exists())
        self.assertFalse(any(args[0] == 'hdiutil' for args in calls))
        self.assertEqual(idle.call_args_list[0].kwargs['directories'],
                         [root / 'desktop/src-tauri/target', root / 'desktop/src-tauri/resources/runtime'])
        if idle_error is None:
            self.assertEqual(idle.call_args.kwargs['directories'], [root / 'desktop/src-tauri/target'])
        return root, calls

    def test_mac_target_in_use_blocks_clean_and_build(self):
        _, calls = self.build_fixture(idle_error=RuntimeError('controlled target in use'))
        self.assertFalse(any(args[0] in {'cargo', 'npm'} for args in calls))

    def test_mac_signing_failure_cannot_reach_dmg(self):
        root, calls = self.build_fixture(signing_error=RuntimeError('controlled signing failure'))
        clean = next(args for args in calls if args[0] == 'cargo')
        self.assertEqual(clean[clean.index('--target-dir') + 1], str(root / 'desktop/src-tauri/target'))


@unittest.skipUnless(sys.platform == 'darwin' and Path('/usr/sbin/lsof').is_file(), 'macOS read-only process inventory')
class NativeInventoryTests(unittest.TestCase):
    def test_real_inventory_rejects_this_running_interpreter(self):
        # Framework Python's sys.executable may name its already-exited launcher.
        # Ask libproc independently for this process's real executable instead.
        libproc = ctypes.CDLL('/usr/lib/libproc.dylib', use_errno=True)
        libproc.proc_pidpath.argtypes = [ctypes.c_int, ctypes.c_void_p, ctypes.c_uint32]
        libproc.proc_pidpath.restype = ctypes.c_int
        buffer = ctypes.create_string_buffer(4096)
        self.assertGreater(libproc.proc_pidpath(os.getpid(), buffer, len(buffer)), 0)
        with self.assertRaisesRegex(RuntimeError, 'in use by process'):
            local_signing.require_idle([Path(os.fsdecode(buffer.value)).resolve()])

    def test_real_inventory_accepts_fresh_files_named_like_running_products(self):
        with tempfile.TemporaryDirectory(prefix='vilox-idle-candidates-') as folder:
            paths = [Path(folder) / name for name in ('vilox-engine', 'vilox')]
            for path in paths:
                path.write_bytes(b'controlled candidate, never executed or signed')
            local_signing.require_idle(paths)


if __name__ == '__main__':
    unittest.main()
