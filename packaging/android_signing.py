#!/usr/bin/env python3
"""Resolve and verify the Vilox Android release signing identity."""
from dataclasses import dataclass
from pathlib import Path
import os
import re
import subprocess

ROOT = Path(__file__).resolve().parent.parent
DEFAULT_KEYSTORE = ROOT / '.toolchains/android/vilox-release.jks'
DEFAULT_PROPERTIES = ROOT / '.toolchains/android/signing.properties'


@dataclass(frozen=True)
class AndroidSigning:
    keystore: Path
    store_secret: str
    key_alias: str
    key_secret: str


def read_properties(path):
    values = {}
    if not path.is_file():
        return values
    for number, line in enumerate(path.read_text().splitlines(), 1):
        stripped = line.strip()
        if not stripped or stripped.startswith(('#', '!')):
            continue
        key, separator, value = stripped.partition('=')
        if not separator:
            raise SystemExit(f'{path}:{number}: expected key=value')
        values[key.strip()] = value.strip()
    return values


def absolute(path):
    path = Path(path).expanduser()
    return path if path.is_absolute() else (ROOT / path).resolve()


def resolve_android_signing():
    properties = read_properties(DEFAULT_PROPERTIES)
    keystore = absolute(os.environ.get('VILOX_ANDROID_KEYSTORE')
                        or properties.get('storeFile')
                        or DEFAULT_KEYSTORE)
    store_secret = os.environ.get('VILOX_ANDROID_KEYSTORE_PASSWORD') or properties.get('storePassword') or ''
    key_alias = os.environ.get('VILOX_ANDROID_KEY_ALIAS') or properties.get('keyAlias') or 'vilox'
    key_secret = os.environ.get('VILOX_ANDROID_KEY_PASSWORD') or properties.get('keyPassword') or store_secret
    missing = []
    if not keystore.is_file():
        missing.append(str(keystore))
    if not store_secret:
        missing.append('VILOX_ANDROID_KEYSTORE_PASSWORD')
    if not key_secret:
        missing.append('VILOX_ANDROID_KEY_PASSWORD')
    if missing:
        raise SystemExit(
            'Android executor release signing material is missing: ' + ', '.join(missing) +
            '. Run scripts/prepare-android-signing.py for this checkout, or provide ' +
            'VILOX_ANDROID_KEYSTORE and VILOX_ANDROID_KEYSTORE_PASSWORD.'
        )
    return AndroidSigning(keystore, store_secret, key_alias, key_secret)


def signing_environment(signing):
    return {
        'VILOX_ANDROID_KEYSTORE': str(signing.keystore),
        'VILOX_ANDROID_KEYSTORE_PASSWORD': signing.store_secret,
        'VILOX_ANDROID_KEY_ALIAS': signing.key_alias,
        'VILOX_ANDROID_KEY_PASSWORD': signing.key_secret,
    }


def android_sdk():
    for candidate in (os.environ.get('ANDROID_HOME'), os.environ.get('ANDROID_SDK_ROOT'),
                      Path.home() / 'Android/sdk', Path.home() / 'Library/Android/sdk'):
        if candidate and Path(candidate).is_dir():
            return Path(candidate)
    raise SystemExit('ANDROID_HOME is required to verify the Android executor signature')


def build_tool(name):
    sdk = android_sdk()
    versions = []
    for entry in (sdk / 'build-tools').iterdir():
        if (entry.is_dir() and re.fullmatch(r'[0-9]+(\.[0-9]+)*', entry.name)
                and (entry / name).is_file()):
            versions.append(entry)
    if not versions:
        raise SystemExit(f'Android build-tools {name} is required to verify the executor APK')
    newest = max(versions, key=lambda entry: tuple(int(part) for part in entry.name.split('.')))
    return newest / name


def keystore_sha256(signing):
    result = subprocess.run(
        ['keytool', '-list', '-v', '-keystore', str(signing.keystore),
         '-alias', signing.key_alias, '-storepass', signing.store_secret],
        capture_output=True, text=True)
    if result.returncode:
        raise SystemExit('Cannot read the Android signing certificate: ' + result.stderr.strip())
    match = re.search(r'SHA256:\s*([0-9A-Fa-f:]+)', result.stdout)
    if not match:
        raise SystemExit('Cannot read the Android signing certificate SHA-256 fingerprint')
    return match.group(1).replace(':', '').lower()


def verify_android_apk(signing, apk):
    apk = Path(apk)
    if not apk.is_file():
        raise SystemExit('Android executor APK is missing: ' + str(apk))
    result = subprocess.run([str(build_tool('apksigner')), 'verify', '--print-certs', str(apk)],
                            capture_output=True, text=True)
    if result.returncode:
        raise SystemExit('Android executor APK signature verification failed: '
                         + (result.stdout + result.stderr).strip())
    expected = keystore_sha256(signing)
    observed = re.findall(r'certificate SHA-256 digest:\s*([0-9A-Fa-f]+)', result.stdout)
    if not observed or any(digest.lower() != expected for digest in observed):
        raise SystemExit('Android executor APK is not signed by the configured Vilox release key')
    return expected
