#!/usr/bin/env python3
"""Build, verify and explicitly install the self-contained local Codex plugin.

No command starts/stops an Engine, edits old Vilox state or rewrites Codex caches.
"""
from pathlib import Path, PurePosixPath
import argparse
import asyncio
import hashlib
import importlib.util
import json
import os
import plistlib
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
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
FRONTEND_IGNORED = shutil.ignore_patterns(*IGNORE_PATTERNS, 'src-tauri')
REQUIRED = ('bin/vilox-engine', 'bin/vilox', 'node/bin/node', 'worker/dist/runner.js',
            'worker/dist/index.js', 'native/vilox-device.apk',
            'web/index.html', 'native/scrcpy-server', 'compliance/NOTICE.txt', 'compliance/sbom.json')
if sys.platform == 'darwin':
    REQUIRED += ('bin/vilox-ios-webinspector',)
IOS_CAPTURE_RELATIVE = 'native/ios-simulator-capture'
IOS_CAPTURE_RECEIPT = 'native/ios-simulator-capture.json'
IOS_CAPTURE_APPLICATION = Path('/Applications/Vilox Studio.app')
IOS_CAPTURE_PROVIDER = 'dev.vilox.simulatorcapture.provider'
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
            # Finder changes this directory metadata independently of payloads.
            if path.name == '.DS_Store' and path.is_file():
                continue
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
        owned = local_go_module(module, host_source, ROOT, ROOT / '.checks/plugin-delivery-license-cache')
        if owned:
            observe(name, module.get('Version', ''), Path(module['Dir']), owned['kind'], owned['declaredLicense'], owned['documents'])
            components[-1]['sourceProvenance'] = owned['sourceProvenance']
        else:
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


def build_ios_proxy_component(host, runtime):
    """Build the pinned macOS read/QR component from the frozen Engine copy.

    This does not deploy a privileged writer or execute a preferences command.
    Runtime selection uses only these two exact manifest-declared paths.
    """
    source = host / 'internal/proxyroute/iospreparation'
    component = runtime / 'native/vilox-proxy-preferences'
    receipt_path = runtime / 'native/macos-proxy-component.json'
    raw = json.loads(subprocess.check_output(
        ['python3', str(source / 'build.py'), '--output', str(component)],
        cwd=host, text=True))
    expected = {'path', 'sha256', 'sourceSha256', 'architectures',
                'minimumMacOS', 'signature', 'systemWriteExecuted'}
    if (not isinstance(raw, dict) or set(raw) != expected
            or raw['path'] != str(component.resolve())
            or raw['sha256'] != digest(component)
            or raw['sourceSha256'] != digest(source / 'ProxyPreferences.swift')
            or not isinstance(raw['architectures'], list)
            or sorted(raw['architectures']) != ['arm64', 'x86_64']
            or raw['minimumMacOS'] != '13.0' or raw['signature'] != 'ad-hoc'
            or raw['systemWriteExecuted'] is not False):
        raise SystemExit('macOS proxy component build receipt differs from frozen material')
    receipt = {'path': 'native/vilox-proxy-preferences', 'sha256': raw['sha256'],
               'sourceHash': raw['sourceSha256'], 'architectures': raw['architectures'],
               'minimumMacOS': raw['minimumMacOS'], 'signature': raw['signature'],
               'systemWriteExecuted': False}
    write_json(receipt_path, receipt)
    return receipt


def ios_capture_identity_hash(identity):
    rows = subprocess.check_output(['security', 'find-identity', '-v', '-p', 'codesigning'], text=True)
    matches = [sha for sha, name in re.findall(r'([A-F0-9]{40}) "([^"\n]+)"', rows)
               if sha.casefold() == identity.casefold() or name == identity]
    if len(matches) != 1:
        raise SystemExit('Simulator capture requires one exact existing signing identity')
    return matches[0]


