#!/usr/bin/env python3
"""Brand the XCTest execution component and verify its actual wrapper signature."""
from pathlib import Path
import argparse
import json
import datetime
import os
import plistlib
import re
import shutil
import subprocess
import tempfile
import time

DISPLAY_NAME = 'Vilox Agent'
RUNNER_ID = 'dev.vilox.automation.xctrunner'
APP_ID_PATTERN = re.compile(r'^[A-Za-z][A-Za-z0-9_-]*(\.[A-Za-z0-9_-]+)+$')
p = argparse.ArgumentParser()
p.add_argument('--products')
p.add_argument('--check-only', action='store_true')
p.add_argument('--resign-only', action='store_true')
p.add_argument('--device-udid', default=os.environ.get('VILOX_DEVICE_UDID'))
p.add_argument('--signing-identity', default=os.environ.get('VILOX_RUNNER_SIGNING_IDENTITY'))
p.add_argument('--runner-profile', default=os.environ.get('VILOX_RUNNER_PROFILE'))
p.add_argument('--print-runner-bundle-id', action='store_true')
p.add_argument('--expected-runner-bundle-id', default=os.environ.get('VILOX_RUNNER_BUNDLE_ID'))
args = p.parse_args()
if not args.print_runner_bundle_id and not args.products:
    raise SystemExit('IOS_SIGNING_RUNNER_PRODUCT_MISSING')
products = Path(args.products).resolve() if args.products else None
runner = products / 'ViloxAutomation-Runner.app' if products else None
assets = runner / 'PlugIns' / 'ViloxAutomation.xctest' if runner else None
# Explicit runner signing material means this build is signed even when the
# xcodebuild preflight was bypassed with CODE_SIGNING_ALLOWED=NO: iphoneos
# targets otherwise demand a locally registered profile before compiling,
# while the only signing decision Vilox accepts is the explicit post-build
# re-signing below. `unsigned` remains the compile-only product where no
# signing material was provided at all.
manual_signing = args.signing_identity not in (None, '-') and args.runner_profile
unsigned = os.environ.get('CODE_SIGNING_ALLOWED') == 'NO' and not manual_signing
simulator_adhoc = not unsigned and os.environ.get('PLATFORM_NAME') == 'iphonesimulator'
if simulator_adhoc and (os.environ.get('CODE_SIGN_IDENTITY') != '-'
                        or args.signing_identity not in (None, '-') or args.runner_profile):
    raise SystemExit('Simulator Runner branding requires the explicit local ad-hoc identity "-" and no phone profile')
if os.environ.get('PLATFORM_NAME') == 'iphonesimulator' and manual_signing:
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
    # The loaded MH_BUNDLE receives a code signature from the same identity,
    # without process entitlements.
    test = test_code(bundle)
    subprocess.run(['codesign', '--force', '--sign', identity, '--timestamp=none', str(test)],
                   check=True, capture_output=True)
    if actual_entitlements(test):
        raise SystemExit('XCTest loadable code must not claim process entitlements')

def profile(path, device_udid=None):
    result = subprocess.run(['security', 'cms', '-D', '-i', str(path)], capture_output=True, check=True)
    value = plistlib.loads(result.stdout)
    entitlements = value.get('Entitlements', {})
    app_id = entitlements.get('application-identifier', '')
    teams = value.get('TeamIdentifier', [])
    # Runtime and packaged physical signing both require an exact Runner App
    # ID. A wildcard depends on a broader online trust path and is not a
    # deliberate authorization of this execution component.
    if len(teams) != 1:
        raise SystemExit('IOS_SIGNING_PROFILE_TEAM_INVALID')
    if not app_id.startswith(teams[0] + '.') or app_id == teams[0] + '.' or '*' in app_id:
        raise SystemExit('IOS_SIGNING_PROFILE_APP_ID_MISMATCH')
    if value['ExpirationDate'].replace(tzinfo=datetime.timezone.utc) <= datetime.datetime.now(datetime.timezone.utc):
        raise SystemExit('IOS_SIGNING_PROFILE_EXPIRED')
    if device_udid is not None and device_udid not in value.get('ProvisionedDevices', []):
        raise SystemExit('IOS_SIGNING_PROFILE_DEVICE_NOT_COVERED')
    return value

