#!/usr/bin/env python3
"""Check the sole build root and cross-platform product identities."""
from pathlib import Path
import importlib.util
import json
import re
import plistlib
import tomllib

ROOT = Path(__file__).resolve().parent.parent
obsolete = (
    'vilox-next', 'src', 'packages', 'electron', 'web', 'network', 'vendor',
    'android-helper', 'android-demo', 'ios-demo', 'harmony-demo', 'harmony-runner',
    'host', 'studio', 'host-ocr', 'agents', 'conformance', 'benchmarks', 'examples',
    'package.json', 'package-lock.json', 'electron-builder.yml',
    'electron-builder.release.cjs', 'tsconfig.json', 'tsconfig.web.json', 'vite.config.ts',
)
errors = [f'obsolete build entry remains: {name}' for name in obsolete if (ROOT / name).exists()]
if (ROOT / 'engine/cmd/viloxd').exists():
    errors.append('obsolete Engine command remains: engine/cmd/viloxd')
required = ('contracts/schema.json', 'engine/go.mod', 'engine/cmd/vilox/main.go',
            'engine/cmd/vilox-engine/main.go', 'worker/package-lock.json',
            'desktop/package-lock.json', 'desktop/src-tauri/Cargo.lock',
            'device/ios/Vilox.xcodeproj/project.pbxproj', 'docs/PRODUCT-PLAN.md')
errors += [f'missing build source: {name}' for name in required if not (ROOT / name).is_file()]


def load(name):
    return json.loads((ROOT / name).read_text())


if load('worker/package.json')['name'] != '@vilox/test' or load('worker/package.json').get('private') is not True:
    errors.append('author package identity differs')
if load('fixtures/cases/package.json')['devDependencies'] != {'@vilox/test': 'file:../../worker'}:
    errors.append('fixture author runtime is not the sole SDK')
tauri = load('desktop/src-tauri/tauri.conf.json')
if tauri['identifier'] != 'dev.vilox.studio' or tauri['productName'] != 'Vilox Studio':
    errors.append('desktop product identity differs')
for name, identity in [('device/harmony/AppScope/app.json5', 'dev.vilox.mobile'),
                       ('fixtures/harmony/AppScope/app.json5', 'dev.vilox.demo')]:
    if load(name)['app']['bundleName'] != identity:
        errors.append(f'Harmony identity differs: {name}')
for name, identity in [('device/android/app/build.gradle.kts', 'dev.vilox.mobile'),
                       ('device/android/demo/build.gradle.kts', 'dev.vilox.demo')]:
    if not re.search(r'applicationId\s*=\s*"' + re.escape(identity) + '"', (ROOT / name).read_text()):
        errors.append(f'Android identity differs: {name}')

# Product release identity is separate from the execution protocol. Compare
# source metadata and lockfiles so CLI/native builds cannot silently lag Studio.
release = load('.codex-plugin/plugin.json')['version']
for name in ['worker/package.json', 'desktop/package.json', 'desktop/src-tauri/tauri.conf.json',
             'device/harmony/oh-package.json5', 'device/harmony/entry/oh-package.json5',
             'fixtures/extensions/demo-testing/vilox-plugin.json',
             'fixtures/harmony/oh-package.json5', 'fixtures/harmony/entry/oh-package.json5']:
    if load(name)['version'] != release:
        errors.append(f'product version differs: {name}')
for name in ['worker/package-lock.json', 'desktop/package-lock.json']:
    lock = load(name)
    if lock['version'] != release or lock['packages']['']['version'] != release:
        errors.append(f'product lock version differs: {name}')
if load('fixtures/cases/package-lock.json')['packages']['../../worker']['version'] != release:
    errors.append('fixture local author runtime lock version differs')
for name, expression in [('worker/src/index.ts', r'export const VERSION = "([^"]+)"'),
                         ('engine/cmd/vilox/main.go', r'var buildVersion = "([^"]+)"')]:
    match = re.search(expression, (ROOT / name).read_text())
    if match is None or match[1] != release:
        errors.append(f'compiled product version differs: {name}')
rust = tomllib.loads((ROOT / 'desktop/src-tauri/Cargo.toml').read_text())
rust_lock = tomllib.loads((ROOT / 'desktop/src-tauri/Cargo.lock').read_text())
if rust['package']['version'] != release or [item['version'] for item in rust_lock['package'] if item['name'] == 'vilox-desktop'] != [release]:
    errors.append('Studio Rust version/lock differs')
