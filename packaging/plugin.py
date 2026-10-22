#!/usr/bin/env python3
"""Build, verify and explicitly install the self-contained local Codex plugin.

No command starts/stops an Engine, edits old Vilox state or rewrites Codex caches.
The service-plan command writes a reviewable LaunchAgent to the selected output.
"""
from pathlib import Path, PurePosixPath
import argparse
import datetime
import hashlib
import importlib.util
import json
import os
import plistlib
import re
import shlex
import shutil
import subprocess
import tempfile
import zipfile
from plugin_licenses import supplement_license
from local_signing import sign_binaries

ROOT = Path(__file__).resolve().parent.parent
SPEC = importlib.util.spec_from_file_location('vilox_sources', ROOT / 'scripts/source-manifest.py')
SOURCES = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(SOURCES)
IGNORED = shutil.ignore_patterns('node_modules', 'dist', 'build', 'target', '.gradle',
                                '.hvigor', 'oh_modules', '__pycache__', '*.log',
                                'local.properties', 'DerivedData', '*.xcuserstate')
REQUIRED = ('bin/viloxd', 'bin/vilox', 'node/bin/node', 'worker/dist/runner.js',
            'worker/dist/index.js', 'worker/dist/runtime.json', 'native/vilox-device.apk',
            'native/vilox-demo.apk', 'web/index.html', 'native/scrcpy-server', 'compliance/NOTICE.txt', 'compliance/sbom.json')
PLUGIN_DYNAMIC_FILES = frozenset({'.mcp.json', '.codex-plugin/installation.json'})


def digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def read_json(path):
    def unique_object(pairs):
        value = {}
        for key, item in pairs:
            if key in value:
                raise SystemExit('Duplicate JSON key in plugin material')
            value[key] = item
        return value
    return json.loads(path.read_text(), object_pairs_hook=unique_object)


def run(command, **kwargs):
    subprocess.run([str(item) for item in command], check=True, **kwargs)


def plugin_inventory(plugin):
    """Hash plugin material without following aliases or including mutable routing."""
    if plugin.is_symlink() or not plugin.is_dir():
        raise SystemExit('Plugin root must be a real directory')
    files = {}

    def visit(directory, record=True):
        for path in sorted(directory.iterdir()):
            name = path.relative_to(plugin).as_posix()
            if path.is_symlink():
                raise SystemExit('Plugin material contains a symlink: ' + name)
            if name == 'runtime':
                if not path.is_dir():
                    raise SystemExit('Plugin runtime must be a real directory')
                # Runtime bytes have their own inventory. Still reject aliases
                # anywhere below the plugin root instead of hiding them here.
                visit(path, record=False)
            elif name in PLUGIN_DYNAMIC_FILES:
                if not path.is_file():
                    raise SystemExit('Plugin routing configuration must be a regular file: ' + name)
            elif path.is_dir():
                visit(path, record)
            elif path.is_file():
                if record:
                    files[name] = {'sha256': digest(path), 'size': path.stat().st_size}
            else:
                raise SystemExit('Plugin material contains a non-regular file: ' + name)

    visit(plugin)
    return files


def verify_plugin_files(plugin, manifest):
    expected = manifest.get('pluginFiles') if isinstance(manifest, dict) else None
    if not isinstance(expected, dict) or not 0 < len(expected) <= 25000:
        raise SystemExit('Invalid plugin file inventory')
    for name, entry in expected.items():
        if not isinstance(name, str):
            raise SystemExit('Invalid plugin payload path type')
        relative = PurePosixPath(name)
        if not relative.parts or relative.is_absolute() or '..' in relative.parts or relative.as_posix() != name or '\\' in name or '\x00' in name or relative.parts[0] == 'runtime' or name in PLUGIN_DYNAMIC_FILES:
            raise SystemExit('Invalid plugin payload entry: ' + name)
        if not isinstance(entry, dict) or set(entry) != {'sha256', 'size'} or type(entry['size']) is not int or entry['size'] < 0 or not isinstance(entry['sha256'], str) or not re.fullmatch(r'[a-f0-9]{64}', entry['sha256']):
            raise SystemExit('Invalid plugin payload metadata: ' + name)
    observed = plugin_inventory(plugin)
    if set(observed) != set(expected):
        raise SystemExit('Plugin contains missing or unlisted payload files')
    for name, entry in expected.items():
        if entry != observed[name]:
            raise SystemExit('Plugin payload hash/size mismatch: ' + name)


