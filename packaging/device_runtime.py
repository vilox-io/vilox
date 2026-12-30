"""Package the executor release selected by engine/go.mod or its local workspace."""
from pathlib import Path
import argparse
import base64
import filecmp
import re
import tempfile
import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tarfile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / 'scripts'))
sys.path.insert(0, str(ROOT / 'packaging'))
from device_source import device_root

MODULE = 'github.com/vilox-io/vilox-device'
SDK = 'github.com/vilox-io/vilox'


def runtime_commands(source):
    """Use the same command graph for build, software inventory and signing."""
    commands = {name: './cmd/' + name for name in ('vilox-engine', 'vilox')}
    if sys.platform == 'darwin':
        commands['vilox-ios-webinspector'] = './cmd/vilox-ios-webinspector'
        if (source / 'cmd/vilox-ios-preview/main.go').is_file():
            commands['vilox-ios-preview'] = MODULE + '/cmd/vilox-ios-preview'
    return commands


def select_device(*, release):
    if release and os.environ.get('GOWORK') != 'off':
        raise SystemExit('Device release requires explicit GOWORK=off')
    if release and os.environ.get('VILOX_DEVICE_RUNTIME'):
        raise SystemExit('VILOX_DEVICE_RUNTIME is only available for local Device builds')
    source = device_root()
    info = json.loads(subprocess.check_output(['go', 'list', '-m', '-json', MODULE], cwd=ROOT / 'engine'))
    local = bool(info.get('Main') or info.get('Replace'))
    if release and local:
        raise SystemExit('Device release forbids workspace modules and replacements')
    if not local and os.environ.get('VILOX_DEVICE_RUNTIME'):
        raise SystemExit('Local Device Runtime requires an explicit local Go workspace')
    return source, info


