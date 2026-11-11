#!/usr/bin/env python3
"""Sync Lab release metadata from the product source and its native build number.

Run before native Lab builds, then xcodegen in lab/app/ios. --check never writes.
This does not touch Dev's independent version or any product metadata.
"""
import argparse
import json
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def outputs():
    release = json.loads((ROOT / '.codex-plugin/plugin.json').read_text())['version']
    build = json.loads((ROOT / 'device/harmony/AppScope/app.json5').read_text())['app']['versionCode']
    result = {}
    path = ROOT / 'lab/extensions/testing/vilox-plugin.json'
    extension = json.loads(path.read_text())
    extension['version'] = release
    result[path] = (json.dumps(extension, ensure_ascii=False, indent=2) + '\n').encode()
    for name in ['lab/app/harmony/oh-package.json5', 'lab/app/harmony/entry/oh-package.json5']:
        path = ROOT / name
        result[path] = re.sub(r'("version"\s*:\s*")[^"]+(")',
                              lambda m: m[1] + release + m[2], path.read_text()).encode()
    path = ROOT / 'lab/app/harmony/AppScope/app.json5'
    text = re.sub(r'("versionName"\s*:\s*")[^"]+"', lambda m: m[1] + release + '"', path.read_text())
    text = re.sub(r'("versionCode"\s*:\s*)\d+', lambda m: m[1] + str(build), text)
    result[path] = text.encode()
    path = ROOT / 'lab/app/android/app/build.gradle.kts'
    text = re.sub(r'versionName\s*=\s*"[^"]+"', 'versionName = ' + json.dumps(release), path.read_text())
    text = re.sub(r'versionCode\s*=\s*\d+', 'versionCode = ' + str(build), text)
    result[path] = text.encode()
    path = ROOT / 'lab/app/ios/project.yml'
    text = re.sub(r'MARKETING_VERSION:\s*"[^"]+"', 'MARKETING_VERSION: ' + json.dumps(release), path.read_text())
    text = re.sub(r'CURRENT_PROJECT_VERSION:\s*"[^"]+"', 'CURRENT_PROJECT_VERSION: "' + str(build) + '"', text)
    result[path] = text.encode()
    for asset in ['hybrid.html', 'lab-poster.png', 'lab-clip.mp4']:
        result[ROOT / 'lab/app/harmony/entry/src/main/resources/rawfile' / asset] = (ROOT / 'lab/app/web' / asset).read_bytes()
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--check', action='store_true')
    args = parser.parse_args()
    stale = []
    for path, expected in outputs().items():
        if args.check:
            if not path.is_file() or path.read_bytes() != expected:
                stale.append(str(path.relative_to(ROOT)))
        else:
            path.write_bytes(expected)
    if stale:
        raise SystemExit('Lab release metadata/assets need sync: ' + ', '.join(stale))
    print('Lab release metadata and shared web asset ' + ('verified' if args.check else 'synced'))


if __name__ == '__main__':
    main()
