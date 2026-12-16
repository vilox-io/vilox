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
    'host', 'host-ocr', 'agents', 'conformance', 'benchmarks', 'examples',
    'package.json', 'package-lock.json', 'electron-builder.yml', 'studio/src-tauri/Cargo.toml',
    'electron-builder.release.cjs', 'tsconfig.json', 'tsconfig.web.json', 'vite.config.ts',
)


def parse_go_mod(path):
    module, requires, replaces, block = None, set(), [], None
    for raw in path.read_text().splitlines():
        line = raw.split('//', 1)[0].strip()
        if not line:
            continue
        if block:
            if line == ')':
                block = None
                continue
            values = line.split()
            if block == 'require' and len(values) >= 2:
                requires.add((values[0], values[1]))
            elif block == 'replace' and '=>' in values:
                replaces.append(values)
            continue
        if line in ('require (', 'replace ('):
            block = line.split()[0]
        elif line.startswith('module '):
            module = line.split()[1]
        elif line.startswith('require '):
            values = line.split()[1:]
            if len(values) >= 2:
                requires.add((values[0], values[1]))
        elif line.startswith('replace '):
            replaces.append(line.split()[1:])
    return module, requires, replaces


def parse_replace(tokens):
    if '=>' not in tokens:
        return None
    cut = tokens.index('=>')
    old, new = tokens[:cut], tokens[cut + 1:]
    if len(old) not in (1, 2) or len(new) not in (1, 2):
        return None
    return old[0], old[1] if len(old) == 2 else '', new[0], new[1] if len(new) == 2 else ''


errors = [f'obsolete build entry remains: {name}' for name in obsolete if (ROOT / name).exists()]
if (ROOT / 'engine/cmd/viloxd').exists():
    errors.append('obsolete Engine command remains: engine/cmd/viloxd')
required = ('contracts/schema.json', 'go.mod', 'go.sum', 'engine/go.mod', 'engine/go.sum',
            'engine/cmd/vilox/main.go',
            'engine/cmd/vilox-engine/main.go', 'worker/package-lock.json',
            'studio/package-lock.json', 'studio/index.html', 'packaging/plugin.py',
            'device/ios/Vilox.xcodeproj/project.pbxproj')
errors += [f'missing build source: {name}' for name in required if not (ROOT / name).is_file()]
sdk = ROOT / 'sdk'
if not sdk.is_dir() or not any(sdk.rglob('*.go')):
    errors.append('missing SDK Go source under sdk/')
if sdk.is_dir() and any(sdk.rglob('go.mod')):
    errors.append('sdk/ must stay part of the root Go module, not a nested module')
if (ROOT / 'go.mod').is_file():
    if parse_go_mod(ROOT / 'go.mod')[0] != 'github.com/vilox-io/vilox':
        errors.append('root go.mod module must be github.com/vilox-io/vilox')
if (ROOT / 'engine/go.mod').is_file():
    engine_module, engine_requires, engine_replaces = parse_go_mod(ROOT / 'engine/go.mod')
    if engine_module != 'github.com/vilox-io/vilox/engine':
        errors.append('engine/go.mod module must be github.com/vilox-io/vilox/engine')
    if ('github.com/vilox-io/vilox', 'v0.0.0') not in engine_requires:
        errors.append('engine/go.mod must require github.com/vilox-io/vilox v0.0.0')
    if ('github.com/vilox-io/vilox', '', '..', '') not in [parse_replace(value) for value in engine_replaces]:
        errors.append('engine/go.mod must replace github.com/vilox-io/vilox => ..')


def load(name):
    return json.loads((ROOT / name).read_text())


if load('worker/package.json')['name'] != '@vilox/test' or load('worker/package.json').get('private') is not True:
    errors.append('author package identity differs')
if load('studio/package.json')['name'] != 'vilox-studio' or load('studio/package.json').get('private') is not True:
    errors.append('web studio package identity differs')
harmony_manifest = 'device/harmony/AppScope/app.json5'
harmony_app = load(harmony_manifest)['app']
if harmony_app['bundleName'] != 'dev.vilox.mobile':
    errors.append(f'Harmony identity differs: {harmony_manifest}')
android_build_file = 'device/android/app/build.gradle.kts'
android_build = (ROOT / android_build_file).read_text()
if not re.search(r'applicationId\s*=\s*"dev\.vilox\.mobile"', android_build):
    errors.append(f'Android identity differs: {android_build_file}')

# Product release identity is separate from the execution protocol. Compare
# source metadata and lockfiles so CLI/native builds cannot silently lag the web runtime.
release = load('.codex-plugin/plugin.json')['version']
for name in ['worker/package.json', 'studio/package.json',
             'device/harmony/oh-package.json5', 'device/harmony/entry/oh-package.json5']:
    if load(name)['version'] != release:
        errors.append(f'product version differs: {name}')
for name in ['worker/package-lock.json', 'studio/package-lock.json']:
    lock = load(name)
    if lock['version'] != release or lock['packages']['']['version'] != release:
        errors.append(f'product lock version differs: {name}')
for name, expression in [('worker/src/index.ts', r'export const VERSION = "([^"]+)"'),
                         ('engine/cmd/vilox/main.go', r'var buildVersion = "([^"]+)"')]:
    match = re.search(expression, (ROOT / name).read_text())
    if match is None or match[1] != release:
        errors.append(f'compiled product version differs: {name}')
version = re.search(r'versionName\s*=\s*"([^"]+)"', android_build)
if version is None or version[1] != release:
    errors.append(f'Android release metadata differs: {android_build_file}')
if harmony_app['versionName'] != release:
    errors.append(f'Harmony product version differs: {harmony_manifest}')
project = (ROOT / 'device/ios/Vilox.xcodeproj/project.pbxproj').read_text()
if set(re.findall(r'"MARKETING_VERSION" = "([^"]+)"', project)) != {release}:
    errors.append('generated iOS target versions differ')

# These are responsibility boundaries, not a second Go package resolver. The
# compiler still checks imports/cycles; this check prevents valid imports from
# quietly reintroducing a second owner or pulling device execution into parsing.
# digest/executiontrace carry no execution policy.
allowed_imports = {
    'selector': {'contracts'},
    'store': {'contracts', 'digest'},
    'workersup': {'contracts', 'selector', 'store', 'processgroup', 'executiontrace', 'envvars'},
    'processgroup': set(),
    'runtimecontrol': {'client', 'contracts', 'errs', 'localipc', 'payload', 'proxyroute'},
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
    if relative.parts[0] not in {'contracts', 'studio', 'device', 'engine', 'packaging', 'worker'}:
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

# Lab is an ordinary consumer of the public product. Product code must not
# name it, so a Lab-only branch cannot hide inside the general base.
lab_reference = re.compile(r'(?<![\w.-])lab/(?:app|tests|server|spec)|ViloxLab|lab-server|dev\.vilox\.lab')
for path in sources.sources():
    relative = path.relative_to(ROOT)
    if relative.parts[0] not in {'contracts', 'studio', 'device', 'engine', 'extensions', 'worker'}:
        continue
    if path.suffix in {'.png', '.ico', '.icns', '.jpg'} or path.name.endswith('.lock'):
        continue
    try:
        text = path.read_text()
    except UnicodeDecodeError:
        continue
    if lab_reference.search(text):
        errors.append(f'product code references Lab: {relative}')

if errors:
    raise SystemExit('\n'.join(errors))
print('Sole root, canonical Vilox identities, author runtime and Go responsibility boundaries verified.')
