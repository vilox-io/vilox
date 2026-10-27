"""Exercise protocol ownership using the actual authored roots and compiler."""
import importlib.util
import json
from pathlib import Path
import shutil
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location("contract_roots", ROOT / "contracts/schema.py")
compiler = importlib.util.module_from_spec(spec)
spec.loader.exec_module(compiler)


class ContractRootsTest(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.root = Path(self.folder.name)
        for name in ["schema.json", "native.schema.json", "shared.schema.json"]:
            shutil.copy2(ROOT / "contracts" / name, self.root / name)

    def edit(self, filename, callback):
        path = self.root / filename
        document = json.loads(path.read_text())
        callback(document)
        path.write_text(json.dumps(document))

    def test_model_and_workspace_changes_do_not_change_native_contract(self):
        engine, native = compiler.compile_contracts(self.root)
        self.assertTrue({"ModelSettings", "Workspace", "PlannedCase"} <= engine["$defs"].keys())
        self.assertFalse({"ModelSettings", "Workspace", "PlannedCase", "Observation"} & native["$defs"].keys())
        self.assertNotIn("x-methods", native)
        self.edit("schema.json", lambda d: d["$defs"]["Workspace"]["properties"].update(
            proposalField={"type": "string"}))
        next_engine, next_native = compiler.compile_contracts(self.root)
        self.assertNotEqual(compiler.encode(engine), compiler.encode(next_engine))
        self.assertEqual(compiler.encode(native), compiler.encode(next_native))

    def test_web_inputs_belong_to_engine_not_native_executor(self):
        engine, native = compiler.compile_contracts(self.root)
        web = {"web.click", "web.fill", "web.scroll"}
        self.assertTrue(web <= engine["x-input-operations"].keys())
        self.assertFalse(web & native["x-input-operations"].keys())
        self.assertTrue(all(not engine["x-input-operations"][op]["x-requires-observation"] for op in web))
        self.assertNotIn("WebBinding", native["$defs"])

    def test_shared_geometry_changes_reach_both_consumers(self):
        engine, native = compiler.compile_contracts(self.root)
        self.edit("shared.schema.json", lambda d: d["$defs"]["UINode"]["properties"].update(
            geometryRevision={"type": "string"}))
        next_engine, next_native = compiler.compile_contracts(self.root)
        self.assertNotEqual(compiler.encode(engine), compiler.encode(next_engine))
        self.assertNotEqual(compiler.encode(native), compiler.encode(next_native))
        self.assertEqual(next_engine["$defs"]["UINode"], next_native["$defs"]["UINode"])

    def test_wrong_definition_owner_is_not_silently_resolved_by_name(self):
        self.edit("native.schema.json", lambda d: d["$defs"]["NativeCommand"]["properties"].update(
            observation={"$ref": "shared.schema.json#/$defs/NativeCaptureRef"}))
        with self.assertRaisesRegex(ValueError, "wrong owner"):
            compiler.compile_contracts(self.root)

    def test_duplicate_definition_is_rejected(self):
        self.edit("schema.json", lambda d: d["$defs"].update(UINode={"type": "object"}))
        with self.assertRaisesRegex(ValueError, "Duplicate"):
            compiler.compile_contracts(self.root)


if __name__ == "__main__":
    unittest.main()
