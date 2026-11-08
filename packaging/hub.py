#!/usr/bin/env python3
"""Build/verify an explicitly selected, independent Hub component; never install it."""
from pathlib import Path, PurePosixPath
import argparse
import hashlib
import importlib.util
import json
import os
import re
import secrets
import selectors
import shutil
import signal
import subprocess
import tempfile
import urllib.error
import urllib.request
import uuid

ROOT = Path(__file__).resolve().parent.parent
SPEC = importlib.util.spec_from_file_location('vilox_hub_sources', ROOT / 'scripts/source-manifest.py')
SOURCES = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(SOURCES)
PUBLIC_PACKAGES = frozenset({
    'dev.vilox/engine/cmd/vilox-hub', 'dev.vilox/engine/internal/hub',
    'dev.vilox/engine/internal/contracts', 'dev.vilox/engine/internal/digest',
    'dev.vilox/engine/internal/client',
    'dev.vilox/engine/internal/baselineasset',
    'dev.vilox/engine/internal/protodescriptor',
})
FORMAT = 'Vilox release component 1.0'


def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def read_json(path):
    def unique(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError('Duplicate JSON key: ' + key)
            result[key] = value
        return result
    return json.loads(path.read_text(), object_pairs_hook=unique)


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def go_environment(target=None):
    environment = dict(os.environ, GOTOOLCHAIN='local', GOPROXY='off', GOSUMDB='off',
                       GOWORK='off', GOFLAGS='', CGO_ENABLED='0')
    # Host means the actual compiler host, not ambient GOOS/GOARCH overrides.
    host = json.loads(subprocess.check_output(
        ['go', 'env', '-json', 'GOHOSTOS', 'GOHOSTARCH', 'GOVERSION', 'GOROOT'],
        env=environment, text=True))
    selected = (host['GOHOSTOS'], host['GOHOSTARCH']) if target is None or target == 'host' else tuple(target.split('/'))
    if len(selected) != 2 or selected[0] not in {'darwin', 'linux'} or selected[1] not in {'arm64', 'amd64'}:
        raise ValueError('Hub target must be an explicit supported Go OS/architecture or host')
    environment.update(GOOS=selected[0], GOARCH=selected[1])
    return environment, host


def go_packages(engine, environment):
    raw = subprocess.check_output(['go', 'list', '-mod=readonly', '-deps', '-json', './cmd/vilox-hub'],
                                  cwd=engine, env=environment, text=True)
    decoder, offset, packages = json.JSONDecoder(), 0, []
    while offset < len(raw):
        while offset < len(raw) and raw[offset].isspace():
            offset += 1
        if offset == len(raw):
            break
        package, offset = decoder.raw_decode(raw, offset)
        if package.get('Module', {}).get('Main') and package['ImportPath'] not in PUBLIC_PACKAGES:
            raise ValueError('Hub dependency is outside the public component closure: ' + package['ImportPath'])
        packages.append(package)
    return packages


def checked_copy(source, destination, relative, source_inventory):
    expected = source_inventory.get(relative)
    if source.is_symlink() or not source.is_file() or expected is None:
        raise ValueError('Hub compile/material input is not inventoried: ' + relative)
    if expected['sha256'] != digest(source) or expected['bytes'] != source.stat().st_size:
        raise ValueError('Hub source changed before snapshot: ' + relative)
    destination.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(source, destination)
    if digest(destination) != expected['sha256']:
        raise ValueError('Hub snapshot differs from the frozen source: ' + relative)


def snapshot_engine(engine, destination, packages, inventory):
    engine = engine.resolve()
    inputs = {'go.mod', 'go.sum'}
    for package in packages:
        if not package.get('Module', {}).get('Main'):
            continue
        directory = Path(package['Dir']).resolve().relative_to(engine)
        for key in ('GoFiles', 'CgoFiles', 'CFiles', 'HFiles', 'SFiles', 'SysoFiles', 'EmbedFiles'):
            inputs.update((directory / name).as_posix() for name in package.get(key, []))
    for name in sorted(inputs):
        checked_copy(engine / name, destination / name, 'engine/' + name, inventory)
    return sorted('engine/' + name for name in inputs)


def component_inventory(folder):
    files = {}
    if folder.is_symlink() or not folder.is_dir():
        raise ValueError('Hub component must be a real directory')
    for path in sorted(folder.rglob('*')):
        if path.is_symlink():
            raise ValueError('Hub component contains an alias: ' + str(path))
        if path.is_file() and path != folder / 'release-manifest.json':
            files[path.relative_to(folder).as_posix()] = {'sha256': digest(path), 'size': path.stat().st_size}
        elif not path.is_file() and not path.is_dir():
            raise ValueError('Hub component contains a non-regular file')
    return files


def compliance(folder, packages, host):
    licenses = folder / 'compliance/licenses'
    licenses.mkdir(parents=True)
    components, unresolved = [], []
    modules = {p['Module']['Path']: p['Module'] for p in packages
               if p.get('Module') and not p['Module'].get('Main')}
    observations = [(name, m.get('Version', ''), Path(m.get('Dir', '/__missing__')), m.get('Sum', ''))
                    for name, m in sorted(modules.items())]
    observations.append(('Go standard library and runtime', host['GOVERSION'], Path(host['GOROOT']), ''))
    for name, version, directory, checksum in observations:
        documents = [p for p in sorted(directory.iterdir()) if p.is_file()
                     and p.name.lower().startswith(('license', 'licence', 'copying', 'notice'))] if directory.is_dir() else []
        if name == 'Go standard library and runtime' and not documents:
            # Homebrew keeps the official Go LICENSE beside libexec, as the
            # existing Studio inventory also observes for this toolchain.
            document = directory.parent / 'LICENSE'
            if document.is_file():
                documents = [document]
        texts = []
        for document in documents:
            sha = digest(document)
            if not (licenses / sha).exists():
                shutil.copy2(document, licenses / sha)
            texts.append({'name': document.name, 'sha256': sha, 'path': 'licenses/' + sha})
        if not texts:
            unresolved.append({'name': name, 'reason': 'No observed local locked source license; no download attempted'})
        components.append({'name': name, 'version': version, 'moduleSum': checksum, 'observedLicenseFiles': texts})
    report = {'format': 'Vilox component inventory 1.0', 'components': components,
              'unresolved': unresolved, 'technicalInventoryComplete': not unresolved,
              'redistributionApproved': False,
              'notes': ['Only the actual Hub Go closure and compiler/runtime; no Node, device runtime or business extension.',
                        'Observed license text is not legal clearance. No dependency or license downloads were performed.']}
    write_json(folder / 'compliance/sbom.json', report)
    if unresolved:
        raise ValueError('Hub license/source inventory is incomplete')


def compiled_info(binary):
    return json.loads(subprocess.check_output(['go', 'version', '-m', '-json', str(binary)], text=True))


def identity_expectation(manifest):
    return {'component': 'vilox-hub', 'version': manifest['version'],
            'buildId': manifest['buildId'], 'sourceTreeSha256': manifest['sourceTreeSha256'],
            'schemaHash': manifest['schemaHash'], 'protocolVersion': manifest['protocolVersion'],
            'goos': manifest['target']['goos'], 'goarch': manifest['target']['goarch']}


def build_component(folder, before, version, build_id, engine=None, target=None):
    """Build one canonical payload from inventoried compile inputs; no service start."""
    folder = Path(folder).absolute()
    if folder.exists() or folder.is_symlink():
        raise ValueError('Refusing to overwrite an earlier Hub component')
    folder.mkdir(parents=True)
    engine = Path(engine or ROOT / 'engine').absolute()
    environment, host = go_environment(target)
    packages = go_packages(engine, environment)
    inventory = {entry['path']: entry for entry in before['files']}
    schema_hash = inventory['contracts/hub.schema.json']['sha256']
    schema = read_json(ROOT / 'contracts/hub.schema.json')
    protocol = schema['$defs']['Request']['properties']['protocol']['const']
    write_json(folder / 'source-inventory.json', before)
    for name, destination in [('contracts/hub.schema.json', 'contracts/hub.schema.json'),
                              ('engine/internal/hub/README.md', 'README.md'),
                              ('packaging/hub-release.md', 'DELIVERY.md'),
                              ('LICENSE', 'LICENSE'), ('NOTICE', 'NOTICE')]:
        checked_copy(ROOT / name, folder / destination, name, inventory)
    binary = folder / 'bin/vilox-hub'
    binary.parent.mkdir()
    ldflags = ' '.join('-X main.' + key + '=' + value for key, value in {
        'buildVersion': version, 'buildSourceHash': before['sourceTreeSha256'],
        'buildSchemaHash': schema_hash, 'buildID': build_id}.items())
    with tempfile.TemporaryDirectory(prefix='vilox-hub-compile-') as temporary:
        snapshot = Path(temporary) / 'engine'
        inputs = snapshot_engine(engine, snapshot, packages, inventory)
        subprocess.run(['go', 'build', '-mod=readonly', '-trimpath', '-buildvcs=false',
                        '-ldflags', ldflags, '-o', str(binary), './cmd/vilox-hub'],
                       cwd=snapshot, env=environment, check=True)
    info = compiled_info(binary)
    compliance(folder, packages, host)
    manifest = {'format': FORMAT, 'component': 'vilox-hub', 'version': version,
                'buildId': build_id, 'sourceTreeSha256': before['sourceTreeSha256'],
                'schemaHash': schema_hash, 'protocolVersion': protocol,
                'target': {'goos': environment['GOOS'], 'goarch': environment['GOARCH']},
                'entrypoint': 'bin/vilox-hub', 'commands': ['version', 'serve', 'agent', 'notify', 'rpc', 'asset'],
                'compileInputs': inputs, 'localPackages': sorted(p['ImportPath'] for p in packages if p.get('Module', {}).get('Main')),
                'goBuildInfo': info, 'installed': False, 'backgroundServiceStarted': False,
                'productionSigned': False, 'notarized': False,
                'signingStatus': 'pending_explicit_credentials_and_authorization',
                'files': component_inventory(folder)}
    write_json(folder / 'release-manifest.json', manifest)
    return verify(folder)


def verify(folder, smoke=False):
    """Check all bytes before executing the single declared entrypoint."""
    folder = Path(folder).absolute()
    manifest = read_json(folder / 'release-manifest.json')
    if manifest.get('format') != FORMAT or manifest.get('component') != 'vilox-hub' or manifest.get('entrypoint') != 'bin/vilox-hub':
        raise ValueError('Invalid Hub component identity or entrypoint')
    if not re.fullmatch(r'[0-9A-Za-z][0-9A-Za-z._-]{0,127}', manifest.get('buildId', '')) or not re.fullmatch(r'[a-f0-9]{64}', manifest.get('sourceTreeSha256', '')):
        raise ValueError('Invalid Hub build/source identity')
    if any(manifest.get(key) is not False for key in ('installed', 'backgroundServiceStarted', 'productionSigned', 'notarized')):
        raise ValueError('Hub release must not claim installation, background activation or production signing')
    expected = manifest.get('files')
    if not isinstance(expected, dict) or not expected:
        raise ValueError('Hub file inventory missing')
    for name in expected:
        path = PurePosixPath(name)
        if not isinstance(name, str) or path.is_absolute() or '..' in path.parts or path.as_posix() != name or '\\' in name:
            raise ValueError('Invalid Hub payload path')
    if component_inventory(folder) != expected:
        raise ValueError('Hub payload hash/size or file set differs')
    required = {'bin/vilox-hub', 'contracts/hub.schema.json', 'README.md', 'DELIVERY.md',
                'LICENSE', 'NOTICE', 'compliance/sbom.json', 'source-inventory.json'}
    if not required <= expected.keys():
        raise ValueError('Hub required public material missing')
    source = read_json(folder / 'source-inventory.json')
    raw = json.dumps(source['files'], ensure_ascii=False, separators=(',', ':')).encode()
    if hashlib.sha256(raw).hexdigest() != source['sourceTreeSha256'] or source['sourceTreeSha256'] != manifest['sourceTreeSha256']:
        raise ValueError('Hub authoritative source inventory differs')
    source_files = {entry['path']: entry for entry in source['files']}
    if manifest['schemaHash'] != digest(folder / 'contracts/hub.schema.json') or source_files['contracts/hub.schema.json']['sha256'] != manifest['schemaHash']:
        raise ValueError('Hub packaged schema does not match compiled source identity')
    if not set(manifest['localPackages']) <= PUBLIC_PACKAGES or not manifest['localPackages']:
        raise ValueError('Hub includes a non-public runtime dependency')
    sbom = read_json(folder / 'compliance/sbom.json')
    if sbom.get('unresolved') or sbom.get('technicalInventoryComplete') is not True:
        raise ValueError('Hub compliance material incomplete')
    binary = folder / manifest['entrypoint']
    info = compiled_info(binary)
    if info != manifest['goBuildInfo'] or info.get('Path') != 'dev.vilox/engine/cmd/vilox-hub':
        raise ValueError('Hub actual Go build information differs')
    settings = {entry['Key']: entry.get('Value', '') for entry in info['Settings']}
    if settings.get('GOOS') != manifest['target']['goos'] or settings.get('GOARCH') != manifest['target']['goarch'] or settings.get('CGO_ENABLED') != '0':
        raise ValueError('Hub actual target or build mode differs')
    _, host = go_environment()
    executable = manifest['target'] == {'goos': host['GOHOSTOS'], 'goarch': host['GOHOSTARCH']}
    receipt = {'component': 'vilox-hub', 'status': 'verified', 'version': manifest['version'],
               'buildId': manifest['buildId'], 'sourceTreeSha256': manifest['sourceTreeSha256'],
               'componentPath': str(folder), 'releaseManifestSha256': digest(folder / 'release-manifest.json'),
               'binarySha256': digest(binary), 'schemaHash': manifest['schemaHash'], 'target': manifest['target'],
               'installed': False, 'backgroundServiceStarted': False, 'productionSigned': False, 'notarized': False,
               'binaryIdentity': 'not_executed_foreign_target', 'loopbackSmoke': {'status': 'not_requested'}}
    if executable:
        identity = json.loads(subprocess.check_output([str(binary), 'version'], text=True, timeout=10))
        if identity != identity_expectation(manifest):
            raise ValueError('Hub actual compiled identity differs from its release manifest')
        receipt['binaryIdentity'] = identity
    if smoke:
        if not executable:
            raise ValueError('Cannot execute a foreign-target Hub smoke test')
        receipt['loopbackSmoke'] = loopback_smoke(binary, folder / 'contracts/hub.schema.json')
    return receipt


def loopback_smoke(binary, schema):
    """Only this owned temporary service, never the Engine or any device."""
    with tempfile.TemporaryDirectory(prefix='vilox-hub-smoke-') as temporary:
        root = Path(temporary)
        token = secrets.token_urlsafe(40)
        config = {'root': str(root / 'state'), 'ownerId': 'package-verifier', 'ownerToken': token,
                  'schema': str(schema), 'listen': '127.0.0.1:0', 'leaseSeconds': 10,
                  'heartbeatSeconds': 20, 'maxArtifactBytes': 4096}
        path = root / 'config.json'
        write_json(path, config)
        path.chmod(0o600)
        with (root / 'stderr.log').open('wb') as errors:
            process = subprocess.Popen([str(binary), 'serve', '--config', str(path)],
                                       stdout=subprocess.PIPE, stderr=errors, text=True)
            try:
                with selectors.DefaultSelector() as selected:
                    selected.register(process.stdout, selectors.EVENT_READ)
                    if not selected.select(timeout=15):
                        raise RuntimeError('Owned Hub did not emit a listener receipt')
                    bound = json.loads(process.stdout.readline())
                address = bound.get('address', '')
                if bound.get('tls') is not False or not re.fullmatch(r'127\.0\.0\.1:[1-9][0-9]{0,4}', address):
                    raise ValueError('Owned Hub did not bind the explicitly requested loopback address')
                opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
                def rpc(method, request_id, params):
                    body = json.dumps({'protocol': bound['protocol'], 'requestId': request_id,
                                       'method': method, 'params': params}).encode()
                    request = urllib.request.Request('http://' + address + '/v1/rpc', data=body,
                                                     headers={'Authorization': 'Bearer ' + token,
                                                              'Content-Type': 'application/json'})
                    with opener.open(request, timeout=10) as response:
                        reply = json.load(response)
                    if reply.get('requestId') != request_id or 'error' in reply:
                        raise ValueError('Owned Hub original RPC failed')
                    return reply['result']
                original = rpc('teams.create', 'package-original-team', {'name': 'Owned package smoke'})
                repeated = rpc('teams.create', 'package-original-team', {'name': 'Owned package smoke'})
                receipt = rpc('requests.get', 'package-read-original', {'requestId': 'package-original-team'})
                if original != repeated or receipt['response']['result'] != original:
                    raise ValueError('Owned Hub failed original request identity/readback')
            finally:
                if process.poll() is None:
                    process.send_signal(signal.SIGINT)
                try:
                    _, _ = process.communicate(timeout=15)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.communicate(timeout=5)
                    raise RuntimeError('Owned smoke service failed graceful closure; only that process was killed')
            if process.returncode != 0:
                raise RuntimeError('Owned smoke service failed to close cleanly')
            return {'status': 'passed', 'address': address, 'originalRequestId': 'package-original-team',
                    'originalReceiptReadBack': True, 'sameRequestSameResult': True,
                    'serviceExitCode': process.returncode, 'ownedServiceStopped': True,
                    'engineOrDeviceUsed': False, 'externalNotificationSent': False}


def build(output, target=None):
    output = Path(output).absolute()
    if output.exists() or output.is_symlink():
        raise ValueError('Refusing to overwrite an earlier Hub build/evidence directory')
    output.mkdir(parents=True)
    before = SOURCES.manifest()
    write_json(output / 'source-before.json', before)
    build_id = uuid.uuid4().hex
    version = read_json(ROOT / '.codex-plugin/plugin.json')['version']
    try:
        component = build_component(output / 'hub', before, version, build_id, target=target)
        after = SOURCES.manifest()
        write_json(output / 'source-after.json', after)
        stable = before == after
        receipt = {'status': 'built' if stable else 'source_changed_rebuild_required',
                   'version': version, 'buildId': build_id, 'sourceTreeSha256': before['sourceTreeSha256'],
                   'sourceAfterSha256': after['sourceTreeSha256'], 'sourceStable': stable,
                   'includeHub': True, 'hub': component, 'installed': False,
                   'productionSigned': False, 'notarized': False}
        write_json(output / 'build-receipt.json', receipt)
        if not stable:
            raise ValueError('Source changed during Hub packaging; candidate is not current')
        return receipt
    except BaseException as error:
        write_json(output / 'build-error.json', {'errorType': type(error).__name__, 'installed': False,
                                               'sourceAfterSha256': SOURCES.manifest()['sourceTreeSha256']})
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest='action', required=True)
    selected = commands.add_parser('build')
    selected.add_argument('--output', type=Path, required=True)
    selected.add_argument('--target', required=True, help='host or explicit darwin|linux/arm64|amd64; no downloads')
    selected = commands.add_parser('verify')
    selected.add_argument('--component', type=Path, required=True)
    selected.add_argument('--smoke', action='store_true', help='explicitly start and close one temporary loopback Hub')
    args = parser.parse_args()
    result = build(args.output, args.target) if args.action == 'build' else verify(args.component, args.smoke)
    print(json.dumps(result))


if __name__ == '__main__':
    main()
