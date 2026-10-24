#!/usr/bin/env python3
"""Check the sole build root and cross-platform product identities."""
from pathlib import Path
import importlib.util
import json
import re

ROOT = Path(__file__).resolve().parent.parent
obsolete = (
    'vilox-next', 'src', 'packages', 'electron', 'web', 'network', 'vendor',
    'android-helper', 'android-demo', 'ios-demo', 'harmony-demo', 'harmony-runner',
    'host', 'studio', 'host-ocr', 'agents', 'conformance', 'benchmarks', 'examples',
    'package.json', 'package-lock.json', 'electron-builder.yml',
    'electron-builder.release.cjs', 'tsconfig.json', 'tsconfig.web.json', 'vite.config.ts',
)
errors = [f'obsolete build entry remains: {name}' for name in obsolete if (ROOT / name).exists()]
required = ('contracts/schema.json', 'engine/go.mod', 'engine/cmd/vilox/main.go',
            'engine/cmd/viloxd/main.go', 'worker/package-lock.json',
            'desktop/package-lock.json', 'desktop/src-tauri/Cargo.lock',
            'device/ios/Vilox.xcodeproj/project.pbxproj', 'docs/ARCHITECTURE.md')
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

# These are responsibility boundaries, not a second Go package resolver. The
# compiler still checks imports/cycles; this check prevents valid imports from
# quietly reintroducing a second owner or pulling device execution into parsing.
allowed_imports = {
    'selector': {'contracts'},
    'store': {'contracts'},
    'workersup': {'contracts', 'selector', 'store'},
    'runtimecontrol': {'client', 'contracts', 'localipc', 'payload'},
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