def load(source, name):
    spec = importlib.util.spec_from_file_location('device_' + name, source / 'packaging' / (name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def openssl3():
    # Ed25519 verification needs OpenSSL 3: the system openssl on macOS is
    # LibreSSL, whose pkeyutl has no -rawin. Prefer OpenSSL on PATH, then the
    # Homebrew openssl@3 installation that brew intentionally keeps off PATH.
    candidates = [shutil.which("openssl"), "/opt/homebrew/opt/openssl@3/bin/openssl",
                  "/usr/local/opt/openssl@3/bin/openssl"]
    for candidate in candidates:
        if not candidate or not os.access(candidate, os.X_OK):
            continue
        result = subprocess.run([candidate, "pkeyutl", "-help"],
                                capture_output=True, text=True)
        if "-rawin" in (result.stdout + result.stderr):
            return candidate
    raise SystemExit(
        "Ed25519 verification requires OpenSSL 3: install it with 'brew install openssl@3' or put OpenSSL 3 on PATH")


def download(source, work):
    release = load(source, 'release')
    version = release.read_version()
    key = re.search(r"^RELEASE_PUBLIC_KEY='([A-Za-z0-9+/=]+)'$", (ROOT / 'scripts/install.sh').read_text(), re.M)
    if not key or release.trust_anchor() != base64.b64decode(key[1], validate=True):
        raise SystemExit('Device publisher key differs from Vilox')

    archive = release.release_names(version, 'darwin-arm64')[1]
    base = 'https://github.com/vilox-io/vilox-device/releases/download/v' + version + '/'
    # Select one source for the whole release. A partial or invalid local
    # release fails the build before any payload is copied into the plugin.
    configured = os.environ.get('VILOX_DEVICE_ASSETS')
    pinned = ROOT / '.toolchains' / 'downloads' / 'vilox-device' / ('v' + version)
    cache = Path(configured) if configured else pinned
    use_cache = bool(configured) or cache.exists()

    def fetch(name):
        target = work / name
        if use_cache:
            shutil.copyfile(cache / name, target)
            return target
        subprocess.run(['curl', '--proto', '=https', '--proto-redir', '=https', '-fsSL',
                        base + name, '-o', target], check=True)
        return target
    sums = fetch('SHA256SUMS').read_bytes()
    # The macOS system openssl is LibreSSL and cannot verify the signed
    # checksums. Missing OpenSSL 3 stops here with install guidance. Prepend
    # its directory to PATH only for the two device release calls below.
    openssl_dir = str(Path(openssl3()).parent)
    original_path = os.environ['PATH']
    os.environ['PATH'] = openssl_dir + os.pathsep + original_path
    try:
        release.require_openssl3()
        release.verify_signature(version, sums, fetch('SHA256SUMS.sig'))
    finally:
        os.environ['PATH'] = original_path
    expected = [line.split()[0] for line in sums.decode('ascii').splitlines()
                if line.endswith('  ' + archive)]
    path = fetch(archive)
    if expected != [release.digest(path)]:
        raise SystemExit('Signed device Runtime digest mismatch')
    release.check_layout(release.archive_members(path, 'runtime'), 'runtime', False)
    with tarfile.open(path, 'r:gz') as bundle:
        bundle.extractall(work, filter='data')
    return work / 'runtime'


def signed_payload(source, work):
    builder = load(source, 'runtime')
    payload = download(source, work)
    check_payload(builder, builder.read_manifest(source), payload, False)
    return payload


def integrate(work, host, runtime, without_ios_physical, device):
    source, info = device
    if info.get('Main') or info.get('Replace'):
        # The frozen host builds outside the caller's go.work. Only change its
        # disposable module, never the checked-in dependency.
        subprocess.run(['go', 'mod', 'edit', '-replace', MODULE + '=' + str(source)], cwd=host,
                       env=dict(os.environ, GOWORK='off'), check=True)
        builder = load(source, 'runtime')
        supplied = os.environ.get('VILOX_DEVICE_RUNTIME')
        if supplied:
            payload = Path(supplied).expanduser().resolve(strict=True)
        else:
            payload = work / 'local-device'
            builder.build(payload, ROOT / '.toolchains/gradle-8.13/bin/gradle',
                          ROOT / 'third_party/scrcpy/build/scrcpy-server', without_ios_physical)
        check_payload(builder, builder.read_manifest(source), payload, without_ios_physical)
    else:
        payload = signed_payload(source, work)
    ignore = shutil.ignore_patterns('ios-physical') if without_ios_physical else None
    shutil.copytree(payload/'native',runtime/'native',ignore=ignore)
    shutil.copytree(payload/'templates/ios',runtime/'templates/ios')
    shutil.copy2(payload/'device-runtime.json',runtime/'device-runtime.json')
    return payload/'web/vilox-harmony.zip'


def check_payload(builder, expected, payload, without_ios_physical):
    builder.check_complete(payload)
    if not (payload / 'native/compliance/sbom.json').is_file():
        raise SystemExit('Device Runtime is missing the mobile dependency inventory')
    if json.loads((payload/'device-runtime.json').read_text()) != expected:
        raise SystemExit('Device Runtime version, native source or protocol differs from the Go dependency')
    if not without_ios_physical and not (payload/'native/ios-physical/vilox-physical.xctestrun').is_file():
        raise SystemExit('Physical iOS Runner is missing')


def verify_release_inputs(runtime, report):
    """Signing can be invoked separately on a candidate built under a different workspace."""
    source, info = select_device(release=True)
    listed = {(entry['name'], entry['version'], entry.get('moduleSum'))
              for entry in report['components'] if entry['kind'] == 'go-module'}
    for name, package in runtime_commands(source).items():
        binary = runtime / 'bin' / name
        build = json.loads(subprocess.check_output(['go', 'version', '-m', '-json', binary]))
        if package.startswith(MODULE + '/'):
            if build['Path'] != package:
                raise SystemExit('Unexpected Device command: ' + name)
            device = build['Main']
        else:
            device = next((dep for dep in build['Deps'] if dep['Path'] == MODULE), None)
        if (not device or device.get('Replace') or device['Version'] != info['Version']
                or not info.get('Sum') or device['Sum'] != info['Sum']):
            raise SystemExit('Compiled Device dependency differs from engine/go.mod: ' + name)
        for dep in build['Deps']:
            if dep['Path'] == SDK:
                if (dep.get('Replace') or {}).get('Path') != '..':
                    raise SystemExit('Compiled SDK must come from the product root')
            elif dep.get('Replace') or (dep['Path'], dep['Version'], dep['Sum']) not in listed:
                raise SystemExit('Compiled Go dependency differs from inventory: ' + dep['Path'])

    def files(root):
        return {path.relative_to(root) for folder in ('native', 'templates/ios')
                for path in (root / folder).rglob('*') if path.is_file()}

    with tempfile.TemporaryDirectory(prefix='vilox-release-device-') as tmp:
        signed = signed_payload(source, Path(tmp))
        expected = files(signed)
        if files(runtime) != expected:
            raise SystemExit('Device payload files differ from the signed Runtime')
        for path in expected | {Path('device-runtime.json'), Path('web/vilox-harmony.zip')}:
            if not filecmp.cmp(runtime / path, signed / path, shallow=False):
                raise SystemExit('Device payload differs from the signed Runtime: ' + str(path))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--check-source', action='store_true', help='check the pinned module before loading Device code')
    mode.add_argument('--verify-release', action='store_true')
    args = parser.parse_args()
    source, info = select_device(release=True)
    if args.verify_release:
        with tempfile.TemporaryDirectory(prefix='vilox-check-device-') as tmp:
            signed_payload(source, Path(tmp))
        print('Verified signed Device Runtime', info['Version'])
    else:
        print('Pinned Device module', info['Version'])
