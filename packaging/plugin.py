#!/usr/bin/env python3
"""Build, verify and explicitly install the self-contained local Codex plugin.

No command starts/stops an Engine, edits old Vilox state or rewrites Codex caches.
"""
from pathlib import Path
import argparse
import asyncio
import hashlib
import importlib.util
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import time
import zipfile
import uuid
from plugin_licenses import supplement_license
from local_signing import (cli_signing_subject, require_idle, require_local_update, require_signature_update,
                           runtime_signing, sign_binaries, signing_selection, verify_binaries)
from source_licenses import local_go_module

ROOT = Path(__file__).resolve().parent.parent
SPEC = importlib.util.spec_from_file_location('vilox_sources', ROOT / 'scripts/source-manifest.py')
SOURCES = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(SOURCES)
IGNORE_PATTERNS = (*SOURCES.IGNORED, *SOURCES.IGNORED_FILES,
                   '*.log', 'DerivedData', '*.xcuserstate')
IGNORED = shutil.ignore_patterns(*IGNORE_PATTERNS)
REQUIRED = ('bin/vilox-engine', 'bin/vilox', 'node/bin/node', 'worker/dist/runner.js',
            'worker/dist/index.js', 'native/vilox-device.apk',
            'web/index.html', 'native/scrcpy-server', 'compliance/NOTICE.txt', 'compliance/sbom.json')
if sys.platform == 'darwin':
    REQUIRED += ('bin/vilox-ios-webinspector', 'native/ios-simulator/vilox-simulator.xctestrun',
                 'native/harmony/entry-default-unsigned.hap', 'native/harmony/entry-ohosTest-unsigned.hap')




def numeric_version_parts(name):
    parts = name.split('.')
    if not parts or any(not part.isdigit() or str(int(part)) != part for part in parts):
        return None
    return tuple(int(part) for part in parts)


def valid_harmony_sdk_root(root):
    root = Path(root).expanduser()
    return ((root / 'toolchains' / 'hdc').is_file()
            and (root / 'native' / 'llvm').is_dir()
            and (root / 'ets').is_dir()
            and (root / 'js').is_dir())


def normalize_harmony_sdk(candidate):
    # hvigor expects OHOS_BASE_SDK_HOME to be the parent directory that holds
    # per-API-version subdirectories such as "26.0.0". Operators commonly
    # point it at the API directory itself; normalize that form by walking up
    # one level so both spellings work. Returns (sdk_root, api_dir) or None.
    candidate = Path(candidate).expanduser().resolve()
    if not candidate.is_dir():
        return None
    if valid_harmony_sdk_root(candidate):
        # candidate itself is an API directory; lift to the parent SDK root.
        parent = candidate.parent
        if numeric_version_parts(candidate.name) is not None or candidate.name == 'openharmony':
            return parent, candidate
        # The directory has the API layout but its name is not a version; treat
        # it as a single-version SDK root containing only itself.
        return candidate, candidate
    # candidate may be a parent SDK root; pick the newest usable API directory.
    children = []
    try:
        children = sorted((child for child in candidate.iterdir() if child.is_dir()),
                          key=lambda child: numeric_version_parts(child.name) or (), reverse=True)
    except OSError:
        children = []
    for child in children:
        if numeric_version_parts(child.name) is not None and valid_harmony_sdk_root(child):
            return candidate, child
    default = candidate / 'default' / 'openharmony'
    if valid_harmony_sdk_root(default):
        return candidate, default
    return None


def resolve_harmony_sdk():
    # Resolve to a (sdk_root, api_dir, source) triple. sdk_root is what hvigor
    # consumes via OHOS_BASE_SDK_HOME; api_dir is where the native compiler and
    # sysroot live. Explicit operator overrides always beat discovery and the
    # repository-pinned copy.
    explicit = os.environ.get('OHOS_BASE_SDK_HOME')
    if explicit:
        resolved = normalize_harmony_sdk(explicit)
        if resolved:
            sdk_root, api_dir = resolved
            return sdk_root, api_dir, 'OHOS_BASE_SDK_HOME'
        raise SystemExit('OHOS_BASE_SDK_HOME does not contain a usable OpenHarmony SDK: ' + str(explicit))
    deveco = os.environ.get('DEVECO_SDK_HOME')
    if not deveco and sys.platform == 'darwin':
        deveco = '/Applications/DevEco-Studio.app/Contents/sdk'
    for root in [deveco, Path.home() / 'Library/Huawei/Sdk/openharmony']:
        if not root:
            continue
        resolved = normalize_harmony_sdk(root)
        if resolved:
            sdk_root, api_dir = resolved
            return sdk_root, api_dir, 'local discovery'
    pinned_root = ROOT / '.toolchains/ohos-sdk-26'
    resolved = normalize_harmony_sdk(pinned_root)
    if resolved:
        sdk_root, api_dir = resolved
        return sdk_root, api_dir, 'pinned .toolchains SDK'
    raise SystemExit('OpenHarmony SDK is required to build current Harmony sources; set OHOS_BASE_SDK_HOME or prepare .toolchains/ohos-sdk-26')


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