def profile_app_id(authorized):
    """The exact App ID the Runner process must claim for this profile."""
    app_id = authorized['Entitlements']['application-identifier']
    return app_id


def runner_app_id(authorized):
    """The exact bundle identity this profile authorizes for the Runner."""
    app_id = profile_app_id(authorized)
    team = authorized['TeamIdentifier'][0]
    if not app_id.startswith(team + '.') or '*' in app_id:
        raise SystemExit('IOS_SIGNING_PROFILE_APP_ID_MISMATCH')
    bundle_id = app_id[len(team) + 1:]
    if len(bundle_id) > 255 or not APP_ID_PATTERN.fullmatch(bundle_id):
        raise SystemExit('IOS_SIGNING_PROFILE_APP_ID_MISMATCH')
    return bundle_id


def print_runner_bundle_id(runner_profile, device_udid=None):
    authorized = profile(Path(runner_profile).resolve(), device_udid)
    print(runner_app_id(authorized))


def set_runner_bundle_id(bundle, bundle_id):
    info = read(bundle)
    info['CFBundleIdentifier'] = bundle_id
    (bundle / 'Info.plist').write_bytes(plistlib.dumps(info, fmt=plistlib.FMT_BINARY))


def app_id_matches_profile(entitlement_app_id, authorized):
    profile_app = authorized['Entitlements']['application-identifier']
    if profile_app.endswith('.*'):
        return entitlement_app_id == profile_app_id(authorized)
    return entitlement_app_id == profile_app

def resign_candidate(candidate, identity, runner_profile, device_udid=None):
    """Sign one already branded Runner copy with the operator's material."""
    sign_test_code(candidate, identity)
    authorized = profile(Path(runner_profile).resolve(), device_udid)
    bundle_id = runner_app_id(authorized)
    try:
        old = actual_entitlements(candidate)
    except subprocess.CalledProcessError:
        # CI physical products are deliberately unsigned. There is no signed
        # entitlement document to preserve; the exact profile-driven identity
        # below is the complete entitlement set this Runner needs.
        old = {}
    old['application-identifier'] = profile_app_id(authorized)
    old['com.apple.developer.team-identifier'] = authorized['TeamIdentifier'][0]
    if 'get-task-allow' in authorized['Entitlements']:
        old['get-task-allow'] = authorized['Entitlements']['get-task-allow']
    set_runner_bundle_id(candidate, bundle_id)
    entitlement_path = candidate.parent / 'wrapper.entitlements'
    entitlement_path.write_bytes(plistlib.dumps(old))
    try:
        shutil.copyfile(runner_profile, candidate / 'embedded.mobileprovision')
        subprocess.run(['codesign', '--force', '--sign', identity, '--entitlements', str(entitlement_path), str(candidate)], check=True, capture_output=True)
    finally:
        entitlement_path.unlink(missing_ok=True)

def replace_runner(products, candidate):
    target = products / candidate.name
    backup = candidate.parent / 'original.app'
    target.rename(backup)
    try:
        candidate.rename(target)
    except BaseException:
        backup.rename(target)
        raise

def writable_copy(source, destination):
    """Copy the Runner into a mutable staging candidate.

    Payload files are installed read-only as evidence they are immutable.
    The re-signing candidate is a mutable working copy, never the payload
    itself: bytes are identical, but file modes become owner-writable so the
    signature replacement and provisioning-profile embedding can write.
    """
    shutil.copytree(source, destination, symlinks=True)
    for root, directories, files in os.walk(destination):
        for name in directories:
            os.chmod(os.path.join(root, name), 0o700)
        for name in files:
            path = os.path.join(root, name)
            if not os.path.islink(path):
                os.chmod(path, 0o600)