build_numbers = []
for name in ['device/android/app/build.gradle.kts', 'device/android/demo/build.gradle.kts']:
    text = (ROOT / name).read_text()
    version = re.search(r'versionName\s*=\s*"([^"]+)"', text)
    number = re.search(r'versionCode\s*=\s*(\d+)', text)
    if version is None or version[1] != release or number is None:
        errors.append(f'Android release metadata differs: {name}')
    else:
        build_numbers.append(int(number[1]))
for name in ['device/harmony/AppScope/app.json5', 'fixtures/harmony/AppScope/app.json5']:
    app = load(name)['app']
    if app['versionName'] != release:
        errors.append(f'Harmony product version differs: {name}')
    build_numbers.append(app['versionCode'])
with (ROOT / 'device/ios/Demo/Info.plist').open('rb') as stream:
    demo = plistlib.load(stream)
if demo['CFBundleShortVersionString'] != release:
    errors.append('iOS Demo product version differs')
build_numbers.append(int(demo['CFBundleVersion']))
project = (ROOT / 'device/ios/Vilox.xcodeproj/project.pbxproj').read_text()
if set(re.findall(r'"MARKETING_VERSION" = "([^"]+)"', project)) != {release}:
    errors.append('generated iOS target versions differ')
build_numbers.extend(int(value) for value in re.findall(r'"CURRENT_PROJECT_VERSION" = "(\d+)"', project))
if not build_numbers or len(set(build_numbers)) != 1 or build_numbers[0] < 1:
    errors.append('native build numbers differ')

# These are responsibility boundaries, not a second Go package resolver. The
# compiler still checks imports/cycles; this check prevents valid imports from
# quietly reintroducing a second owner or pulling device execution into parsing.
allowed_imports = {
    'selector': {'contracts'},
    'store': {'contracts'},
    'workersup': {'contracts', 'selector', 'store', 'processgroup'},
    'processgroup': set(),
    'runtimecontrol': {'client', 'contracts', 'errs', 'localipc', 'payload'},
}
forbidden_imports = {
    'authority': {'orchestrator', 'workersup', 'model', 'netplane'},
    'providers': {'orchestrator', 'workersup', 'model', 'netplane'},
    'netplane': {'authority', 'orchestrator', 'workersup', 'model'},
}
for directory in sorted(allowed_imports.keys() | forbidden_imports.keys()):
    for path in sorted((ROOT / 'engine/internal' / directory).rglob('*.go')):
        if path.name.endswith('_test.go'):
            continue
        imports = re.finditer(r'^import\s+(?:\((.*?)^\)|("[^"]+"))',
                              path.read_text(), re.M | re.S)
        for block in imports:
            for dependency in re.findall(r'"dev\.vilox/engine/internal/([^"/]+)(?:/[^"\n]*)?"',
                                         block.group(1) or block.group(2)):
                if ((directory in allowed_imports and dependency not in allowed_imports[directory])
                        or dependency in forbidden_imports.get(directory, set())):
                    errors.append(f'Go responsibility boundary violated: {path.relative_to(ROOT)} -> {dependency}')

spec = importlib.util.spec_from_file_location('source_manifest', ROOT / 'scripts/source-manifest.py')
sources = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sources)
for path in sources.sources():
    relative = path.relative_to(ROOT)
    if relative.parts[0] not in {'contracts', 'desktop', 'device', 'fixtures', 'engine', 'packaging', 'worker'}:
        continue
    if path.suffix in {'.png', '.ico', '.icns'} or path.name.endswith('.lock'):
        continue
    try:
        text = path.read_text()
    except UnicodeDecodeError:
        continue
    if '@vilox/wright' in text or 'auth.delegateWright' in text or 'auth.revokeWright' in text:
        errors.append(f'obsolete author contract remains: {relative}')
    if relative.name.startswith('wright_') or relative.name.startswith('wright-'):
        errors.append(f'obsolete author filename remains: {relative}')
    if re.search(r'vilox-next|Vilox Next|ViloxNext|Vilox-Next|dev\.vilox\.vx|@vilox-next|\bVx[A-Z]|\bVX_|\.vx\.', text):
        errors.append(f'temporary product identity remains: {relative}')

if errors:
    raise SystemExit('\n'.join(errors))
print('Sole root, canonical Vilox identities, author runtime and Go responsibility boundaries verified.')
