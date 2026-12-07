#!/usr/bin/env python3
"""Build and sign the iOS simulator capture system extension and its activator host app.

Both bundles are signed with an Apple Development identity. Provisioning profiles
are produced by Xcode automatic signing (xcodebuild -allowProvisioningUpdates),
which creates them online for team 3J5HG8H4G8 without any manual Apple Developer
console step. No installation or activation happens here.
"""
import argparse
import pathlib
import plistlib
import re
import shutil
import subprocess
import sys
import tempfile
import time

ROOT = pathlib.Path(__file__).resolve().parent
PROVIDER_ID = 'dev.vilox.simulatorcapture.provider'
HOST_ID = 'dev.vilox.iossysext.host'
SIGN_IDENTITY = 'Apple Development: yang weng (4ATYX43L6N)'


def run(*args, **kwargs):
    return subprocess.run(args, check=True, **kwargs)


def identity_team(identity):
    """Read the team identifier embedded in the signing certificate, exactly
    the way packaging/plugin.py does: the profile Xcode automatic signing
    creates is keyed to that team, so the probe project must use the same one
    rather than any hardcoded team."""
    pem = subprocess.check_output(['security', 'find-certificate', '-c', identity, '-p'],
                                  stderr=subprocess.DEVNULL)
    subject = subprocess.check_output(['openssl', 'x509', '-noout', '-subject', '-nameopt', 'RFC2253'],
                                      input=pem).decode()
    match = re.search(r'OU=([A-Z0-9]{10})', subject)
    if not match:
        raise SystemExit('Signing identity carries no Apple team identifier: ' + identity)
    return match.group(1)


def compile_provider(output):
    subprocess.run([
        'xcrun', 'swiftc', '-parse-as-library', '-O', '-target', 'arm64-apple-macos15.0',
        '-module-name', 'ViloxIOSSimCaptureProvider',
        '-framework', 'NetworkExtension', '-framework', 'Network', '-framework', 'Security',
        str(ROOT / 'provider' / 'Provider.swift'), str(ROOT / 'provider' / 'main.swift'), '-o', str(output),
    ], check=True)


def compile_host(output):
    subprocess.run([
        'xcrun', 'swiftc', '-O', '-target', 'arm64-apple-macos15.0',
        '-framework', 'SystemExtensions', '-framework', 'Foundation',
        str(ROOT / 'host' / 'main.swift'), '-o', str(output),
    ], check=True)


def sign(bundle, entitlements, identity):
    subprocess.run([
        'codesign', '--force', '--sign', identity, '--timestamp=none',
        '--entitlements', str(entitlements), '--generate-entitlement-der',
        str(bundle),
    ], check=True)


def write_entitlements(path, entries):
    document = {}
    for key, value in entries.items():
        document[key] = value
    with open(path, 'wb') as handle:
        plistlib.dump(document, handle)
    return pathlib.Path(path)


def provider_entitlements(path, team_id):
    # The transparent proxy provider talks to the system over a mach service in
    # its application group: activation validation fails opaquely
    # (OSSystemExtensionErrorValidationFailed) when the group is absent, so all
    # four keys are required here, not just the network extension value.
    return write_entitlements(path, {
        'com.apple.application-identifier': team_id + '.' + PROVIDER_ID,
        'com.apple.developer.team-identifier': team_id,
        'com.apple.developer.networking.networkextension': ['app-proxy-provider'],
        'com.apple.security.application-groups': [team_id + '.dev.vilox.simulatorcapture'],
    })


def host_entitlements(path, team_id):
    # The host is the process that writes the transparent-proxy configuration
    # through NETunnelProviderManager.saveToPreferences. macOS authorises that
    # write against the host's own networkextension entitlement, not just the
    # embedded provider's: without it the save fails with a bare
    # "permission denied" even though the extension itself activates fine.
    return write_entitlements(path, {
        'com.apple.application-identifier': team_id + '.' + HOST_ID,
        'com.apple.developer.team-identifier': team_id,
        'com.apple.developer.system-extension.install': True,
        'com.apple.developer.networking.networkextension': ['app-proxy-provider'],
    })


def embed_profile(bundle, profile):
    target = bundle / 'Contents' / 'embedded.provisionprofile'
    shutil.copyfile(profile, target)


def stamp_version(plist_path, version):
    """macOS treats a same-bundleID activation as a downgrade when the system
    extension store already carries a higher CFBundleVersion, even for a
    terminated extension awaiting uninstall, and rejects it opaquely. The
    version therefore tracks the build clock, which outranks every historical
    build and stays monotonic across upgrades."""
    with plist_path.open('rb') as handle:
        document = plistlib.load(handle)
    document['CFBundleVersion'] = version
    document['CFBundleShortVersionString'] = version
    with plist_path.open('wb') as handle:
        plistlib.dump(document, handle)


def stamp_team(plist_path, team_id):
    # NEMachServiceName embeds the team identifier because the mach service
    # lives inside the team-scoped application group; a hardcoded team would
    # sign successfully but fail activation validation for any other signer.
    with plist_path.open('rb') as handle:
        document = plistlib.load(handle)
    extension = document.get('NetworkExtension')
    if isinstance(extension, dict) and 'NEMachServiceName' in extension:
        extension['NEMachServiceName'] = team_id + '.dev.vilox.simulatorcapture.service'
    with plist_path.open('wb') as handle:
        plistlib.dump(document, handle)


