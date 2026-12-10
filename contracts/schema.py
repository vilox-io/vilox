"""Compile the Engine and native protocol roots from their owned definitions.

Shared definitions are authored once. Native output never includes Engine
methods or definitions, so an Engine-only change cannot alter native bindings.
"""
import copy
import json
from pathlib import Path


def compile_contracts(directory: Path):
    documents = {name: json.loads((directory / name).read_text()) for name in
                 ("schema.json", "native.schema.json", "shared.schema.json")}
    owners = {}
    for filename, document in documents.items():
        for name in document["$defs"]:
            if name in owners:
                raise ValueError(f"Duplicate contract definition: {name}")
            owners[name] = filename

    def flatten(root, include_all=False):
        result = copy.deepcopy(documents[root])
        selected = {}

        def walk(value, owner):
            if isinstance(value, dict):
                if "$ref" in value:
                    target = value["$ref"]
                    resource, separator, fragment = target.partition("#/$defs/")
                    if not separator or resource not in ("", *documents):
                        raise ValueError(f"Unsupported contract reference: {target}")
                    resource = resource or owner
                    if owners.get(fragment) != resource:
                        raise ValueError(f"Contract reference has wrong owner: {target} in {owner}")
                    value["$ref"] = "#/$defs/" + fragment
                    include(fragment)
                for key, child in value.items():
                    if key != "$ref":
                        walk(child, owner)
            elif isinstance(value, list):
                for child in value:
                    walk(child, owner)

        def include(name):
            if name in selected:
                return
            owner = owners[name]
            selected[name] = copy.deepcopy(documents[owner]["$defs"][name])
            walk(selected[name], owner)

        for name in (owners if include_all else documents[root]["$defs"]):
            include(name)
        for key, value in result.items():
            if key != "$defs":
                walk(value, root)
        result["$defs"] = dict(sorted(selected.items()))
        return result

    native = flatten("native.schema.json")
    engine = flatten("schema.json", include_all=True)
    native_inputs = native["x-input-operations"]
    engine_inputs = engine.get("x-input-operations", {})
    if set(native_inputs) & set(engine_inputs):
        raise ValueError("Duplicate native and Engine input operations")
    device_operations = native.get("x-device-operations", {})
    if set(native_inputs) & set(device_operations):
        raise ValueError("Duplicate native input and device operations")
    engine["x-input-operations"] = {**copy.deepcopy(native_inputs), **engine_inputs}
    engine["x-platform-input-defaults"] = copy.deepcopy(native["x-platform-input-defaults"])
    # Device-scoped diagnostics are executable by the native runtime but are
    # deliberately absent from the public input-operation union.
    engine["x-device-operations"] = copy.deepcopy(device_operations)
    return engine, native


def encode(document):
    return (json.dumps(document, ensure_ascii=False, indent=2) + "\n").encode()
