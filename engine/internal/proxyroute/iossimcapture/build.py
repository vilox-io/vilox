#!/usr/bin/env python3
"""Build locally; inspect signing prerequisites without contacting Apple.

No installation, activation, signing-account mutation, or global proxy changes.
Signing is optional and requires existing exact profiles supplied explicitly.
"""
import argparse
import datetime
import hashlib
import fnmatch
import json
import pathlib
import plistlib
import re
import shutil
import subprocess

ROOT = pathlib.Path(__file__).resolve().parent
HOST_ID = 'dev.vilox.studio'
PROVIDER_ID = 'dev.vilox.simulatorcapture.provider'
GROUP_ID = 'dev.vilox.simulatorcapture'
NE_KEY = 'com.apple.developer.networking.networkextension'
INSTALL_KEY = 'com.apple.developer.system-extension.install'
GROUP_KEY = 'com.apple.security.application-groups'


def run(*args):
    return subprocess.check_output(args, stderr=subprocess.PIPE)


def profile(path):
    return plistlib.loads(run('security', 'cms', '-D', '-i', str(path)))


def profile_summary(path):
    value = profile(path)
    entitlements = value.get('Entitlements', {})
    return {'path': str(path), 'name': value.get('Name'), 'teamIDs': value.get('TeamIdentifier', []),
            'platforms': value.get('Platform', []), 'expires': str(value.get('ExpirationDate')),
            'applicationID': entitlements.get('com.apple.application-identifier', entitlements.get('application-identifier')),
            'appGroups': entitlements.get(GROUP_KEY, []), 'networkExtension': entitlements.get(NE_KEY, []), 'systemExtensionInstall': entitlements.get(INSTALL_KEY, False),
            'certificateSHA1s': [hashlib.sha1(c).hexdigest().upper() for c in value.get('DeveloperCertificates', [])]}


def preflight():
    directories = [pathlib.Path.home() / 'Library/Developer/Xcode/UserData/Provisioning Profiles',
                   pathlib.Path.home() / 'Library/MobileDevice/Provisioning Profiles']
    profiles = []
    for directory in directories:
        for path in sorted(directory.glob('*')):
            if path.suffix in ('.mobileprovision', '.provisionprofile'):
                profiles.append(profile_summary(path))
    xcode = pathlib.Path.home() / 'Library/Preferences/com.apple.dt.Xcode.plist'
    teams = []
    if xcode.exists():
        prefs = plistlib.loads(xcode.read_bytes())
        for account in prefs.get('IDEProvisioningTeamByIdentifier', {}).values():
            for team in account:
                teams.append({k: team.get(k) for k in ('teamID', 'isFreeProvisioningTeam', 'teamType')})
    identities = run('security', 'find-identity', '-v', '-p', 'codesigning').decode()
    development = re.findall(r'([A-F0-9]{40}) "Apple Development:[^"]+"', identities)
    developer_id = re.findall(r'([A-F0-9]{40}) "Developer ID Application:[^"]+"', identities)
    usable_profiles = [p for p in profiles if any(v in ('OSX', 'macOS') for v in p['platforms']) and p['networkExtension']]
    return {'format': 'vilox-ios-simulator-capture-prerequisites/v1',
            'hostBundleID': HOST_ID, 'providerBundleID': PROVIDER_ID,
            'appleDevelopmentIdentitySHA1s': development, 'developerIDIdentitySHA1s': developer_id,
            'cachedXcodeTeams': teams, 'profiles': profiles,
            'macOSNetworkExtensionProfileAvailable': bool(usable_profiles),
            'localDevelopmentSupported': True,
            'requiredDevelopmentCapabilities': {HOST_ID: {NE_KEY: ['app-proxy-provider'], INSTALL_KEY: True, GROUP_KEY: ['TEAMID.' + GROUP_ID]},
                                                PROVIDER_ID: {NE_KEY: ['app-proxy-provider'], GROUP_KEY: ['TEAMID.' + GROUP_ID]}},
            'requiredDistributionCapabilities': {HOST_ID: {NE_KEY: ['app-proxy-provider-systemextension'], INSTALL_KEY: True, GROUP_KEY: ['TEAMID.' + GROUP_ID]},
                                                 PROVIDER_ID: {NE_KEY: ['app-proxy-provider-systemextension'], GROUP_KEY: ['TEAMID.' + GROUP_ID]}},
            'accountContacted': False, 'systemMutationPerformed': False,
            'remaining': ['Obtain matching explicit macOS development profiles for both bundle IDs on one existing paid team, with Network Extensions, host System Extension install and shared TEAMID.dev.vilox.simulatorcapture App Group; no new Developer ID certificate is required for local development.',
                          'Sign both bundles with one Apple Development identity present in both profiles.',
                          'Install containing app under /Applications, activate provider, obtain ordinary macOS approval, then configure exact session/app/simulator scope.',
                          'Perform HTTP/HTTPS, source isolation, relaunch and stop/removal acceptance; build/profile facts do not prove capture or target-App TLS acceptance.']}


