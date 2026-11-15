"""Explicit local Apple signing; never selects a certificate or changes Keychain ACLs."""
from pathlib import Path
import argparse
import hashlib
import json
import os
import plistlib
import re
import shlex
import stat
import subprocess
import sys

PRODUCT_ID = 'dev.vilox.studio'


def signing_selection(identity=None, unsigned=False):
    if identity and unsigned:
        raise ValueError('Choose an explicit --sign-identity or --unsigned development candidate')
    if identity:
        if identity == '-' or not identity.strip():
            raise ValueError('--sign-identity requires a persistent certificate identity')
        return {'mode': 'certificate', 'source': 'explicit --sign-identity', 'identity': identity}
    return {'mode': 'unsigned', 'source': 'explicit --unsigned' if unsigned else 'development API default'}


def signature(path, *, verify=True):
    """Read embedded identity; candidates must also pass signature verification."""
    path = Path(path).absolute()
    if path.is_symlink() or not path.exists():
        raise ValueError('A real existing code-signature subject is required: ' + str(path))
    if sys.platform != 'darwin':
        return {'path': str(path), 'mode': 'unsigned', 'signature': 'not-applicable'}
    result = subprocess.run(['codesign', '-d', '-r-', '--verbose=2', str(path)],
                            capture_output=True, text=True)
    output = result.stdout + result.stderr
    if result.returncode:
        if result.returncode == 1 and 'code object is not signed at all' in output:
            return {'path': str(path), 'mode': 'unsigned'}
        raise subprocess.CalledProcessError(result.returncode, result.args,
                                            output=result.stdout, stderr=result.stderr)
    if verify:
        subprocess.run(['codesign', '--verify', '--strict', str(path)], check=True)
    fields = dict(line.split('=', 1) for line in output.splitlines()
                  if line.startswith(('Identifier=', 'TeamIdentifier=')))
    requirement = next((line for line in output.splitlines() if line.startswith('designated => ')), '')
    team = fields.get('TeamIdentifier', '')
    if 'Signature=adhoc' in output:
        return {'path': str(path), 'mode': 'unsigned', 'signature': 'ad-hoc'}
    if (fields.get('Identifier') != PRODUCT_ID or not team or team == 'not set'
            or not requirement or 'cdhash ' in requirement):
        raise RuntimeError('Cannot establish persistent Vilox signing identity: ' + str(path))
    return {'path': str(path), 'mode': 'certificate', 'teamIdentifier': team,
            'designatedRequirement': requirement}


def verify_binaries(directory, selection=None):
    directory = Path(directory)
    paths = [directory / name for name in ('vilox-engine', 'vilox')]
    if (directory / 'vilox-ios-webinspector').exists():
        paths.append(directory / 'vilox-ios-webinspector')
    if (directory / 'vilox-ui-bridge').exists():
        paths.append(directory / 'vilox-ui-bridge')
    receipts = [signature(path) for path in paths]
    modes = {row['mode'] for row in receipts}
    if len(modes) != 1 or selection and modes != {selection['mode']}:
        raise RuntimeError('Engine and CLI do not match the selected signing mode')
    result = {'mode': receipts[0]['mode'], 'path': str(paths[0].absolute()),
              'paths': [str(path.absolute()) for path in paths]}
    if result['mode'] == 'certificate':
        identities = {(row['teamIdentifier'], row['designatedRequirement']) for row in receipts}
        if len(identities) != 1:
            raise RuntimeError('Engine and CLI have different signing identities')
        result.update(teamIdentifier=receipts[0]['teamIdentifier'],
                      designatedRequirement=receipts[0]['designatedRequirement'])
    if selection:
        result.update({key: selection[key] for key in ('source', 'identity') if key in selection})
    return result


