#!/usr/bin/env python3
"""Brand the XCTest execution component and verify its actual App Group signature.

The authored ViloxAgent.app embeds the VPN extension. This script never embeds
an extension in Xcode's wrapper and never selects a certificate/profile itself.
"""
from pathlib import Path
import argparse
import datetime
import os
import plistlib
import re
import shutil
import subprocess
import tempfile

DISPLAY_NAME = 'Vilox Automation'
RUNNER_ID = 'dev.vilox.automation.xctrunner'
APP_GROUP = 'group.dev.vilox.agent'
p = argparse.ArgumentParser()
p.add_argument('--products', required=True)
p.add_argument('--check-only', action='store_true')
p.add_argument('--signing-identity', default=os.environ.get('VILOX_RUNNER_SIGNING_IDENTITY'))
p.add_argument('--runner-profile', default=os.environ.get('VILOX_RUNNER_PROFILE'))
args = p.parse_args()
products = Path(args.products).resolve()
runner = products / 'ViloxAutomation-Runner.app'
assets = runner / 'PlugIns' / 'ViloxAutomation.xctest'
unsigned = os.environ.get('CODE_SIGNING_ALLOWED') == 'NO'
simulator_adhoc = not unsigned and os.environ.get('PLATFORM_NAME') == 'iphonesimulator'
if simulator_adhoc and (os.environ.get('CODE_SIGN_IDENTITY') != '-'
                        or args.signing_identity not in (None, '-') or args.runner_profile):
    raise SystemExit('Simulator Runner branding requires the explicit local ad-hoc identity "-" and no phone profile')

def read(bundle):
    return plistlib.loads((bundle / 'Info.plist').read_bytes())

def actual_entitlements(bundle):
    result = subprocess.run(['codesign', '-d', '--entitlements', ':-', str(bundle)], capture_output=True, check=True)
    return plistlib.loads(result.stdout) if result.stdout.strip() else {}

def code_type(bundle, expected):
    executable = bundle / read(bundle)['CFBundleExecutable']
    headers = subprocess.run(['xcrun', 'otool', '-hv', str(executable)],
                             capture_output=True, text=True, check=True).stdout
    types = {line.split()[4] for line in headers.splitlines() if line.startswith('MH_MAGIC')}
    if types != {expected}:
        raise SystemExit('XCTest wrapper/loadable bundle Mach-O role differs: ' + str(bundle))

def test_code(bundle):
    test = bundle / 'PlugIns' / 'ViloxAutomation.xctest'
    if read(test).get('CFBundleIdentifier') != 'dev.vilox.automation':
        raise SystemExit('XCTest loadable bundle identity differs')
    code_type(test, 'BUNDLE')
    if (test / 'embedded.mobileprovision').exists():
        raise SystemExit('XCTest loadable code must not carry a process provisioning profile')
    return test

def sign_test_code(bundle, identity):
    # The Runner process owns App Group access. Its loaded MH_BUNDLE receives
    # a code signature from the same identity, without process entitlements.
    test = test_code(bundle)
    subprocess.run(['codesign', '--force', '--sign', identity, '--timestamp=none', str(test)],
                   check=True, capture_output=True)
    if actual_entitlements(test):
        raise SystemExit('XCTest loadable code must not claim process entitlements')

def profile(path):
    result = subprocess.run(['security', 'cms', '-D', '-i', str(path)], capture_output=True, check=True)
    value = plistlib.loads(result.stdout)
    entitlements = value.get('Entitlements', {})
    app_id = entitlements.get('application-identifier', '')
    teams = value.get('TeamIdentifier', [])
    if len(teams) != 1 or app_id != teams[0] + '.' + RUNNER_ID:
        raise SystemExit('Runner App Group requires the explicit wrapper App ID and one actual profile Team')
    if APP_GROUP not in entitlements.get('com.apple.security.application-groups', []):
        raise SystemExit('Runner profile does not authorize group.dev.vilox.agent')
    if value['ExpirationDate'].replace(tzinfo=datetime.timezone.utc) <= datetime.datetime.now(datetime.timezone.utc):
        raise SystemExit('Runner profile has expired')
    return value

