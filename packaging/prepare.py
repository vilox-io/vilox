#!/usr/bin/env python3
"""Copy one verified plugin runtime into Tauri resources without rebuilding it."""
from dataclasses import dataclass
from pathlib import Path
import argparse
import hashlib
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
    manifest_bytes: bytes
    cli: dict

    @property
    def source_hash(self):
        return self.manifest['sourceTreeSha256']

    @property
    def manifest_hash(self):
        return hashlib.sha256(self.manifest_bytes).hexdigest()


def source_manifest():
    return plugin_bundle.SOURCES.manifest()


def require_unchanged(expected, phase):
    current = source_manifest()
    if current['sourceTreeSha256'] != expected:
        raise RuntimeError('Authoritative source changed during ' + phase)
    return current


def verify_cli(runtime, manifest):
    identity = json.loads(subprocess.check_output(
        [str(runtime / 'bin/vilox'), 'version'], cwd='/tmp', text=True))
    schema_bytes = (runtime / 'worker/dist/generated/schema.json').read_bytes()
    if json.loads(schema_bytes)['protocolVersion'] != manifest['protocolVersion']:
        raise RuntimeError('Bundled schema protocol differs from the runtime manifest')
    schema_hash = hashlib.sha256(schema_bytes).hexdigest()
    expected = {'version': manifest['version'], 'sourceTreeSha256': manifest['sourceTreeSha256'],
                'protocolVersion': manifest['protocolVersion'], 'schemaHash': schema_hash}
    if any(identity.get(key) != value for key, value in expected.items()):
        raise RuntimeError('Compiled CLI identity differs from the selected runtime')
    return identity


def verified_plugin(plugin):
    """Verify one immutable delivery artifact independently of the checkout."""
    if not plugin.is_absolute():
        raise ValueError('--plugin must be an absolute path')
    manifest_path = plugin / 'runtime/manifest.json'
    raw = manifest_path.read_bytes()
    manifest = json.loads(raw)
    plugin_bundle.verify(plugin)
    plugin = plugin.resolve(strict=True)
    if manifest_path.read_bytes() != raw:
        raise RuntimeError('Selected plugin manifest changed during verification')
    cli = verify_cli(plugin / 'runtime', manifest)
    return Material(plugin, manifest, raw, cli)


def checked_plugin(plugin, expected_source_hash=None):
    """Require verified material built from the current authoritative source."""
    material = verified_plugin(plugin)
    current = source_manifest()
    expected = expected_source_hash or current['sourceTreeSha256']
    if current['sourceTreeSha256'] != expected or material.source_hash != expected:
        raise RuntimeError('Selected plugin does not match the current authoritative source')
    version = json.loads((ROOT / 'desktop/package.json').read_text())['version']
    if material.manifest['version'] != version:
        raise RuntimeError('Selected plugin version differs from the desktop product')
    if ((ROOT / 'contracts/generated/schema.json').read_bytes()
            != (material.plugin / 'runtime/worker/dist/generated/schema.json').read_bytes()):
        raise RuntimeError('Selected plugin schema differs from the current authoritative source')
    return material


def verify_material(material, runtime):
    if (material.plugin / 'runtime/manifest.json').read_bytes() != material.manifest_bytes:
        raise RuntimeError('Selected plugin manifest changed')
    if (runtime / 'manifest.json').read_bytes() != material.manifest_bytes:
        raise RuntimeError('Copied runtime manifest is not byte-identical to the plugin')
    plugin_bundle.verify_runtime(runtime, material.manifest)


def prepare_runtime(plugin, destination=None, expected_source_hash=None):
    material = checked_plugin(plugin, expected_source_hash)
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
            require_unchanged(material.source_hash, 'runtime preparation')
            current = checked_plugin(material.plugin, material.source_hash)
            if current.manifest_bytes != material.manifest_bytes:
                raise RuntimeError('Selected plugin material changed during preparation')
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
                require_unchanged(material.source_hash, 'runtime promotion')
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
               'version': material.manifest['version'], 'sourceTreeSha256': material.source_hash,
               'runtimeManifestSha256': material.manifest_hash,
               'runtimeFiles': len(material.manifest['files']), 'cli': material.cli,
               'runtimeRecompiled': False, 'runtimeManifestRewritten': False,
               'studioStarted': False,
               'iosAgentDelivery': plugin_bundle.verify_ios_agent_delivery(destination)}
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
