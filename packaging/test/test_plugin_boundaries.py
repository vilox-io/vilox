"""Plugin material and freshness boundaries; never build or install a product."""
from pathlib import Path
import contextlib
import io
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
import prepare
import test_material as material_fixture


class PluginBoundaryTests(unittest.TestCase):
    setUp = material_fixture.MaterialTests.setUp
    fixture = material_fixture.MaterialTests.plugin

    def test_build_snapshot_keeps_source_and_excludes_editor_and_compiler_state(self):
        source = self.folder / 'build-source'
        retained = ['entry/src/main/ets/pages/Index.ets', 'build-profile.json5',
                    '.idea-source/config.json', 'entry/src/main/resources/rawfile/bridge.so']
        omitted = ['.idea/workspace.xml', '.idea/.deveco/cxx/.cache/clangd/database.db-wal',
                   '.kotlin/sessions/compiler.salive', '.build/checkouts/temporary/Source.swift',
                   'entry/.cxx/default/intermediate.o', '.vilox/private/state.json']
        for name in retained + omitted:
            path = source / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(b'original bytes')
        destination = self.folder / 'build-snapshot'
        shutil.copytree(source, destination, ignore=plugin.IGNORED)
        actual = sorted(path.relative_to(destination).as_posix()
                        for path in destination.rglob('*') if path.is_file())
        self.assertEqual(actual, sorted(retained))
        for name in retained:
            self.assertEqual((destination / name).read_bytes(), (source / name).read_bytes())

    def reject_before_execution(self, selected, message):
        for operation in [plugin.verify, prepare.checked_plugin]:
            with self.subTest(operation=operation.__name__), patch.object(plugin.subprocess, 'check_output') as identity, \
                    patch.object(plugin, 'probe_mcp') as mcp:
                with self.assertRaisesRegex(SystemExit, message):
                    operation(selected)
                identity.assert_not_called()
                mcp.assert_not_called()

    def rewrite_manifest(self, selected, manifest):
        plugin.write_json(selected / 'runtime/manifest.json', manifest)

    def test_inventory_binds_real_skill_icon_metadata_and_notices(self):
        selected = self.fixture()
        manifest = plugin.read_json(selected / 'runtime/manifest.json')
        expected = manifest['pluginFiles']
        self.assertEqual(expected, plugin.plugin_inventory(selected))
        for name in ['.codex-plugin/plugin.json', 'skills/vilox-testing/SKILL.md',
                     'skills/vilox-testing/assets/vilox-icon.png', 'skills/vilox-testing/agents/openai.yaml',
                     'LICENSE', 'NOTICE']:
            self.assertIn(name, expected)
            self.assertEqual(expected[name]['sha256'], plugin.digest(selected / name))
        self.assertFalse(set(expected) & plugin.PLUGIN_DYNAMIC_FILES)
        self.assertFalse(any(name == 'runtime' or name.startswith('runtime/') for name in expected))
        with contextlib.redirect_stdout(io.StringIO()):
            receipt = plugin.verify(selected)
        self.assertEqual(receipt['pluginFiles'], len(expected))

    def test_compiled_cli_protocol_and_schema_match_runtime_before_mcp(self):
        selected = self.fixture()
        manifest = plugin.read_json(selected / 'runtime/manifest.json')
        correct = {'version': manifest['version'], 'sourceTreeSha256': manifest['sourceTreeSha256'],
                   'protocolVersion': manifest['protocolVersion'],
                   'schemaHash': plugin.digest(ROOT / 'contracts/generated/schema.json')}
        for field in ['protocolVersion', 'schemaHash']:
            with self.subTest(field=field), patch.object(plugin.subprocess, 'check_output',
                    return_value=json.dumps({**correct, field: 'different'})), \
                    patch.object(plugin, 'probe_mcp') as mcp:
                with self.assertRaisesRegex(SystemExit, 'CLI compiled identity differs'):
                    plugin.verify(selected)
                mcp.assert_not_called()

    def test_missing_and_changed_plugin_files_block_cli_and_mcp(self):
        selected = self.fixture()
        for name in ['.codex-plugin/plugin.json', 'skills/vilox-testing/SKILL.md',
                     'skills/vilox-testing/assets/vilox-icon.png', 'LICENSE', 'NOTICE']:
            path = selected / name
            original = path.read_bytes()
            try:
                with self.subTest(name=name, mutation='changed'):
                    path.write_bytes(original + b'changed')
                    self.reject_before_execution(selected, 'Plugin payload hash/size mismatch')
                with self.subTest(name=name, mutation='missing'):
                    path.unlink()
                    self.reject_before_execution(selected, 'missing or unlisted payload files')
            finally:
                path.write_bytes(original)

    def test_only_two_exact_dynamic_files_and_exact_runtime_tree_are_excluded(self):
        selected = self.fixture()
        for name in ['skills/vilox-testing/extra.md', '.mcp.json.backup', '.codex-plugin/installation.json.extra',
                     'runtime-extra/unlisted', 'assets/unlisted.png']:
            path = selected / name
            path.parent.mkdir(exist_ok=True)
            try:
                path.write_text('unlisted plugin payload')
                self.assertIn(name, plugin.plugin_inventory(selected))
                self.reject_before_execution(selected, 'missing or unlisted payload files')
            finally:
                path.unlink()

    def test_inventory_is_mandatory_and_canonical(self):
        selected = self.fixture()
        original = plugin.read_json(selected / 'runtime/manifest.json')
        for value in [None, [], 'manifest', 1]:
            with self.subTest(manifest=value):
                self.rewrite_manifest(selected, value)
                self.reject_before_execution(selected, 'Invalid plugin file inventory')
        for value in [None, [], 'inventory', {}, 1]:
            with self.subTest(inventory=value):
                self.rewrite_manifest(selected, {**original, 'pluginFiles': value})
                self.reject_before_execution(selected, 'Invalid plugin file inventory')
        no_inventory = dict(original)
        del no_inventory['pluginFiles']
        self.rewrite_manifest(selected, no_inventory)
        self.reject_before_execution(selected, 'Invalid plugin file inventory')
        entry = next(iter(original['pluginFiles'].values()))
        for name in ['', '.', '/outside', '../outside', 'skills/../outside', './LICENSE',
                     'skills//file', 'skills/./file', 'skills\\file', 'bad\x00path',
                     'runtime', 'runtime/bin/vilox', '.mcp.json', '.codex-plugin/installation.json']:
            with self.subTest(path=name):
                self.rewrite_manifest(selected, {**original, 'pluginFiles': {name: entry}})
                self.reject_before_execution(selected, 'Invalid plugin payload entry')
        for entry in [None, {}, {'size': True, 'sha256': 'a' * 64}, {'size': -1, 'sha256': 'a' * 64},
                      {'size': 1, 'sha256': 'invalid'}, {'size': 1, 'sha256': 'a' * 64, 'extra': 0}]:
            with self.subTest(entry=entry):
                self.rewrite_manifest(selected, {**original, 'pluginFiles': {'LICENSE': entry}})
                self.reject_before_execution(selected, 'Invalid plugin payload metadata')

    def test_duplicate_json_paths_and_dynamic_keys_are_not_silently_overwritten(self):
        selected = self.fixture()
        manifest_path = selected / 'runtime/manifest.json'
        manifest_raw = manifest_path.read_text()
        for name, change in [
            ('runtime/manifest.json', lambda raw: raw.replace('"pluginFiles": {', '"pluginFiles": {}, "pluginFiles": {', 1)),
            ('runtime/manifest.json', lambda raw: raw.replace('"LICENSE": {', '"LICENSE": {}, "LICENSE": {', 1)),
            ('.mcp.json', lambda raw: raw.replace('"mcpServers": {', '"mcpServers": {}, "mcpServers": {', 1)),
            ('.codex-plugin/installation.json', lambda raw: raw.replace('"runtime":', '"runtime":"wrong", "runtime":', 1)),
        ]:
            path = selected / name
            raw = path.read_text()
            corrupted = change(raw)
            self.assertNotEqual(raw, corrupted)
            try:
                with self.subTest(path=name, corrupted=corrupted[:40]):
                    path.write_text(corrupted)
                    self.reject_before_execution(selected, 'Duplicate JSON key')
            finally:
                path.write_text(raw)
        self.assertEqual(manifest_path.read_text(), manifest_raw)

    def test_all_plugin_symlinks_are_rejected_including_excluded_paths(self):
        selected = self.fixture()
        for name in ['LICENSE', 'skills', '.codex-plugin', '.mcp.json', '.codex-plugin/installation.json',
                     'runtime', 'runtime/worker', 'runtime/bin/vilox']:
            path = selected / name
            saved = self.folder / 'saved-material'
            path.rename(saved)
            try:
                path.symlink_to(saved, target_is_directory=saved.is_dir())
                with self.subTest(path=name):
                    self.reject_before_execution(selected, 'symlink')
            finally:
                path.unlink()
                saved.rename(path)
        alias = self.folder / 'plugin-alias'
        alias.symlink_to(selected, target_is_directory=True)
        self.reject_before_execution(alias, 'symlink')

    def test_dynamic_configuration_remains_exact_and_validates_runtime_identity(self):
        selected = self.fixture()
        build_id = plugin.read_json(selected / 'runtime/manifest.json')['buildId']
        for name, value, error in [
            ('.mcp.json', {'mcpServers': {'vilox-rune': {'command': 'wrong', 'args': ['mcp']}}}, 'MCP command'),
            ('.mcp.json', {'mcpServers': {'vilox-rune': {'command': str(selected / 'runtime/bin/vilox'), 'args': ['mcp']},
                                         'extra': {'command': 'wrong'}}}, 'MCP command'),
            ('.mcp.json', {'mcpServers': {'vilox-rune': {'command': str(selected / 'runtime/bin/vilox'), 'args': ['mcp']}},
                           'extra': True}, 'MCP command'),
            ('.codex-plugin/installation.json', {'runtime': 'relative', 'buildId': build_id, 'installationId': ''}, 'runtime identity differs'),
            ('.codex-plugin/installation.json', {'runtime': str(selected / 'runtime/../runtime'),
                                                'buildId': build_id, 'installationId': ''}, 'runtime identity differs'),
            ('.codex-plugin/installation.json', {'runtime': str(selected / 'runtime'), 'buildId': 'different', 'installationId': ''}, 'runtime identity differs'),
            ('.codex-plugin/installation.json', {'runtime': str(selected / 'runtime'), 'buildId': build_id,
                                                'installationId': 'different'}, 'runtime identity differs'),
            ('.codex-plugin/installation.json', {'runtime': str(selected / 'runtime'), 'buildId': build_id,
                                                'installationId': '', 'extra': True}, 'routing configuration'),
        ]:
            path = selected / name
            raw = path.read_bytes()
            try:
                with self.subTest(path=name, value=value):
                    plugin.write_json(path, value)
                    self.reject_before_execution(selected, error)
            finally:
                path.write_bytes(raw)

    def test_external_immutable_runtime_and_runtime_only_app_are_supported(self):
        selected = self.fixture()
        external = self.folder / 'immutable-runtime'
        material_fixture.installed_runtime(selected, external)
        plugin.configure_entry(selected, external)
        with contextlib.redirect_stdout(io.StringIO()):
            receipt = plugin.verify(selected)
            material = prepare.checked_plugin(selected)
        self.assertEqual(receipt['mcp']['command'], str(external / 'bin/vilox'))
        app_runtime = self.folder / 'Vilox Studio.app/Contents/Resources/runtime'
        shutil.copytree(selected / 'runtime', app_runtime)
        prepare.verify_material(material, app_runtime)
        self.assertFalse((app_runtime.parent / 'skills').exists())


