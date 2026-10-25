"""Packaging-to-Go installation contract; no real user install or Engine start."""
from pathlib import Path
import contextlib
import io
import json
import shutil
import subprocess
import unittest
from unittest.mock import patch

import test_material as material_fixture
import plugin


class RuntimeInstallationTests(unittest.TestCase):
    setUp = material_fixture.MaterialTests.setUp
    fixture = material_fixture.MaterialTests.plugin

    def installed(self, selected):
        runtime = self.folder / 'shared runtime' / 'versions' / 'candidate'
        return material_fixture.installed_runtime(selected, runtime)

    def receipt(self, runtime):
        manifest = plugin.read_json(runtime / 'manifest.json')
        return {'manifest': str(runtime / 'manifest.json'),
                **{key: manifest[key] for key in ['version', 'buildId', 'installationId']}}

    def test_shared_runtime_is_selected_only_from_verified_go_receipt(self):
        selected = self.fixture()
        runtime = self.installed(selected)
        self.assertNotEqual((selected / 'runtime/manifest.json').read_bytes(), (runtime / 'manifest.json').read_bytes())
        with patch.object(plugin.subprocess, 'check_output', return_value=json.dumps(self.receipt(runtime))) as command:
            self.assertEqual(plugin.install_runtime(selected / 'runtime'), runtime)
        command.assert_called_once_with(
            [str(selected / 'runtime/bin/vilox'), 'engine', 'install', '--runtime', str(selected / 'runtime')],
            cwd='/tmp', text=True)
        # A valid manifest alone cannot conceal corruption in an installed file.
        (runtime / 'web/index.html').write_text('corrupted')
        with patch.object(plugin.subprocess, 'check_output', return_value=json.dumps(self.receipt(runtime))):
            with self.assertRaisesRegex(SystemExit, 'hash/size mismatch'):
                plugin.install_runtime(selected / 'runtime')

    def test_plugin_and_cli_use_shared_payload_after_source_is_removed(self):
        selected = self.fixture()
        runtime = self.installed(selected)
        destination = self.folder / 'installed-plugin'
        cli = self.folder / 'bin/vilox'
        with patch.object(plugin, 'install_runtime', return_value=runtime) as install, contextlib.redirect_stdout(io.StringIO()):
            receipt = plugin.install(selected, destination)
            plugin.install_cli(selected, cli)
        self.assertEqual(install.call_count, 2)
        self.assertEqual(receipt['runtime'], str(runtime))
        self.assertFalse(receipt['studioStarted'])
        mcp = plugin.read_json(destination / '.mcp.json')['mcpServers']['vilox-test']
        self.assertEqual(mcp, {'command': str(runtime / 'bin/vilox'),
                              'args': ['mcp', '--runtime', str(runtime)]})
        shutil.rmtree(selected)
        compiled = json.loads(subprocess.check_output([str(cli), 'version'], cwd='/tmp', text=True))
        self.assertEqual(compiled['version'], receipt['version'])
        with contextlib.redirect_stdout(io.StringIO()):
            plugin.verify(destination)
        # Removing either entry never removes the common runtime.
        shutil.rmtree(destination)
        cli.unlink()
        self.assertTrue((runtime / 'manifest.json').is_file())

    def test_install_refusal_preserves_existing_entry_and_cli(self):
        selected = self.fixture()
        destination = self.folder / 'installed-plugin'
        shutil.copytree(selected, destination)
        before = plugin.plugin_inventory(destination)
        cli = self.folder / 'vilox'
        cli.write_text('existing entry')
        with patch.object(plugin, 'install_runtime', side_effect=SystemExit('RUNTIME_UPDATE_REQUIRES_STOP')), contextlib.redirect_stdout(io.StringIO()):
            with self.assertRaisesRegex(SystemExit, 'RUNTIME_UPDATE_REQUIRES_STOP'):
                plugin.install(selected, destination)
            with self.assertRaisesRegex(SystemExit, 'RUNTIME_UPDATE_REQUIRES_STOP'):
                plugin.install_cli(selected, cli)
        self.assertEqual(before, plugin.plugin_inventory(destination))
        self.assertEqual(cli.read_text(), 'existing entry')

    def test_mismatched_installation_receipt_is_not_promoted(self):
        selected = self.fixture()
        runtime = self.installed(selected)
        for change in [{'buildId': 'different-build'}, {'installationId': 'different-install'},
                       {'installationId': ''}, {'version': '99.0.0'},
                       {'manifest': 'relative/manifest.json'}, {'extra': True}]:
            with self.subTest(change=change), patch.object(plugin.subprocess, 'check_output',
                    return_value=json.dumps({**self.receipt(runtime), **change})):
                with self.assertRaisesRegex(SystemExit, 'installation (identity|receipt)'):
                    plugin.install_runtime(selected / 'runtime')

    def test_installed_manifest_must_describe_the_selected_build_and_copy(self):
        selected = self.fixture()
        runtime = self.installed(selected)
        path = runtime / 'manifest.json'
        original = plugin.read_json(path)
        receipt = json.dumps(self.receipt(runtime))
        mutations = [
            {'buildId': 'another-build'},
            {'installationId': 'another-installation'},
            {'protocolVersion': 'different'},
            {'files': {**original['files'], 'unlisted': {'size': 1}}},
        ]
        for change in mutations:
            with self.subTest(change=change):
                plugin.write_json(path, {**original, **change})
                with patch.object(plugin.subprocess, 'check_output', return_value=receipt):
                    with self.assertRaisesRegex(SystemExit, 'installation identity'):
                        plugin.install_runtime(selected / 'runtime')
        plugin.write_json(path, original)


if __name__ == '__main__':
    unittest.main()
