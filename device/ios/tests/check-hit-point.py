#!/usr/bin/env python3
"""Execute the actual capture/dispatch hit-point guards, without XCTest or devices."""
from pathlib import Path
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
native = (HERE.parent / 'Runner/NativeEvents.m').read_text()
swift = (HERE.parent / 'Runner/NativeExecutor.swift').read_text()


def section(source, start, end):
    if source.count(start) != 1 or source.count(end) != 1:
        raise SystemExit('Native hit-point test source boundary changed')
    return start + source.split(start, 1)[1].split(end, 1)[0]


declarations = section(native, '@interface NSObject (ViloxXCTestEvents)', '@interface XCUIElement (ViloxCapture)')
getter = section(native, 'static BOOL ViloxHasTypedGetter', '// Preserve every field used by the current XCTest')
point = section(native, 'static NSArray<NSNumber *> *ViloxCapturedHitPoint', 'static NSDictionary *ViloxSnapshotFacts')
source = section(native, 'static id ViloxSnapshotAttributeDataSource', 'static id<XCUIElementSnapshot> ViloxVisibleSnapshot')
guard = section(swift, 'private enum NativeHitPointGuard', '/// Captures and SDK calls belong to one replaceable execution session.')

with tempfile.TemporaryDirectory(prefix='vilox-native-hit-point-') as directory:
    path = Path(directory)
    (path / 'NativeHitPoint.inc').write_text(declarations + getter + point)
    native_binary = path / 'native-check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-framework', 'CoreGraphics',
                    '-I', str(path), str(HERE / 'native-hit-point.m'), '-o', str(native_binary)], check=True)
    subprocess.run([str(native_binary)], check=True)
    header = (HERE.parent / 'Runner/NativeEvents.h').read_text()
    error_types = header.split('FOUNDATION_EXPORT NSErrorDomain const ViloxNativeErrorDomain;', 1)[1].split('// The only Objective-C', 1)[0]
    # Snapshot-source fixtures need error/identity primitives, not capture timing.
    helpers = section(native, 'NSErrorDomain const ViloxNativeErrorDomain',
                      'typedef struct {\n    uint64_t started;')
    helpers += section(native, 'static BOOL ViloxRequires', 'static NSString *ViloxRole')
    values = section(native, 'static NSString *ViloxRawString', '// XCUIHitPointResult returns a logical screen CGPoint')
    complete = section(native, 'static NSDictionary *ViloxCompleteEditableFacts', 'static NSDictionary<NSString *, NSNumber *> *ViloxIdentityCounts')
    (path / 'NativeCaptureValue.inc').write_text(error_types + helpers + values + complete)
    (path / 'NativeSnapshotSource.inc').write_text(declarations + getter + source)
    source_binary = path / 'source-check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-Wall', '-Wextra', '-Werror',
                    '-DVILOX_SNAPSHOT_SOURCE_TEST', '-framework', 'Foundation',
                    '-I', str(path), str(HERE / 'native-capture-value.m'), '-o', str(source_binary)], check=True)
    subprocess.run([str(source_binary)], check=True)
    main = path / 'main.swift'
    main.write_text('import Foundation\nimport CoreGraphics\n' + guard + (HERE / 'native-hit-point.swift').read_text())
    swift_binary = path / 'swift-check'
    subprocess.run(['xcrun', 'swiftc', '-warnings-as-errors', str(main), '-framework', 'Foundation',
                    '-framework', 'CoreGraphics', '-o', str(swift_binary)], check=True)
    subprocess.run([str(swift_binary)], check=True)
