#!/usr/bin/env python3
"""Copy one verified plugin runtime into Tauri resources without rebuilding it."""
from dataclasses import dataclass
from pathlib import Path
import argparse
import json
import os
import shutil
import stat
import subprocess
import tempfile

import plugin as plugin_bundle

ROOT = Path(__file__).resolve().parent.parent


@dataclass(frozen=True)
class Material:
    plugin: Path
    manifest: dict
    cli: dict

def verify_cli(runtime, manifest):
    identity = json.loads(subprocess.check_output(
        [str(runtime / 'bin/vilox'), 'version'], cwd='/tmp', text=True))
    schema_bytes = (runtime / 'worker/dist/generated/schema.json').read_bytes()
    if json.loads(schema_bytes)['protocolVersion'] != manifest['protocolVersion']:
        raise RuntimeError('Bundled schema protocol differs from the runtime manifest')
    return identity


def verified_plugin(plugin):
    """Verify one immutable delivery artifact independently of the checkout."""
    if not plugin.is_absolute():
        raise ValueError('--plugin must be an absolute path')
    manifest_path = plugin / 'runtime/manifest.json'
    manifest = json.loads(manifest_path.read_bytes())
    plugin_bundle.verify(plugin)
    plugin = plugin.resolve(strict=True)
    cli = verify_cli(plugin / 'runtime', manifest)
    return Material(plugin, manifest, cli)


def checked_plugin(plugin):
    """Require verified material built from the current product version."""
    material = verified_plugin(plugin)
    version = json.loads((ROOT / 'desktop/package.json').read_text())['version']
    if material.manifest['version'] != version:
        raise RuntimeError('Selected plugin version differs from the desktop product')
    if ((ROOT / 'contracts/generated/schema.json').read_bytes()
            != (material.plugin / 'runtime/worker/dist/generated/schema.json').read_bytes()):
        raise RuntimeError('Selected plugin schema differs from the current authoritative source')
    return material


def verify_material(material, runtime):
    plugin_bundle.verify_runtime(runtime, material.manifest)


def prepare_runtime(plugin, destination=None):
    material = checked_plugin(plugin)
    destination = destination or ROOT / 'desktop/src-tauri/resources/runtime'
    destination = destination.absolute()
    if destination.is_symlink() or destination.exists() and not destination.is_dir():
        raise ValueError('Runtime destination must be an owned generated directory')
    destination.parent.mkdir(parents=True, exist_ok=True)
    checks = ROOT / '.checks'
    checks.mkdir(exist_ok=True)
    # Both staging and the generated destination are excluded from source identity.
    # Verify before promotion so a rejected copy leaves the previous payload intact.
    with tempfile.TemporaryDirectory(prefix='runtime-material-', dir=checks) as temporary:
        staging = Path(temporary)
        try:
            candidate = staging / 'runtime'
            shutil.copytree(material.plugin / 'runtime', candidate, symlinks=False)
            verify_material(material, candidate)
            previous = staging / 'previous-runtime'
            previous_mode = None
            # macOS requires owner write access on a directory moved across
            # parents. Change only generated directory roots, never material bytes.
            candidate.chmod(stat.S_IMODE(candidate.stat().st_mode) | stat.S_IWUSR)
            promoted = False
            try:
                if destination.exists():
                    previous_mode = stat.S_IMODE(destination.stat().st_mode)
                    destination.chmod(previous_mode | stat.S_IWUSR)
                    destination.rename(previous)
                candidate.rename(destination)
                promoted = True
                verify_material(material, destination)
            except BaseException:
                if promoted:
                    destination.rename(staging / 'rejected-runtime')
                if previous.exists():
                    previous.rename(destination)
                if previous_mode is not None and destination.exists():
                    destination.chmod(previous_mode)
                raise
        finally:
            # A selected immutable runtime can have read-only directories. Only
            # generated scratch/retired copies are made removable, never source.
            for directory, _, _ in os.walk(staging):
                path = Path(directory)
                path.chmod(stat.S_IMODE(path.stat().st_mode) | stat.S_IWUSR)
    receipt = {'prepared': True, 'plugin': str(material.plugin), 'runtime': str(destination),
               'version': material.manifest['version'],
               'runtimeFiles': len(material.manifest['files']), 'cli': material.cli,
               'runtimeRecompiled': False, 'runtimeManifestRewritten': False,
               'studioStarted': False}
    return material, receipt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--plugin', type=Path, required=True,
                        help='absolute path of the verified plugin from the final source freeze')
    args = parser.parse_args()
    _, receipt = prepare_runtime(args.plugin)
    print(json.dumps(receipt))


if __name__ == '__main__':
    main()
