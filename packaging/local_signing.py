"""Explicit local Apple signing; never selects a certificate or changes Keychain ACLs."""
from pathlib import Path
import argparse
import hashlib
import json
import os
import plistlib
import re
import stat
import subprocess
import sys

PRODUCT_ID = 'dev.vilox.studio'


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


def _sign(path, identity):
    path = Path(path).absolute()
    if not identity or path.is_symlink() or not path.exists():
        raise ValueError('An explicit signing identity and an owned, real candidate are required')
    # Studio and its local clients deliberately share one designated identity,
    # so a rebuild does not change the identity authorized for their Keychain items.
    subprocess.run(['codesign', '--force', '--sign', identity, '--identifier', PRODUCT_ID,
                    '--timestamp=none', str(path)], check=True)
    subprocess.run(['codesign', '--verify', '--strict', str(path)], check=True)
    result = subprocess.run(['codesign', '-d', '-r-', '--verbose=2', str(path)],
                            check=True, capture_output=True, text=True)
    output = result.stdout + result.stderr
    requirement = next((line for line in output.splitlines() if line.startswith('designated => ')), '')
    team = next((line.split('=', 1)[1] for line in output.splitlines() if line.startswith('TeamIdentifier=')), '')
    if not team or team == 'not set' or not requirement or 'cdhash ' in requirement:
        raise RuntimeError('A persistent certificate-backed signing identity is required')
    return {'path': str(path), 'teamIdentifier': team, 'designatedRequirement': requirement}


def sign_binaries(directory, identity):
    directory = Path(directory)
    paths = [directory / name for name in ('viloxd', 'vilox')]
    if (directory / 'vilox-dev-bridge').exists():
        paths.append(directory / 'vilox-dev-bridge')
    if not all(path.is_file() and not path.is_symlink() for path in paths):
        raise ValueError('Complete owned Vilox candidate binaries are required')
    require_idle(paths)
    receipts = [_sign(path, identity) for path in paths]
    if len({row['designatedRequirement'] for row in receipts}) != 1:
        raise RuntimeError('Studio local clients have different signing identities')
    for row, path in zip(receipts, paths):
        row['sha256'] = hashlib.sha256(path.read_bytes()).hexdigest()
    return receipts


def sign_app(app, identity):
    app = Path(app)
    with (app / 'Contents/Info.plist').open('rb') as stream:
        if plistlib.load(stream).get('CFBundleIdentifier') != PRODUCT_ID:
            raise ValueError('Exact Vilox Studio candidate application required')
    # Runtime binaries were signed before their immutable manifest was made.
    # Only seal the outer application here; do not rewrite the selected runtime.
    require_idle(directories=[app])
    result = _sign(app, identity)
    for name in ('viloxd', 'vilox'):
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
        require_idle([args.binaries / name for name in ('viloxd', 'vilox', 'vilox-dev-bridge')])
    else:
        if not args.identity:
            parser.error('--identity is required for signing')
        print(json.dumps(sign_binaries(args.binaries, args.identity), indent=2))
