#!/usr/bin/env python3
"""Execute production IR, Act flow and input submitter against a controlled SDK."""
from pathlib import Path
import json
import subprocess
import tempfile

here = Path(__file__).resolve().parent
ios = here.parent
selector_corpus = ios.parents[1] / 'contracts/testdata/native-selector-cases.json'
source = (ios / 'Runner/NativeExecutor.swift').read_text()

# Inspect the actual target -> source phase -> build file -> file reference
# graph; a mere project file reference would not compile the identity source.
project = json.loads(subprocess.check_output(['plutil', '-convert', 'json', '-o', '-',
    str(ios / 'Vilox.xcodeproj/project.pbxproj')]))['objects']
targets = [value for value in project.values() if value.get('isa') == 'PBXNativeTarget' and value.get('name') == 'ViloxAutomation']
assert len(targets) == 1, 'exactly one Runner target required'
compiled = [project[project[entry]['fileRef']]['path']
    for phase in targets[0]['buildPhases'] if project[phase]['isa'] == 'PBXSourcesBuildPhase'
    for entry in project[phase]['files']]
assert 'Shared/NativeIdentity.swift' in compiled, 'NativeIdentity.swift must be a compiled Runner source'
print('Runner build membership: NativeIdentity.swift is compiled', flush=True)

def section(start, end):
    assert source.count(start) == 1 and source.count(end) == 1, 'production Act source boundary changed'
    return start + source.split(start, 1)[1].split(end, 1)[0]

guards = section('private enum NativeHitPointGuard', '/// Captures and SDK calls belong to one replaceable execution session.')
capabilities = section('    func capabilities()', '    private func capture(')
submit = section('    private func perform(', '    private func background(')
flow = section('    @MainActor\n    private final class ActRun', '    func act(_ request: NativeActRequest, task: ExecutionSession.Task, started: UInt64)')
hydrate = section('    private func actionTarget(', '    private func validateVisualPixels(').replace('private func actionTarget(', 'private func hydratedActionTarget(')
projection = 'private enum NativeCaptureTree' + source.split('private enum NativeCaptureTree', 1)[1]
type_preparation = '        case "type":' + source.split('\n        case "type":', 1)[1].split('\n        case "key":', 1)[0]
keyboard_preparation = section('        // Text records use the keyboard destination', '        switch operation {')
fixture = (here / 'native-act.swift').read_text()
fixture = fixture.replace('// PRODUCTION_GUARDS', guards).replace('// PRODUCTION_CAPABILITIES', capabilities).replace('// PRODUCTION_KEYBOARD_PREPARATION', keyboard_preparation).replace('// PRODUCTION_TYPE_PREPARATION', type_preparation).replace('// PRODUCTION_PERFORM', submit).replace('// PRODUCTION_ACT', flow).replace('// PRODUCTION_HYDRATION', hydrate).replace('// PRODUCTION_PROJECTION', projection)

with tempfile.TemporaryDirectory(prefix='vilox-ios-native-act-') as directory:
    root = Path(directory)
    generated = root / 'NativeActCheck.swift'
    generated.write_text(fixture)
    binary = root / 'check'
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', str(ios / 'Shared/JSONValue.swift'),
        str(ios / 'Shared/Generated.swift'), str(ios / 'Runner/ExecutionSession.swift'), str(ios / 'Runner/NativeSelector.swift'), str(ios / 'Runner/NativeReadError.swift'),
        str(generated), '-o', str(binary)], check=True)
    subprocess.run([str(binary), str(selector_corpus)], check=True, timeout=30)
