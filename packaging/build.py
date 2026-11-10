#!/usr/bin/env python3
"""Build a local Studio App, optionally with a DMG, from one verified plugin runtime."""
from pathlib import Path
import argparse
import hashlib
import json
import os
import plistlib
import shutil
import subprocess
import tempfile

from prepare import (ROOT, checked_plugin, prepare_runtime, require_unchanged,
                     source_manifest, verify_cli, verify_material)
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
    runtime = app / 'Contents/Resources/runtime'
    verify_material(material, runtime)
    return verify_cli(runtime, material.manifest)


def build_candidate(plugin, output=None, sign_identity=None, unsigned=False, *, package_format='dmg'):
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
        phase = 'verify built Studio application'
        cli = verify_application(built_app, material)
        if file_inventory(built_app / 'Contents/Resources/compliance') != compliance_files:
            raise RuntimeError('Built application notices differ from the selected inventory')
        if sign_identity:
            phase = 'sign local Studio candidate'
            sign_app(built_app, sign_identity)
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
        verify_application(app, material)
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
        verify_application(app, material)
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
                   'dataMigration': False, 'studioStarted': False}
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


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--plugin', type=Path, required=True,
                        help='absolute path of the verified plugin from the final source freeze')
    parser.add_argument('--output', type=Path, help='new candidate App, optional DMG and receipt directory outside target; must not exist')
    parser.add_argument('--format', choices=('app', 'dmg'), default='dmg',
                        help='app only, or app plus a verified DMG (default: dmg)')
    signing = parser.add_mutually_exclusive_group(required=True)
    signing.add_argument('--sign-identity', help='same explicit Apple identity as the selected signed plugin runtime')
    signing.add_argument('--unsigned', action='store_true', help='explicit unsigned development candidate with an unsigned Engine and CLI')
    args = parser.parse_args()
    build_candidate(args.plugin, args.output, args.sign_identity, args.unsigned, package_format=args.format)


if __name__ == '__main__':
    main()
