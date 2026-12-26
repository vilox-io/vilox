"""Package the executor release selected by engine/go.mod or its local workspace."""
from pathlib import Path
import argparse
import base64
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
import release as vilox_release


def load(source, name):
    spec = importlib.util.spec_from_file_location('device_' + name, source / 'packaging' / (name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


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
    openssl_dir = str(Path(vilox_release.openssl3()).parent)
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


def integrate(work, host, runtime, without_ios_physical):
    source = device_root()
    module = 'github.com/vilox-io/vilox-device'
    info = json.loads(subprocess.check_output(['go','list','-m','-json',module], cwd=ROOT/'engine'))
    local = info.get('Main') or info.get('Replace')
    builder = load(source, 'runtime')
    expected = builder.read_manifest(source)
    if local:
        # The frozen host builds outside the caller's go.work. Only change its
        # disposable module, never the checked-in dependency.
        subprocess.run(['go','mod','edit','-replace',module + '=' + str(source)],cwd=host,check=True)
    supplied = os.environ.get('VILOX_DEVICE_RUNTIME')
    if supplied:
        if not local:
            raise SystemExit('Local Device Runtime requires an explicit local Go workspace')
        payload = Path(supplied).expanduser().resolve(strict=True)
    elif local:
        payload = work / 'local-device'
        builder.build(payload,ROOT/'.toolchains/gradle-8.13/bin/gradle',
                      ROOT/'third_party/scrcpy/build/scrcpy-server',without_ios_physical)
    else:
        payload = download(source, work)
    check_payload(builder, expected, payload, without_ios_physical)
    ignore = shutil.ignore_patterns('ios-physical') if without_ios_physical else None
    shutil.copytree(payload/'native',runtime/'native',ignore=ignore)
    shutil.copytree(payload/'templates/ios',runtime/'templates/ios')
    shutil.copy2(payload/'device-runtime.json',runtime/'device-runtime.json')
    return payload/'web/vilox-harmony.zip'


def check_payload(builder, expected, payload, without_ios_physical):
    builder.check_complete(payload)
    if json.loads((payload/'device-runtime.json').read_text()) != expected:
        raise SystemExit('Device Runtime version, native source or protocol differs from the Go dependency')
    if not without_ios_physical and not (payload/'native/ios-physical/vilox-physical.xctestrun').is_file():
        raise SystemExit('Physical iOS Runner is missing')


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--verify-release', action='store_true', required=True)
    parser.parse_args()
    source = device_root()
    builder = load(source, 'runtime')
    expected = builder.read_manifest(source)
    with tempfile.TemporaryDirectory(prefix='vilox-check-device-') as tmp:
        check_payload(builder, expected, download(source, Path(tmp)), False)
    print('Verified signed Device Runtime', expected['version'])