def find_profile(bundle_id, team_id, require_groups=False, require_networkextension=False):
    directory = pathlib.Path.home() / 'Library/Developer/Xcode/UserData/Provisioning Profiles'
    for path in sorted(directory.glob('*.provisionprofile')):
        try:
            data = subprocess.check_output(['security', 'cms', '-D', '-i', str(path)])
            value = plistlib.loads(data)
        except Exception:
            continue
        entitlements = value.get('Entitlements', {})
        appid = entitlements.get('com.apple.application-identifier', '')
        if appid == team_id + '.' + bundle_id:
            if require_groups and not entitlements.get('com.apple.security.application-groups'):
                continue
            if require_networkextension and not entitlements.get('com.apple.developer.networking.networkextension'):
                continue
            return path
    return None


def xcode_provision(bundle_id, team_id, entitlements_file, workdir, require_groups=False):
    """Drive a throwaway xcodebuild so Xcode automatic signing creates the
    macOS development profile for bundle_id online. Returns the profile path."""
    probe = workdir / 'provision_probe'
    probe.mkdir(parents=True)
    (probe / 'main.swift').write_text('import Cocoa\nprint("probe")\n')
    shutil.copyfile(entitlements_file, probe / 'probe.entitlements')
    project_yml = probe / 'project.yml'
    project_yml.write_text(
        'name: ProvisionProbe\n'
        'options:\n'
        '  bundleIdPrefix: dev.vilox\n'
        'targets:\n'
        '  ProvisionProbe:\n'
        '    type: application\n'
        '    platform: macOS\n'
        '    deploymentTarget: "15.0"\n'
        '    sources:\n'
        '      - path: main.swift\n'
        '    settings:\n'
        '      base:\n'
        f'        PRODUCT_BUNDLE_IDENTIFIER: {bundle_id}\n'
        '        CODE_SIGN_STYLE: Automatic\n'
        f'        DEVELOPMENT_TEAM: {team_id}\n'
        '        CODE_SIGN_ENTITLEMENTS: probe.entitlements\n'
        '        GENERATE_INFOPLIST_FILE: YES\n'
    )
    subprocess.run(['xcodegen', 'generate'], cwd=probe, check=True,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    subprocess.run([
        'xcodebuild', '-project', str(probe / 'ProvisionProbe.xcodeproj'),
        '-scheme', 'ProvisionProbe', '-configuration', 'Debug', 'build',
        '-allowProvisioningUpdates',
    ], cwd=probe, check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    profile = find_profile(bundle_id, team_id, require_groups=require_groups)
    if profile is None:
        if require_groups:
            raise SystemExit(
                f'automatic signing produced no macOS profile with application-groups for {bundle_id}. '
                'The transparent proxy provider needs its mach-service application group, which Xcode '
                'automatic signing only embeds once the App Groups capability is enabled on the '
                'application identifier. Open the project in Xcode, select the target, enable '
                'App Groups under Signing & Capabilities with group dev.vilox.simulatorcapture, build '
                'once, then rerun this script.')
        raise SystemExit(f'automatic signing did not produce a macOS profile for {bundle_id}')
    return profile


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=pathlib.Path, required=True)
    parser.add_argument('--identity', default=SIGN_IDENTITY)
    parser.add_argument('--host-profile', type=pathlib.Path)
    parser.add_argument('--provider-profile', type=pathlib.Path)
    args = parser.parse_args()

    if args.output.exists():
        raise SystemExit(f'output already exists: {args.output}')
    args.output.mkdir(parents=True)

    with tempfile.TemporaryDirectory() as tmp:
        workdir = pathlib.Path(tmp)
        team_id = identity_team(args.identity)
        version = str(int(time.time()))
        host_entitlements_file = host_entitlements(workdir / 'host.entitlements', team_id)
        provider_entitlements_file = provider_entitlements(workdir / 'provider.entitlements', team_id)
        host_profile = args.host_profile or find_profile(HOST_ID, team_id, require_networkextension=True) or xcode_provision(HOST_ID, team_id, host_entitlements_file, workdir / 'hp')
        provider_profile = args.provider_profile or find_profile(PROVIDER_ID, team_id, require_groups=True) or xcode_provision(PROVIDER_ID, team_id, provider_entitlements_file, workdir / 'pp', require_groups=True)

        extension = args.output / (PROVIDER_ID + '.systemextension')
        (extension / 'Contents' / 'MacOS').mkdir(parents=True)
        shutil.copyfile(ROOT / 'provider' / 'Info.plist', extension / 'Contents' / 'Info.plist')
        stamp_version(extension / 'Contents' / 'Info.plist', version)
        stamp_team(extension / 'Contents' / 'Info.plist', team_id)
        compile_provider(extension / 'Contents' / 'MacOS' / 'ViloxSimulatorCaptureProvider')
        embed_profile(extension, provider_profile)
        sign(extension, provider_entitlements_file, args.identity)

        host = args.output / 'ViloxIOSSimCaptureHost.app'
        (host / 'Contents' / 'MacOS').mkdir(parents=True)
        (host / 'Contents' / 'Library' / 'SystemExtensions').mkdir(parents=True)
        shutil.copyfile(ROOT / 'host' / 'Info.plist', host / 'Contents' / 'Info.plist')
        stamp_version(host / 'Contents' / 'Info.plist', version)
        compile_host(host / 'Contents' / 'MacOS' / 'vilox-ios-sysext-host')
        shutil.copytree(extension, host / 'Contents' / 'Library' / 'SystemExtensions' / extension.name)
        embed_profile(host, host_profile)
        sign(host, host_entitlements_file, args.identity)

    print(f'built {host}')
    print(f'built {extension}')


if __name__ == '__main__':
    main()