def checked(bundle):
    info = read(bundle)
    code_type(bundle, 'EXECUTE')
    test = test_code(bundle)
    if (info.get('CFBundleIdentifier') != RUNNER_ID or info.get('CFBundleDisplayName') != DISPLAY_NAME
            or info.get('CFBundleName') != DISPLAY_NAME):
        raise SystemExit('Runner product identity/display name does not identify the automation component')
    if not info.get('CFBundleIcons', {}).get('CFBundlePrimaryIcon') or not list(bundle.glob('AppIcon*.png')) or not (bundle / 'Assets.car').is_file():
        raise SystemExit('Runner execution component is missing its compiled icon')
    if list(bundle.glob('PlugIns/*.appex')):
        raise SystemExit('A VPN extension belongs in the authored Agent app, never the XCTest wrapper')
    if not unsigned and actual_entitlements(test):
        raise SystemExit('XCTest loadable code must not claim process entitlements')
    if simulator_adhoc:
        if info.get('CFBundleSupportedPlatforms') != ['iPhoneSimulator'] or info.get('DTPlatformName') != 'iphonesimulator':
            raise SystemExit('Simulator ad-hoc branding cannot sign an iPhoneOS product')
        build = subprocess.run(['xcrun', 'vtool', '-show-build', str(bundle / info['CFBundleExecutable'])],
                               capture_output=True, text=True, check=True)
        platforms = re.findall(r'^\s*platform\s+(\S+)', build.stdout, re.MULTILINE)
        if not platforms or any(value != 'IOSSIMULATOR' for value in platforms):
            raise SystemExit('Runner Mach-O slices are not all iOS simulator products')
        signature = subprocess.run(['codesign', '-dvv', str(bundle)],
                                   capture_output=True, text=True, check=True)
        if 'Signature=adhoc' not in signature.stderr or (bundle / 'embedded.mobileprovision').exists():
            raise SystemExit('Simulator Runner must have a complete ad-hoc signature without a phone profile')
        test_signature = subprocess.run(['codesign', '-dvv', str(test)],
                                        capture_output=True, text=True, check=True)
        if 'Signature=adhoc' not in test_signature.stderr:
            raise SystemExit('Simulator XCTest loadable code must use the same ad-hoc signing mode')
        if actual_entitlements(bundle).get('com.apple.security.application-groups') != [APP_GROUP]:
            raise SystemExit('Actual simulator Runner executable lacks its exact App Group entitlement')
        subprocess.run(['codesign', '--verify', '--deep', '--strict', str(bundle)], check=True, capture_output=True)
    elif not unsigned:
        entitlement = actual_entitlements(bundle)
        authorized = profile(bundle / 'embedded.mobileprovision')
        if entitlement.get('com.apple.security.application-groups') != [APP_GROUP]:
            raise SystemExit('Actual Runner executable lacks its exact App Group entitlement')
        if entitlement.get('application-identifier') != authorized['Entitlements']['application-identifier']:
            raise SystemExit('Runner executable App ID differs from its embedded profile')
        if entitlement.get('com.apple.developer.team-identifier') != authorized['TeamIdentifier'][0]:
            raise SystemExit('Runner executable Team differs from its embedded profile')
        with tempfile.TemporaryDirectory(prefix='vilox-runner-signature-') as temporary:
            prefix = str(Path(temporary) / 'certificate')
            subprocess.run(['codesign', '-d', '--extract-certificates=' + prefix, str(bundle)], check=True, capture_output=True)
            leaf = Path(prefix + '0').read_bytes()
            if leaf not in authorized.get('DeveloperCertificates', []):
                raise SystemExit('Actual Runner signing certificate is not authorized by its embedded profile')
            test_prefix = str(Path(temporary) / 'test-certificate')
            subprocess.run(['codesign', '-d', '--extract-certificates=' + test_prefix, str(test)], check=True, capture_output=True)
            if Path(test_prefix + '0').read_bytes() != leaf:
                raise SystemExit('XCTest loadable code and Runner must use the same signing certificate')
        subprocess.run(['codesign', '--verify', '--deep', '--strict', str(bundle)], check=True, capture_output=True)
    return info