def runtime_signing(runtime):
    runtime = Path(runtime)
    path = runtime / 'local-signing.json'
    if path.is_symlink() or not path.is_file():
        raise ValueError('Runtime signing provenance local-signing.json is required as a real file')
    selection = json.loads(path.read_text())
    if not isinstance(selection, dict):
        raise RuntimeError('Runtime signing provenance must be an object')
    expected = signing_selection(selection.get('identity'), selection.get('source') == 'explicit --unsigned')
    fields = set(expected) | ({'teamIdentifier', 'designatedRequirement'} if expected['mode'] == 'certificate' else set())
    if set(selection) != fields or any(selection.get(key) != value for key, value in expected.items()):
        raise RuntimeError('Runtime signing provenance is not an explicit selection')
    actual = verify_binaries(runtime / 'bin', selection)
    if any(actual.get(key) != value for key, value in selection.items()):
        raise RuntimeError('Runtime signing provenance differs from its embedded signatures')
    return actual


def require_signature_update(candidate, previous):
    """A certificate-backed local client can only be replaced by its identity."""
    if sys.platform != 'darwin':
        return
    for path in dict.fromkeys(Path(value).absolute() for value in previous):
        if not path.exists() and not path.is_symlink():
            continue
        # A broken installed bundle still supplies its old privacy identity.
        # Requiring its resource seal to be intact would prevent repairing it;
        # every candidate is verified against that requirement below.
        old = signature(path, verify=False)
        if old['mode'] != 'certificate':
            continue
        if candidate['mode'] != 'certificate':
            raise RuntimeError('Refusing unsigned replacement of certificate-backed Vilox: ' + str(path))
        try:
            for subject in candidate.get('paths', [candidate['path']]):
                subprocess.run(['codesign', '--verify', '--strict', '-R',
                                '=' + old['designatedRequirement'].removeprefix('designated => '),
                                subject], check=True)
        except subprocess.CalledProcessError as error:
            raise RuntimeError('Candidate does not satisfy the existing Vilox signing requirement: ' + str(path)) from error


def require_local_update(candidate):
    if sys.platform != 'darwin':
        return
    import pwd
    home = Path(pwd.getpwuid(os.getuid()).pw_dir)
    root = home / 'Library/Application Support/dev.vilox.runtime'
    previous = [root / 'Vilox Engine']
    active = root / 'active.json'
    if active.exists():
        record = json.loads(active.read_text())
        expected = root / 'versions' / (record['version'] + '-' + record['installationId']) / 'manifest.json'
        if (not record['installationId'] or Path(record['manifest']) != expected
                or expected != expected.resolve(strict=True)):
            raise RuntimeError('Cannot establish installed runtime signing subjects')
        previous.extend(expected.parent / 'bin' / name for name in ('vilox-engine', 'vilox'))
    require_signature_update(candidate, previous)


def cli_signing_subject(destination):
    """Follow only the exact wrapper format owned by install-cli."""
    destination = Path(destination)
    with destination.open('rb') as stream:
        wrapper = stream.read(len(b'#!/bin/sh\nexec ')) == b'#!/bin/sh\nexec '
    if not wrapper:
        return destination
    lines = destination.read_text().splitlines()
    command = shlex.split(lines[1]) if len(lines) == 2 else []
    if len(command) != 3 or command[0] != 'exec' or command[2] != '$@' or not Path(command[1]).is_absolute():
        raise RuntimeError('Cannot establish the existing Vilox CLI wrapper signing subject')
    return Path(command[1])


