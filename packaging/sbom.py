#!/usr/bin/env python3
"""Collect the product inventory from the build inputs and the selected Device Runtime."""
from pathlib import Path
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile

from device_runtime import MODULE, RELEASE_COMMANDS, SDK, select_device, signed_payload
from plugin_licenses import supplement_license
from source_licenses import license_title, local_go_module, repository_license

ROOT = Path(__file__).resolve().parents[1]
COMMANDS = RELEASE_COMMANDS if sys.platform == 'darwin' else ('vilox-engine', 'vilox')
CACHE = ROOT / '.checks/plugin-delivery-license-cache'


def decode_json(raw):
    def unique_object(pairs):
        value = {}
        for key, item in pairs:
            if key in value:
                raise SystemExit('Duplicate JSON key in plugin material')
            value[key] = item
        return value
    return json.loads(raw, object_pairs_hook=unique_object)


def read_json(path):
    return decode_json(path.read_bytes())


def go_modules(host):
    raw = subprocess.check_output(
        ['go', 'list', '-deps', '-json', *('./cmd/' + name for name in COMMANDS)],
        cwd=host, env=dict(os.environ, GOWORK='off'), text=True)
    decoder, offset, modules = json.JSONDecoder(), 0, {}
    while offset < len(raw):
        while offset < len(raw) and raw[offset].isspace():
            offset += 1
        if offset == len(raw):
            break
        package, offset = decoder.raw_decode(raw, offset)
        module = package.get('Module')
        if module and not module.get('Main'):
            selected = modules.setdefault(module['Path'], module)
            files = package.get('GoFiles', []) + package.get('CgoFiles', [])
            selected.setdefault('_sources', set()).update(Path(package['Dir']) / name for name in files)
    return modules


def observe(output, name, version, kind, documents, declared=None):
    texts = []
    entry = {'name': name, 'version': version, 'kind': kind, 'observedLicenseFiles': texts}
    if declared is not None:
        entry['declaredLicense'] = declared
    if not documents and kind.startswith('npm-'):
        supplement = supplement_license(name, version, CACHE)
        if supplement:
            path, provenance = supplement
            documents = [path]
            entry['licenseProvenance'] = provenance
    if not documents:
        raise SystemExit('No verified license text: ' + name)
    for path in documents:
        raw = path.read_bytes()
        if not raw.strip():
            raise SystemExit('Empty license material: ' + str(path))
        identity = hashlib.sha256(raw).hexdigest()
        relative = 'licenses/' + identity
        (output / relative).write_bytes(raw)
        texts.append({'name': path.name, 'sha256': identity, 'path': relative})
    return entry


def license_files(folder):
    documents = sorted(path for path in folder.iterdir() if path.is_file()
                       and path.name.lower().startswith(('license', 'licence', 'copying', 'notice')))
    if documents and all(path.name.lower().startswith('notice') for path in documents):
        raise SystemExit('Missing license text alongside NOTICE: ' + str(folder))
    return documents


def go_components(output, root, source):
    host = root / 'engine'
    go = json.loads(subprocess.check_output(['go', 'env', '-json', 'GOROOT', 'GOVERSION'], cwd=host,
                                            env=dict(os.environ, GOWORK='off')))
    goroot = Path(go['GOROOT'])
    license_file = goroot / 'LICENSE'
    if not license_file.is_file():  # Homebrew installs the text alongside libexec.
        license_file = goroot.parent / 'LICENSE'
    yield observe(output, 'Go standard library and runtime', go['GOVERSION'], 'compiler-runtime',
                  [license_file], 'BSD-3-Clause')
    for name, module in sorted(go_modules(host).items()):
        folder = Path(module['Dir'])
        if name == SDK:
            owned = local_go_module(module, host, root, CACHE)
            entry = observe(output, name, module['Version'], owned['kind'], owned['documents'],
                            owned['declaredLicense'])
            entry['sourceProvenance'] = owned['sourceProvenance']
        elif name == MODULE:
            if folder.resolve() != source.resolve():
                raise SystemExit('Compiled Device module and Runtime sources differ')
            title, documents = repository_license(source)
            entry = observe(output, name, 'v' + (source / 'VERSION').read_text().strip(),
                            'go-module', documents, title)
        else:
            entry = observe(output, name, module['Version'], 'go-module', license_files(folder))
        if module.get('Sum'):
            entry['moduleSum'] = module['Sum']
        yield entry


