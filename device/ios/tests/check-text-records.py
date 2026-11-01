#!/usr/bin/env python3
"""Exercise production clear construction/dispatch without injecting device input."""
from pathlib import Path
import argparse
import subprocess
import tempfile

HERE = Path(__file__).resolve().parent
parser = argparse.ArgumentParser()
parser.add_argument('--source', type=Path, default=HERE.parent / 'Runner/NativeEvents.m')
parser.add_argument('--fixture', type=Path, default=HERE / 'native-text-records.m')
args = parser.parse_args()
source = args.source.read_text()

def section(start, end):
    if source.count(start) != 1 or source.count(end) != 1:
        raise SystemExit('Native text record source boundary changed')
    return start + source.split(start, 1)[1].split(end, 1)[0]

declarations = section('@interface NSObject (ViloxXCTestEvents)', '@interface XCUIElement (ViloxCapture)')
requires = section('static BOOL ViloxRequires', 'static BOOL ViloxCaptureReject')
construction = section('+ (id)recordForOperation:', '+ (id)pinchRecordAtCenter:')
submission = section('+ (BOOL)submitRecord:', '+ (NSDictionary *)lifecycle:')

with tempfile.TemporaryDirectory(prefix='vilox-native-text-record-') as directory:
    root = Path(directory)
    (root / 'NativeTextRecords.inc').write_text(declarations + requires +
        '@implementation ViloxNativeEvents\n' + construction + submission + '@end\n')
    binary = root / 'check'
    subprocess.run(['xcrun', 'clang', '-fobjc-arc', '-fblocks', '-Wall', '-Wextra', '-Werror',
                    '-framework', 'Foundation', '-framework', 'CoreGraphics', '-I', str(root),
                    str(args.fixture), '-o', str(binary)], check=True)
    subprocess.run([str(binary)], check=True)