def _mapped_files(raw):
    """Parse the system lsof NUL field format, never its display columns."""
    if not raw or not raw.endswith(b'\0\n'):
        raise RuntimeError('Incomplete running executable inventory')
    result, current, pid = [], {}, None

    def finish():
        if not current:
            return
        if set(current) != {'f', 'D', 'i', 'n'} or current['f'] != b'txt' or pid is None:
            raise RuntimeError('Incomplete running executable inventory')
        try:
            device = int(current['D'], 16)
            inode = int(current['i'], 10)
        except ValueError as error:
            raise RuntimeError('Invalid running executable file identity') from error
        if device <= 0 or inode <= 0 or not current['n'].startswith(b'/'):
            raise RuntimeError('Invalid running executable file identity')
        # lsof may escape non-printable filename bytes, even in NUL mode.
        # Match both the literal and decoded name; the kernel inode is checked too.
        escaped = re.compile(rb'\\x([0-9a-fA-F]{2})|\\([bfrnt\\])|\^([@-\x5f?])')
        def decode(match):
            if match[1] is not None:
                return bytes([int(match[1], 16)])
            if match[2] is not None:
                return {b'b': b'\b', b'f': b'\f', b'r': b'\r', b'n': b'\n', b't': b'\t', b'\\': b'\\'}[match[2]]
            return bytes([127 if match[3] == b'?' else match[3][0] ^ 64])
        names = {current['n'], escaped.sub(decode, current['n'])}
        paths = set()
        for name in names:
            paths.add(Path(os.fsdecode(name)).resolve())
            if name.endswith(b' (deleted)'):
                paths.add(Path(os.fsdecode(name[:-10])).resolve())
        result.append((pid, paths, (device, inode)))

    for field in raw.split(b'\0'):
        field = field.lstrip(b'\n')
        if not field:
            continue
        kind, value = chr(field[0]), field[1:]
        if kind in {'p', 'f'}:
            finish()
            current = {}
        if kind == 'p':
            if not value.isdigit() or int(value) <= 0:
                raise RuntimeError('Invalid running executable process identity')
            pid = int(value)
        elif kind in {'f', 'D', 'i', 'n'} and kind not in current:
            current[kind] = value
        else:
            raise RuntimeError('Invalid running executable inventory field')
    finish()
    if not result:
        raise RuntimeError('Empty running executable inventory')
    return result


def require_idle(paths=(), directories=()):
    """Reject mapped candidate files before any overwrite, signing or target clean.

    A candidate must remain unlaunched between this check and its promotion.
    This is a read-only gate, not permission to stop a process or alter a service.
    """
    if sys.platform != 'darwin':
        raise RuntimeError('Running executable verification requires macOS')
    roots, candidates = set(), set()
    for value in directories:
        directory = Path(value).absolute()
        if directory.is_symlink():
            raise ValueError('Candidate directory must not be a symlink')
        roots.add(directory.resolve())
        if directory.exists():
            def fail_walk(error):
                raise error
            for folder, dirs, files in os.walk(directory, followlinks=False, onerror=fail_walk):
                dirs[:] = [name for name in dirs if not (Path(folder) / name).is_symlink()]
                for name in files:
                    path = Path(folder) / name
                    if not path.is_symlink():
                        candidates.add(path.resolve())
    for value in paths:
        path = Path(value).absolute()
        if path.is_symlink():
            raise ValueError('Candidate executable must not be a symlink')
        candidates.add(path.resolve())
    identities = {}
    for path in candidates:
        try:
            info = path.stat()
        except FileNotFoundError:
            identities[path] = None
            continue
        if not stat.S_ISREG(info.st_mode):
            raise ValueError('Candidate executable must be a regular file')
        identities[path] = (info.st_dev, info.st_ino)
    try:
        inventory = subprocess.run(['/usr/sbin/lsof', '-nP', '-F0pfDin', '-d', 'txt'],
                                   capture_output=True, timeout=15, check=True)
    except (OSError, subprocess.SubprocessError) as error:
        raise RuntimeError('Cannot verify that candidate executables are idle') from error
    if inventory.stderr:
        raise RuntimeError('Running executable inventory is incomplete; no files may be changed')
    mapped = _mapped_files(inventory.stdout)
    file_ids = {identity for identity in identities.values() if identity is not None}
    for pid, names, identity in mapped:
        if identity in file_ids or any(name in candidates or any(name.is_relative_to(root) for root in roots)
                                       for name in names):
            raise RuntimeError(f'Candidate is in use by process {pid}; no files may be changed')
    # A concurrent replacement invalidates the identity checked above.
    for path, identity in identities.items():
        try:
            info = path.stat()
            after = (info.st_dev, info.st_ino)
        except FileNotFoundError:
            after = None
        if after != identity:
            raise RuntimeError('Candidate changed during running executable verification')


