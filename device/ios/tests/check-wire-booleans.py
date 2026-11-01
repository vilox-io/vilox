#!/usr/bin/env python3
"""Check actual native boolean producers through Foundation JSON, without XCTest."""
from pathlib import Path
import argparse
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
parser = argparse.ArgumentParser()
parser.add_argument('--source', type=Path, default=HERE.parent / 'Runner/NativeEvents.m')
SOURCE = parser.parse_args().source.read_text()


def section(start, end):
    if SOURCE.count(start) != 1 or SOURCE.count(end) != 1:
        raise SystemExit('Native wire boolean test source boundary changed')
    return start + SOURCE.split(start, 1)[1].split(end, 1)[0]


declarations = section('@interface NSObject (ViloxXCTestEvents)', '@interface XCUIElement (ViloxCapture)')
requirements = section('static BOOL ViloxRequires', '// This is a finite mapping')
capture = section('static BOOL ViloxHasTypedGetter', '// Only a change between bookends')
capture += section('static NSString *ViloxCanonicalValue', 'static NSString *ViloxProjectedText')
capture += section('static NSArray<NSNumber *> *ViloxCapturedHitPoint', 'static NSDictionary<NSString *, NSNumber *> *ViloxIdentityCounts')
capture += section('static NSDictionary<NSString *, NSNumber *> *ViloxIdentityCounts', '// requestSnapshot sanitizes its transport attributes itself')
geometry = section('+ (NSDictionary *)geometryForApplication:', '+ (NSDictionary *)screenshotForApplication:')
text_state = section('+ (NSNumber *)keyboardFocusForElement:', '+ (id)recordForOperation:')
target_state = section('+ (NSDictionary *)targetStateForElement:', '+ (NSNumber *)keyboardFocusForElement:')

with tempfile.TemporaryDirectory(prefix='vilox-native-wire-booleans-') as directory:
    path = Path(directory)
    (path / 'NativeWireHelpers.inc').write_text(declarations + requirements + capture)
    (path / 'NativeWireGeometry.inc').write_text(geometry)
    (path / 'NativeWireTextState.inc').write_text(text_state)
    (path / 'NativeWireTargetState.inc').write_text(target_state)
    binary = path / 'check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-fblocks', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-framework', 'CoreGraphics',
                    '-I', str(path), str(HERE / 'native-wire-booleans.m'), '-o', str(binary)], check=True)
    subprocess.run([str(binary)], check=True)