def verify_reusable_capture_source(previous, source):
    if (previous / '.codex-plugin/plugin.json').is_file():
        package = verify(previous, emit=False)
        runtime = previous / 'runtime'
        receipt = verify_ios_simulator_capture_component(runtime)
        return runtime, receipt, {'sourcePlugin': str(previous), 'buildId': package['buildId'],
                                  'sourceTreeSha256': package['sourceTreeSha256']}
    if previous.suffix == '.app':
        run(['codesign', '--verify', '--deep', '--strict', previous])
        with (previous / 'Contents/Info.plist').open('rb') as stream:
            if plistlib.load(stream).get('CFBundleIdentifier') != 'dev.vilox.studio':
                raise SystemExit('Reusable capture application must be Vilox Studio')
        runtime = previous / 'Contents/Resources/runtime'
        manifest = read_json(runtime / 'manifest.json')
        verify_runtime(runtime, manifest)
        receipt = verify_ios_simulator_capture_component(runtime)
        return runtime, receipt, {'sourceStudio': str(previous), 'buildId': manifest['buildId'],
                                  'sourceTreeSha256': manifest['sourceTreeSha256']}
    before, after = read_json(previous / 'source-before.json'), read_json(previous / 'source-after.json')
    files = before.get('files')
    if not isinstance(files, list) or before != after:
        raise SystemExit('Reusable capture requires an unchanged prior source snapshot')
    tree_hash = hashlib.sha256(json.dumps(files, ensure_ascii=False, separators=(',', ':')).encode()).hexdigest()
    if tree_hash != before.get('sourceTreeSha256'):
        raise SystemExit('Reusable capture source snapshot hash differs')
    prior_sources = {row['path']: row for row in files}
    if len(prior_sources) != len(files): raise SystemExit('Reusable capture has duplicate source paths')
    for path in [source / 'build.py', *sorted((source / 'Sources').glob('*.swift'))]:
        name = 'engine/internal/proxyroute/iossimcapture/' + path.relative_to(source).as_posix()
        if prior_sources.get(name) != {'path': name, 'sha256': digest(path), 'bytes': path.stat().st_size}:
            raise SystemExit('Reusable capture recipe changed: ' + name)
    built = read_json(previous / 'build-receipt.json')
    runtime = previous / 'plugin/runtime'
    manifest = read_json(runtime / 'manifest.json')
    if (built.get('status') != 'built' or built.get('sourceStable') is not True
            or manifest.get('sourceStable') is not True or built.get('buildId') != manifest.get('buildId')
            or any(row.get(key) != tree_hash for row in (built, manifest)
                   for key in ('sourceTreeSha256', 'sourceAfterSha256'))):
        raise SystemExit('Reusable capture requires completed stable build provenance')
    receipt = verify_ios_simulator_capture_component(runtime)
    if built.get('iosSimulatorCapture') != receipt:
        raise SystemExit('Reusable capture differs from completed build receipt')
    observed = ios_capture_files(runtime / IOS_CAPTURE_RELATIVE)
    expected = {IOS_CAPTURE_RELATIVE + '/' + name: entry for name, entry in observed.items()}
    expected[IOS_CAPTURE_RECEIPT] = {'sha256': digest(runtime / IOS_CAPTURE_RECEIPT),
                                    'size': (runtime / IOS_CAPTURE_RECEIPT).stat().st_size}
    declared = {name: entry for name, entry in manifest.get('files', {}).items()
                if name == IOS_CAPTURE_RECEIPT or name.startswith(IOS_CAPTURE_RELATIVE + '/')}
    if declared != expected: raise SystemExit('Reusable capture runtime file inventory differs')
    return runtime, receipt, {'sourceBuild': str(previous), 'buildId': manifest['buildId'], 'sourceTreeSha256': tree_hash}


def verify_capture_signer(subject, identity, entitlements=None):
    run(['codesign', '--verify', '--deep', '--strict', subject])
    if entitlements is not None:
        actual = plistlib.loads(subprocess.check_output(
            ['codesign', '-d', '--entitlements', ':-', str(subject)], stderr=subprocess.PIPE))
        if actual != entitlements: raise SystemExit('Reusable capture entitlements differ')
    with tempfile.TemporaryDirectory(prefix='vilox-capture-certificate-') as temporary:
        certificate = Path(temporary) / 'certificate'
        run(['codesign', '-d', '--extract-certificates=' + str(certificate), subject], stderr=subprocess.PIPE)
        if hashlib.sha1(Path(str(certificate) + '0').read_bytes()).hexdigest().upper() != identity.upper():
            raise SystemExit('Reusable capture signing identity differs')