def _sign(path, identity, entitlements=None):
    path = Path(path).absolute()
    if not identity or path.is_symlink() or not path.exists():
        raise ValueError('An explicit signing identity and an owned, real candidate are required')
    # Keep the product's explicit Apple identity stable across local rebuilds.
    command = ['codesign', '--force', '--sign', identity, '--identifier', PRODUCT_ID, '--timestamp=none']
    if entitlements is not None:
        import tempfile
        with tempfile.TemporaryDirectory(prefix='vilox-host-signing-') as temporary:
            manifest = Path(temporary) / 'host.entitlements'
            manifest.write_bytes(plistlib.dumps(entitlements))
            subprocess.run(command + ['--entitlements', str(manifest), str(path)], check=True)
    else:
        subprocess.run(command + [str(path)], check=True)
    result = signature(path)
    if result['mode'] != 'certificate':
        raise RuntimeError('A persistent certificate-backed signing identity is required')
    return result


def sign_binaries(directory, identity):
    directory = Path(directory)
    paths = [directory / name for name in ('vilox-engine', 'vilox')]
    if (directory / 'vilox-ios-webinspector').exists():
        paths.append(directory / 'vilox-ios-webinspector')
    if (directory / 'vilox-ui-bridge').exists():
        paths.append(directory / 'vilox-ui-bridge')
    if not all(path.is_file() and not path.is_symlink() for path in paths):
        raise ValueError('Complete owned Vilox candidate binaries are required')
    require_idle(paths)
    receipts = [_sign(path, identity) for path in paths]
    if len({row['designatedRequirement'] for row in receipts}) != 1:
        raise RuntimeError('Studio local clients have different signing identities')
    for row, path in zip(receipts, paths):
        row['sha256'] = hashlib.sha256(path.read_bytes()).hexdigest()
    return receipts


def sign_app(app, identity, *, entitlements=None):
    app = Path(app)
    with (app / 'Contents/Info.plist').open('rb') as stream:
        if plistlib.load(stream).get('CFBundleIdentifier') != PRODUCT_ID:
            raise ValueError('Exact Vilox Studio candidate application required')
    # Runtime binaries were signed before their immutable manifest was made.
    # Only seal the outer application here; do not rewrite the selected runtime.
    runtime = runtime_signing(app / 'Contents/Resources/runtime')
    if runtime['mode'] != 'certificate':
        raise RuntimeError('Certificate-signed Studio requires the same signed Engine and CLI')
    require_idle(directories=[app])
    result = _sign(app, identity, entitlements)
    for name in ('vilox-engine', 'vilox'):
        binary = app / 'Contents/Resources/runtime/bin' / name
        subprocess.run(['codesign', '--verify', '--strict', '-R',
                        '=' + result['designatedRequirement'].removeprefix('designated => '), str(binary)], check=True)
    subprocess.run(['codesign', '--verify', '--deep', '--strict', str(app)], check=True)
    return result


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--identity')
    parser.add_argument('--check-idle', action='store_true', help='read-only gate before rebuilding these binaries')
    parser.add_argument('--binaries', type=Path, required=True,
                        help='idle candidate directory, never the directory of a running Engine')
    args = parser.parse_args()
    if args.check_idle:
        if args.identity:
            parser.error('--check-idle does not sign or accept --identity')
        require_idle([args.binaries / name for name in ('vilox-engine', 'vilox', 'vilox-ui-bridge')])
    else:
        if not args.identity:
            parser.error('--identity is required for signing')
        print(json.dumps(sign_binaries(args.binaries, args.identity), indent=2))