def inventory(runtime, host_source, frontend, source_root):
    """Inventory the actual Go and production npm inputs bundled by this command."""
    compliance = runtime / 'compliance'
    licenses = compliance / 'licenses'
    licenses.mkdir(parents=True)
    components, unresolved = [], []

    def observe(name, version, source, kind, declared='unknown', documents=None):
        texts = []
        candidates = documents if documents is not None else [source] if source.is_file() else sorted(source.iterdir()) if source.is_dir() else []
        for path in candidates:
            if path.is_file() and (documents is not None or source.is_file() or path.name.lower().startswith(('license', 'licence', 'copying', 'notice'))):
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

    raw = subprocess.check_output(['go', 'list', '-deps', '-json', './cmd/vilox-engine', './cmd/vilox', './cmd/vilox-ios-webinspector'], cwd=host_source, text=True)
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
            selected.setdefault('_sources', set()).update(str(Path(package['Dir']) / name) for name in package.get('GoFiles', []) + package.get('CgoFiles', []))
    for name, module in sorted(modules.items()):
        owned = local_go_module(module, host_source, ROOT, ROOT / '.checks/plugin-delivery-license-cache',
                                source_root=source_root)
        if owned:
            observe(name, module.get('Version', ''), Path(module['Dir']), owned['kind'], owned['declaredLicense'], owned['documents'])
            components[-1]['sourceProvenance'] = owned['sourceProvenance']
        else:
            observe(name, module.get('Version', ''), Path(module.get('Dir', '/__missing_module__')), 'go-module')
    for root, kind in [(runtime / 'worker', 'npm-production'), (frontend, 'npm-web')]:
        lock = read_json(root / 'package-lock.json')
        for relative, metadata in sorted(lock['packages'].items()):
            if not relative.startswith('node_modules/') or metadata.get('dev'):
                continue
            path = root / relative
            if metadata.get('optional') and not (path / 'package.json').is_file():
                continue
            package = read_json(path / 'package.json')
            observe(package['name'], package['version'], path, kind, package.get('license', 'unknown'))
    observe('node', json.loads((ROOT / 'packaging/node-runtime.lock.json').read_text())['version'], runtime / 'node', 'bundled-node')
    observe('scrcpy-server', '5.0.1', ROOT / 'third_party/scrcpy', 'source-built-preview', 'Apache-2.0')
    observe('ios-event-bridge', 'pinned source adaptation', ROOT / 'third_party/ios-events.LICENSE', 'source-template', 'BSD-3-Clause')
    write_json(compliance / 'sbom.json', {'format': 'Vilox plugin component inventory 1.0',
               'components': components, 'unresolved': unresolved, 'redistributionApproved': False,
               'notes': ['Observed license texts and locked versions; no legal clearance is inferred.',
                         'Source native templates and the exact preview/Android artifacts are listed in the runtime manifest.']})
    (compliance / 'NOTICE.txt').write_text((ROOT / 'NOTICE').read_text() + '\nSee sbom.json and licenses/ for the actual plugin runtime dependencies.\n')


def copy_ios_products(derived, destination, descriptor_name):
    """Copy one xcodebuild test-products layout into the payload.

    The xctestrun file generated in the build root is renamed to the fixed
    payload descriptor name; its internal paths are all __TESTROOT__-relative,
    so the frozen preparation snapshot logic only depends on the directory
    layout, not the file name. Only the xctestrun and the product directory it
    names are payload material.
    """
    products = Path(derived) / 'Build/Products'
    runs = sorted(products.glob('*.xctestrun'))
    if len(runs) != 1:
        raise SystemExit('iOS build produced an ambiguous xctestrun inventory: ' + str(products))
    destination.mkdir(parents=True)
    for entry in products.iterdir():
        if entry.name.startswith('.'):
            continue
        target = destination / entry.name
        if entry.suffix == '.xctestrun':
            shutil.copy2(entry, destination / descriptor_name)
        elif entry.is_dir():
            shutil.copytree(entry, target, symlinks=True)


def trash_replace(path):
    """Replace a stale build output directory by moving it to the Trash.

    Build outputs are disposable intermediate artifacts; the deliverables are
    the installed product host and the managed runtime. Refusing to rebuild
    over them only accumulated orphaned copies on disk, so an existing output
    is moved aside recoverably instead of blocking the build.
    """
    trash = Path.home() / '.Trash'
    if not trash.is_dir():
        shutil.rmtree(path)
        return
    destination = trash / (path.name + '-' + uuid.uuid4().hex[:8])
    shutil.move(str(path), str(destination))