def build_ios_simulator_capture_component(host, runtime, sign_identity=None, host_profile=None, provider_profile=None, component=None, bundle_version=None):
    source = host / 'internal/proxyroute/iossimcapture'
    output = runtime / IOS_CAPTURE_RELATIVE
    if not bundle_version:
        raise SystemExit('--ios-capture-bundle-version is required; provider versions must increase explicitly')
    if (host_profile or provider_profile) and not sign_identity or host_profile and not provider_profile:
        raise SystemExit('Capture profiles require the explicit signing identity and provider profile')
    provenance = None
    if component:
        previous = component.resolve(strict=True)
        prior_runtime, prior, provenance = verify_reusable_capture_source(previous, source)
        expected = {path.relative_to(source).as_posix(): digest(path) for path in [source / 'build.py', *sorted((source / 'Sources').glob('*.swift'))]}
        manifest = read_json(prior_runtime / IOS_CAPTURE_RELATIVE / 'build.json')
        if prior['sourceSHA256'] != expected or manifest['bundleVersion'] != bundle_version:
            raise SystemExit('Reusable single-host capture source/version differs; no legacy companion fallback')
        if not prior['signedWithProvisioningProfiles'] or not provider_profile or not sign_identity:
            raise SystemExit('Reuse requires the exact signed provider and signing inputs')
        # The existing profile and certificate must authorize the unchanged provider.
        spec = importlib.util.spec_from_file_location('capture_builder', source / 'build.py')
        builder = importlib.util.module_from_spec(spec); spec.loader.exec_module(builder)
        identity = ios_capture_identity_hash(sign_identity)
        team, entitlements = builder.check_profile(provider_profile, IOS_CAPTURE_PROVIDER, identity, False)
        if digest(provider_profile) != digest(prior_runtime / IOS_CAPTURE_RELATIVE / manifest['providerPath'] / 'Contents/embedded.provisionprofile'):
            raise SystemExit('Reusable capture provider profile differs')
        if host_profile:
            host_team, _ = builder.check_profile(host_profile, 'dev.vilox.studio', identity, True)
            if host_team != team: raise SystemExit('Capture host/provider teams differ')
        provider = prior_runtime / IOS_CAPTURE_RELATIVE / manifest['providerPath']
        verify_capture_signer(provider, identity, entitlements)
        verify_capture_signer(prior_runtime / IOS_CAPTURE_RELATIVE / manifest['controllerLibrary'], identity)
        shutil.copytree(prior_runtime / IOS_CAPTURE_RELATIVE, output)
        raw = manifest
        provenance.update({'mode': 'reused-single-host-component', 'signingIdentitySHA1': identity,
                           'providerProfileSHA256': digest(provider_profile)})
    else:
        command = ['python3', str(source / 'build.py'), '--output', str(output), '--bundle-version', bundle_version]
        if provider_profile:
            command += ['--identity', ios_capture_identity_hash(sign_identity), '--provider-profile', str(provider_profile)]
            if host_profile: command += ['--host-profile', str(host_profile)]
        raw = json.loads(subprocess.check_output(command, cwd=host, text=True))
    expected_sources = {path.relative_to(source).as_posix(): digest(path)
                        for path in [source / 'build.py', *sorted((source / 'Sources').glob('*.swift'))]}
    if (raw.get('sourceSHA256') != expected_sources or raw.get('bundleVersion') != bundle_version
            or raw.get('signedWithProvisioningProfiles') != bool(provider_profile)):
        raise SystemExit('Capture component differs from frozen build inputs')
    receipt = {'format': 'vilox-ios-simulator-capture-payload/v2', 'path': IOS_CAPTURE_RELATIVE,
               'hostBundleID': 'dev.vilox.studio', 'buildIdentity': raw['buildIdentity'],
               'sourceSHA256': raw['sourceSHA256'], 'files': ios_capture_files(output),
               'signedWithProvisioningProfiles': raw['signedWithProvisioningProfiles'],
               'readiness': 'host_installation_required', 'installPath': str(IOS_CAPTURE_APPLICATION),
               'activated': False, 'captureVerified': False}
    if provenance: receipt['buildProvenance'] = provenance
    write_json(runtime / IOS_CAPTURE_RECEIPT, receipt)
    verify_ios_simulator_capture_component(runtime)
    return receipt


def verify_ios_simulator_capture_component(runtime):
    receipt = read_json(runtime / IOS_CAPTURE_RECEIPT)
    if (receipt.get('format') != 'vilox-ios-simulator-capture-payload/v2'
            or receipt.get('path') != IOS_CAPTURE_RELATIVE or receipt.get('hostBundleID') != 'dev.vilox.studio'
            or receipt.get('installPath') != str(IOS_CAPTURE_APPLICATION)
            or type(receipt.get('signedWithProvisioningProfiles')) is not bool
            or receipt.get('activated') is not False or receipt.get('captureVerified') is not False):
        raise SystemExit('Invalid single-host capture payload receipt')
    sources = receipt.get('sourceSHA256')
    if (not isinstance(sources, dict) or 'build.py' not in sources
            or any(name != 'build.py' and not re.fullmatch(r'Sources/[A-Za-z]+\.swift', name)
                   or not re.fullmatch(r'[a-f0-9]{64}', value) for name, value in sources.items())):
        raise SystemExit('Invalid capture component source identity')
    identity = hashlib.sha256(''.join(name + ':' + value + '\n' for name, value in sorted(sources.items())).encode()).hexdigest()
    folder = runtime / IOS_CAPTURE_RELATIVE
    manifest = read_json(folder / 'build.json')
    if (receipt['files'] != ios_capture_files(folder) or identity != receipt['buildIdentity']
            or manifest.get('format') != 'vilox-ios-simulator-capture-component/v2'
            or manifest.get('hostBundleID') != 'dev.vilox.studio' or manifest.get('providerBundleID') != IOS_CAPTURE_PROVIDER
            or manifest.get('buildIdentity') != identity or manifest.get('sourceSHA256') != sources
            or manifest.get('architecture') != 'arm64' or manifest.get('minimumMacOS') != '15.0'
            or manifest.get('groupID') != 'dev.vilox.simulatorcapture'
            or any(manifest.get(key) is not False for key in ('installed', 'activated', 'captureVerified'))
            or receipt.get('readiness') != 'host_installation_required'
            or manifest.get('providerPath') != IOS_CAPTURE_PROVIDER + '.systemextension'
            or manifest.get('controllerLibrary') != 'libViloxCaptureController.dylib'
            or manifest.get('signedWithProvisioningProfiles') != receipt['signedWithProvisioningProfiles']):
        raise SystemExit('Single-host capture component differs from its receipt')
    provider = folder / manifest['providerPath']
    info = plistlib.loads((provider / 'Contents/Info.plist').read_bytes())
    if (info.get('CFBundleIdentifier') != IOS_CAPTURE_PROVIDER or info.get('CFBundleVersion') != manifest['bundleVersion']
            or info.get('CFBundleExecutable') != 'ViloxSimulatorCaptureProvider'
            or info.get('LSMinimumSystemVersion') != '15.0' or info.get('ViloxBuildIdentity') != identity
            or not (provider / 'Contents/MacOS/ViloxSimulatorCaptureProvider').is_file()):
        raise SystemExit('Capture provider bundle identity differs')
    if not (folder / manifest['controllerLibrary']).is_file(): raise SystemExit('Capture controller library missing')
    if receipt['signedWithProvisioningProfiles']:
        for subject in [provider, folder / manifest['controllerLibrary']]: run(['codesign', '--verify', '--deep', '--strict', subject])
    return receipt


