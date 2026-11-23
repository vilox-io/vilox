#!/usr/bin/env python3
"""Build a local Studio App, optionally with a DMG, from one verified plugin runtime."""
from pathlib import Path
import argparse
import hashlib
import json
import os
import plistlib
import re
import shutil
import subprocess
import tempfile

from prepare import (ROOT, checked_plugin, prepare_runtime, require_unchanged,
                     source_manifest, verified_plugin, verify_cli, verify_material)
from local_signing import (require_idle, runtime_signing, sign_app, signature,
                           signing_selection)


def write_json(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def file_inventory(folder):
    return {path.relative_to(folder).as_posix(): {
        'sha256': hashlib.sha256(path.read_bytes()).hexdigest(), 'size': path.stat().st_size,
    } for path in sorted(folder.rglob('*')) if path.is_file() and path.name != '.DS_Store'}


def verify_frontend_config(config):
    build = config.get('build', {})
    if build.get('frontendDist') != 'resources/runtime/web' or build.get('beforeBuildCommand') is not None:
        raise RuntimeError('Studio must embed the verified runtime/web without a second frontend build')


def verify_application(app, material):
    with (app / 'Contents/Info.plist').open('rb') as stream:
        info = plistlib.load(stream)
    name = info.get('CFBundleDisplayName', info.get('CFBundleName'))
    if info.get('CFBundleIdentifier') != 'dev.vilox.studio' or name != 'Vilox Studio':
        raise RuntimeError('Built application product identity differs')
    if info.get('CFBundleShortVersionString') != material.manifest['version']:
        raise RuntimeError('Built application version differs from its selected runtime')
    usage = info.get('NSLocalNetworkUsageDescription')
    services = info.get('NSBonjourServices')
    required_services = {'_adb-tls-pairing._tcp', '_adb-tls-connect._tcp', '_adb._tcp'}
    if (not isinstance(usage, str) or not usage.strip()
            or not isinstance(services, list) or len(services) != len(required_services)
            or any(not isinstance(service, str) for service in services)
            or set(services) != required_services):
        raise RuntimeError('Built application local network declarations are incomplete')
    runtime = app / 'Contents/Resources/runtime'
    verify_material(material, runtime)
    verify_capture_host(app, material)
    return verify_cli(runtime, material.manifest)


def verify_built_application(app, material):
    cli = verify_application(app, material)
    info = plistlib.loads((app / 'Contents/Info.plist').read_bytes())
    network_usage = plistlib.loads((ROOT / 'desktop/src-tauri/Info.plist').read_bytes())
    if any(info.get(key) != value for key, value in network_usage.items()):
        raise RuntimeError('Built application local network declarations differ from source')
    return cli


def embed_capture_host(app, material, identity, host_profile):
    import plugin as plugin_bundle
    receipt = plugin_bundle.verify_ios_simulator_capture_component(material.plugin / 'runtime')
    folder = material.plugin / 'runtime' / plugin_bundle.IOS_CAPTURE_RELATIVE
    component = json.loads((folder / 'build.json').read_text())
    destination = app / 'Contents/Library/SystemExtensions' / component['providerPath']
    destination.parent.mkdir(parents=True, exist_ok=True)
    shutil.copytree(folder / component['providerPath'], destination)
    frameworks = app / 'Contents/Frameworks'; frameworks.mkdir(exist_ok=True)
    shutil.copy2(folder / component['controllerLibrary'], frameworks / component['controllerLibrary'])
    # Validate the exported production C ABI without invoking the component.
    symbols = subprocess.check_output(['nm', '-gU', str(frameworks / component['controllerLibrary'])], text=True)
    if '_vilox_capture_main' not in symbols.split(): raise RuntimeError('Capture controller ABI missing')
    entitlements = None
    if host_profile:
        if not identity or not receipt['signedWithProvisioningProfiles']:
            raise RuntimeError('Studio host profile requires signed provider and explicit identity')
        import importlib.util
        source = ROOT / 'engine/internal/proxyroute/iossimcapture/build.py'
        spec = importlib.util.spec_from_file_location('capture_builder', source)
        builder = importlib.util.module_from_spec(spec); spec.loader.exec_module(builder)
        team, entitlements = builder.check_profile(host_profile, 'dev.vilox.studio', plugin_bundle.ios_capture_identity_hash(identity), True)
        provider_team, _ = builder.check_profile(folder / component['providerPath'] / 'Contents/embedded.provisionprofile',
                                                  plugin_bundle.IOS_CAPTURE_PROVIDER, plugin_bundle.ios_capture_identity_hash(identity), False)
        if team != provider_team: raise RuntimeError('Studio host/provider teams differ')
        shutil.copyfile(host_profile, app / 'Contents/embedded.provisionprofile')
    info_path = app / 'Contents/Info.plist'
    info = plistlib.loads(info_path.read_bytes())
    info['NSSystemExtensionUsageDescription'] = 'Capture only explicitly selected iOS simulator app TCP flows for this Vilox session.'
    info_path.write_bytes(plistlib.dumps(info))
    write_json(app / 'Contents/Resources/ios-simulator-capture.json',
               {**receipt, 'hostSignedWithProvisioningProfile': host_profile is not None,
                'providerBundleVersion': component['bundleVersion']})
    return entitlements


def verify_capture_host(app, material):
    import plugin as plugin_bundle
    receipt = plugin_bundle.verify_ios_simulator_capture_component(material.plugin / 'runtime')
    component = json.loads((material.plugin / 'runtime' / plugin_bundle.IOS_CAPTURE_RELATIVE / 'build.json').read_text())
    actual = json.loads((app / 'Contents/Resources/ios-simulator-capture.json').read_text())
    if any(actual.get(key) != value for key, value in receipt.items()):
        raise RuntimeError('Single host component receipt differs from selected runtime')
    folder = material.plugin / 'runtime' / plugin_bundle.IOS_CAPTURE_RELATIVE
    if file_inventory(folder / component['providerPath']) != file_inventory(app / 'Contents/Library/SystemExtensions' / component['providerPath']):
        raise RuntimeError('Embedded capture provider differs')
    if hashlib.sha256((folder / component['controllerLibrary']).read_bytes()).digest() != hashlib.sha256((app / 'Contents/Frameworks' / component['controllerLibrary']).read_bytes()).digest():
        raise RuntimeError('Embedded capture controller differs')
    return actual


def _capture_host_payload(app):
    import plugin as plugin_bundle
    info = plistlib.loads((app / 'Contents/Info.plist').read_bytes())
    executable = info['CFBundleExecutable']
    if (info.get('CFBundleIdentifier') != 'dev.vilox.studio'
            or not isinstance(executable, str) or not executable
            or Path(executable).name != executable):
        raise RuntimeError('Capture host product identity differs')
    receipt = json.loads((app / 'Contents/Resources/ios-simulator-capture.json').read_text())
    # This records the enclosing plugin build, not the reused component recipe.
    receipt.pop('buildProvenance', None)
    entitlements = plistlib.loads(subprocess.check_output(
        ['codesign', '-d', '--entitlements', ':-', str(app)], stderr=subprocess.PIPE))
    return {
        'executable': executable,
        'receipt': receipt,
        'provider': plugin_bundle.ios_capture_files(app / 'Contents/Library/SystemExtensions'
                                                  / 'dev.vilox.simulatorcapture.provider.systemextension'),
        'controller': (app / 'Contents/Frameworks/libViloxCaptureController.dylib').read_bytes(),
        'profile': (app / 'Contents/embedded.provisionprofile').read_bytes(),
        'entitlements': entitlements,
    }


def capture_host_payload_unchanged(previous, candidate):
    from local_signing import require_signature_update
    if _capture_host_payload(previous) != _capture_host_payload(candidate):
        return False
    selected_identity = signature(candidate)
    if selected_identity['mode'] != 'certificate':
        return False
    require_signature_update(selected_identity, [previous])
    subprocess.run(['codesign', '--verify', '--deep', '--strict', str(candidate)], check=True)
    try:
        old_identity = signature(previous)
        subprocess.run(['codesign', '--verify', '--deep', '--strict', str(previous)], check=True)
    except subprocess.CalledProcessError:
        # A damaged old host may still be repaired through the original closed-
        # configuration update path; it cannot authorize retaining a live one.
        return False
    return (old_identity['mode'] == 'certificate'
            and old_identity['teamIdentifier'] == selected_identity['teamIdentifier'])


def build_candidate(plugin, output=None, sign_identity=None, unsigned=False, *, package_format='dmg', ios_capture_host_profile=None):
    if package_format not in ('app', 'dmg'):
        raise ValueError('Studio package format must be app or dmg')
    if 'TAURI_CONFIG' in os.environ:
        raise ValueError('Studio packaging requires the base Tauri configuration, without TAURI_CONFIG overlays')
    target = ROOT / 'desktop/src-tauri/target'
    checks = ROOT / '.checks'
    checks.mkdir(exist_ok=True)
    if output is None:
        output = Path(tempfile.mkdtemp(prefix='desktop-build-', dir=checks))
    else:
        output = output.absolute()
        if output.resolve().is_relative_to(target.resolve()):
            raise ValueError('Candidate output must be outside the rebuildable Studio target')
        if output.exists():
            raise ValueError('Refusing to overwrite an earlier build/evidence directory')
        output.mkdir(parents=True)
    before = source_manifest()
    write_json(output / 'source-before.json', before)
    source_hash = before['sourceTreeSha256']
    phase = 'verify selected runtime'
    try:
        material = checked_plugin(plugin, source_hash)
        selection = signing_selection(sign_identity, unsigned)
        runtime_identity = runtime_signing(material.plugin / 'runtime')
        if runtime_identity['mode'] != selection['mode']:
            raise RuntimeError('Selected runtime does not match the Studio signing mode')
        phase = 'check generated protocol'
        subprocess.run(['python3', str(ROOT / 'contracts/generate.py'), '--check'], check=True)
        built_app = target / 'debug/bundle/macos/Vilox Studio.app'
        phase = 'verify idle Studio outputs'
        require_idle(directories=[target, ROOT / 'desktop/src-tauri/resources/runtime'])
        phase = 'prepare Studio runtime'
        material, prepared = prepare_runtime(plugin, expected_source_hash=source_hash)
        write_json(output / 'runtime-prepared.json', prepared)
        phase = 'verify shared Studio frontend'
        verify_frontend_config(json.loads((ROOT / 'desktop/src-tauri/tauri.conf.json').read_text()))
        frontend_files = file_inventory(ROOT / 'desktop/src-tauri/resources/runtime/web')
        if not frontend_files or frontend_files != file_inventory(material.plugin / 'runtime/web'):
            raise RuntimeError('Studio frontend differs from the verified browser runtime')
        write_json(output / 'embedded-frontend-source.json', frontend_files)
        phase = 'prepare Studio assets and notices'
        subprocess.run(['node', str(ROOT / 'packaging/build-icons.mjs')], check=True)
        subprocess.run(['python3', str(ROOT / 'packaging/sbom.py')], check=True)
        compliance_source = ROOT / 'dist/compliance'
        inventory = json.loads((compliance_source / 'sbom.json').read_text())
        if inventory.get('unresolved') or not inventory.get('technicalInventoryComplete'):
            raise RuntimeError('Distribution source/notice inventory is incomplete')
        compliance = ROOT / 'desktop/src-tauri/resources/compliance'
        if compliance.is_symlink():
            raise RuntimeError('Generated compliance destination is an unexpected symlink')
        if compliance.exists():
            shutil.rmtree(compliance)
        shutil.copytree(compliance_source, compliance)
        compliance_files = file_inventory(compliance)
        write_json(output / 'app-compliance.json', compliance_files)
        require_unchanged(source_hash, 'Studio asset preparation')
        # Full Studio notices are separate App resources. The canonical runtime,
        # including its original manifest, remains byte-identical to the plugin.
        verify_material(material, ROOT / 'desktop/src-tauri/resources/runtime')
        environment = {key: value for key, value in os.environ.items()
                       if not key.startswith(('APPLE_', 'APP_STORE_CONNECT_', 'TAURI_SIGNING_'))}
        environment['PATH'] = os.pathsep.join((str(ROOT / '.toolchains/rust/bin'),
                                               str(ROOT / '.toolchains/node/bin'),
                                               environment.get('PATH', '')))
        environment['CARGO_TARGET_DIR'] = str(target)
        phase = 'remove previous generated Studio outputs'
        # Tauri copies resources both into target/debug and into the App bundle.
        # Clear only these generated owners: read-only payload files cannot be
        # overwritten by tauri-build's fs::copy, and removed resources must not linger.
        # Keep Cargo's deps/build/incremental caches and linked binary for reuse.
        require_idle(directories=[target])
        generated = (built_app, target / 'debug/runtime', target / 'debug/compliance')
        for directory in generated:
            if directory.is_symlink() or not directory.resolve().is_relative_to(target.resolve()):
                raise RuntimeError('Generated Studio output resolves outside its target owner: ' + str(directory))
        for directory in generated:
            if directory.exists():
                shutil.rmtree(directory)
        phase = 'build Studio application'
        subprocess.run(['npm', 'run', 'tauri', '--', 'build', '--debug', '--bundles', 'app'],
                       cwd=ROOT / 'desktop', env=environment, check=True)
        require_unchanged(source_hash, 'Studio compilation')
        selected = checked_plugin(plugin, source_hash)
        if selected.manifest_bytes != material.manifest_bytes:
            raise RuntimeError('Selected plugin runtime changed during Studio compilation')
        phase = 'embed single capture host'
        host_entitlements = embed_capture_host(built_app, material, sign_identity, ios_capture_host_profile)
        if not sign_identity and signature(built_app, verify=False).get('signature') == 'ad-hoc':
            # Tauri may leave an outer ad-hoc seal before runtime resources are
            # embedded. An unsigned candidate must become genuinely unsigned;
            # otherwise the stale resource seal is not a valid signature.
            subprocess.run(['codesign', '--remove-signature', str(built_app)], check=True)
        phase = 'verify built Studio application'
        cli = verify_built_application(built_app, material)
        if file_inventory(built_app / 'Contents/Resources/compliance') != compliance_files:
            raise RuntimeError('Built application notices differ from the selected inventory')
        if sign_identity:
            phase = 'sign local Studio candidate'
            sign_app(built_app, sign_identity, entitlements=host_entitlements)
        phase = 'verify Studio signing identity'
        built_identity = signature(built_app)
        if built_identity['mode'] != selection['mode']:
            raise RuntimeError('Studio does not match the explicitly selected runtime signing mode')
        if built_identity['mode'] == 'certificate' and any(
                built_identity[key] != runtime_identity[key]
                for key in ('teamIdentifier', 'designatedRequirement')):
            raise RuntimeError('Studio, Engine and CLI have different signing identities')
        phase = 'retain verified Studio application'
        app = output / 'Vilox Studio.app'
        app_files = file_inventory(built_app)
        shutil.copytree(built_app, app, symlinks=True)
        phase = 'verify retained Studio application'
        if file_inventory(app) != app_files:
            raise RuntimeError('Retained candidate application differs from the verified build')
        app_identity = signature(app)
        if any(app_identity[key] != value for key, value in built_identity.items() if key != 'path'):
            raise RuntimeError('Retained candidate application signing identity differs')
        verify_built_application(app, material)
        if sign_identity:
            write_json(output / 'development-signing.json', app_identity)
        app_inventory = output / 'app-files.json'
        write_json(app_inventory, app_files)
        version = material.manifest['version']
        dmg = None
        if package_format == 'dmg':
            phase = 'create candidate DMG'
            dmg = output / f'Vilox-{version}-macos-arm64-candidate.dmg'
            with tempfile.TemporaryDirectory(prefix='.vilox-dmg-', dir=output) as temporary:
                staging = Path(temporary)
                shutil.copytree(app, staging / 'Vilox Studio.app', symlinks=True)
                (staging / 'Applications').symlink_to('/Applications', target_is_directory=True)
                subprocess.run(['hdiutil', 'create', '-srcfolder', str(staging), '-volname', 'Vilox',
                                '-format', 'UDZO', str(dmg)], check=True)
                phase = 'verify candidate DMG'
                subprocess.run(['hdiutil', 'verify', str(dmg)], check=True)
        phase = 'verify final Studio candidate'
        packaging_phase = 'DMG creation' if package_format == 'dmg' else 'App packaging'
        after = require_unchanged(source_hash, packaging_phase)
        write_json(output / 'source-after.json', after)
        verify_built_application(app, material)
        if file_inventory(app) != app_files or signature(app) != app_identity:
            raise RuntimeError('Retained candidate application changed during ' + packaging_phase)
        receipt = {'candidate': True, 'scope': 'local-studio-candidate', 'format': package_format,
                   'sourceTreeSha256': source_hash,
                   'sourceBeforeSha256': source_hash, 'sourceAfterSha256': after['sourceTreeSha256'],
                   'sourceUnchanged': True, 'plugin': str(material.plugin), 'version': version,
                   'runtimeManifestSha256': material.manifest_hash,
                   'runtimeFiles': len(material.manifest['files']), 'cli': cli,
                   'app': str(app), 'dmg': str(dmg) if dmg is not None else None,
                   'appInventory': str(app_inventory),
                   'appInventorySha256': hashlib.file_digest(app_inventory.open('rb'), 'sha256').hexdigest(),
                   'dmgSha256': hashlib.file_digest(dmg.open('rb'), 'sha256').hexdigest() if dmg is not None else None,
                   'productionNotarized': False, 'developerIDSigningPerformed': False,
                   'developmentSigningPerformed': bool(sign_identity),
                   'localSigning': {**selection, 'runtime': runtime_identity, 'app': app_identity},
                   'runtimeRecompiled': False, 'runtimeManifestRewritten': False,
                   'embeddedFrontendSource': 'runtime/web', 'frontendRecompiled': False,
                   'dataMigration': False, 'studioStarted': False,
                   'captureHostSigningPending': ios_capture_host_profile is None,
                   'singleHost': 'dev.vilox.studio'}
        write_json(output / 'build-receipt.json', receipt)
        print(json.dumps(receipt))
        return receipt
    except BaseException as error:
        after = source_manifest()
        write_json(output / 'source-after.json', after)
        write_json(output / 'build-error.json', {
            'scope': 'local-studio-candidate', 'format': package_format,
            'phase': phase, 'errorType': type(error).__name__, 'installable': False,
            'sourceBeforeSha256': source_hash, 'sourceAfterSha256': after['sourceTreeSha256'],
            'sourceUnchanged': source_hash == after['sourceTreeSha256'],
        })
        raise


def inactive_capture_configuration(app, error_code):
    info = plistlib.loads((app / 'Contents/Info.plist').read_bytes())
    executable = app / 'Contents/MacOS' / info['CFBundleExecutable']
    expected = json.loads((app / 'Contents/Resources/ios-simulator-capture.json').read_text())
    status = json.loads(subprocess.check_output([str(executable), '--capture-component', 'status'], text=True))
    if (status.get('buildIdentity') != expected['buildIdentity']
            or type(status.get('installedConfiguration')) is not bool
            or status.get('provider') is not None):
        raise RuntimeError(error_code)
    if status['installedConfiguration']:
        # The signed controller verifies ownership, no on-demand rules and the
        # retired original shutdown record. A disabled bit alone is insufficient.
        if (status.get('configurationState') != 'inactive'
                or status.get('enabled') is not False
                or type(status.get('status')) is not int or status['status'] not in (0, 1)
                or status.get('routingMethod') != 'transparent' or status.get('sourceScopeVerified') is not True
                or not isinstance(status.get('retiredRegistry'), dict)
                or not isinstance(status.get('managementConfigurationHash'), str)
                or not re.fullmatch('[0-9a-f]{64}', status['managementConfigurationHash'])):
            raise RuntimeError(error_code)
    return status


def install_product(app, plugin, cli_destination=None):
    import plugin as plugin_bundle
    from local_signing import require_signature_update
    material = verified_plugin(plugin)
    verify_application(app, material)
    capture = verify_capture_host(app, material)
    if not capture['hostSignedWithProvisioningProfile']:
        raise RuntimeError('IOS_SIMULATOR_CAPTURE_HOST_PROFILE_REQUIRED')
    destination = Path('/Applications/Vilox Studio.app')
    previous_identity = destination.lstat() if destination.exists() else None
    if destination.is_symlink(): raise RuntimeError('Product host must not be a symlink')
    selected_identity = signature(app)
    require_signature_update(selected_identity, [destination])
    require_idle(directories=[destination])
    capture_preserved = False
    inactive_configuration = None
    old_capture = destination / 'Contents/Resources/ios-simulator-capture.json'
    if old_capture.exists():
        old = json.loads(old_capture.read_text())
        def version(value):
            if not isinstance(value, str) or not re.fullmatch(r'[0-9]+(?:\.[0-9]+){0,2}', value):
                raise RuntimeError('Capture provider version is not explicit')
            return tuple(int(part) for part in value.split('.')) + (0,) * (3 - len(value.split('.')))
        provider = 'Contents/Library/SystemExtensions/dev.vilox.simulatorcapture.provider.systemextension'
        changed = file_inventory(app / provider) != file_inventory(destination / provider)
        if version(capture['providerBundleVersion']) < version(old['providerBundleVersion']) or changed and version(capture['providerBundleVersion']) <= version(old['providerBundleVersion']):
            raise RuntimeError('Changed capture provider requires an increased version')
        capture_preserved = capture_host_payload_unchanged(destination, app)
        if not capture_preserved:
            inactive_configuration = inactive_capture_configuration(destination, 'IOS_SIMULATOR_CAPTURE_UPDATE_REQUIRES_EXACT_SOURCE_CLOSE')
    # Runtime publication is guarded by the existing bootstrap/engine locks.
    # Until the App promotion succeeds the returned host pending remains explicit.
    runtime, _ = plugin_bundle.install_runtime(plugin / 'runtime')
    with tempfile.TemporaryDirectory(prefix='.vilox-product-', dir=destination.parent) as temporary:
        stage = Path(temporary) / destination.name
        shutil.copytree(app, stage, symlinks=True)
        if file_inventory(stage) != file_inventory(app): raise RuntimeError('Product staging differs')
        signature(stage)
        require_idle(directories=[destination])
        current = destination.lstat() if destination.exists() or destination.is_symlink() else None
        if ((current is None) != (previous_identity is None)
                or current is not None and not os.path.samestat(current, previous_identity)):
            raise RuntimeError('Product host changed during installation; preserving other writer')
        if capture_preserved and not capture_host_payload_unchanged(destination, stage):
            raise RuntimeError('Capture host payload changed during installation')
        if inactive_configuration is not None and inactive_capture_configuration(destination, 'IOS_SIMULATOR_CAPTURE_UPDATE_REQUIRES_EXACT_SOURCE_CLOSE') != inactive_configuration:
            raise RuntimeError('Capture configuration changed during installation')
        previous = Path(temporary) / 'previous.app'
        if destination.exists(): destination.rename(previous)
        try: stage.rename(destination)
        except BaseException:
            if previous.exists(): previous.rename(destination)
            raise
    _, pending = plugin_bundle.install_runtime(plugin / 'runtime')
    if cli_destination is not None: plugin_bundle.install_cli(plugin, cli_destination)
    receipt = {'installed': True, 'app': str(destination), 'runtime': str(runtime),
               'singleHost': 'dev.vilox.studio', 'studioStarted': False,
               'extensionActivated': False, 'capturePending': pending,
               'captureConfigurationPreserved': capture_preserved,
               'cli': str(cli_destination) if cli_destination is not None else None}
    print(json.dumps(receipt))
    return receipt


def uninstall_product(plugin):
    # Removal is explicit and cannot retire unknown capture operations. The
    # source owner must close them before this installer is invoked.
    material = verified_plugin(plugin)
    destination = Path('/Applications/Vilox Studio.app')
    verify_application(destination, material)
    require_idle(directories=[destination])
    info = plistlib.loads((destination / 'Contents/Info.plist').read_bytes())
    executable = destination / 'Contents/MacOS' / info['CFBundleExecutable']
    inactive_capture_configuration(destination, 'IOS_SIMULATOR_CAPTURE_UNINSTALL_REQUIRES_EXACT_SOURCE_CLOSE')
    import pwd
    root = Path(pwd.getpwuid(os.getuid()).pw_dir) / 'Library/Application Support/dev.vilox.runtime'
    active = json.loads((root / 'active.json').read_text())
    runtime = Path(active['manifest']).parent
    expected = root / 'versions' / (active['version'] + '-' + active['installationId'])
    if runtime != expected or runtime != runtime.resolve(strict=True):
        raise RuntimeError('Cannot establish selected runtime owner')
    require_idle(directories=[runtime])
    # Only the exact installed host issues public API deactivation. No system
    # preference file, other app, profile or retained report is deleted here.
    result = json.loads(subprocess.check_output([str(executable), '--capture-component', 'deactivate'], text=True))
    if result.get('result') != 'activation_finished' or result.get('value') != 0:
        raise RuntimeError('IOS_SIMULATOR_CAPTURE_DEACTIVATION_UNCONFIRMED')
    status = inactive_capture_configuration(destination, 'IOS_SIMULATOR_CAPTURE_UNINSTALL_REQUIRES_EXACT_SOURCE_CLOSE')
    if status['installedConfiguration']:
        raise RuntimeError('IOS_SIMULATOR_CAPTURE_DEACTIVATION_UNCONFIRMED')
    require_idle(directories=[destination])
    shutil.rmtree(destination)
    receipt = {'applicationRemoved': True, 'extensionDeactivationResult': result,
               'retainedRuntime': str(runtime), 'retainedReports': True, 'studioStarted': False,
               'boundary': 'Only the product host was removed; ordinary Engine/CLI and original reports remain. iOS capture now requires host installation.'}
    print(json.dumps(receipt))
    return receipt


def main():
    import sys
    if len(sys.argv) > 1 and sys.argv[1] in ('install', 'uninstall'):
        action = sys.argv[1]
        operation = argparse.ArgumentParser(description='Manage the one product host; never starts Studio UI')
        operation.add_argument('--plugin', type=Path, required=True)
        if action == 'install':
            operation.add_argument('--app', type=Path, required=True)
            operation.add_argument('--cli-destination', type=Path, help='explicit CLI wrapper destination; installs matching CLI without UI')
        args = operation.parse_args(sys.argv[2:])
        if action == 'install': install_product(args.app, args.plugin, args.cli_destination)
        else: uninstall_product(args.plugin)
        return
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--plugin', type=Path, required=True,
                        help='absolute path of the verified plugin from the final source freeze')
    parser.add_argument('--output', type=Path, help='new candidate App, optional DMG and receipt directory outside target; must not exist')
    parser.add_argument('--ios-capture-host-profile', type=Path, help='exact dev.vilox.studio host profile; omission leaves capture signing pending')
    parser.add_argument('--cli-destination', type=Path, help='explicit matching CLI wrapper destination when --install is selected')
    parser.add_argument('--install', action='store_true', help='explicitly install the completed product, without starting UI or activating capture')
    parser.add_argument('--format', choices=('app', 'dmg'), default='dmg',
                        help='app only, or app plus a verified DMG (default: dmg)')
    signing = parser.add_mutually_exclusive_group(required=True)
    signing.add_argument('--sign-identity', help='same explicit Apple identity as the selected signed plugin runtime')
    signing.add_argument('--unsigned', action='store_true', help='explicit unsigned development candidate with an unsigned Engine and CLI')
    args = parser.parse_args()
    if args.cli_destination and not args.install: parser.error('--cli-destination requires --install')
    receipt = build_candidate(args.plugin, args.output, args.sign_identity, args.unsigned, package_format=args.format, ios_capture_host_profile=args.ios_capture_host_profile)
    if args.install: install_product(Path(receipt['app']), args.plugin, args.cli_destination)


if __name__ == '__main__':
    main()