def write_plist(path, value):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(plistlib.dumps(value))


def check_profile(path, bundle_id, identity, host):
    p = profile(path)
    e = p['Entitlements']
    appid = e.get('com.apple.application-identifier', e.get('application-identifier', ''))
    if not any(x in ('OSX', 'macOS') for x in p.get('Platform', [])) or appid != p['TeamIdentifier'][0] + '.' + bundle_id:
        raise ValueError(f'Exact macOS profile required for {bundle_id}')
    if p['ExpirationDate'] <= datetime.datetime.now(datetime.timezone.utc).replace(tzinfo=None):
        raise ValueError('Provisioning profile expired')
    if identity.upper() not in [hashlib.sha1(c).hexdigest().upper() for c in p.get('DeveloperCertificates', [])]:
        raise ValueError('Signing identity absent from profile')
    values = e.get(NE_KEY, [])
    allowed = [v for v in values if v in ('app-proxy-provider', 'app-proxy-provider-systemextension')]
    if not allowed or host and not e.get(INSTALL_KEY):
        raise ValueError('Profile lacks required Network/System Extension capabilities')
    group = p['TeamIdentifier'][0] + '.' + GROUP_ID
    if not any(fnmatch.fnmatchcase(group, pattern) for pattern in e.get(GROUP_KEY, [])):
        raise ValueError('Profile lacks shared app group for NE Mach service')
    entitlements = {NE_KEY: [allowed[0]], GROUP_KEY: [group], 'com.apple.developer.team-identifier': p['TeamIdentifier'][0],
                    'com.apple.application-identifier': appid}
    if host: entitlements[INSTALL_KEY] = True
    if e.get('get-task-allow'): entitlements['get-task-allow'] = True
    return p['TeamIdentifier'][0], entitlements


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=pathlib.Path)
    parser.add_argument('--preflight-only', '--preflight', action='store_true')
    parser.add_argument('--identity', help='Existing codesigning SHA-1; no identity creation')
    parser.add_argument('--host-profile', type=pathlib.Path, help='Exact dev.vilox.studio profile; optional signing prerequisite')
    parser.add_argument('--provider-profile', type=pathlib.Path)
    parser.add_argument('--bundle-version', required=False, help='Explicit monotonically increasing provider version')
    args = parser.parse_args()
    if args.preflight_only:
        print(json.dumps(preflight(), indent=2)); return
    if args.output is None or not args.bundle_version or not re.fullmatch(r'[0-9]+(?:\.[0-9]+){0,2}', args.bundle_version):
        parser.error('--output and an explicit --bundle-version are required')
    if bool(args.identity) != bool(args.provider_profile) or args.host_profile and not args.identity:
        parser.error('Signing requires --identity and exact --provider-profile; host profile must match Studio')
    args.output.mkdir(parents=True, exist_ok=False)
    provider = args.output / (PROVIDER_ID + '.systemextension')
    source_hashes = {str(p.relative_to(ROOT)): hashlib.sha256(p.read_bytes()).hexdigest()
                     for p in [ROOT / 'build.py', *sorted((ROOT / 'Sources').glob('*.swift'))]}
    build_identity = hashlib.sha256(''.join(k + ':' + v + '\n' for k, v in sorted(source_hashes.items())).encode()).hexdigest()
    identity_source = args.output / 'BuildIdentity.swift'
    identity_source.write_text('let buildIdentity = ' + json.dumps(build_identity) + '\n')
    info = {'CFBundleVersion': args.bundle_version, 'CFBundleShortVersionString': '0.1.0',
            'LSMinimumSystemVersion': '15.0', 'ViloxBuildIdentity': build_identity,
            'CFBundleIdentifier': PROVIDER_ID, 'CFBundleName': 'Vilox Capture Provider',
            'CFBundleExecutable': 'ViloxSimulatorCaptureProvider', 'CFBundlePackageType': 'SYSX',
            'NSSystemExtensionUsageDescription': 'Capture explicitly selected iOS simulator app TCP flows.',
            'NetworkExtension': {'NEMachServiceName': 'UNSIGNED.' + GROUP_ID + '.service',
                                'NEProviderClasses': {'com.apple.networkextension.app-proxy': 'ViloxSimulatorCaptureProvider.SimulatorCaptureProvider'}}}
    write_plist(provider / 'Contents/Info.plist', info)
    executable = provider / 'Contents/MacOS/ViloxSimulatorCaptureProvider'
    executable.parent.mkdir(parents=True)
    subprocess.run(['xcrun', 'swiftc', '-parse-as-library', '-O', '-target', 'arm64-apple-macos15.0',
                    '-module-name', 'ViloxSimulatorCaptureProvider', '-framework', 'NetworkExtension',
                    '-framework', 'Network', '-framework', 'Security', str(ROOT / 'Sources/Configuration.swift'),
                    str(ROOT / 'Sources/Provider.swift'),
                    str(identity_source), '-o', str(executable)], check=True)
    library = args.output / 'libViloxCaptureController.dylib'
    subprocess.run(['xcrun', 'swiftc', '-parse-as-library', '-emit-library', '-O', '-target', 'arm64-apple-macos15.0',
                    '-module-name', 'ViloxCaptureController', '-framework', 'NetworkExtension',
                    '-framework', 'SystemExtensions', '-framework', 'Security',
                    '-Xlinker', '-install_name', '-Xlinker', '@rpath/libViloxCaptureController.dylib',
                    str(ROOT / 'Sources/Configuration.swift'), str(ROOT / 'Sources/Controller.swift'),
                    str(identity_source), '-o', str(library)], check=True)
    signed = bool(args.identity)
    if signed:
        team, entitlements = check_profile(args.provider_profile, PROVIDER_ID, args.identity, False)
        info['NetworkExtension']['NEMachServiceName'] = team + '.' + GROUP_ID + '.service'
        write_plist(provider / 'Contents/Info.plist', info)
        shutil.copyfile(args.provider_profile, provider / 'Contents/embedded.provisionprofile')
        path = args.output / 'provider.signing.entitlements'; write_plist(path, entitlements)
        subprocess.run(['codesign', '--force', '--sign', args.identity, '--entitlements', str(path), str(provider)], check=True)
        subprocess.run(['codesign', '--force', '--sign', args.identity, str(library)], check=True)
        if args.host_profile:
            host_team, _ = check_profile(args.host_profile, HOST_ID, args.identity, True)
            if host_team != team: raise ValueError('Studio and provider must have the same Team ID')
    manifest = {'format': 'vilox-ios-simulator-capture-component/v2', 'hostBundleID': HOST_ID,
                'providerBundleID': PROVIDER_ID, 'groupID': GROUP_ID, 'controllerLibrary': library.name,
                'captureMechanism': 'transparent-source-audit-token',
                'providerPath': provider.name, 'architecture': 'arm64', 'minimumMacOS': '15.0',
                'signedWithProvisioningProfiles': signed, 'hostProfileValidated': bool(args.host_profile),
                'installed': False, 'activated': False, 'captureVerified': False,
                'buildIdentity': build_identity, 'bundleVersion': args.bundle_version, 'sourceSHA256': source_hashes}
    (args.output / 'build.json').write_text(json.dumps(manifest, indent=2) + '\n')
    print(json.dumps(manifest, indent=2))


if __name__ == '__main__':
    main()
