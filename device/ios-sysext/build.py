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


def embed_profile(bundle, profile):
    target = bundle / 'Contents' / 'embedded.provisionprofile'
    shutil.copyfile(profile, target)


def find_profile(bundle_id, team_id):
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
            return path
    return None


def xcode_provision(bundle_id, team_id, entitlements_file, workdir):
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
    profile = find_profile(bundle_id, team_id)
    if profile is None:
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
        host_profile = args.host_profile or xcode_provision(HOST_ID, team_id, ROOT / 'host' / 'host.entitlements', workdir / 'hp')
        provider_profile = args.provider_profile or xcode_provision(PROVIDER_ID, team_id, ROOT / 'provider' / 'provider.entitlements', workdir / 'pp')

        extension = args.output / (PROVIDER_ID + '.systemextension')
        (extension / 'Contents' / 'MacOS').mkdir(parents=True)
        shutil.copyfile(ROOT / 'provider' / 'Info.plist', extension / 'Contents' / 'Info.plist')
        compile_provider(extension / 'Contents' / 'MacOS' / 'ViloxSimulatorCaptureProvider')
        embed_profile(extension, provider_profile)
        sign(extension, ROOT / 'provider' / 'provider.entitlements', args.identity)

        host = args.output / 'ViloxIOSSimCaptureHost.app'
        (host / 'Contents' / 'MacOS').mkdir(parents=True)
        (host / 'Contents' / 'Library' / 'SystemExtensions').mkdir(parents=True)
        shutil.copyfile(ROOT / 'host' / 'Info.plist', host / 'Contents' / 'Info.plist')
        compile_host(host / 'Contents' / 'MacOS' / 'vilox-ios-sysext-host')
        shutil.copytree(extension, host / 'Contents' / 'Library' / 'SystemExtensions' / extension.name)
        embed_profile(host, host_profile)
        sign(host, ROOT / 'host' / 'host.entitlements', args.identity)

    print(f'built {host}')
    print(f'built {extension}')


if __name__ == '__main__':
    main()