def npm_packages(root):
    lock = read_json(root / 'package-lock.json')
    for relative, metadata in sorted(lock['packages'].items()):
        if not relative.startswith('node_modules/') or metadata.get('dev'):
            continue
        path = root / relative
        if metadata.get('optional') and not (path / 'package.json').is_file():
            continue
        name = metadata.get('name', relative.rsplit('node_modules/', 1)[1])
        yield path, name, metadata['version']


def npm_components(output, root, kind):
    for path, name, version in npm_packages(root):
        package = read_json(path / 'package.json')
        if package['name'] != name or package['version'] != version or not package.get('license'):
            raise SystemExit('Missing npm declaration or lock mismatch: ' + name)
        yield observe(output, package['name'], package['version'], kind, license_files(path), package['license'])


def inventory(output, root, worker, frontend, node, source, runtime):
    """Both CI and the frozen plugin use the graph resolved by the Device producer."""
    (output / 'licenses').mkdir(parents=True, exist_ok=True)
    shutil.copyfile(root / 'LICENSE', output / 'LICENSE')
    shutil.copyfile(root / 'NOTICE', output / 'NOTICE.txt')
    components = list(go_components(output, root, source))
    components.extend(npm_components(output, worker, 'npm-production'))
    components.extend(npm_components(output, frontend, 'npm-web'))
    node_version = read_json(ROOT / 'packaging/node-runtime.lock.json')['version']
    components.append(observe(output, 'node', node_version, 'bundled-node', [node / 'LICENSE'],
                              'MIT and bundled third-party notices'))
    third_party = source / 'third_party'
    scrcpy = third_party / 'scrcpy'
    receipt = read_json(scrcpy / 'artifact.json')
    preview = observe(output, 'scrcpy-server', receipt['version'], 'source-built-preview',
                      [scrcpy / 'LICENSE', scrcpy / 'NOTICE'], 'Apache-2.0')
    preview.update(sourceCommit=receipt['sourceCommit'], artifactSha256=receipt['artifactSha256'])
    components.append(preview)
    components.append(observe(output, 'ios-event-bridge', '3d6a4e03cdd673e540289c610f7e189f8ffea434',
                              'source-template', [third_party / 'ios-events.LICENSE'], 'BSD-3-Clause'))

    mobile_root = runtime / 'native/compliance'
    mobile = read_json(mobile_root / 'sbom.json')
    components.extend(mobile['components'])
    report = {'format': 'Vilox plugin component inventory 1.0', 'components': components,
              'unresolved': mobile['unresolved'], 'technicalInventoryComplete': not mobile['unresolved'],
              'redistributionApproved': False}
    check_components(report, mobile)
    # Device document paths are relative to its sbom.json. Preserve the same
    # layout for the combined report, including POM and OHPM declarations.
    for folder in ('licenses', 'provenance'):
        shutil.copytree(mobile_root / folder, output / folder, dirs_exist_ok=True)
    (output / 'sbom.json').write_text(json.dumps(report, ensure_ascii=False, indent=2) + '\n')
    return report