def ios_capture_files(app):
    if app.is_symlink() or not app.is_dir():
        raise SystemExit('Simulator capture application must be a real directory')
    result = {}
    for path in sorted(app.rglob('*')):
        if path.is_symlink():
            raise SystemExit('Simulator capture bundle contains an alias')
        if path.is_file():
            result[path.relative_to(app).as_posix()] = {'sha256': digest(path), 'size': path.stat().st_size}
        elif not path.is_dir():
            raise SystemExit('Simulator capture bundle contains a non-regular file')
    return result


def build_ios_agent_delivery(runtime, work, physical_signing=None):
    import ios_agent
    source = work / 'ios-agent-source'
    shutil.copytree(runtime / 'templates/ios', source)
    deliveries = {}
    for kind in ('physical', 'simulator'):
        destination = runtime / 'native/ios-agent' / kind
        destination.parent.mkdir(parents=True, exist_ok=True)
        value = ios_agent.build(source, destination, kind=kind,
                                physical_signing=physical_signing if kind == 'physical' else None)
        deliveries[kind] = {'manifest': destination.relative_to(runtime).as_posix() + '/' + ios_agent.MANIFEST,
                            'manifestSHA256': digest(destination / ios_agent.MANIFEST),
                            'signingState': value['signingState'],
                            'signingPending': value['signingState'] == 'unsigned',
                            'runtimeAccepted': False}
    write_json(runtime / 'native/ios-agent.json',
               {'format': 'vilox-ios-agent-payload/v1', 'deliveries': deliveries,
                'signingPending': deliveries['physical']['signingPending'],
                'deviceAcceptancePerformed': False})
    return verify_ios_agent_delivery(runtime)


def verify_ios_agent_delivery(runtime):
    import ios_agent
    receipt = read_json(runtime / 'native/ios-agent.json')
    if receipt.get('format') != 'vilox-ios-agent-payload/v1' or set(receipt.get('deliveries', {})) != {'physical', 'simulator'}:
        raise SystemExit('Actual iOS Agent application delivery is missing')
    for kind, delivery in receipt['deliveries'].items():
        expected = 'native/ios-agent/' + kind + '/' + ios_agent.MANIFEST
        if delivery.get('manifest') != expected or delivery.get('manifestSHA256') != digest(runtime / expected):
            raise SystemExit('iOS Agent delivery manifest changed')
        value = ios_agent.verify((runtime / expected).parent)
        if (value['signingState'] != delivery.get('signingState')
                or delivery.get('signingPending') != (value['signingState'] == 'unsigned')
                or kind == 'simulator' and value['signingState'] != 'ad-hoc'):
            raise SystemExit('iOS Agent delivery signing state differs')
    return receipt


