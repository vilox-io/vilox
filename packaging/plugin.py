#!/usr/bin/env python3
"""Build, verify and explicitly install the self-contained local Codex plugin.

No command starts/stops an Engine, edits old Vilox state or rewrites Codex caches.
"""
from pathlib import Path
import argparse
import asyncio
import ctypes
import importlib.util
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import uuid

from device_runtime import integrate, runtime_commands, select_device
from local_signing import (cli_signing_subject, require_idle, require_local_update, require_signature_update,
                           runtime_signing, sign_binaries, signing_selection, verify_binaries)
from sbom import inventory, read_json, verify_inventory

ROOT = Path(__file__).resolve().parent.parent
SPEC = importlib.util.spec_from_file_location('vilox_sources', ROOT / 'scripts/source-manifest.py')
SOURCES = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(SOURCES)
IGNORE_PATTERNS = (*SOURCES.IGNORED, *SOURCES.IGNORED_FILES,
                   '*.log', 'DerivedData', '*.xcuserstate')
IGNORED = shutil.ignore_patterns(*IGNORE_PATTERNS)
REQUIRED = ('bin/vilox-engine', 'bin/vilox', 'node/bin/node', 'worker/dist/runner.js',
            'worker/dist/index.js', 'worker/dist/outline.js', 'worker/dist/lab-config.js',
            'native/vilox-device.apk',
            'web/index.html', 'native/scrcpy-server', 'compliance/NOTICE.txt', 'compliance/sbom.json')
if sys.platform == 'darwin':
    REQUIRED += ('bin/vilox-ios-webinspector', 'bin/vilox-ios-preview', 'native/ios-simulator/vilox-simulator.xctestrun',
                 'native/harmony/entry-default-unsigned.hap', 'native/harmony/entry-ohosTest-unsigned.hap')


def write_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(value, ensure_ascii=False, indent=2) + '\n')


def run(command, **kwargs):
    subprocess.run([str(item) for item in command], check=True, **kwargs)


def candidate_identity(output):
    """Recognize a previous build by its own receipt and bundled identities."""
    if output.is_symlink() or any(parent.is_symlink() for parent in output.parents):
        raise SystemExit('Refusing a candidate output symlink: ' + str(output))
    if not output.exists():
        return None
    if not output.is_dir():
        raise SystemExit('Candidate output must be a directory: ' + str(output))
    info = output.lstat()
    entries = {item.name: item for item in output.iterdir()}
    if entries:
        plugin = output / 'plugin'
        signed = 'development-signing.json' in entries
        markers = (output / 'build-receipt.json', plugin / '.codex-plugin/plugin.json',
                   plugin / 'runtime/manifest.json')
        if (entries.keys() - {'plugin', 'build-receipt.json', 'development-signing.json'}
                or any(item.is_symlink() for item in entries.values())
                or signed and not entries['development-signing.json'].is_file()
                or (plugin / '.codex-plugin').is_symlink() or (plugin / 'runtime').is_symlink()
                or any(path.is_symlink() or not path.is_file() for path in markers)):
            raise SystemExit('Refusing unrecognized nonempty candidate output: ' + str(output))
        try:
            receipt, metadata, manifest = map(read_json, markers)
        except ValueError as error:
            raise SystemExit('Invalid candidate metadata: ' + str(output)) from error
        version, build_id, installation_id = runtime_identity(manifest)
        if (not isinstance(receipt, dict) or receipt.get('status') != 'built'
                or receipt.get('developmentSigningPerformed', False) is not signed
                or receipt.get('plugin') != os.path.abspath(plugin) or receipt.get('buildId') != build_id
                or receipt.get('version') != version or installation_id
                or not isinstance(metadata, dict) or metadata.get('name') != 'vilox'
                or metadata.get('version') != version):
            raise SystemExit('Existing Vilox candidate identity differs: ' + str(output))
    return info.st_dev, info.st_ino, info.st_mtime_ns


def publish_candidate(stage, output, previous):
    if candidate_identity(output) != previous:
        raise SystemExit('Candidate output changed during build: ' + str(output))
    if previous is None:
        stage.rename(output)
        return
    # Exchange directories in one operation. On failure the old candidate
    # stays at output. On success the temporary directory owns the old tree.
    libc = ctypes.CDLL(None, use_errno=True)
    if sys.platform == 'darwin':
        result = libc.renamex_np(os.fsencode(stage), os.fsencode(output), 2)  # RENAME_SWAP
    elif sys.platform == 'linux':
        at_fdcwd = -100
        result = libc.renameat2(at_fdcwd, os.fsencode(stage), at_fdcwd, os.fsencode(output), 2)  # RENAME_EXCHANGE
    else:
        raise SystemExit('Atomic candidate exchange is unavailable on this platform')
    if result:
        code = ctypes.get_errno()
        raise OSError(code, os.strerror(code), output)


def build(output, sign_identity=None, unsigned=False, without_ios_physical=False, release=False):
    if release and without_ios_physical:
        raise SystemExit('Release builds require the physical iOS Runner')
    device = select_device(release=release)
    selection = signing_selection(sign_identity, unsigned)
    output = output.absolute()
    previous = candidate_identity(output)
    output = Path(os.path.abspath(output))
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='.vilox-candidate-', dir=output.parent) as temporary:
        stage = Path(temporary)
        run(['python3', ROOT / 'contracts/generate.py', '--check'], cwd=ROOT)
        with tempfile.TemporaryDirectory(prefix='vilox-plugin-build-') as work:
            verified, receipt = _build_plugin(stage, Path(work), uuid.uuid4().hex, selection,
                                              sign_identity, without_ios_physical, output / 'plugin', device)
        publish_candidate(stage, output, previous)
    print(json.dumps(verified))
    print(json.dumps(receipt))


