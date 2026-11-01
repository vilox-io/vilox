#!/usr/bin/env python3
"""Exercise the actual native schema validator/response wrapper, without XCTest."""
from pathlib import Path
import json
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
IOS = HERE.parent
with tempfile.TemporaryDirectory(prefix='vilox-native-schema-') as directory:
    binary = Path(directory) / 'schema-checks'
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', '-parse-as-library',
                    str(IOS / 'Shared/JSONValue.swift'),
                    str(IOS / 'Runner/NativeReadError.swift'),
                    str(HERE / 'native-schema-validator.swift'), '-o', str(binary)], check=True)
    # Derived schemas exercise the evaluator's branch accounting and schema
    # expansion without introducing another nested payload or public contract.
    schema = json.loads((IOS / 'Shared/schema.json').read_text())
    defs = schema['$defs']
    defs['Expansion0'] = {'$ref': '#/$defs/NativeCandidate'}
    for index in range(1, 257):
        defs[f'Expansion{index}'] = {'allOf': [{'$ref': f'#/$defs/Expansion{index - 1}'}]}
    for keyword, name in [('oneOf', 'OverlapOne'), ('anyOf', 'OverlapAny')]:
        defs[name] = {keyword: [{'required': ['left']}, {'required': ['right']}]}
    derived = Path(directory) / 'derived-schema.json'
    derived.write_text(json.dumps(schema))
    subprocess.run([str(binary), str(IOS / 'Shared/schema.json'), str(derived)], check=True)