def build(output, sign_identity=None, include_hub=False, unsigned=False, ios_capture_host_profile=None, ios_capture_provider_profile=None, ios_capture_component=None, ios_capture_bundle_version=None,
          ios_agent_profile=None, ios_packet_tunnel_profile=None, ios_runner_profile=None, ios_agent_device_udids=()):
    selection = signing_selection(sign_identity, unsigned)
    if (ios_capture_host_profile or ios_capture_provider_profile) and not sign_identity or ios_capture_host_profile and not ios_capture_provider_profile:
        raise SystemExit('Simulator capture signing requires --sign-identity and the exact --ios-capture-provider-profile')
    if ios_capture_component and not ios_capture_provider_profile:
        raise SystemExit('--ios-capture-component requires --sign-identity and the exact --ios-capture-provider-profile')
    import ios_agent
    physical_signing = None
    if any((ios_agent_profile, ios_packet_tunnel_profile, ios_runner_profile, ios_agent_device_udids)):
        try:
            physical_signing = ios_agent.physical_signing_inputs(sign_identity, ios_agent_profile,
                ios_packet_tunnel_profile, ios_runner_profile, ios_agent_device_udids)
        except (ValueError, OSError) as error:
            raise SystemExit(str(error)) from error
    output = output.resolve()
    if output.exists():
        raise SystemExit('Refusing to overwrite an earlier build/evidence directory: ' + str(output))
    output.mkdir(parents=True)
    build_id = uuid.uuid4().hex
    before = SOURCES.manifest()
    write_json(output / 'source-before.json', before)
    run(['python3', ROOT / 'contracts/generate.py', '--check'], cwd=ROOT)
    # Templates include precompiled UiTest bridges. Copying their manifest
    # identity alone cannot prove they were built from the current C++ source.
    # Verify both ABIs without changing the frozen inputs or building a HAP.
    run(['python3', ROOT / 'scripts/build-harmony.py', '--bridge-only', '--check-bridge'], cwd=ROOT)
    # Frozen compile inputs and intermediate outputs belong to this build only;
    # final payloads, logs and provenance stay in the caller's candidate root.
    with tempfile.TemporaryDirectory(prefix='vilox-plugin-build-') as temporary:
        _build_plugin(output, Path(temporary), before, build_id, selection, sign_identity, include_hub, ios_capture_host_profile, ios_capture_provider_profile, ios_capture_component, ios_capture_bundle_version, physical_signing)