if args.check_only:
    checked(runner)
    print('Verified actual XCTest wrapper identity, branding, layout and signing mode')
    raise SystemExit(0)
if not runner.is_dir() or not assets.is_dir():
    raise SystemExit('The generated Runner and embedded UI-test bundle must exist')
if read(runner).get('CFBundleIdentifier') != RUNNER_ID:
    raise SystemExit('Refusing to brand a different Runner')
source = read(assets)
icons = sorted(assets.glob('AppIcon*.png'))
if not icons or not (assets / 'Assets.car').is_file() or not source.get('CFBundleIcons'):
    raise SystemExit('Compiled approved icon is missing from the UI-test bundle')
if not unsigned and not simulator_adhoc and (not args.signing_identity or not args.runner_profile):
    raise SystemExit('Signed Runner branding requires explicit --signing-identity and --runner-profile (or VILOX_RUNNER_*); no template/macOS identity is reused')

with tempfile.TemporaryDirectory(prefix='.vilox-runner-brand-', dir=products) as directory:
    staging = Path(directory)
    candidate = staging / runner.name
    shutil.copytree(runner, candidate, symlinks=True)
    info = read(candidate)
    info['CFBundleDisplayName'] = DISPLAY_NAME
    info['CFBundleName'] = DISPLAY_NAME
    info['CFBundleShortVersionString'] = source['CFBundleShortVersionString']
    info['CFBundleVersion'] = source['CFBundleVersion']
    for key in ['CFBundleIcons', 'CFBundleIcons~ipad']:
        if key in source:
            info[key] = source[key]
    for icon in icons:
        shutil.copyfile(icon, candidate / icon.name)
    shutil.copyfile(assets / 'Assets.car', candidate / 'Assets.car')
    (candidate / 'Info.plist').write_bytes(plistlib.dumps(info, fmt=plistlib.FMT_BINARY))
    if unsigned:
        # SDK templates can carry Apple's signature; this compile-only product
        # must not retain it as if the user had signed the changed wrapper.
        signature = subprocess.run(['codesign', '-d', str(candidate)], capture_output=True)
        if signature.returncode == 0:
            subprocess.run(['codesign', '--remove-signature', str(candidate)], check=True, capture_output=True)
    elif simulator_adhoc:
        sign_test_code(candidate, '-')
        old = actual_entitlements(runner)
        old['com.apple.security.application-groups'] = [APP_GROUP]
        entitlement_path = staging / 'wrapper.entitlements'
        entitlement_path.write_bytes(plistlib.dumps(old))
        subprocess.run(['codesign', '--force', '--sign', '-', '--entitlements', str(entitlement_path),
                        str(candidate)], check=True, capture_output=True)
    else:
        sign_test_code(candidate, args.signing_identity)
        authorized = profile(Path(args.runner_profile).resolve())
        old = actual_entitlements(runner)
        old['application-identifier'] = authorized['Entitlements']['application-identifier']
        old['com.apple.developer.team-identifier'] = authorized['TeamIdentifier'][0]
        old['com.apple.security.application-groups'] = [APP_GROUP]
        if 'get-task-allow' in authorized['Entitlements']:
            old['get-task-allow'] = authorized['Entitlements']['get-task-allow']
        entitlement_path = staging / 'wrapper.entitlements'
        entitlement_path.write_bytes(plistlib.dumps(old))
        shutil.copyfile(args.runner_profile, candidate / 'embedded.mobileprovision')
        subprocess.run(['codesign', '--force', '--sign', args.signing_identity, '--entitlements', str(entitlement_path), str(candidate)], check=True, capture_output=True)
    checked(candidate)
    backup = staging / 'original.app'
    runner.rename(backup)
    try:
        candidate.rename(runner)
    except BaseException:
        backup.rename(runner)
        raise
checked(runner)
print('Vilox Automation wrapper verified; authored Vilox Agent remains the sole VPN containing app')