def checked(bundle, expected_runner_id=RUNNER_ID):
    info = read(bundle)
    code_type(bundle, 'EXECUTE')
    test = test_code(bundle)
    if (info.get('CFBundleIdentifier') != expected_runner_id or info.get('CFBundleDisplayName') != DISPLAY_NAME
            or info.get('CFBundleName') != DISPLAY_NAME):
        raise SystemExit('Runner product identity/display name does not identify the automation component')
    if not info.get('CFBundleIcons', {}).get('CFBundlePrimaryIcon') or not list(bundle.glob('AppIcon*.png')) or not (bundle / 'Assets.car').is_file():
        raise SystemExit('Runner execution component is missing its compiled icon')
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
        subprocess.run(['codesign', '--verify', '--deep', '--strict', str(bundle)], check=True, capture_output=True)
    elif not unsigned:
        entitlement = actual_entitlements(bundle)
        authorized = profile(bundle / 'embedded.mobileprovision')
        if not app_id_matches_profile(entitlement.get('application-identifier', ''), authorized):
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

if args.print_runner_bundle_id:
    if not args.runner_profile:
        raise SystemExit('IOS_SIGNING_CONFIG_REQUIRED')
    print_runner_bundle_id(args.runner_profile, args.device_udid)
    raise SystemExit(0)

if args.resign_only:
    if not runner.is_dir() or not assets.is_dir():
        raise SystemExit('IOS_SIGNING_RUNNER_PRODUCT_MISSING')
    if not args.signing_identity or not args.runner_profile:
        raise SystemExit('IOS_SIGNING_CONFIG_REQUIRED')
    original_id = read(runner).get('CFBundleIdentifier')
    configured_profile = profile(Path(args.runner_profile).resolve(), args.device_udid)
    runner_id = runner_app_id(configured_profile)
    if args.expected_runner_bundle_id and args.expected_runner_bundle_id != runner_id:
        raise SystemExit('IOS_SIGNING_PROFILE_APP_ID_MISMATCH')
    if original_id not in (RUNNER_ID, runner_id):
        raise SystemExit('IOS_SIGNING_RUNNER_PRODUCT_INVALID')
    with tempfile.TemporaryDirectory(prefix='.vilox-runner-resign-', dir=products) as directory:
        staging = Path(directory)
        candidate = staging / runner.name
        writable_copy(runner, candidate)
        resign_candidate(candidate, args.signing_identity, args.runner_profile, args.device_udid)
        checked(candidate, runner_id)
        replace_runner(products, candidate)
    checked(runner, runner_id)
    print('Vilox Agent wrapper re-signed and verified')
    raise SystemExit(0)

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