def _build_plugin(output, work, before, build_id, selection, sign_identity, include_hub, ios_capture_host_profile=None, ios_capture_provider_profile=None, ios_capture_component=None, ios_capture_bundle_version=None, physical_signing=None):
    plugin = output / 'plugin'
    runtime = plugin / 'runtime'
    plugin.mkdir()
    for name in ['.codex-plugin', 'skills']:
        shutil.copytree(ROOT / name, plugin / name, ignore=IGNORED, symlinks=True)
    for name in ['.mcp.json', 'LICENSE', 'NOTICE']:
        shutil.copy2(ROOT / name, plugin / name, follow_symlinks=False)
    plugin_inventory(plugin)
    version = read_json(plugin / '.codex-plugin/plugin.json')['version']
    source_hash = before['sourceTreeSha256']
    host = work / 'engine'
    shutil.copytree(ROOT / 'engine', host, ignore=IGNORED)
    (runtime / 'bin').mkdir(parents=True)
    for name in ['vilox-engine', 'vilox'] + (['vilox-ios-webinspector'] if sys.platform == 'darwin' else []):
        command = ['go', 'build', '-trimpath']
        if name == 'vilox':
            command += ['-ldflags', '-X main.buildVersion=' + version + ' -X main.buildSourceHash=' + source_hash]
        run(command + ['-o', runtime / 'bin' / name, './cmd/' + name], cwd=host)
    hub_component = None
    if include_hub:
        from hub import build_component
        hub_component = build_component(output / 'components/hub', before, version, build_id, engine=host)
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
    shutil.copy2(ROOT / 'LICENSE', work / 'LICENSE')
    environment = dict(os.environ)
    environment['PATH'] = str(toolchain / 'bin') + os.pathsep + environment.get('PATH', '')
    npm = [node, toolchain / 'lib/node_modules/npm/bin/npm-cli.js']
    run(npm + ['ci', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=worker, env=environment)
    run(npm + ['run', 'build'], cwd=worker, env=environment)
    run(npm + ['prune', '--omit=dev', '--ignore-scripts', '--no-audit', '--no-fund'], cwd=worker, env=environment)
    # Mac and browser use the identical production frontend and Engine.
    frontend = work / 'desktop'
    # Vite needs web sources only; Rust and its staged runtime are built separately.
    shutil.copytree(ROOT / 'desktop', frontend, ignore=FRONTEND_IGNORED)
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
    native = runtime / 'native'
    native.mkdir()
    ios_agent_delivery = build_ios_agent_delivery(runtime, work, physical_signing)
    build_ios_proxy_component(host, runtime)
    ios_capture = build_ios_simulator_capture_component(host, runtime, sign_identity, ios_capture_host_profile, ios_capture_provider_profile, ios_capture_component, ios_capture_bundle_version)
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
    android_command = [gradle, '-p', android, ':app:assembleDebug', '--no-daemon']
    with (output / 'android-build.log').open('wb') as log:
        run(android_command, env=android_environment, stdout=log, stderr=subprocess.STDOUT)
    android_version_file = android / 'app/build/generated/agent-version/metadata.properties'
    android_version = dict(line.split('=', 1) for line in android_version_file.read_text().splitlines())
    android_version_code = int(android_version['versionCode'])
    if android_version_code <= max(int(android_version['previousVersionCode']), int(android_version['minimumVersionCode'])):
        raise SystemExit('Android Agent build did not reserve an increasing versionCode')
    shutil.copy2(android_version_file, output / 'android-build-version.properties')
    shutil.copy2(android / 'app/build/outputs/apk/debug/app-debug.apk', native / 'vilox-device.apk')
    expected_android = json.loads((ROOT / 'contracts/generated/native-source-manifest.json').read_text())['android']['sourceHash']
    expected_schema = digest(ROOT / 'contracts/generated/native-schema.json')
    android_proof = verify_android(native / 'vilox-device.apk', expected_android, expected_schema)
    sdk = Path(os.environ.get('ANDROID_HOME') or Path.home() / 'Android/sdk')
    build_tools = sorted((path for path in (sdk / 'build-tools').glob('*/aapt')
                          if re.fullmatch(r'[0-9]+(\.[0-9]+)*', path.parent.name)),
                         key=lambda path: tuple(int(part) for part in path.parent.name.split('.')))
    if not build_tools:
        raise SystemExit('Android aapt required to verify actual APK package identities')
    for name, package in [('vilox-device.apk', 'dev.vilox.mobile')]:
        badging = subprocess.check_output([str(build_tools[-1]), 'dump', 'badging', str(native / name)], text=True)
        actual_package = re.match(r"package: name='([^']+)' versionCode='([0-9]+)' versionName='([^']*)'", badging)
        if not actual_package or actual_package[1] != package:
            raise SystemExit('Actual APK package identity differs: ' + name)
        if int(actual_package[2]) != android_version_code or actual_package[3] != android_version['versionName']:
            raise SystemExit('Actual Android Agent APK version differs from its reserved build version')
    android_proof['versionCode'] = android_version_code
    android_proof['versionName'] = android_version['versionName']
    android_proof['previousVersionCode'] = int(android_version['previousVersionCode'])
    android_proof['sourceTreeSha256'] = source_hash
    android_proof['buildLogSha256'] = digest(output / 'android-build.log')
    android_proof['basis'] = 'Isolated current-source Gradle build of Mobile; compiled source/schema identity verified'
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
             for p in sorted(runtime.rglob('*')) if p.is_file() and p.name != '.DS_Store'}
    write_json(runtime / 'manifest.json', {'version': version, 'protocolVersion': read_json(ROOT / 'contracts/generated/manifest.json')['protocolVersion'], 'buildId': build_id,
               'sourceTreeSha256': source_hash, 'sourceStable': stable,
               'sourceAfterSha256': after['sourceTreeSha256'], 'development': True,
               'nodeVersion': node_version, 'androidBuildProof': android_proof,
               'missing': [], 'files': files, 'pluginFiles': plugin_inventory(plugin)})
    configure_entry(plugin, runtime)
    receipt = {'status': 'built' if stable else 'source_changed_rebuild_required',
               'plugin': str(plugin), 'version': version, 'buildId': build_id, 'sourceTreeSha256': source_hash,
               'sourceAfterSha256': after['sourceTreeSha256'], 'sourceStable': stable,
               'nativeQualificationAccepted': False, 'productionSigned': False,
               'includeHub': include_hub, 'hub': hub_component,
               'developmentSigningPerformed': bool(sign_identity), 'localSigning': signing, 'iosSimulatorCapture': ios_capture, 'iosAgentDelivery': ios_agent_delivery}
    if not stable:
        write_json(output / 'build-receipt.json', receipt)
        raise SystemExit(3)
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


def configure_entry(plugin, runtime):
    runtime = runtime.resolve()
    _, build_id, installation_id = runtime_identity(read_json(runtime / 'manifest.json'))
    write_json(plugin / '.mcp.json', {'mcpServers': {'vilox-rune': {
        'command': str(runtime / 'bin/vilox'), 'args': ['mcp', '--runtime', str(runtime)]}}})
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
        if path.stat().st_size != entry['size'] or digest(path) != entry['sha256']:
            raise SystemExit('Payload hash/size mismatch: ' + name)
    verify_ios_simulator_capture_component(runtime)
    verify_ios_agent_delivery(runtime)
    proof = manifest.get('androidBuildProof', {})
    if proof.get('sourceTreeSha256') != manifest.get('sourceTreeSha256'):
        raise SystemExit('Android Mobile build proof does not match runtime source')
    verify_android(runtime / 'native/vilox-device.apk', proof.get('sourceHash', ''), proof.get('schemaHash', ''))
    if proof.get('apkSha256') != digest(runtime / 'native/vilox-device.apk'):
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


