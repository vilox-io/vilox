#!/usr/bin/env python3
"""Compile actual capture identity/hierarchy functions with isolated Foundation fixtures.

This does not load XCTest, build a Runner, or discover or operate a device.
"""
from pathlib import Path
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
SOURCE = (HERE.parent / 'Runner/NativeEvents.m').read_text()


def section(start, end):
    if SOURCE.count(start) != 1 or SOURCE.count(end) != 1:
        raise SystemExit('Native identity test source boundary changed')
    return SOURCE.split(start, 1)[1].split(end, 1)[0]


declarations = '@interface NSObject (ViloxXCTestEvents)' + section(
    '@interface NSObject (ViloxXCTestEvents)', '@interface XCUIElement (ViloxCapture)')
identity = 'static BOOL ViloxHasTypedGetter' + section(
    'static BOOL ViloxHasTypedGetter', 'static NSString *ViloxRawString')
same_element = 'static BOOL ViloxSameCapturedElement' + section(
    'static BOOL ViloxSameCapturedElement', 'static BOOL ViloxValueProjectionMatches')
wants_field = 'static BOOL ViloxWantsField' + section('static BOOL ViloxWantsField', 'static NSDictionary *ViloxSnapshotFacts')
hierarchy = wants_field + 'static NSDictionary<NSString *, NSNumber *> *ViloxIdentityCounts' + section(
    'static NSDictionary<NSString *, NSNumber *> *ViloxIdentityCounts', '// requestSnapshot sanitizes its transport attributes itself')

with tempfile.TemporaryDirectory(prefix='vilox-native-identity-') as directory:
    path = Path(directory)
    (path / 'NativeIdentity.inc').write_text(declarations + identity + same_element)
    (path / 'NativeHierarchy.inc').write_text(hierarchy)
    binary = path / 'check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-framework', 'CoreGraphics',
                    '-I', str(path), str(HERE / 'native-identity.m'), '-o', str(binary)], check=True)
    subprocess.run([str(binary)], check=True)
    header = (HERE.parent / 'Runner/NativeEvents.h').read_text()
    error_types = header.split('FOUNDATION_EXPORT NSErrorDomain const ViloxNativeErrorDomain;', 1)[1].split('// The only Objective-C', 1)[0]
    # Value fixtures exercise error/identity primitives, not the independent
    # capture timer. Keep unrelated timer dependencies out of this source slice.
    helpers = 'NSErrorDomain const ViloxNativeErrorDomain' + section(
        'NSErrorDomain const ViloxNativeErrorDomain', 'typedef struct {\n    uint64_t started;')
    helpers += 'static BOOL ViloxRequires' + section(
        'static BOOL ViloxRequires', 'static NSString *ViloxRole')
    values = 'static NSString *ViloxRawString' + section(
        'static NSString *ViloxRawString', '// XCUIHitPointResult returns a logical screen CGPoint')
    complete = 'static NSDictionary *ViloxCompleteEditableFacts' + section(
        'static NSDictionary *ViloxCompleteEditableFacts', 'static NSDictionary<NSString *, NSNumber *> *ViloxIdentityCounts')
    (path / 'NativeCaptureValue.inc').write_text(error_types + helpers + values + complete)
    value_binary = path / 'value-check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-I', str(path),
                    str(HERE / 'native-capture-value.m'), '-o', str(value_binary)], check=True)
    subprocess.run([str(value_binary)], check=True)
    attributes = 'static NSArray<NSString *> *ViloxHierarchyAttributeNames' + section(
        'static NSArray<NSString *> *ViloxHierarchyAttributeNames', 'static NSDictionary *ViloxVisibilityAttributes')
    (path / 'NativeAttributeNames.inc').write_text(declarations + attributes)
    attribute_binary = path / 'attribute-check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-I', str(path),
                    str(HERE / 'native-attribute-names.m'), '-o', str(attribute_binary)], check=True)
    subprocess.run([str(attribute_binary)], check=True)
    context = '+ (NSNumber *)foregroundForApplication:' + section(
        '+ (NSNumber *)foregroundForApplication:', '+ (NSDictionary *)geometryForApplication:')
    (path / 'NativeAppContext.inc').write_text(context)
    lifecycle = SOURCE.split('+ (NSDictionary *)lifecycle:', 1)[1].rsplit('@end', 1)[0]
    (path / 'NativeLifecycle.inc').write_text('+ (NSDictionary *)lifecycle:' + lifecycle)
    lifecycle_binary = path / 'lifecycle-check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-fblocks', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-I', str(path),
                    str(HERE / 'native-lifecycle.m'), '-o', str(lifecycle_binary)], check=True)
    subprocess.run([str(lifecycle_binary)], check=True)

subprocess.run(['python3', str(HERE / 'check-hit-point.py')], check=True)
subprocess.run(['python3', str(HERE / 'check-wire-booleans.py')], check=True)

subprocess.run(['python3', str(HERE / 'check-capture-bookends.py')], check=True)
subprocess.run(['python3', str(HERE / 'check-text-records.py')], check=True)
subprocess.run(['python3', str(HERE / 'check-candidate-geometry.py')], check=True)
