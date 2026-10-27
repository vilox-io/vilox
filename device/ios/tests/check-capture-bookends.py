#!/usr/bin/env python3
"""Execute production bookend serialization/projection and observe wire code.

Only the frozen facts and capture boundary are fixtures. No XCTest is loaded,
no Runner is built, and no device is discovered or operated.
"""
from pathlib import Path
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
native = (HERE.parent / 'Runner/NativeEvents.m').read_text()
swift = (HERE.parent / 'Runner/NativeExecutor.swift').read_text()


def section(source, start, end):
    if source.count(start) != 1 or source.count(end) != 1:
        raise SystemExit('Native capture bookend source boundary changed')
    return start + source.split(start, 1)[1].split(end, 1)[0]


editable = section(native, 'static BOOL ViloxEditableType', '// This is a finite mapping')
role = section(native, 'static NSString *ViloxRole', 'static BOOL ViloxHasTypedGetter')
text = section(native, 'static NSString *ViloxProjectedText', '// XCElementSnapshot getters can fault through AX')
node = section(native, 'static NSDictionary *ViloxSerializeCaptureNode', '@implementation ViloxNativeEvents')
project = 'private enum NativeCaptureTree' + swift.split('private enum NativeCaptureTree', 1)[1]
observe = section(swift, '    func observe(projection: String) throws -> [String: Any] {', '    private func logicalPoint')
if swift.count('private enum NativeCaptureTree') != 1:
    raise SystemExit('Native capture projection source boundary changed')
# Fixture execution below proves each pure helper uses its own input. These
# call-site checks separately bind that helper to the real AFTER materialization.
for binding in [
    '[peerNodes addObject:ViloxSerializeCaptureNode(afterFacts[index], visibleAfterChildren[index], confirmed)]',
    'if (foreground && wantsTree && wantsPixels) result[@"peerNodes"] = [peerNodes copy]',
]:
    if native.count(binding) != 1:
        raise SystemExit('Native peer lost its independent AFTER source')

with tempfile.TemporaryDirectory(prefix='vilox-capture-bookends-') as directory:
    path = Path(directory)
    (path / 'NativeCaptureNode.inc').write_text(editable + role + text + node)
    binary = path / 'native-check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-framework', 'CoreGraphics',
                    '-I', str(path), str(HERE / 'native-capture-bookends.m'), '-o', str(binary)], check=True)
    sample = path / 'scalar-node.json'
    subprocess.run([str(binary), str(sample)], check=True)
    main = path / 'main.swift'
    fixture = (HERE / 'native-capture-bookends.swift').read_text()
    if fixture.count('// PRODUCTION_OBSERVE') != 1:
        raise SystemExit('Native capture observe fixture boundary changed')
    fixture = fixture.replace('// PRODUCTION_OBSERVE', observe)
    errors = (HERE.parent / 'Runner/NativeReadError.swift').read_text()
    main.write_text('import Foundation\nimport CoreGraphics\nimport Dispatch\n' + errors + project + fixture)
    swift_binary = path / 'swift-check'
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', str(HERE.parent / 'Shared/JSONValue.swift'), str(main), '-framework', 'Foundation',
                    '-framework', 'CoreGraphics', '-o', str(swift_binary)], check=True)
    subprocess.run([str(swift_binary), str(sample), str(HERE.parent.parent.parent / 'contracts/generated/native-schema.json')], check=True)