async def probe_mcp(command, cwd):
    """Complete discovery before EOF ends the client's owned MCP session."""
    process = await asyncio.create_subprocess_exec(
        command['command'], *command['args'], cwd=cwd,
        stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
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
    verify_plugin_files(plugin, manifest)
    metadata = read_json(plugin / '.codex-plugin/plugin.json')
    _, build_id, _ = runtime_identity(manifest)
    if not re.fullmatch(r'[a-f0-9]{64}', manifest.get('sourceTreeSha256', '')):
        raise SystemExit('Invalid immutable runtime identity')
    if not manifest.get('sourceStable') or manifest.get('sourceTreeSha256') != manifest.get('sourceAfterSha256'):
        raise SystemExit('Build source changed; rebuild before installation')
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
    command = {'command': str(runtime / 'bin/vilox'), 'args': ['mcp', '--runtime', str(runtime)]}
    if read_json(plugin / '.mcp.json') != {'mcpServers': {'vilox-rune': command}}:
        raise SystemExit('MCP command does not select its own runtime')
    identity = json.loads(subprocess.check_output([str(runtime / 'bin/vilox'), 'version'], text=True))
    if (identity.get('version') != manifest['version'] or identity.get('sourceTreeSha256') != manifest['sourceTreeSha256']
            or identity.get('protocolVersion') != manifest['protocolVersion']
            or identity.get('schemaHash') != digest(bundled_schema_path)):
        raise SystemExit('CLI compiled identity differs from runtime manifest')
    with tempfile.TemporaryDirectory(prefix='vilox-plugin-cwd-', dir='/tmp') as unrelated:
        responses = asyncio.run(probe_mcp(command, unrelated))
    if responses[0]['result']['serverInfo']['version'] != manifest['version']:
        raise SystemExit('MCP response does not match installed product version')
    tools = {item['name'] for item in responses[1]['result']['tools']}
    catalog = read_json(runtime / 'worker/dist/generated/schema.json')['x-methods']
    expected = {'vilox_workspace'} | {info['mcp'] for name, info in catalog.items()
        if info['mcp'] and (name in {'studio.status', 'workspace.list'} or
            info['workspace'] == 'optional' and (name.startswith('device.') or name == 'request.status'))}
    if tools != expected:
        raise SystemExit('Unbound MCP differs from the bundled device/bootstrap catalog')
    receipt = {'status': 'verified', 'plugin': str(plugin), 'version': metadata['version'],
               'sourceTreeSha256': manifest['sourceTreeSha256'], 'buildId': build_id, 'installationId': installation_id,
               'runtimeFiles': len(manifest['files']),
               'pluginFiles': len(manifest['pluginFiles']),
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
            or set(installed) not in (identity_fields, identity_fields | {'simulatorCapturePending'})
            or not all(isinstance(installed.get(key), str) for key in identity_fields)):
        raise SystemExit('Invalid shared runtime installation receipt')
    pending = installed.get('simulatorCapturePending')
    if 'simulatorCapturePending' in installed:
        component = read_json(runtime / 'native/ios-simulator-capture.json')
        if (not isinstance(pending, dict)
                or set(pending) != {'state', 'reason', 'expectedBuildIdentity', 'currentBuildIdentity', 'path'}
                or not all(isinstance(value, str) and value for value in pending.values())
                or pending['state'] != 'deferred'
                or pending['expectedBuildIdentity'] != component['buildIdentity']
                or pending['path'] != component['installPath']):
            raise SystemExit('Invalid simulator capture pending receipt')
    selected = Path(installed['manifest'])
    if (not selected.is_absolute() or selected != selected.resolve() or selected.name != 'manifest.json'
            or installed['version'] != version or installed['buildId'] != build_id
            or not installed['installationId']):
        raise SystemExit('Shared runtime installation identity differs')
    selected_manifest = read_json(selected)
    if runtime_identity(selected_manifest) != (version, build_id, installed['installationId']):
        raise SystemExit('Shared runtime installation identity differs')
    expected_files = {name: {'size': entry['size']} for name, entry in manifest['files'].items()}
    if (selected_manifest.get('protocolVersion') != manifest['protocolVersion']
            or selected_manifest.get('files') != expected_files or selected_manifest.get('missing')):
        raise SystemExit('Shared runtime installation identity differs')
    # Go serializes its own small installation manifest. Full material checks
    # here use the original build inventory, not manifest byte equality.
    verify_runtime(selected.parent, manifest)
    return selected.parent, pending


def install(plugin, destination):
    verify(plugin)
    plugin, destination = plugin.resolve(), destination.expanduser().absolute()
    if destination.is_symlink():
        raise SystemExit('Refusing to replace an unreviewed plugin source symlink')
    previous_identity = destination.stat() if destination.exists() else None
    if previous_identity is not None:
        old = read_json(destination / '.codex-plugin/plugin.json')
        if old.get('name') != 'vilox-test':
            raise SystemExit('Destination is not the Vilox plugin')
        previous_runtime = Path(read_json(destination / '.codex-plugin/installation.json')['runtime'])
        require_signature_update(runtime_signing(plugin / 'runtime'),
                                 [previous_runtime / 'bin' / name for name in ('vilox-engine', 'vilox')])
    immutable, capture_pending = install_runtime(plugin / 'runtime')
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
                    'codexCacheRefreshed': False, 'studioStarted': False,
                    'iosSimulatorCapture': {**verify_ios_simulator_capture_component(immutable),
                                            'installed': capture_pending is None,
                                            **({'pending': capture_pending} if capture_pending else {}),
                                            'activatedByInstaller': False}})
    print(json.dumps(receipt))
    return receipt