def inventory(runtime, host_source):
    """Inventory the actual Go and production npm inputs bundled by this command."""
    compliance = runtime / 'compliance'
    licenses = compliance / 'licenses'
    licenses.mkdir(parents=True)
    components, unresolved = [], []

    def observe(name, version, source, kind, declared='unknown'):
        texts = []
        candidates = [source] if source.is_file() else sorted(source.iterdir()) if source.is_dir() else []
        for path in candidates:
            if path.is_file() and (source.is_file() or path.name.lower().startswith(('license', 'licence', 'copying', 'notice'))):
                identity = digest(path)
                if not (licenses / identity).exists():
                    shutil.copy2(path, licenses / identity)
                texts.append({'name': path.name, 'sha256': identity, 'path': 'licenses/' + identity})
        supplement_error = None
        if not texts:
            try:
                supplement = supplement_license(name, version, ROOT / '.checks/plugin-delivery-license-cache')
                if supplement is not None:
                    path, provenance = supplement
                    identity = provenance['sha256']
                    if not (licenses / identity).exists(): shutil.copy2(path, licenses / identity)
                    texts.append({'name': 'upstream LICENSE', 'sha256': identity,
                                  'path': 'licenses/' + identity, 'provenance': provenance})
            except Exception as error:
                supplement_error = type(error).__name__
        if not texts:
            unresolved.append({'name': name, 'version': version, 'reason': 'no verified license text',
                               'supplementError': supplement_error})
        components.append({'name': name, 'version': version, 'kind': kind,
                           'declaredLicense': declared, 'observedLicenseFiles': texts})

    raw = subprocess.check_output(['go', 'list', '-deps', '-json', './cmd/viloxd', './cmd/vilox'], cwd=host_source, text=True)
    decoder, offset, modules = json.JSONDecoder(), 0, {}
    while offset < len(raw):
        while offset < len(raw) and raw[offset].isspace():
            offset += 1
        if offset == len(raw):
            break
        package, offset = decoder.raw_decode(raw, offset)
        module = package.get('Module')
        if module and not module.get('Main'):
            modules[module['Path']] = module
    for name, module in sorted(modules.items()):
        observe(name, module.get('Version', ''), Path(module.get('Dir', '/__missing_module__')), 'go-module')
    worker = runtime / 'worker'
    lock = json.loads((worker / 'package-lock.json').read_text())
    for relative, metadata in sorted(lock.get('packages', {}).items()):
        path = worker / relative
        if not relative.startswith('node_modules/') or metadata.get('dev') or not (path / 'package.json').is_file():
            continue
        package = json.loads((path / 'package.json').read_text())
        observe(package.get('name', relative), package.get('version', ''), path,
                'npm-production', package.get('license', 'unknown'))
    observe('node', json.loads((ROOT / 'packaging/node-runtime.lock.json').read_text())['version'], runtime / 'node', 'bundled-node')
    observe('scrcpy-server', '5.0.1', ROOT / 'third_party/scrcpy', 'source-built-preview', 'Apache-2.0')
    observe('ios-event-bridge', 'pinned source adaptation', ROOT / 'third_party/ios-events.LICENSE', 'source-template', 'BSD-3-Clause')
    write_json(compliance / 'sbom.json', {'format': 'Vilox plugin component inventory 1.0',
               'components': components, 'unresolved': unresolved, 'redistributionApproved': False,
               'notes': ['Observed license texts and locked versions; no legal clearance is inferred.',
                         'Source native templates and the exact preview/Android artifacts are listed in the runtime manifest.']})
    (compliance / 'NOTICE.txt').write_text((ROOT / 'NOTICE').read_text() + '\nSee sbom.json and licenses/ for the actual plugin runtime dependencies.\n')