expected_runner_id = RUNNER_ID
with tempfile.TemporaryDirectory(prefix='.vilox-runner-brand-', dir=products) as directory:
    staging = Path(directory)
    candidate = staging / runner.name
    writable_copy(runner, candidate)
    info = read(candidate)
    info['CFBundleDisplayName'] = DISPLAY_NAME
    info['CFBundleName'] = DISPLAY_NAME
    info['CFBundleShortVersionString'] = source['CFBundleShortVersionString']
    # The Runner version is derived from the iOS executor content identity,
    # not the clock: an unchanged executor reinstalls as the exact same build,
    # so physical devices never re-challenge a signature they already trust.
    # Locate the manifest relative to this script so the layout holds both in
    # the repository (device/ios/brand-runner.py) and in a packaged payload
    # (templates/ios/brand-runner.py): contracts/generated sits three levels up.
    script_dir = Path(__file__).resolve().parent
    # A standalone UIKit entry point also works when the simulator has no
    # XCTest search path. The test bundle and xctestrun remain Xcode products.
    sdk = info['DTPlatformName']
    simulator = sdk == 'iphonesimulator'
    executable = candidate / info['CFBundleExecutable']
    architectures = ['arm64', 'x86_64'] if simulator else ['arm64']
    slices = []
    for arch in architectures:
        target = arch + '-apple-ios16.0' + ('-simulator' if simulator else '')
        output = staging / arch
        subprocess.run(['xcrun', '--sdk', sdk, 'clang', '-target', target, '-fobjc-arc', '-Os',
                        '-framework', 'UIKit', '-framework', 'Foundation',
                        '-framework', 'QuartzCore', '-framework', 'CoreGraphics',
                        '-Wl,-rpath,@executable_path/Frameworks',
                        '-Wl,-rpath,/System/Developer/Library/Frameworks',
                        '-Wl,-rpath,/Developer/Library/Frameworks',
                        script_dir / 'AgentMain.m', '-o', output], check=True)
        slices.append(output)
    subprocess.run(['xcrun', 'lipo', '-create', *slices, '-output', executable], check=True)
    scenes = info['UIApplicationSceneManifest']['UISceneConfigurations']
    for scene in scenes['UIWindowSceneSessionRoleApplication']:
        scene['UISceneDelegateClassName'] = 'ViloxAgentDelegate'
        scene['UISceneStoryboardFile'] = 'Agent'
    storyboard = staging / 'Agent.storyboard'
    template = (script_dir / 'Agent.storyboard').read_text()
    storyboard.write_text(template.replace('VILOX_VERSION', info['CFBundleShortVersionString']))
    subprocess.run(['xcrun', 'ibtool', '--compile', candidate / 'Agent.storyboardc',
                    '--target-device', 'iphone', '--target-device', 'ipad',
                    '--minimum-deployment-target', '16.0', storyboard], check=True)
    shutil.copyfile(assets / 'AppIcon60x60@2x.png', candidate / 'AgentIcon.png')
    info['UILaunchStoryboardName'] = 'Agent'
    info['UIUserInterfaceStyle'] = 'Light'
    identity_manifest = script_dir.parent.parent / 'contracts/generated/native-source-manifest.json'
    if not identity_manifest.is_file():
        raise SystemExit('iOS native source identity manifest missing: ' + str(identity_manifest))
    ios_source_hash = json.loads(identity_manifest.read_text())['ios']['sourceHash']
    info['CFBundleVersion'] = str((int(ios_source_hash[:8], 16) & 0x3FFFFFFF) + 500_000_000)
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
        entitlement_path = staging / 'wrapper.entitlements'
        entitlement_path.write_bytes(plistlib.dumps(old))
        subprocess.run(['codesign', '--force', '--sign', '-', '--entitlements', str(entitlement_path),
                        str(candidate)], check=True, capture_output=True)
    else:
        sign_test_code(candidate, args.signing_identity)
        authorized = profile(Path(args.runner_profile).resolve(), args.device_udid)
        runner_id = runner_app_id(authorized)
        old = actual_entitlements(runner)
        old['application-identifier'] = profile_app_id(authorized)
        old['com.apple.developer.team-identifier'] = authorized['TeamIdentifier'][0]
        if 'get-task-allow' in authorized['Entitlements']:
            old['get-task-allow'] = authorized['Entitlements']['get-task-allow']
        set_runner_bundle_id(candidate, runner_id)
        expected_runner_id = runner_id
        entitlement_path = staging / 'wrapper.entitlements'
        entitlement_path.write_bytes(plistlib.dumps(old))
        shutil.copyfile(args.runner_profile, candidate / 'embedded.mobileprovision')
        subprocess.run(['codesign', '--force', '--sign', args.signing_identity, '--entitlements', str(entitlement_path), str(candidate)], check=True, capture_output=True)
    checked(candidate, expected_runner_id)
    backup = staging / 'original.app'
    runner.rename(backup)
    try:
        candidate.rename(runner)
    except BaseException:
        backup.rename(runner)
        raise
checked(runner, expected_runner_id)
print('Vilox Agent wrapper verified')