def install_cli(plugin, destination):
    identity = verify(plugin)
    destination = destination.expanduser().absolute()
    if destination.is_symlink() or destination.exists() and not destination.is_file():
        raise SystemExit('Refusing to replace an unreviewed CLI symlink or non-file')
    if destination.exists():
        require_signature_update(runtime_signing(plugin / 'runtime'), [cli_signing_subject(destination)])
    runtime, capture_pending = install_runtime(plugin / 'runtime')
    destination.parent.mkdir(parents=True, exist_ok=True)
    previous = digest(destination) if destination.exists() else None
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
    print(json.dumps({'cli': str(destination), 'backup': None,
                      'version': compiled['version'], 'sourceTreeSha256': compiled['sourceTreeSha256'],
                      'wrapperSha256': digest(destination), 'studioStarted': False,
                      'iosSimulatorCapture': {**verify_ios_simulator_capture_component(runtime),
                                              'installed': capture_pending is None,
                                              **({'pending': capture_pending} if capture_pending else {}),
                                              'activatedByInstaller': False}}))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest='action', required=True)
    item = sub.add_parser('build'); item.add_argument('--output', type=Path, required=True)
    signing = item.add_mutually_exclusive_group(required=True)
    signing.add_argument('--sign-identity', help='explicit local Apple signing identity; no account changes or notarization')
    signing.add_argument('--unsigned', action='store_true', help='explicit unsigned development candidate; cannot replace an existing certificate-backed identity')
    item.add_argument('--include-hub', action='store_true', help='also build a separate Hub component; never install or start it')
    item.add_argument('--ios-capture-bundle-version', required=True, help='explicit provider bundle version; increase for each changed extension')
    item.add_argument('--ios-capture-host-profile', type=Path, help='exact dev.vilox.studio macOS host profile; never the former companion profile')
    item.add_argument('--ios-capture-provider-profile', type=Path, help='exact existing macOS app-proxy provider profile; omitted profile leaves signing pending')
    item.add_argument('--ios-capture-component', type=Path, help='reuse the exact signed capture component from a completed build, verified plugin or signed Vilox Studio; requires unchanged recipe/Swift, signing identity and exact provider profile')
    item.add_argument('--ios-agent-profile', type=Path, help='exact physical Agent development profile; requires all three iOS profiles, device UDIDs and the existing --sign-identity')
    item.add_argument('--ios-packet-tunnel-profile', type=Path, help='exact physical embedded PacketTunnel development profile')
    item.add_argument('--ios-runner-profile', type=Path, help='exact physical XCTest Runner development profile')
    item.add_argument('--ios-agent-device-udid', action='append', default=[], help='iPhone UDID covered by all three profiles; repeat for each intended device')
    for name in ['verify', 'install', 'install-cli']:
        item = sub.add_parser(name); item.add_argument('--plugin', type=Path, required=True)
        if name == 'install':
            item.add_argument('--destination', type=Path, required=True)
        if name == 'install-cli':
            item.add_argument('--destination', type=Path, required=True)
    args = parser.parse_args()
    if args.action == 'build':
        if (args.ios_capture_host_profile or args.ios_capture_provider_profile) and not args.sign_identity or args.ios_capture_host_profile and not args.ios_capture_provider_profile:
            parser.error('simulator capture requires --sign-identity and --ios-capture-provider-profile; an optional host profile must match Studio')
        if args.ios_capture_component and not args.ios_capture_provider_profile:
            parser.error('--ios-capture-component requires --sign-identity and the exact --ios-capture-provider-profile')
        output_existed = args.output.exists()
        try:
            build(args.output, args.sign_identity, include_hub=args.include_hub, unsigned=args.unsigned, ios_capture_host_profile=args.ios_capture_host_profile, ios_capture_provider_profile=args.ios_capture_provider_profile, ios_capture_component=args.ios_capture_component, ios_capture_bundle_version=args.ios_capture_bundle_version,
                  ios_agent_profile=args.ios_agent_profile, ios_packet_tunnel_profile=args.ios_packet_tunnel_profile,
                  ios_runner_profile=args.ios_runner_profile, ios_agent_device_udids=args.ios_agent_device_udid)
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
    elif args.action == 'install': install(args.plugin, args.destination)
    elif args.action == 'install-cli': install_cli(args.plugin, args.destination)

if __name__ == '__main__':
    main()