def build(output, sign_identity=None, unsigned=False, runner_profile=None, without_ios_physical=False,
          example_workspace=None):
    selection = signing_selection(sign_identity, unsigned)
    if runner_profile:
        raise SystemExit('The physical executors ship unsigned for local re-signing at preparation; --runner-profile is no longer a build input')
    output = output.resolve()
    if output.exists():
        trash_replace(output)
    output.mkdir(parents=True)
    try:
        build_id = uuid.uuid4().hex
        run(['python3', ROOT / 'contracts/generate.py', '--check'], cwd=ROOT)
        # Templates include precompiled UiTest bridges. Copying their manifest
        # identity alone cannot prove they were built from the current C++ source.
        # Verify both ABIs without changing the frozen inputs or building a HAP.
        run(['python3', ROOT / 'scripts/build-harmony.py', '--bridge-only', '--check-bridge'], cwd=ROOT)
        # Frozen compile inputs and intermediate outputs belong to this build only;
        # final payloads, logs and provenance stay in the caller's candidate root.
        with tempfile.TemporaryDirectory(prefix='vilox-plugin-build-') as temporary:
            _build_plugin(output, Path(temporary), build_id, selection, sign_identity, without_ios_physical,
                          example_workspace)
    except BaseException as error:
        write_json(output / 'build-error.json', {'errorType': type(error).__name__, 'installable': False})
        raise