def check_components(report, mobile):
    if (report.get('unresolved') != [] or mobile.get('unresolved') != []
            or report.get('technicalInventoryComplete') is not True):
        raise SystemExit('Unresolved dependency inventory')
    components = report['components']
    kinds = {entry['kind'] for entry in mobile['components']}
    if (not {'maven-native-runtime', 'ohpm-native-runtime-graph'} <= kinds
            or [entry for entry in components if entry['kind'] in kinds] != mobile['components']):
        raise SystemExit('Product inventory differs from the Device mobile dependencies')
    required = {SDK, MODULE, 'Go standard library and runtime', 'node', 'scrcpy-server', 'ios-event-bridge'}
    if not required <= {entry['name'] for entry in components}:
        raise SystemExit('Missing required runtime components')
    for entry in components:
        kind = entry['kind']
        if not entry.get('name') or not entry.get('version'):
            raise SystemExit('Component identity is missing')
        if kind != 'ohpm-native-runtime-graph' and not entry.get('observedLicenseFiles'):
            raise SystemExit('Missing license text: ' + entry['name'])
        if kind == 'maven-native-runtime':
            declarations = entry.get('licenseDeclarations')
            if not declarations or not all(item['name'].strip() for item in declarations):
                raise SystemExit('Missing Maven license declaration: ' + entry['name'])
        elif (not entry.get('declaredLicense') and
              (entry['name'] == MODULE or kind not in ('go-module', 'ohpm-native-runtime-graph'))):
            raise SystemExit('Missing license declaration: ' + entry['name'])
        if kind in ('maven-native-runtime', 'ohpm-native-runtime-graph') and not entry.get('metadataProvenance'):
            raise SystemExit('Missing mobile provenance: ' + entry['name'])


def verify_inventory(read, root=None):
    """Read a candidate directory or the already authenticated, unmodified release tar."""
    report = decode_json(read('compliance/sbom.json'))
    mobile = decode_json(read('native/compliance/sbom.json'))
    check_components(report, mobile)
    device = next(entry for entry in report['components'] if entry['name'] == MODULE)
    if device['version'] != 'v' + decode_json(read('device-runtime.json'))['version']:
        raise SystemExit('Device component version differs from the Runtime')
    documents = {'LICENSE': read('compliance/LICENSE'), 'NOTICE': read('compliance/NOTICE.txt')}
    if root and any(raw != (root / name).read_bytes() for name, raw in documents.items()):
        raise SystemExit('Product LICENSE or NOTICE differs from the source')
    sdk = next(entry for entry in report['components'] if entry['name'] == SDK)
    title = license_title(documents['LICENSE'].decode(), documents['NOTICE'].decode())
    if (sdk.get('declaredLicense') != title or sdk['kind'] != 'first-party-go-module'
            or not sdk.get('sourceProvenance', {}).get('compiledSources')):
        raise SystemExit('Root SDK license or source provenance differs')
    mobile_kinds = {entry['kind'] for entry in mobile['components']}
    for entry in report['components']:
        for group, folder in [('observedLicenseFiles', 'licenses'), ('metadataProvenance', 'provenance')]:
            for item in entry.get(group, []):
                identity = item['sha256']
                if not re.fullmatch('[0-9a-f]{64}', identity) or item['path'] != folder + '/' + identity:
                    raise SystemExit('Invalid inventory document path: ' + entry['name'])
                raw = read('compliance/' + item['path'])
                if not raw.strip() or hashlib.sha256(raw).hexdigest() != identity:
                    raise SystemExit('Inventory document differs: ' + entry['name'])
                if entry['kind'] in mobile_kinds and raw != read('native/compliance/' + item['path']):
                    raise SystemExit('Mobile document differs: ' + entry['name'])
                if entry is sdk and group == 'observedLicenseFiles' and documents.get(item['name']) == raw:
                    del documents[item['name']]
    if documents:
        raise SystemExit('Root SDK license or notice is missing from the inventory')
    return report


def check_package_locks(report, runtime):
    for root, kind in [(runtime / 'worker', 'npm-production'), (ROOT / 'studio', 'npm-web')]:
        listed = {(entry['name'], entry['version']) for entry in report['components'] if entry['kind'] == kind}
        for _, name, version in npm_packages(root):
            if (name, version) not in listed:
                raise SystemExit('Missing locked dependency in inventory: ' + name)


def main():
    source, _ = select_device(release=True)
    output = ROOT / 'dist/compliance'
    with tempfile.TemporaryDirectory(prefix='vilox-inventory-') as tmp:
        runtime = signed_payload(source, Path(tmp))
        report = inventory(output, ROOT, ROOT / 'worker', ROOT / 'studio', ROOT / '.toolchains/node',
                           source, runtime)
    print(json.dumps({'components': len(report['components']), 'unresolved': len(report['unresolved']),
                      'path': str(output / 'sbom.json')}))


if __name__ == '__main__':
    main()
