#!/usr/bin/env python3
"""Create or inspect the local Vilox Android release signing identity."""
from pathlib import Path
import argparse
import json
import os
import re
import secrets
import subprocess

ROOT = Path(__file__).resolve().parent.parent
DEFAULT_KEYSTORE = ROOT / '.toolchains/android/vilox-release.jks'
DEFAULT_PROPERTIES = ROOT / '.toolchains/android/signing.properties'
DEFAULT_DNAME = 'CN=Vilox Device Executor, OU=Device Automation, O=Vilox, C=US'


def fingerprint(keystore, alias, store_secret):
    result = subprocess.run(
        ['keytool', '-list', '-v', '-keystore', str(keystore),
         '-alias', alias, '-storepass', store_secret],
        capture_output=True, text=True)
    if result.returncode:
        raise SystemExit('Cannot read the Android signing identity: ' + result.stderr.strip())
    match = re.search(r'SHA256:\s*([0-9A-Fa-f:]+)', result.stdout)
    if not match:
        raise SystemExit('Cannot read the Android signing certificate SHA-256 fingerprint')
    return match.group(1).replace(':', '').lower()


def read_properties(path):
    values = {}
    for line in path.read_text().splitlines():
        stripped = line.strip()
        if not stripped or stripped.startswith(('#', '!')):
            continue
        key, separator, value = stripped.partition('=')
        if not separator:
            raise SystemExit(f'{path}: expected key=value')
        values[key.strip()] = value.strip()
    return values


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--keystore', type=Path, default=DEFAULT_KEYSTORE)
    parser.add_argument('--properties', type=Path, default=DEFAULT_PROPERTIES)
    parser.add_argument('--alias', default='vilox')
    parser.add_argument('--dname', default=DEFAULT_DNAME)
    args = parser.parse_args()

    keystore = args.keystore.expanduser()
    properties = args.properties.expanduser()
    if keystore.exists():
        if not properties.is_file():
            raise SystemExit('The Android keystore exists but its password file is missing; restore both or move them away together')
        values = read_properties(properties)
        sha256 = fingerprint(keystore, values.get('keyAlias', args.alias),
                             values.get('storePassword', ''))
        print(json.dumps({'created': False, 'keystore': str(keystore), 'alias': values.get('keyAlias', args.alias),
                          'sha256': sha256, 'next': 'back up both files; they are the Android update identity'}, indent=2))
        return
    if properties.exists():
        raise SystemExit('The Android signing properties exist without their keystore; restore both or move them away together')

    keystore.parent.mkdir(parents=True, exist_ok=True)
    properties.parent.mkdir(parents=True, exist_ok=True)
    store_secret = secrets.token_urlsafe(36)
    command = ['keytool', '-genkeypair', '-keystore', str(keystore), '-storetype', 'PKCS12',
               '-alias', args.alias, '-keyalg', 'RSA', '-keysize', '4096', '-validity', '10000',
               '-dname', args.dname, '-sigalg', 'SHA256withRSA',
               '-storepass', store_secret, '-keypass', store_secret]
    subprocess.run(command, check=True)
    previous = os.umask(0o077)
    try:
        keystore.chmod(0o600)
        properties.write_text(
            'storeFile=' + str(keystore.resolve()) + '\n' +
            'storePassword=' + store_secret + '\n' +
            'keyAlias=' + args.alias + '\n' +
            'keyPassword=' + store_secret + '\n')
    finally:
        os.umask(previous)
    sha256 = fingerprint(keystore, args.alias, store_secret)
    print(json.dumps({'created': True, 'keystore': str(keystore), 'alias': args.alias,
                      'sha256': sha256,
                      'next': 'back up both files and add the keystore base64 plus passwords to the release secrets'}, indent=2))


if __name__ == '__main__':
    main()