def _build_plugin(output, work, build_id, selection, sign_identity, without_ios_physical,
                  example_workspace=None):
    plugin = output / 'plugin'
    runtime = plugin / 'runtime'
    plugin.mkdir()
    for name in ['.codex-plugin', 'skills']:
        shutil.copytree(ROOT / name, plugin / name, ignore=IGNORED, symlinks=True)
    for name in ['.mcp.json', 'LICENSE', 'NOTICE']:
        shutil.copy2(ROOT / name, plugin / name, follow_symlinks=False)
    version = read_json(plugin / '.codex-plugin/plugin.json')['version']
    for name in ['go.mod', 'go.sum']:
        source = ROOT / name
        if not source.is_file():
            raise SystemExit('Root Go module source is missing: ' + name)
        shutil.copy2(source, work / name)
    shutil.copytree(ROOT / 'sdk', work / 'sdk', ignore=IGNORED)
    shutil.copytree(ROOT / 'contracts', work / 'contracts', ignore=IGNORED)
    shutil.copy2(ROOT / 'LICENSE', work / 'LICENSE')
    shutil.copy2(ROOT / 'NOTICE', work / 'NOTICE')
    host = work / 'engine'
    shutil.copytree(ROOT / 'engine', host, ignore=IGNORED)
    (runtime / 'bin').mkdir(parents=True)
    for name in ['vilox-engine', 'vilox'] + (['vilox-ios-webinspector'] if sys.platform == 'darwin' else []):
        command = ['go', 'build', '-trimpath']
        if name == 'vilox':
            command += ['-ldflags', '-X main.buildVersion=' + version]
        run(command + ['-o', runtime / 'bin' / name, './cmd/' + name], cwd=host)
    if sign_identity:
        write_json(output / 'development-signing.json', sign_binaries(runtime / 'bin', sign_identity))
    signing = verify_binaries(runtime / 'bin', selection)
    # Keep explicit provenance inside the immutable runtime so Go's copy/install
    # retains it without extending or rewriting the runtime manifest contract.
    write_json(runtime / 'local-signing.json',
               {key: value for key, value in signing.items() if key not in {'path', 'paths'}})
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
    environment = dict(os.environ)
    environment['PATH'] = str(toolchain / 'bin') + os.pathsep + environment.get('PATH', '')
    npm = [node, toolchain / 'lib/node_modules/npm/bin/npm-cli.js']
    run(npm + ['ci', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=worker, env=environment)
    run(npm + ['run', 'build'], cwd=worker, env=environment)
    run(npm + ['prune', '--omit=dev', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=worker, env=environment)
    frontend = work / 'studio'
    shutil.copytree(ROOT / 'studio', frontend, ignore=IGNORED)
    run(npm + ['ci', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=frontend, env=environment)
    run(npm + ['run', 'build'], cwd=frontend, env=environment)
    shutil.copytree(frontend / 'dist', runtime / 'web')
    (runtime / 'worker').mkdir()
    for name in ['dist', 'node_modules']:
        shutil.copytree(worker / name, runtime / 'worker' / name, symlinks=False)
    for name in ['package.json', 'package-lock.json']:
        shutil.copy2(worker / name, runtime / 'worker' / name)
    shutil.copytree(ROOT / 'device/ios', runtime / 'templates/ios', ignore=IGNORED)
    native = runtime / 'native'
    native.mkdir()
    # Build the executor from this runtime's frozen source copy. Lab is a
    # separately built test target, not a dependency of the generic runtime.
    # Keep the production source graph: Android's JNI builder resolves its
    # owned Go module at ../../engine, inside this same frozen build copy.
    android = work / 'device/android'
    shutil.copytree(ROOT / 'device/android', android, ignore=IGNORED)
    gradle = ROOT / '.toolchains/gradle-8.13/bin/gradle'
    if not gradle.is_file():
        raise SystemExit('Pinned Gradle 8.13 is required to build current Android sources')
    android_environment = dict(environment)
    android_environment.setdefault('ANDROID_HOME', str(Path.home() / 'Android/sdk'))
    android_command = [gradle, '-p', android, ':app:assembleRelease', '--no-daemon']
    with (output / 'android-build.log').open('wb') as log:
        run(android_command, env=android_environment, stdout=log, stderr=subprocess.STDOUT)
    release_apk = android / 'app/build/outputs/apk/release/app-release-unsigned.apk'
    if not release_apk.is_file():
        raise SystemExit('Android release build did not produce app-release-unsigned.apk')
    shutil.copy2(release_apk, native / 'vilox-device.apk')
    expected_schema = digest(ROOT / 'contracts/generated/native-schema.json')
    with zipfile.ZipFile(native / 'vilox-device.apk') as archive:
        if hashlib.sha256(archive.read('assets/schema.json')).hexdigest() != expected_schema:
            raise SystemExit('APK schema asset differs from the compiled protocol')
    sdk = Path(os.environ.get('ANDROID_HOME') or Path.home() / 'Android/sdk')
    build_tools = sorted((path for path in (sdk / 'build-tools').glob('*/aapt')
                          if re.fullmatch(r'[0-9]+(\.[0-9]+)*', path.parent.name)),
                         key=lambda path: tuple(int(part) for part in path.parent.name.split('.')))
    if not build_tools:
        raise SystemExit('Android aapt required to verify actual APK package identities')
    executor_version = {}
    for line in (android / 'app/executor-version.properties').read_text().splitlines():
        key, separator, value = line.partition('=')
        if separator:
            executor_version[key.strip()] = value.strip()
    for name, package in [('vilox-device.apk', 'dev.vilox.mobile')]:
        badging = subprocess.check_output([str(build_tools[-1]), 'dump', 'badging', str(native / name)], text=True)
        actual_package = re.match(r"package: name='([^']+)' versionCode='([0-9]+)' versionName='([^']*)'", badging)
        if not actual_package or actual_package[1] != package:
            raise SystemExit('Actual APK package identity differs: ' + name)
        if actual_package[2] != executor_version.get('versionCode'):
            raise SystemExit('Actual APK versionCode differs from the generated executor version: ' + name)
    signature = subprocess.run(
        [build_tools[-1].with_name('apksigner'), 'verify', native / 'vilox-device.apk'],
        capture_output=True, text=True,
    )
    if signature.returncode != 1 or 'Missing META-INF/MANIFEST.MF' not in signature.stderr:
        raise SystemExit('The Android release payload must contain an unsigned APK: '
                         + (signature.stdout + signature.stderr).strip())
    # Harmony executor: both HAPs of one executor share a version code, built
    # unsigned. Device preparation signs frozen copies with the operator's own
    # DevEco debug material on the machine that runs the engine; no publisher
    # key or build-machine identity ever enters the payload. DevEco is a macOS
    # toolchain, so the HAP build joins the payload on the same platform
    # condition as iOS.
    if sys.platform == 'darwin':
        harmony_native = native / 'harmony'
        harmony_native.mkdir()
        harmony_project = work / 'device/harmony'
        shutil.copytree(ROOT / 'device/harmony', harmony_project, ignore=IGNORED)
        # Export the unsigned source project before Hvigor writes local build state.
        profile = json.loads((harmony_project / 'build-profile.json5').read_text())
        if profile['app'].get('signingConfigs') or any(
            path.suffix.lower() in {'.p12', '.p7b', '.cer', '.jks', '.keystore', '.pem', '.key'}
            or path.name == 'material' for path in harmony_project.rglob('*')
        ):
            raise SystemExit('Use a clean HarmonyOS project without personal signing material')
        shutil.make_archive(str(runtime / 'web/vilox-harmony'), 'zip', harmony_project.parent, 'harmony')
        ios_source = work / 'device/ios'
        shutil.copytree(ROOT / 'device/ios', ios_source, ignore=IGNORED)
        shutil.copytree(ROOT / 'scripts', work / 'scripts', ignore=IGNORED)
        harmony_sdk_root, harmony_api_dir, harmony_sdk_source = resolve_harmony_sdk()
        print('Using HarmonyOS SDK from ' + harmony_sdk_source + ': root=' + str(harmony_sdk_root) + ' api=' + str(harmony_api_dir))
        harmony_version_code = int(time.time())
        for target in ['default', 'ohosTest']:
            harmony_command = ['python3', work / 'scripts/build-harmony.py', '--target', target,
                               '--version-code', str(harmony_version_code),
                               '--sdk', harmony_sdk_root, '--api-dir', harmony_api_dir]
            with (output / ('harmony-' + target + '-build.log')).open('wb') as log:
                run(harmony_command, cwd=work, stdout=log, stderr=subprocess.STDOUT)
            artifact = work / ('device/harmony/entry/build/default/outputs/' + target + '/entry-' + target + '-unsigned.hap')
            shutil.copy2(artifact, harmony_native / ('entry-' + target + '-unsigned.hap'))
    # iOS executors: simulator and physical products are separate builds. The
    # simulator product uses the explicit local ad-hoc identity; the physical
    # product ships unsigned by xcodebuild and is re-signed by brand-runner.py
    # at preparation time with the device owner's own certificate and profile.
    if sys.platform == 'darwin':
        ios_sim_derived = work / 'ios-simulator-derived'
        simulator_command = ['xcodebuild', '-project', ios_source / 'Vilox.xcodeproj', '-scheme', 'ViloxAutomation',
                             '-sdk', 'iphonesimulator', '-destination', 'generic/platform=iOS Simulator',
                             '-derivedDataPath', ios_sim_derived,
                             'CODE_SIGNING_ALLOWED=YES', 'CODE_SIGNING_REQUIRED=YES', 'CODE_SIGN_STYLE=Manual',
                             'CODE_SIGN_IDENTITY=-', 'DEVELOPMENT_TEAM=', 'build-for-testing']
        with (output / 'ios-simulator-build.log').open('wb') as log:
            run(simulator_command, stdout=log, stderr=subprocess.STDOUT)
        copy_ios_products(ios_sim_derived, native / 'ios-simulator', 'vilox-simulator.xctestrun')
        if not without_ios_physical:
            ios_phys_derived = work / 'ios-physical-derived'
            physical_command = ['xcodebuild', '-project', ios_source / 'Vilox.xcodeproj', '-scheme', 'ViloxAutomation',
                                '-sdk', 'iphoneos', '-destination', 'generic/platform=iOS',
                                '-derivedDataPath', ios_phys_derived,
                                'CODE_SIGNING_ALLOWED=NO', 'build-for-testing']
            with (output / 'ios-physical-build.log').open('wb') as log:
                run(physical_command, stdout=log, stderr=subprocess.STDOUT)
            copy_ios_products(ios_phys_derived, native / 'ios-physical', 'vilox-physical.xctestrun')
    preview = ROOT / 'third_party/scrcpy/build/scrcpy-server'
    provenance = json.loads((ROOT / 'third_party/scrcpy/artifact.json').read_text())
    if digest(preview) != provenance['artifactSha256']:
        raise SystemExit('Pinned scrcpy artifact hash differs')
    shutil.copy2(preview, native / 'scrcpy-server')
    if example_workspace is not None:
        copy_example_workspace(example_workspace, runtime / 'examples/first-run')
    inventory(runtime, host, frontend, work)
    files = {p.relative_to(runtime).as_posix(): {'size': p.stat().st_size}
             for p in sorted(runtime.rglob('*')) if p.is_file() and p.name != '.DS_Store'}
    write_json(runtime / 'manifest.json', {'version': version, 'protocolVersion': read_json(ROOT / 'contracts/generated/manifest.json')['protocolVersion'], 'buildId': build_id,
               'development': True, 'nodeVersion': node_version,
               'missing': [], 'files': files})
    configure_entry(plugin, runtime)
    receipt = {'status': 'built', 'plugin': str(plugin), 'version': version, 'buildId': build_id,
               'nativeQualificationAccepted': False, 'productionSigned': False,
               'developmentSigningPerformed': bool(sign_identity), 'localSigning': signing,
               'androidExecutorVersionCode': int(executor_version['versionCode']),
               'androidExecutorSigned': False}
    verify(plugin)
    write_json(output / 'build-receipt.json', receipt)
    print(json.dumps(receipt))


def runtime_identity(manifest):
    if not isinstance(manifest, dict):
        raise SystemExit('Invalid runtime installation identity')
    version = manifest.get('version')
    build_id = manifest.get('buildId')
    installation_id = manifest.get('installationId', '')
    identifier = r'[0-9A-Za-z][0-9A-Za-z._-]{0,127}'
    if (not isinstance(version, str) or not re.fullmatch(r'(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?', version)
            or not isinstance(build_id, str) or not re.fullmatch(identifier, build_id)
            or not isinstance(installation_id, str)
            or installation_id and not re.fullmatch(identifier, installation_id)):
        raise SystemExit('Invalid runtime installation identity')
    return version, build_id, installation_id


def copy_example_workspace(source, destination):
    """Include only an independently prepared example, never a user's working directory."""
    source = source.resolve(strict=True)
    descriptor = read_json(source / 'example.json')
    case = Path(descriptor['case'])
    if (case.is_absolute() or '..' in case.parts or case.parts[:1] != ('cases',)
            or not case.name.endswith('.vilox.ts') or not (source / case).is_file()):
        raise SystemExit('Expected an example case inside cases/')
    if not (source / 'apps').is_dir() or not (source / 'vilox.config.ts').is_file():
        raise SystemExit('Expected apps/ and vilox.config.ts in the example workspace')
    for entry in source.rglob('*'):
        if entry.is_symlink() or not (entry.is_file() or entry.is_dir()):
            raise SystemExit('Unsupported example file: ' + str(entry.relative_to(source)))
    destination.mkdir(parents=True)
    for name in ['example.json', 'vilox.config.ts']:
        shutil.copy2(source / name, destination / name)
    for name in ['cases', 'apps']:
        shutil.copytree(source / name, destination / name, ignore=shutil.ignore_patterns('.DS_Store'))


def configure_entry(plugin, runtime):
    runtime = runtime.resolve()
    _, build_id, installation_id = runtime_identity(read_json(runtime / 'manifest.json'))
    write_json(plugin / '.mcp.json', {'mcpServers': {'vilox': {
        'command': str(runtime / 'bin/vilox'), 'args': ['mcp']}}})
    write_json(plugin / '.codex-plugin/installation.json', {
        'runtime': str(runtime), 'buildId': build_id, 'installationId': installation_id})


def verify_runtime(runtime, manifest):
    if not isinstance(manifest.get('files'), dict) or not 0 < len(manifest['files']) <= 25000:
        raise SystemExit('Invalid runtime file inventory')
    # Finder metadata is neither executable material nor an authored resource.
    observed = {path.relative_to(runtime).as_posix() for path in runtime.rglob('*')
                if path.is_file() and path.name != '.DS_Store' and path != runtime / 'manifest.json'}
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
        if not isinstance(entry, dict) or entry.get('size') != path.stat().st_size:
            raise SystemExit('Payload size mismatch: ' + name)
async def probe_mcp(command, cwd):
    """Complete discovery before EOF ends the client's owned MCP session."""
    process = await asyncio.create_subprocess_exec(
        command['command'], *command['args'], cwd=cwd,
        stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
        # tools/list encodes the full method catalog on one JSON-RPC line.
        limit=1 << 20,
        env={key: value for key, value in os.environ.items() if key != 'VILOX_WORKSPACE'})
    responses = []
    try:
        async with asyncio.timeout(10):
            for request in [
                {'jsonrpc': '2.0', 'id': 1, 'method': 'initialize', 'params': {
                    'protocolVersion': '2025-06-18', 'capabilities': {},
                    'clientInfo': {'name': 'vilox-package-verifier', 'version': '1'}}},
                {'jsonrpc': '2.0', 'method': 'notifications/initialized'},
                {'jsonrpc': '2.0', 'id': 2, 'method': 'tools/list', 'params': {}},
            ]:
                process.stdin.write((json.dumps(request) + '\n').encode())
                await process.stdin.drain()
                if 'id' not in request:
                    continue
                line = await process.stdout.readline()
                if not line:
                    raise SystemExit('Bundled MCP closed before its discovery response')
                response = json.loads(line)
                if (response.get('jsonrpc') != '2.0' or response.get('id') != request['id']
                        or 'error' in response or not isinstance(response.get('result'), dict)):
                    raise SystemExit('Bundled MCP discovery failed: ' + line.decode().strip())
                responses.append(response)
            process.stdin.close()
            remaining, stderr = await process.communicate()
            if process.returncode or remaining.strip():
                raise SystemExit('Bundled MCP discovery did not close cleanly: ' + stderr.decode())
    finally:
        if process.returncode is None:
            process.kill()
            await process.communicate()
    return responses


def verify(plugin, *, emit=True):
    if plugin.is_symlink() or (plugin / 'runtime').is_symlink():
        raise SystemExit('Plugin root/runtime must not be a symlink')
    plugin = plugin.resolve()
    manifest = read_json(plugin / 'runtime/manifest.json')
    metadata = read_json(plugin / '.codex-plugin/plugin.json')
    if metadata.get('name') != 'vilox':
        raise SystemExit('Plugin identity must be vilox')
    _, build_id, _ = runtime_identity(manifest)
    if metadata['version'] != manifest['version'] or manifest['missing']:
        raise SystemExit('Plugin/runtime metadata mismatch')
    bundled_runtime = plugin / 'runtime'
    verify_runtime(bundled_runtime, manifest)
    # Installation validates one immutable artifact, even while another source
    # revision is being developed in this checkout.
    bundled_schema_path = bundled_runtime / 'worker/dist/generated/schema.json'
    bundled_schema = read_json(bundled_schema_path)
    if manifest['protocolVersion'] != bundled_schema['protocolVersion']:
        raise SystemExit('Plugin/runtime protocol mismatch')
    signing = runtime_signing(bundled_runtime)
    installation = read_json(plugin / '.codex-plugin/installation.json')
    if (not isinstance(installation, dict) or set(installation) != {'runtime', 'buildId', 'installationId'}
            or not all(isinstance(value, str) for value in installation.values())):
        raise SystemExit('Invalid plugin runtime routing configuration')
    runtime = Path(installation['runtime'])
    if not runtime.is_absolute() or runtime != runtime.resolve():
        raise SystemExit('Installed runtime identity differs from its bundled copy')
    installed_manifest = read_json(runtime / 'manifest.json')
    version, selected_build, installation_id = runtime_identity(installed_manifest)
    if (version != manifest['version'] or selected_build != build_id or installation['buildId'] != build_id
            or installation['installationId'] != installation_id
            or runtime != bundled_runtime and not installation_id):
        raise SystemExit('Installed runtime identity differs from its bundled copy')
    if runtime != bundled_runtime:
        expected_files = {name: {'size': entry['size']} for name, entry in manifest['files'].items()}
        if (installed_manifest.get('protocolVersion') != manifest['protocolVersion']
                or installed_manifest.get('files') != expected_files or installed_manifest.get('missing')):
            raise SystemExit('Installed runtime identity differs from its bundled copy')
        verify_runtime(runtime, manifest)
    command = {'command': str(runtime / 'bin/vilox'), 'args': ['mcp']}
    if read_json(plugin / '.mcp.json') != {'mcpServers': {'vilox': command}}:
        raise SystemExit('MCP command does not select its own runtime')
    identity = json.loads(subprocess.check_output([str(runtime / 'bin/vilox'), 'version'], text=True))
    if (identity.get('version') != manifest['version']
            or identity.get('protocolVersion') != manifest['protocolVersion']):
        raise SystemExit('CLI compiled identity differs from runtime manifest')
    with tempfile.TemporaryDirectory(prefix='vilox-plugin-cwd-', dir='/tmp') as unrelated:
        responses = asyncio.run(probe_mcp(command, unrelated))
    if responses[0]['result']['serverInfo']['version'] != manifest['version']:
        raise SystemExit('MCP response does not match installed product version')
    tools = {item['name'] for item in responses[1]['result']['tools']}
    catalog = read_json(runtime / 'worker/dist/generated/schema.json')['x-methods']
    expected = {info['mcp'] for info in catalog.values() if info['mcp']}
    if tools != expected:
        raise SystemExit('MCP tools differ from the bundled command catalog')
    receipt = {'status': 'verified', 'plugin': str(plugin), 'version': metadata['version'],
               'buildId': build_id, 'installationId': installation_id,
               'runtimeFiles': len(manifest['files']),
               'mcp': command, 'bootstrapTools': sorted(tools), 'localSigning': signing,
               'studioStarted': False}
    if emit:
        print(json.dumps(receipt))
    return receipt


def install_runtime(runtime):
    """The Go installer is the only publisher of the per-user active payload."""
    runtime = runtime.resolve(strict=True)
    manifest = read_json(runtime / 'manifest.json')
    version, build_id, _ = runtime_identity(manifest)
    require_local_update(runtime_signing(runtime))
    installed = json.loads(subprocess.check_output(
        [str(runtime / 'bin/vilox'), 'engine', 'install', '--runtime', str(runtime)],
        cwd='/tmp', text=True))
    identity_fields = {'manifest', 'version', 'buildId', 'installationId'}
    if (not isinstance(installed, dict)
            or set(installed) != identity_fields
            or not all(isinstance(installed.get(key), str) for key in identity_fields)):
        raise SystemExit('Invalid shared runtime installation receipt')
    selected = Path(installed['manifest'])
    if (not selected.is_absolute() or selected != selected.resolve() or selected.name != 'manifest.json'
            or installed['version'] != version or installed['buildId'] != build_id
            or not installed['installationId']):
        raise SystemExit('Shared runtime installation identity differs')
    selected_manifest = read_json(selected)
    if runtime_identity(selected_manifest) != (version, build_id, installed['installationId']):
        raise SystemExit('Shared runtime installation identity differs')
    if selected_manifest.get('protocolVersion') != manifest['protocolVersion'] or selected_manifest.get('missing'):
        raise SystemExit('Shared runtime installation identity differs')
    # Go serializes its own small installation manifest. Full material checks
    # here use the original build inventory, not manifest byte equality.
    verify_runtime(selected.parent, manifest)
    return selected.parent


def install(plugin, destination):
    verify(plugin)
    plugin, destination = plugin.resolve(), destination.expanduser().absolute()
    if destination.is_symlink():
        raise SystemExit('Refusing to replace an unreviewed plugin source symlink')
    previous_identity = destination.stat() if destination.exists() else None
    if previous_identity is not None:
        old = read_json(destination / '.codex-plugin/plugin.json')
        if old.get('name') != 'vilox':
            raise SystemExit('Destination is not the Vilox plugin')
        previous_runtime = Path(read_json(destination / '.codex-plugin/installation.json')['runtime'])
        require_signature_update(runtime_signing(plugin / 'runtime'),
                                 [previous_runtime / 'bin' / name for name in ('vilox-engine', 'vilox')])
    immutable = install_runtime(plugin / 'runtime')
    destination.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.vilox-install-', dir=destination.parent) as temporary:
        stage = Path(temporary) / 'plugin'
        previous = Path(temporary) / 'previous-plugin'
        shutil.copytree(plugin, stage)
        configure_entry(stage, immutable)
        verify(stage)
        stage_identity = stage.stat()
        if previous_identity is not None:
            require_idle(directories=[destination])
        current_identity = destination.lstat() if destination.exists() or destination.is_symlink() else None
        if ((current_identity is None) != (previous_identity is None)
                or current_identity is not None and not os.path.samestat(current_identity, previous_identity)):
            raise SystemExit('Plugin changed during installation; preserving the other writer')
        promoted = False
        try:
            if previous_identity is not None:
                destination.rename(previous)
            stage.rename(destination)
            promoted = True
            receipt = verify(destination)
        except BaseException as error:
            if destination.exists() or destination.is_symlink():
                if (not promoted or destination.is_symlink()
                        or not os.path.samestat(destination.stat(), stage_identity)):
                    raise SystemExit('Plugin promotion failed; preserving the existing entry') from error
                destination.rename(stage)
            if previous.exists():
                previous.rename(destination)
            raise
    receipt.update({'sourcePromoted': True, 'runtime': str(immutable), 'backup': None,
                    'codexCacheRefreshed': False, 'studioStarted': False})
    print(json.dumps(receipt))
    return receipt


def install_cli(plugin, destination):
    identity = verify(plugin)
    destination = destination.expanduser().absolute()
    if destination.is_symlink() or destination.exists() and not destination.is_file():
        raise SystemExit('Refusing to replace an unreviewed CLI symlink or non-file')
    if destination.exists():
        require_signature_update(runtime_signing(plugin / 'runtime'), [cli_signing_subject(destination)])
    runtime = install_runtime(plugin / 'runtime')
    destination.parent.mkdir(parents=True, exist_ok=True)
    descriptor, temporary = tempfile.mkstemp(prefix='.vilox-cli-', dir=destination.parent)
    try:
        with os.fdopen(descriptor, 'w') as stream:
            stream.write('#!/bin/sh\nexec ' + shlex.quote(str(runtime / 'bin/vilox')) + ' "$@"\n')
            stream.flush()
            os.fsync(stream.fileno())
        Path(temporary).chmod(0o755)
        os.replace(temporary, destination)
    finally:
        if os.path.exists(temporary): os.unlink(temporary)
    compiled = json.loads(subprocess.check_output([str(destination), 'version'], cwd='/tmp', text=True))
    if compiled['version'] != identity['version']:
        raise SystemExit('Installed CLI identity differs')
    print(json.dumps({'cli': str(destination), 'backup': None,
                      'version': compiled['version'],
                      'studioStarted': False}))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='action', required=True)
    item = sub.add_parser('build'); item.add_argument('--output', type=Path, required=True)
    item.add_argument('--example-workspace', type=Path, help='Include a prepared offline example for Studio')
    signing = item.add_mutually_exclusive_group(required=True)
    signing.add_argument('--sign-identity', help='explicit local Apple signing identity; no account changes or notarization')
    signing.add_argument('--unsigned', action='store_true', help='explicit unsigned development candidate; cannot replace an existing certificate-backed identity')
    item.add_argument('--runner-profile', help='rejected legacy build-time signing input; physical executors ship unsigned and are re-signed at device preparation')
    item.add_argument('--without-ios-physical', action='store_true', help='explicitly build without the physical iOS executor; simulators remain supported')
    for name in ['verify', 'install', 'install-cli']:
        item = sub.add_parser(name); item.add_argument('--plugin', type=Path, required=True)
        if name == 'install':
            item.add_argument('--destination', type=Path, required=True)
        if name == 'install-cli':
            item.add_argument('--destination', type=Path, required=True)
    args = parser.parse_args()
    if args.action == 'build':
        build(args.output, args.sign_identity, unsigned=args.unsigned,
              runner_profile=args.runner_profile, without_ios_physical=args.without_ios_physical,
              example_workspace=args.example_workspace)
    elif args.action == 'verify': verify(args.plugin)
    elif args.action == 'install': install(args.plugin, args.destination)
    elif args.action == 'install-cli': install_cli(args.plugin, args.destination)

if __name__ == '__main__':
    main()
