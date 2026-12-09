#!/usr/bin/env python3
"""Bump the Vilox product version from one authoritative source.

`.codex-plugin/plugin.json` owns the version. This tool propagates it to every
hand-written location, then regenerates contract bindings and the Harmony
UiTest bridge so a release carries one consistent identity. It edits the
working tree only; committing, tagging and pushing stay manual steps.

Integer build numbers (iOS CURRENT_PROJECT_VERSION, Harmony versionCode) are
read from the current tree and incremented by one, never hardcoded. They only
advance when the marketing version actually changes, so re-running the same
target version is idempotent.
"""
from pathlib import Path
import argparse, json, re, subprocess

ROOT = Path(__file__).resolve().parent.parent
PLUGIN = ROOT / '.codex-plugin/plugin.json'


def fail(message):
    raise SystemExit('bump-version: ' + message)


def parse_version(value):
    parts = value.split('.')
    if len(parts) != 3 or not all(re.fullmatch(r'0|[1-9][0-9]*', p) for p in parts):
        fail('version must be semantic X.Y.Z: ' + value)
    return value


def read_plugin_version():
    try:
        return json.loads(PLUGIN.read_text())['version']
    except Exception as error:
        fail('cannot read authoritative version from .codex-plugin/plugin.json: ' + str(error))


def sub_counted(path, pattern, replacement, count, dry):
    """Replace exactly `count` regex matches in one file, returning changed.

    Any other match count means the file layout drifted; the tool refuses to
    guess rather than edit the wrong span. The pattern matches the target
    version too, so the substitution can be byte-identical; only a real content
    change counts as an edit, which keeps re-running the same version a no-op.
    """
    text = path.read_text()
    matches = list(re.finditer(pattern, text))
    if len(matches) != count:
        fail('%s: expected %d match(es) for %r, found %d'
             % (path.relative_to(ROOT), count, pattern, len(matches)))
    updated = re.sub(pattern, replacement, text)
    if updated == text:
        return False
    if not dry:
        path.write_text(updated)
    return True


def json_version(path, dry):
    """Rewrite the root "version" of a package.json/package-lock.json file."""
    document = json.loads(path.read_text())
    changed = False
    if document.get('version') != TARGET:
        document['version'] = TARGET
        changed = True
    packages = document.get('packages')
    if isinstance(packages, dict) and isinstance(packages.get(''), dict):
        if packages[''].get('version') != TARGET:
            packages['']['version'] = TARGET
            changed = True
    if changed and not dry:
        path.write_text(json.dumps(document, indent=2) + '\n')
    return changed


def read_int(path, key, quoted):
    pattern = r'"%s"\s*=\s*"(\d+)"' % key if quoted else r'"%s"\s*:\s*(\d+)' % key
    match = re.search(pattern, path.read_text())
    if not match:
        fail('cannot read integer %s from %s' % (key, path.relative_to(ROOT)))
    return int(match.group(1))


def run(command):
    result = subprocess.run(command)
    if result.returncode:
        fail('command failed (%d): %s' % (result.returncode, ' '.join(str(c) for c in command)))


parser = argparse.ArgumentParser(description='Bump the Vilox product version across every hand-written location.')
parser.add_argument('version', help='semantic version X.Y.Z, for example 0.0.6')
parser.add_argument('--check-only', action='store_true', help='report what would change without writing')
args = parser.parse_args()

TARGET = parse_version(args.version)
current = read_plugin_version()
version_changed = TARGET != current
dry = args.check_only
edits = []


def edit(relative, pattern, replacement, count):
    if sub_counted(ROOT / relative, pattern, replacement, count, dry) and relative not in edits:
        edits.append(relative)


# plugin.json is the authoritative source; write it through JSON so the rest
# of the document is untouched.
document = json.loads(PLUGIN.read_text())
if document.get('version') != TARGET:
    if not dry:
        document['version'] = TARGET
        PLUGIN.write_text(json.dumps(document, indent=2) + '\n')
    edits.append('.codex-plugin/plugin.json')

# Marketing-version (X.Y.Z) textual locations.
edit('engine/cmd/vilox/main.go', r'buildVersion = "[0-9]+\.[0-9]+\.[0-9]+"', 'buildVersion = "' + TARGET + '"', 1)
edit('worker/src/index.ts', r'VERSION = "[0-9]+\.[0-9]+\.[0-9]+"', 'VERSION = "' + TARGET + '"', 1)
edit('device/android/app/build.gradle.kts', r'versionName = "[0-9]+\.[0-9]+\.[0-9]+"', 'versionName = "' + TARGET + '"', 1)
edit('device/harmony/AppScope/app.json5', r'"versionName": "[0-9]+\.[0-9]+\.[0-9]+"', '"versionName": "' + TARGET + '"', 1)
edit('device/harmony/oh-package.json5', r'"version": "[0-9]+\.[0-9]+\.[0-9]+"', '"version": "' + TARGET + '"', 1)
edit('device/harmony/entry/oh-package.json5', r'"version": "[0-9]+\.[0-9]+\.[0-9]+"', '"version": "' + TARGET + '"', 1)
edit('device/ios/Vilox.xcodeproj/project.pbxproj', r'MARKETING_VERSION" = "[0-9]+\.[0-9]+\.[0-9]+"', 'MARKETING_VERSION" = "' + TARGET + '"', 2)

# JSON package versions (package.json + package-lock.json pairs).
for relative in ('worker/package.json', 'worker/package-lock.json', 'studio/package.json', 'studio/package-lock.json'):
    if json_version(ROOT / relative, dry):
        edits.append(relative)

# Integer build numbers: read current, advance by one only on a real version
# change, and write back. They are independent of the marketing string.
pbxproj = ROOT / 'device/ios/Vilox.xcodeproj/project.pbxproj'
appjson = ROOT / 'device/harmony/AppScope/app.json5'
ios_build = read_int(pbxproj, 'CURRENT_PROJECT_VERSION', quoted=True)
harmony_build = read_int(appjson, 'versionCode', quoted=False)
if version_changed:
    ios_build += 1
    harmony_build += 1
    edit('device/ios/Vilox.xcodeproj/project.pbxproj', r'CURRENT_PROJECT_VERSION" = "\d+"', 'CURRENT_PROJECT_VERSION" = "%d"' % ios_build, 2)
    edit('device/harmony/AppScope/app.json5', r'"versionCode": \d+', '"versionCode": %d' % harmony_build, 1)

report = {'version': TARGET, 'previous': current, 'versionChanged': version_changed,
          'iosBuildNumber': ios_build, 'harmonyBuildNumber': harmony_build, 'edited': edits}

if dry:
    print(json.dumps({'checkOnly': True, **report}, indent=2))
    raise SystemExit(0)

# Regenerate contract bindings and the Harmony bridge. Generation is driven by
# the schema and native source hashes, not the marketing version, so a pure
# version bump regenerates byte-identical outputs and adds no diff noise.
run(['python3', str(ROOT / 'contracts/generate.py')])
run(['python3', str(ROOT / 'scripts/build-harmony.py'), '--bridge-only'])

print(json.dumps(report, indent=2))