def build(output, sign_identity=None):
    output = output.resolve()
    if output.exists():
        raise SystemExit('Refusing to overwrite an earlier build/evidence directory: ' + str(output))
    output.mkdir(parents=True)
    before = SOURCES.manifest()
    write_json(output / 'source-before.json', before)
    run(['python3', ROOT / 'contracts/generate.py', '--check'], cwd=ROOT)
    plugin = output / 'plugin'
    runtime = plugin / 'runtime'
    work = output / 'build'
    work.mkdir()
    plugin.mkdir()
    for name in ['.codex-plugin', 'skills']:
        shutil.copytree(ROOT / name, plugin / name, ignore=IGNORED, symlinks=True)
    for name in ['.mcp.json', 'LICENSE', 'NOTICE']:
        shutil.copy2(ROOT / name, plugin / name, follow_symlinks=False)
    plugin_inventory(plugin)
    version = read_json(plugin / '.codex-plugin/plugin.json')['version']
    source_hash = before['sourceTreeSha256']
    host = work / 'studio'
    shutil.copytree(ROOT / 'engine', host, ignore=IGNORED)
    (runtime / 'bin').mkdir(parents=True)
    for name in ['viloxd', 'vilox']:
        command = ['go', 'build', '-trimpath']
        if name == 'vilox':
            command += ['-ldflags', '-X main.buildVersion=' + version + ' -X main.buildSourceHash=' + source_hash]
        run(command + ['-o', runtime / 'bin' / name, './cmd/' + name], cwd=host)
    if sign_identity:
        write_json(output / 'development-signing.json', sign_binaries(runtime / 'bin', sign_identity))
    toolchain = ROOT / '.toolchains/node'
    node = toolchain / 'bin/node'
    if not node.is_file():
        raise SystemExit('Pinned Node runtime is missing; run scripts/prepare-node.py')
    expected_node = json.loads((ROOT / 'packaging/node-runtime.lock.json').read_text())['version']
    node_version = subprocess.check_output([str(node), '--version'], text=True).strip()
    if node_version != expected_node:
        raise SystemExit('Pinned Node version differs')
    (runtime / 'node/bin').mkdir(parents=True)
    shutil.copy2(node, runtime / 'node/bin/node')
    shutil.copy2(toolchain / 'LICENSE', runtime / 'node/LICENSE')
    worker = work / 'worker'
    shutil.copytree(ROOT / 'worker', worker, ignore=IGNORED)
    shutil.copy2(ROOT / 'LICENSE', work / 'LICENSE')
    environment = dict(os.environ)
    environment['PATH'] = str(toolchain / 'bin') + os.pathsep + environment.get('PATH', '')
    npm = [node, toolchain / 'lib/node_modules/npm/bin/npm-cli.js']
    run(npm + ['ci', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=worker, env=environment)
    run(npm + ['run', 'build'], cwd=worker, env=environment)
    run(npm + ['prune', '--omit=dev', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=worker, env=environment)
    # Mac and browser use the identical production frontend and Engine.
    frontend = work / 'desktop'
    shutil.copytree(ROOT / 'desktop', frontend, ignore=IGNORED)
    run(npm + ['ci', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=frontend, env=environment)
    run(npm + ['run', 'build'], cwd=frontend, env=environment)
    shutil.copytree(frontend / 'dist', runtime / 'web')
    (runtime / 'worker').mkdir()
    for name in ['dist', 'node_modules']:
        shutil.copytree(worker / name, runtime / 'worker' / name, symlinks=False)
    for name in ['package.json', 'package-lock.json']:
        shutil.copy2(worker / name, runtime / 'worker' / name)
    for platform in ['ios', 'harmony']:
        shutil.copytree(ROOT / 'device' / platform, runtime / 'templates' / platform, ignore=IGNORED)
    shutil.copytree(ROOT / 'fixtures/harmony', runtime / 'templates/harmony-demo', ignore=IGNORED)
    native = runtime / 'native'
    native.mkdir()
    # Build both APKs from the same frozen source copy as this runtime. A package
    # name and output hash cannot prove that a pre-existing Demo APK is current.
    android = work / 'android'
    shutil.copytree(ROOT / 'device/android', android, ignore=IGNORED)
    gradle = ROOT / '.toolchains/gradle-8.13/bin/gradle'
    if not gradle.is_file():
        raise SystemExit('Pinned Gradle 8.13 is required to build current Android sources')
    android_environment = dict(environment)
    android_environment.setdefault('ANDROID_HOME', str(Path.home() / 'Android/sdk'))
    android_command = [gradle, '-p', android, ':app:assembleDebug', ':demo:assembleDebug', '--no-daemon']
    with (output / 'android-build.log').open('wb') as log:
        run(android_command, env=android_environment, stdout=log, stderr=subprocess.STDOUT)
    shutil.copy2(android / 'app/build/outputs/apk/debug/app-debug.apk', native / 'vilox-device.apk')
    shutil.copy2(android / 'demo/build/outputs/apk/debug/demo-debug.apk', native / 'vilox-demo.apk')
    expected_android = json.loads((ROOT / 'contracts/generated/native-source-manifest.json').read_text())['android']['sourceHash']
    expected_schema = digest(ROOT / 'contracts/schema.json')
    android_proof = verify_android(native / 'vilox-device.apk', expected_android, expected_schema)
    sdk = Path(os.environ.get('ANDROID_HOME') or Path.home() / 'Android/sdk')
    build_tools = sorted((path for path in (sdk / 'build-tools').glob('*/aapt')
                          if re.fullmatch(r'[0-9]+(\.[0-9]+)*', path.parent.name)),
                         key=lambda path: tuple(int(part) for part in path.parent.name.split('.')))
    if not build_tools:
        raise SystemExit('Android aapt required to verify actual APK package identities')
    for name, package in [('vilox-device.apk', 'dev.vilox.mobile'), ('vilox-demo.apk', 'dev.vilox.demo')]:
        badging = subprocess.check_output([str(build_tools[-1]), 'dump', 'badging', str(native / name)], text=True)
        if not badging.startswith("package: name='" + package + "'"):
            raise SystemExit('Actual APK package identity differs: ' + name)
    android_proof['demoSha256'] = digest(native / 'vilox-demo.apk')
    android_proof['sourceTreeSha256'] = source_hash
    android_proof['buildLogSha256'] = digest(output / 'android-build.log')
    android_proof['basis'] = 'Isolated current-source Gradle build of Mobile and Demo; Mobile compiled source/schema identity also verified'
    preview = ROOT / 'third_party/scrcpy/build/scrcpy-server'
    provenance = json.loads((ROOT / 'third_party/scrcpy/artifact.json').read_text())
    if digest(preview) != provenance['artifactSha256']:
        raise SystemExit('Pinned scrcpy artifact hash differs')
    shutil.copy2(preview, native / 'scrcpy-server')
    inventory(runtime, host)
    after = SOURCES.manifest()
    write_json(output / 'source-after.json', after)
    stable = before == after
    files = {p.relative_to(runtime).as_posix(): {'sha256': digest(p), 'size': p.stat().st_size}
             for p in sorted(runtime.rglob('*')) if p.is_file()}
    write_json(runtime / 'manifest.json', {'version': version, 'protocolVersion': '1.0.0',
               'sourceTreeSha256': source_hash, 'sourceStable': stable,
               'sourceAfterSha256': after['sourceTreeSha256'], 'development': True,
               'nodeVersion': node_version, 'androidBuildProof': android_proof,
               'missing': [], 'files': files, 'pluginFiles': plugin_inventory(plugin)})
    configure_entry(plugin, runtime)
    receipt = {'status': 'built' if stable else 'source_changed_rebuild_required',
               'plugin': str(plugin), 'version': version, 'sourceTreeSha256': source_hash,
               'sourceAfterSha256': after['sourceTreeSha256'], 'sourceStable': stable,
               'nativeQualificationAccepted': False, 'productionSigned': False,
               'developmentSigningPerformed': bool(sign_identity)}
    if not stable:
        write_json(output / 'build-receipt.json', receipt)
        raise SystemExit(3)
    verify(plugin)
    write_json(output / 'build-receipt.json', receipt)
    print(json.dumps(receipt))


def configure_entry(plugin, runtime):
    runtime = runtime.resolve()
    write_json(plugin / '.mcp.json', {'mcpServers': {'vilox-rune': {
        'command': str(runtime / 'bin/vilox'), 'args': ['mcp']}}})
    write_json(plugin / '.codex-plugin/installation.json', {
        'runtime': str(runtime), 'manifestSha256': digest(runtime / 'manifest.json')})


def verify_runtime(runtime, manifest):
    if not isinstance(manifest.get('files'), dict) or not 0 < len(manifest['files']) <= 25000:
        raise SystemExit('Invalid runtime file inventory')
    observed = {path.relative_to(runtime).as_posix() for path in runtime.rglob('*')
                if path.is_file() and path != runtime / 'manifest.json'}
    if observed != set(manifest['files']):
        raise SystemExit('Runtime contains missing or unlisted payload files')
    for name in REQUIRED:
        if name not in manifest['files']:
            raise SystemExit('Required payload missing: ' + name)
    for name, entry in manifest['files'].items():
        relative = Path(name)
        path = runtime / relative
        if relative.is_absolute() or '..' in relative.parts or not path.is_file() or not path.resolve().is_relative_to(runtime.resolve()):
            raise SystemExit('Invalid payload entry: ' + name)
        if path.stat().st_size != entry['size'] or digest(path) != entry['sha256']:
            raise SystemExit('Payload hash/size mismatch: ' + name)
    proof = manifest.get('androidBuildProof', {})
    if proof.get('sourceTreeSha256') != manifest.get('sourceTreeSha256'):
        raise SystemExit('Android Mobile/Demo build proof does not match runtime source')
    verify_android(runtime / 'native/vilox-device.apk', proof.get('sourceHash', ''), proof.get('schemaHash', ''))
    if proof.get('apkSha256') != digest(runtime / 'native/vilox-device.apk') or proof.get('demoSha256') != digest(runtime / 'native/vilox-demo.apk'):
        raise SystemExit('Android build proof differs')


def verify_android(apk, source_hash, schema_hash):
    if not re.fullmatch(r'[a-f0-9]{64}', source_hash) or not re.fullmatch(r'[a-f0-9]{64}', schema_hash):
        raise SystemExit('Missing Android compiled source/schema identity')
    with zipfile.ZipFile(apk) as archive:
        dex = [archive.read(name) for name in archive.namelist() if name.startswith('classes') and name.endswith('.dex')]
        if not any(source_hash.encode() in data for data in dex) or not any(schema_hash.encode() in data for data in dex):
            raise SystemExit('APK does not contain the current native source/schema identity; rebuild Android first')
        if hashlib.sha256(archive.read('assets/schema.json')).hexdigest() != schema_hash:
            raise SystemExit('APK schema asset differs from its compiled protocol')
    return {'apkSha256': digest(apk), 'sourceHash': source_hash, 'schemaHash': schema_hash,
            'basis': 'Compiled debug DEX constants and exact bundled schema bytes',
            'nativeQualificationAccepted': False}


def verify(plugin):
    if plugin.is_symlink() or (plugin / 'runtime').is_symlink():
        raise SystemExit('Plugin root/runtime must not be a symlink')
    plugin = plugin.resolve()
    manifest = read_json(plugin / 'runtime/manifest.json')
    verify_plugin_files(plugin, manifest)
    metadata = read_json(plugin / '.codex-plugin/plugin.json')
    if not re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+', manifest.get('version', '')) or not re.fullmatch(r'[a-f0-9]{64}', manifest.get('sourceTreeSha256', '')):
        raise SystemExit('Invalid immutable runtime identity')
    if not manifest.get('sourceStable') or manifest.get('sourceTreeSha256') != manifest.get('sourceAfterSha256'):
        raise SystemExit('Build source changed; rebuild before installation')
    if metadata['version'] != manifest['version'] or manifest['protocolVersion'] != '1.0.0' or manifest['missing']:
        raise SystemExit('Plugin/runtime metadata mismatch')
    bundled_runtime = plugin / 'runtime'
    verify_runtime(bundled_runtime, manifest)
    installation = read_json(plugin / '.codex-plugin/installation.json')
    if not isinstance(installation, dict) or set(installation) != {'runtime', 'manifestSha256'} or not isinstance(installation['runtime'], str) or not isinstance(installation['manifestSha256'], str):
        raise SystemExit('Invalid plugin runtime routing configuration')
    runtime = Path(installation['runtime'])
    if not runtime.is_absolute() or runtime != runtime.resolve() or digest(runtime / 'manifest.json') != installation['manifestSha256'] or digest(runtime / 'manifest.json') != digest(bundled_runtime / 'manifest.json'):
        raise SystemExit('Installed runtime identity differs from its bundled copy')
    verify_runtime(runtime, manifest)
    command = {'command': str(runtime / 'bin/vilox'), 'args': ['mcp']}
    if read_json(plugin / '.mcp.json') != {'mcpServers': {'vilox-rune': command}}:
        raise SystemExit('MCP command does not select its own runtime')
    identity = json.loads(subprocess.check_output([str(runtime / 'bin/vilox'), 'version'], text=True))
    if identity['version'] != manifest['version'] or identity['sourceTreeSha256'] != manifest['sourceTreeSha256']:
        raise SystemExit('CLI compiled identity differs from runtime manifest')
    messages = '\n'.join(json.dumps({'jsonrpc': '2.0', 'id': i, 'method': method, 'params': {}})
                         for i, method in [(1, 'initialize'), (2, 'tools/list')]) + '\n'
    with tempfile.TemporaryDirectory(prefix='vilox-plugin-cwd-', dir='/tmp') as unrelated:
        process = subprocess.run([command['command'], *command['args']], cwd=unrelated,
                                 input=messages, capture_output=True, text=True, timeout=10,
                                 env={key: value for key, value in os.environ.items() if key != 'VILOX_WORKSPACE'})
    if process.returncode:
        raise SystemExit('Bundled MCP initialization failed: ' + process.stderr)
    responses = [json.loads(line) for line in process.stdout.splitlines()]
    if len(responses) != 2 or responses[0]['result']['serverInfo']['version'] != manifest['version']:
        raise SystemExit('MCP response does not match installed product version')
    tools = {item['name'] for item in responses[1]['result']['tools']}
    if tools != {'workspace_select', 'workspace_list', 'studio_status'}:
        raise SystemExit('Unbound MCP exposed project tools')
    receipt = {'status': 'verified', 'plugin': str(plugin), 'version': metadata['version'],
               'sourceTreeSha256': manifest['sourceTreeSha256'], 'runtimeFiles': len(manifest['files']),
               'pluginFiles': len(manifest['pluginFiles']),
               'mcp': command, 'bootstrapTools': sorted(tools), 'studioStarted': False}
    print(json.dumps(receipt))
    return receipt


def install(plugin, destination, runtime_root):
    verify(plugin)
    plugin, destination = plugin.resolve(), destination.expanduser().absolute()
    if destination.is_symlink():
        raise SystemExit('Refusing to replace an unreviewed plugin source symlink')
    if destination.exists():
        old = json.loads((destination / '.codex-plugin/plugin.json').read_text())
        if old.get('name') != 'vilox':
            raise SystemExit('Destination is not the Vilox plugin')
    destination.parent.mkdir(parents=True, exist_ok=True)
    stage = Path(tempfile.mkdtemp(prefix='.vilox-install-', dir=destination.parent))
    shutil.copytree(plugin, stage / 'plugin')
    manifest = json.loads((plugin / 'runtime/manifest.json').read_text())
    immutable = runtime_root.expanduser().resolve() / manifest['version'] / manifest['sourceTreeSha256']
    immutable.parent.mkdir(parents=True, exist_ok=True)
    if immutable.exists():
        if digest(immutable / 'manifest.json') != digest(plugin / 'runtime/manifest.json'):
            raise SystemExit('Existing content-addressed runtime differs; refusing to overwrite')
        verify_runtime(immutable, manifest)
    else:
        temporary = Path(tempfile.mkdtemp(prefix='.runtime-', dir=immutable.parent))
        try:
            shutil.copytree(plugin / 'runtime', temporary / 'payload')
            verify_runtime(temporary / 'payload', manifest)
            (temporary / 'payload').rename(immutable)
            for path in immutable.rglob('*'):
                if path.is_file(): path.chmod(0o444 | (path.stat().st_mode & 0o111))
            for path in sorted(immutable.rglob('*'), key=lambda path: len(path.parts), reverse=True):
                if path.is_dir(): path.chmod(0o555)
            immutable.chmod(0o555)
        finally:
            shutil.rmtree(temporary)
    configure_entry(stage / 'plugin', immutable)
    verify(stage / 'plugin')
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%S%fZ')
    backup = destination.with_name(destination.name + '.before-' + stamp)
    try:
        if destination.exists():
            destination.rename(backup)
        try:
            (stage / 'plugin').rename(destination)
        except BaseException:
            if backup.exists():
                backup.rename(destination)
            raise
    finally:
        shutil.rmtree(stage)
    receipt = verify(destination)
    receipt.update({'sourcePromoted': True, 'runtime': str(immutable), 'backup': str(backup) if backup.exists() else None,
                    'codexCacheRefreshed': False, 'studioStarted': False})
    print(json.dumps(receipt))


def service_plan(plugin, output):
    verify(plugin)
    plugin = plugin.resolve()
    runtime = Path(json.loads((plugin / '.codex-plugin/installation.json').read_text())['runtime'])
    state = Path.home() / 'Library/Application Support/dev.vilox.studio'
    agent = {'Label': 'dev.vilox.studio', 'ProgramArguments': [str(runtime / 'bin/viloxd'),
             '--state', str(state), '--node', str(runtime / 'node/bin/node'), '--worker',
             str(runtime / 'worker/dist/runner.js'), '--web-listen', '127.0.0.1:5123',
             '--web-assets', str(runtime / 'web'), '--scrcpy', str(runtime / 'native/scrcpy-server'),
             '--payload-manifest', str(runtime / 'manifest.json')],
             'RunAtLoad': True, 'KeepAlive': {'SuccessfulExit': False},
             'ProcessType': 'Interactive', 'Umask': 63,
             'StandardOutPath': str(state / 'host.stdout.log'),
             'StandardErrorPath': str(state / 'host.stderr.log')}
    output = output.resolve()
    if output.exists():
        raise SystemExit('Refusing to overwrite an existing service plan')
    output.parent.mkdir(parents=True, exist_ok=True)
    with output.open('wb') as stream:
        plistlib.dump(agent, stream)
    output.chmod(0o600)
    print(json.dumps({'plan': str(output), 'sha256': digest(output), 'studioStarted': False,
                      'state': str(state), 'requiresSingletonOwnerResolved': True}))


def install_cli(plugin, destination):
    identity = verify(plugin)
    runtime = Path(json.loads((plugin / '.codex-plugin/installation.json').read_text())['runtime'])
    destination = destination.expanduser().absolute()
    if destination.is_symlink() or destination.exists() and not destination.is_file():
        raise SystemExit('Refusing to replace an unreviewed CLI symlink or non-file')
    destination.parent.mkdir(parents=True, exist_ok=True)
    previous = digest(destination) if destination.exists() else None
    backup = None
    if destination.exists():
        stamp = datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%S%fZ')
        backup = destination.with_name(destination.name + '.before-' + stamp)
        shutil.copy2(destination, backup)
    descriptor, temporary = tempfile.mkstemp(prefix='.vilox-cli-', dir=destination.parent)
    try:
        with os.fdopen(descriptor, 'w') as stream:
            stream.write('#!/bin/sh\nexec ' + shlex.quote(str(runtime / 'bin/vilox')) + ' "$@"\n')
            stream.flush()
            os.fsync(stream.fileno())
        Path(temporary).chmod(0o755)
        if (digest(destination) if destination.exists() else None) != previous:
            raise SystemExit('CLI changed during installation; preserving the other writer')
        os.replace(temporary, destination)
    finally:
        if os.path.exists(temporary): os.unlink(temporary)
    compiled = json.loads(subprocess.check_output([str(destination), 'version'], cwd='/tmp', text=True))
    if compiled['version'] != identity['version'] or compiled['sourceTreeSha256'] != identity['sourceTreeSha256']:
        raise SystemExit('Installed CLI identity differs')
    print(json.dumps({'cli': str(destination), 'backup': str(backup) if backup else None,
                      'version': compiled['version'], 'sourceTreeSha256': compiled['sourceTreeSha256'],
                      'wrapperSha256': digest(destination), 'studioStarted': False}))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='action', required=True)
    item = sub.add_parser('build'); item.add_argument('--output', type=Path, required=True)
    item.add_argument('--sign-identity', help='explicit local Apple signing identity; no account changes or notarization')
    for name in ['verify', 'install', 'install-cli', 'service-plan']:
        item = sub.add_parser(name); item.add_argument('--plugin', type=Path, required=True)
        if name == 'install':
            item.add_argument('--destination', type=Path, required=True)
            item.add_argument('--runtime-root', type=Path, default=Path.home() / '.local/share/vilox/runtime')
        if name == 'install-cli':
            item.add_argument('--destination', type=Path, required=True)
        if name == 'service-plan':
            item.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    if args.action == 'build':
        output_existed = args.output.exists()
        try:
            build(args.output, args.sign_identity)
        except BaseException as error:
            # Preserve failed compilation and changed-source attempts as well
            # as successful builds; never repurpose their output directory.
            if not output_existed and args.output.is_dir() and (args.output / 'source-before.json').is_file():
                after = SOURCES.manifest()
                if not (args.output / 'source-after.json').exists():
                    write_json(args.output / 'source-after.json', after)
                write_json(args.output / 'build-error.json', {'errorType': type(error).__name__,
                           'sourceAfterSha256': after['sourceTreeSha256'], 'installable': False})
            raise
    elif args.action == 'verify': verify(args.plugin)
    elif args.action == 'install': install(args.plugin, args.destination, args.runtime_root)
    elif args.action == 'install-cli': install_cli(args.plugin, args.destination)
    else: service_plan(args.plugin, args.output)

if __name__ == '__main__':
    main()
