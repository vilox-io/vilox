"""Repository source identity excludes workspace state, not author source."""
from pathlib import Path
import importlib.util
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
SPEC = importlib.util.spec_from_file_location('source_manifest', ROOT / 'scripts/source-manifest.py')
source_manifest = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(source_manifest)


class SourceManifestTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        selected_root = patch.object(source_manifest, 'ROOT', self.root)
        selected_root.start()
        self.addCleanup(selected_root.stop)
        self.write('fixtures/cases/demo.vilox.ts', b'test source')
        self.write('fixtures/cases/mocks/search.json', b'{"results":[]}')

    def write(self, name, content):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content)
        return path

    def test_workspace_state_creation_replacement_and_removal_do_not_change_source(self):
        baseline = source_manifest.manifest()
        runtime_files = [
            '.vilox/state.json',
            'fixtures/cases/.vilox/candidates/current/demo-simulator.ipa',
            'fixtures/cases/.vilox/candidates/current/demo.apk',
            'fixtures/cases/.vilox/candidates/current/demo.hap',
            'fixtures/cases/.vilox/runs/report.json',
            'fixtures/projects/search/.vilox/state.json',
        ]
        for name in runtime_files:
            with self.subTest(path=name):
                path = self.write(name, b'first runtime material')
                self.assertEqual(source_manifest.manifest(), baseline)
                path.write_bytes(b'replacement runtime material with a different size')
                self.assertEqual(source_manifest.manifest(), baseline)
                path.unlink()
                self.assertEqual(source_manifest.manifest(), baseline)

    def test_only_mutable_acceptance_and_progress_ledgers_are_excluded(self):
        baseline = source_manifest.manifest()
        for name in ['docs/requirements.json', 'docs/REFACTOR-STATUS.md', 'docs/V2-PROGRESS.md']:
            path = self.write(name, b'pending acceptance')
            self.assertEqual(source_manifest.manifest(), baseline)
            path.write_bytes(b'new acceptance result')
            self.assertEqual(source_manifest.manifest(), baseline)
        self.write('docs/FINAL-VILOX-ARCHITECTURE.md', b'changed product contract')
        self.assertNotEqual(source_manifest.manifest()['sourceTreeSha256'], baseline['sourceTreeSha256'])

    def test_ide_database_lifecycle_does_not_change_native_source_identity(self):
        self.write('lab/app/harmony/entry/src/main/ets/pages/Index.ets', b'author source')
        self.write('lab/app/harmony/build-profile.json5', b'{"products": []}')
        baseline = source_manifest.manifest()
        for name in [
            'lab/app/harmony/.idea/.deveco/cxx/.cache/clangd/wecode-cpp.db-shm',
            'lab/app/harmony/.idea/.deveco/cxx/.cache/clangd/wecode-cpp.db-wal',
            'engine/.idea/workspace.xml',
        ]:
            with self.subTest(path=name):
                path = self.write(name, b'first IDE state')
                self.assertEqual(source_manifest.manifest(), baseline)
                path.write_bytes(b'changed IDE state with another size')
                self.assertEqual(source_manifest.manifest(), baseline)
                path.unlink()
                self.assertEqual(source_manifest.manifest(), baseline)
        for name in ['lab/app/harmony/entry/src/main/ets/pages/Index.ets',
                     'lab/app/harmony/build-profile.json5', 'docs/PRODUCT-PLAN.md']:
            with self.subTest(authoritative=name):
                before = source_manifest.manifest()['sourceTreeSha256']
                self.write(name, b'changed authoritative input')
                self.assertNotEqual(source_manifest.manifest()['sourceTreeSha256'], before)

    def test_real_case_mock_and_config_source_remain_content_bound(self):
        for name, content in [
            ('fixtures/cases/demo.vilox.ts', b'changed test source'),
            ('fixtures/cases/mocks/search.json', b'{"results":[1]}'),
            ('fixtures/cases/mocks/search.yaml', b'rules: []\n'),
            ('fixtures/cases/vilox.config.ts', b'export default {};\n'),
        ]:
            with self.subTest(path=name):
                baseline = source_manifest.manifest()
                self.write(name, content)
                changed = source_manifest.manifest()
                self.assertNotEqual(changed['sourceTreeSha256'], baseline['sourceTreeSha256'])
                self.assertIn(name, [entry['path'] for entry in changed['files']])

    def test_kotlin_compiler_session_lifecycle_does_not_change_source(self):
        self.write('device/android/app/src/main/NativeExecutor.kt', b'author source')
        baseline = source_manifest.manifest()
        session = self.write('device/android/.kotlin/sessions/kotlin-compiler-123.salive', b'alive')
        self.assertEqual(source_manifest.manifest(), baseline)
        session.write_bytes(b'compiler session changed')
        self.assertEqual(source_manifest.manifest(), baseline)
        session.unlink()
        self.assertEqual(source_manifest.manifest(), baseline)
        self.write('device/android/app/src/main/NativeExecutor.kt', b'changed author source')
        self.assertNotEqual(source_manifest.manifest()['sourceTreeSha256'], baseline['sourceTreeSha256'])

    def test_lab_and_extension_sources_are_bound_without_native_build_caches(self):
        for name in [
            'lab/prepare.py', 'lab/tests/flows.vilox.ts',
            'lab/app/ios/Networking/Package.resolved', 'lab/app/web/lab-clip.mp4',
            'extensions/bilibili/manifest.json',
        ]:
            with self.subTest(path=name):
                before = source_manifest.manifest()['sourceTreeSha256']
                path = self.write(name, b'author source or locked material')
                created = source_manifest.manifest()['sourceTreeSha256']
                self.assertNotEqual(created, before)
                path.write_bytes(b'changed material')
                self.assertNotEqual(source_manifest.manifest()['sourceTreeSha256'], created)
        baseline = source_manifest.manifest()
        for name in [
            'lab/app/ios/Networking/.build/checkouts/nio/Source.swift',
            'lab/app/harmony/entry/.cxx/default/lib.o',
        ]:
            self.write(name, b'rebuildable compiler output')
            self.assertEqual(source_manifest.manifest(), baseline)

    def test_only_exact_runtime_directory_is_excluded(self):
        for name in [
            'fixtures/cases/.vilox.ts',
            'fixtures/cases/.vilox-source/helper.ts',
            'fixtures/cases/mocks/vilox.json',
        ]:
            with self.subTest(path=name):
                baseline = source_manifest.manifest()
                path = self.write(name, b'author source')
                created = source_manifest.manifest()
                self.assertNotEqual(created['sourceTreeSha256'], baseline['sourceTreeSha256'])
                self.assertIn(name, [entry['path'] for entry in created['files']])
                path.write_bytes(b'changed author source')
                self.assertNotEqual(source_manifest.manifest()['sourceTreeSha256'], created['sourceTreeSha256'])


if __name__ == '__main__':
    unittest.main()