def _build_plugin(output, work, build_id, selection, sign_identity, without_ios_physical, destination, device):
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
    source, _ = device
    harmony_template = integrate(work, host, runtime, without_ios_physical, device)
    (runtime / 'bin').mkdir(parents=True)
    for name, package in runtime_commands().items():
        command = ['go', 'build', '-trimpath']
        if name == 'vilox':
            command += ['-ldflags', '-X main.buildVersion=' + version]
        elif name == 'vilox-ios-preview' and sys.platform == 'darwin':
            plist = source / 'cmd/vilox-ios-preview/Info.plist'
            if not plist.is_file():
                raise SystemExit('Missing iOS preview helper Info.plist')
            command += ['-ldflags', f"""-extldflags '"-Wl,-sectcreate,__TEXT,__info_plist,{plist}"'"""]
        run(command + ['-o', runtime / 'bin' / name, package], cwd=host,
            env=dict(os.environ, GOWORK='off'))
    if sign_identity:
        signed = sign_binaries(runtime / 'bin', sign_identity)
        for item in signed:
            item['path'] = str(destination / Path(item['path']).relative_to(plugin))
        write_json(output / 'development-signing.json', signed)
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
    shutil.copy2(harmony_template, runtime / 'web/vilox-harmony.zip')
    inventory(runtime / 'compliance', work, runtime / 'worker', frontend, runtime / 'node', source, runtime)
    shutil.copytree(plugin / 'skills' / 'vilox', runtime / 'skills' / 'vilox', ignore=IGNORED, symlinks=True)
    files = {p.relative_to(runtime).as_posix(): {'size': p.stat().st_size}
             for p in sorted(runtime.rglob('*')) if p.is_file() and p.name != '.DS_Store'}
    write_json(runtime / 'manifest.json', {'version': version, 'protocolVersion': read_json(ROOT / 'contracts/generated/manifest.json')['protocolVersion'], 'buildId': build_id,
               'development': True, 'nodeVersion': node_version,
               'missing': [], 'files': files})
    configure_entry(plugin, runtime)
    executor_version = dict(line.split('=', 1) for line in (source / 'device/android/app/executor-version.properties').read_text().splitlines())
    verified = verify(plugin, staged=True)
    # Verification executes the staged CLI. Only the published paths belong
    # in the MCP entry, installation record and both build receipts.
    command = configure_entry(plugin, runtime, published_runtime=destination / 'runtime')
    signing['paths'] = [str(destination / Path(path).relative_to(plugin)) for path in signing['paths']]
    signing['path'] = signing['paths'][0]
    verified.update(plugin=str(destination), mcp=command, localSigning=signing)
    receipt = {'status': 'built', 'plugin': str(destination), 'version': version, 'buildId': build_id,
               'nativeQualificationAccepted': False, 'productionSigned': False,
               'developmentSigningPerformed': bool(sign_identity), 'localSigning': signing,
               'androidExecutorVersionCode': int(executor_version['versionCode']),
               'androidExecutorSigned': False}
    write_json(output / 'build-receipt.json', receipt)
    return verified, receipt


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


def configure_entry(plugin, runtime, *, published_runtime=None):
    runtime = runtime.resolve()
    _, build_id, installation_id = runtime_identity(read_json(runtime / 'manifest.json'))
    target = published_runtime or runtime
    command = {'command': str(target / 'bin/vilox'), 'args': ['mcp']}
    write_json(plugin / '.mcp.json', {'mcpServers': {'vilox': command}})
    write_json(plugin / '.codex-plugin/installation.json', {
        'runtime': str(target), 'buildId': build_id, 'installationId': installation_id})
    return command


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


def verify(plugin, *, staged=False):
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
    if not staged:
        verify_inventory(lambda name: (bundled_runtime / name).read_bytes(), plugin)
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
    discovered = responses[1]['result']['tools']
    tools = {item['name'] for item in discovered}
    if staged:
        for item in discovered:
            schema = item['inputSchema']
            variants = schema['oneOf']
            actions = schema['properties']['action']['enum']
            if [v['properties']['action']['const'] for v in variants] != actions:
                raise SystemExit('MCP action list differs from its variants: ' + item['name'])
            for variant in variants:
                fields = variant['properties']
                if ('action' not in variant.get('required', []) or
                        not {'params', 'workspaceId', 'application'} <= fields.keys()):
                    raise SystemExit('Incomplete MCP action signature: ' + item['name'])
    catalog = read_json(runtime / 'worker/dist/generated/schema.json')['x-methods']
    expected = {info['mcp'] for info in catalog.values() if info['mcp']}
    if tools != expected:
        raise SystemExit('MCP tools differ from the bundled command catalog')
    receipt = {'status': 'verified', 'plugin': str(plugin), 'version': metadata['version'],
               'buildId': build_id, 'installationId': installation_id,
               'runtimeFiles': len(manifest['files']),
               'mcp': command, 'bootstrapTools': sorted(tools), 'localSigning': signing,
               'studioStarted': False}
    if not staged:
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
    item.add_argument('--release', action='store_true', help='require GOWORK=off and the pinned signed Device Runtime')
    signing = item.add_mutually_exclusive_group(required=True)
    signing.add_argument('--sign-identity', help='explicit local Apple signing identity; no account changes or notarization')
    signing.add_argument('--unsigned', action='store_true', help='explicit unsigned development candidate; cannot replace an existing certificate-backed identity')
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
              without_ios_physical=args.without_ios_physical, release=args.release)
    elif args.action == 'verify': verify(args.plugin)
    elif args.action == 'install': install(args.plugin, args.destination)
    elif args.action == 'install-cli': install_cli(args.plugin, args.destination)

if __name__ == '__main__':
    main()