class PluginFreshnessTests(unittest.TestCase):
    def test_stale_harmony_bridge_stops_packaging_before_copy_or_compilation(self):
        with tempfile.TemporaryDirectory(prefix='vilox-plugin-harmony-freshness-') as temporary:
            root = Path(temporary) / 'source'
            (root / 'contracts').mkdir(parents=True)
            (root / 'contracts/generate.py').write_text("import sys\nassert sys.argv[1:]==['--check']\n")
            (root / 'scripts').mkdir()
            (root / 'scripts/build-harmony.py').write_text(
                "import sys\nassert sys.argv[1:]==['--bridge-only','--check-bridge']\nsys.exit(19)\n")
            output = Path(temporary) / 'candidate'
            before = {'sourceTreeSha256': 'a' * 64, 'files': []}
            with patch.object(plugin, 'ROOT', root), patch.object(plugin.SOURCES, 'manifest', return_value=before), \
                    patch.object(sys, 'argv', ['plugin.py', 'build', '--output', str(output)]), \
                    patch.object(plugin, 'run', wraps=plugin.run) as commands, \
                    patch.object(plugin.shutil, 'copytree') as copied, patch.object(plugin, 'sign_binaries') as signed:
                with self.assertRaises(subprocess.CalledProcessError) as rejected:
                    plugin.main()
                self.assertEqual(rejected.exception.returncode, 19)
                self.assertEqual([call.args[0] for call in commands.call_args_list], [
                    ['python3', root / 'contracts/generate.py', '--check'],
                    ['python3', root / 'scripts/build-harmony.py', '--bridge-only', '--check-bridge']])
                copied.assert_not_called()
                signed.assert_not_called()
            self.assertEqual(plugin.read_json(output / 'source-before.json'), before)
            self.assertEqual(plugin.read_json(output / 'source-after.json'), before)
            self.assertFalse(plugin.read_json(output / 'build-error.json')['installable'])
            self.assertFalse((output / 'build-receipt.json').exists())
            self.assertFalse((output / 'plugin').exists())

    def test_rejected_generator_stops_before_all_compilation_and_success_receipts(self):
        for source_changes in [False, True]:
            with self.subTest(source_changes=source_changes), tempfile.TemporaryDirectory(prefix='vilox-plugin-freshness-') as temporary:
                root = Path(temporary) / 'source'
                (root / 'contracts').mkdir(parents=True)
                (root / 'contracts/generate.py').write_text(
                    "import pathlib,sys\nassert sys.argv[1:]==['--check']\npathlib.Path('check-ran').write_text('rejected')\nsys.exit(17)\n")
                output = Path(temporary) / 'candidate'
                before = {'sourceTreeSha256': 'a' * 64, 'files': []}
                after = {'sourceTreeSha256': ('b' if source_changes else 'a') * 64, 'files': []}
                with patch.object(plugin, 'ROOT', root), patch.object(plugin.SOURCES, 'manifest', side_effect=[before, after]), \
                        patch.object(sys, 'argv', ['plugin.py', 'build', '--output', str(output)]), \
                        patch.object(plugin, 'run', wraps=plugin.run) as commands, \
                        patch.object(plugin.shutil, 'copytree') as copied, patch.object(plugin, 'sign_binaries') as signed:
                    with self.assertRaises(subprocess.CalledProcessError) as rejected:
                        plugin.main()
                    self.assertEqual(rejected.exception.returncode, 17)
                    commands.assert_called_once_with(['python3', root / 'contracts/generate.py', '--check'], cwd=root)
                    copied.assert_not_called()
                    signed.assert_not_called()
                self.assertEqual((root / 'check-ran').read_text(), 'rejected')
                self.assertEqual(plugin.read_json(output / 'source-before.json'), before)
                self.assertEqual(plugin.read_json(output / 'source-after.json'), after)
                self.assertEqual(plugin.read_json(output / 'build-error.json'), {
                    'errorType': 'CalledProcessError', 'sourceAfterSha256': after['sourceTreeSha256'], 'installable': False})
                self.assertFalse((output / 'build-receipt.json').exists())
                self.assertFalse((output / 'plugin').exists())


if __name__ == '__main__':
    unittest.main()
