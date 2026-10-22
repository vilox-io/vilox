#!/usr/bin/env python3
"""Explicit installation/removal of the per-user Engine; builds never invoke it."""
from pathlib import Path
import argparse
import json
import os
import plistlib
import re
import subprocess

from plugin import verify_runtime

LABEL = 'dev.vilox.studio'


def service_arguments(app, state):
    app = app.resolve(strict=True)
    with (app / 'Contents/Info.plist').open('rb') as stream:
        info = plistlib.load(stream)
    runtime = app / 'Contents/Resources/runtime'
    manifest = json.loads((runtime / 'manifest.json').read_text())
    if not re.fullmatch(r'[0-9]+\.[0-9]+\.[0-9]+', manifest.get('version', '')) or not re.fullmatch(r'[a-f0-9]{64}', manifest.get('sourceTreeSha256', '')) or not manifest.get('sourceStable') or manifest.get('sourceTreeSha256') != manifest.get('sourceAfterSha256'):
        raise ValueError('Invalid or unstable bundled runtime source identity')
    if info.get('CFBundleIdentifier') != LABEL or info.get('CFBundleShortVersionString') != manifest.get('version'):
        raise ValueError('App identity/version differs from its selected Engine runtime')
    # This verifies every file, including web/index.html and its assets, against
    # the same source-bound manifest as the bundled Engine, Worker and Mobile.
    verify_runtime(runtime, manifest)
    return [str(runtime / 'bin/viloxd'), '--state', str(state),
            '--node', str(runtime / 'node/bin/node'),
            '--worker', str(runtime / 'worker/dist/runner.js'),
            '--web-listen', '127.0.0.1:5123', '--web-assets', str(runtime / 'web'),
            '--scrcpy', str(runtime / 'native/scrcpy-server'),
            '--payload-manifest', str(runtime / 'manifest.json')]


def install(app):
    path = Path.home() / 'Library/LaunchAgents' / f'{LABEL}.plist'
    if path.exists() or path.is_symlink():
        raise SystemExit('Existing LaunchAgent found; explicitly uninstall it before replacing. Data is preserved.')
    state = Path.home() / 'Library/Application Support' / LABEL
    arguments = service_arguments(app, state)
    path.parent.mkdir(parents=True, exist_ok=True)
    state.mkdir(parents=True, exist_ok=True, mode=0o700)
    agent = {'Label': LABEL, 'ProgramArguments': arguments, 'RunAtLoad': True,
             'KeepAlive': {'SuccessfulExit': False}, 'ProcessType': 'Interactive', 'Umask': 63,
             'StandardOutPath': str(state / 'host.stdout.log'),
             'StandardErrorPath': str(state / 'host.stderr.log')}
    # Exclusive creation protects a concurrently installed user-owned Agent.
    with path.open('xb') as stream:
        plistlib.dump(agent, stream)
    path.chmod(0o600)
    subprocess.run(['launchctl', 'bootstrap', 'gui/' + str(os.getuid()), str(path)], check=True)
    print('Installed ' + LABEL + '. Existing device workflows are not imported.')


def uninstall():
    path = Path.home() / 'Library/LaunchAgents' / f'{LABEL}.plist'
    if path.exists():
        subprocess.run(['launchctl', 'bootout', 'gui/' + str(os.getuid()), str(path)], check=False)
        path.unlink()
    print('Removed only the LaunchAgent. App, Keychain items and system data are preserved.')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=['install', 'uninstall'])
    parser.add_argument('--app', type=Path)
    args = parser.parse_args()
    if args.action == 'uninstall':
        uninstall()
    elif args.app:
        install(args.app)
    else:
        parser.error('--app is required')


if __name__ == '__main__':
    main()
