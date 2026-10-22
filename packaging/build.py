#!/usr/bin/env python3
"""Build a local Studio app/DMG using one already-verified plugin runtime."""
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
from local_signing import require_idle, sign_app


def write_json(path, value):
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def file_inventory(folder):
    return {path.relative_to(folder).as_posix(): {
        'sha256': hashlib.sha256(path.read_bytes()).hexdigest(), 'size': path.stat().st_size,
    } for path in sorted(folder.rglob('*')) if path.is_file()}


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


def build_candidate(plugin, output=None, sign_identity=None):
    if 'TAURI_CONFIG' in os.environ:
        raise ValueError('Studio packaging requires the base Tauri configuration, without TAURI_CONFIG overlays')
    checks = ROOT / '.checks'
    checks.mkdir(exist_ok=True)
    if output is None:
        output = Path(tempfile.mkdtemp(prefix='desktop-build-', dir=checks))
    else:
        output = output.absolute()
        if output.exists():
            raise ValueError('Refusing to overwrite an earlier build/evidence directory')
        output.mkdir(parents=True)
    before = source_manifest()
    write_json(output / 'source-before.json', before)
    source_hash = before['sourceTreeSha256']
    phase = 'verify selected runtime'
    try:
        checked_plugin(plugin, source_hash)
        phase = 'check generated protocol'
        subprocess.run(['python3', str(ROOT / 'contracts/generate.py'), '--check'], check=True)
        target = ROOT / 'desktop/src-tauri/target'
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
        phase = 'build Studio application'
        # Tauri copies the generated runtime into target. A previous bundle
        # can contain read-only compliance files, so every candidate starts
        # from a clean generated target and never reuses stale app resources.
        require_idle(directories=[target])
        subprocess.run(['cargo', 'clean', '--target-dir', str(target),
                        '--manifest-path', str(ROOT / 'desktop/src-tauri/Cargo.toml')],
                       cwd=ROOT, env=environment, check=True)
        subprocess.run(['npm', 'run', 'tauri', '--', 'build', '--debug', '--bundles', 'app'],
                       cwd=ROOT / 'desktop', env=environment, check=True)
        require_unchanged(source_hash, 'Studio compilation')
        selected = checked_plugin(plugin, source_hash)
        if selected.manifest_bytes != material.manifest_bytes:
            raise RuntimeError('Selected plugin runtime changed during Studio compilation')
        app = ROOT / 'desktop/src-tauri/target/debug/bundle/macos/Vilox Studio.app'
        cli = verify_application(app, material)
        if file_inventory(app / 'Contents/Resources/compliance') != compliance_files:
            raise RuntimeError('Built application notices differ from the selected inventory')
        if sign_identity:
            phase = 'sign local Studio candidate'
            write_json(output / 'development-signing.json', sign_app(app, sign_identity))
        phase = 'create candidate DMG'
        version = material.manifest['version']
        dmg = ROOT / 'dist' / f'Vilox-{version}-macos-arm64-candidate.dmg'
        with tempfile.TemporaryDirectory(prefix='vilox-dmg-', dir=checks) as temporary:
            staging = Path(temporary)
            shutil.copytree(app, staging / 'Vilox Studio.app', symlinks=True)
            (staging / 'Applications').symlink_to('/Applications', target_is_directory=True)
            subprocess.run(['hdiutil', 'create', '-srcfolder', str(staging), '-volname', 'Vilox',
                            '-format', 'UDZO', '-ov', str(dmg)], check=True)
            subprocess.run(['hdiutil', 'verify', str(dmg)], check=True)
        after = require_unchanged(source_hash, 'DMG creation')
        write_json(output / 'source-after.json', after)
        verify_application(app, material)
        receipt = {'candidate': True, 'sourceTreeSha256': source_hash,
                   'sourceBeforeSha256': source_hash, 'sourceAfterSha256': after['sourceTreeSha256'],
                   'sourceUnchanged': True, 'plugin': str(material.plugin), 'version': version,
                   'runtimeManifestSha256': material.manifest_hash,
                   'runtimeFiles': len(material.manifest['files']), 'cli': cli,
                   'app': str(app), 'dmg': str(dmg),
                   'dmgSha256': hashlib.file_digest(dmg.open('rb'), 'sha256').hexdigest(),
                   'productionNotarized': False, 'developerIDSigningPerformed': False,
                   'developmentSigningPerformed': bool(sign_identity),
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
            'phase': phase, 'errorType': type(error).__name__, 'installable': False,
            'sourceBeforeSha256': source_hash, 'sourceAfterSha256': after['sourceTreeSha256'],
            'sourceUnchanged': source_hash == after['sourceTreeSha256'],
        })
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--plugin', type=Path, required=True,
                        help='absolute path of the verified plugin from the final source freeze')
    parser.add_argument('--output', type=Path, help='new build receipt directory; must not exist')
    parser.add_argument('--sign-identity', help='same explicit Apple identity as the selected signed plugin runtime')
    args = parser.parse_args()
    build_candidate(args.plugin, args.output, args.sign_identity)


if __name__ == '__main__':
    main()
