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
HOST_ID = 'dev.vilox.simulatorcapture'
PROVIDER_ID = HOST_ID + '.provider'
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
            'requiredDevelopmentCapabilities': {HOST_ID: {NE_KEY: ['app-proxy-provider'], INSTALL_KEY: True, GROUP_KEY: ['TEAMID.' + HOST_ID]},
                                                PROVIDER_ID: {NE_KEY: ['app-proxy-provider'], GROUP_KEY: ['TEAMID.' + HOST_ID]}},
            'requiredDistributionCapabilities': {HOST_ID: {NE_KEY: ['app-proxy-provider-systemextension'], INSTALL_KEY: True, GROUP_KEY: ['TEAMID.' + HOST_ID]},
                                                 PROVIDER_ID: {NE_KEY: ['app-proxy-provider-systemextension'], GROUP_KEY: ['TEAMID.' + HOST_ID]}},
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
    group = p['TeamIdentifier'][0] + '.' + HOST_ID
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
    parser.add_argument('--identity', help='Existing codesigning SHA-1 (no identity creation)')
    parser.add_argument('--host-profile', type=pathlib.Path)
    parser.add_argument('--provider-profile', type=pathlib.Path)
    args = parser.parse_args()
    if args.output is None and not args.preflight_only: parser.error('--output is required for a build')
    prerequisites = preflight()
    if args.output is not None:
        args.output.mkdir(parents=True, exist_ok=True)
        (args.output / 'prerequisites.json').write_text(json.dumps(prerequisites, indent=2) + '\n')
    if args.preflight_only:
        print(json.dumps(prerequisites, indent=2)); return
    signed = args.identity is not None
    if signed != bool(args.host_profile and args.provider_profile):
        raise ValueError('Signing requires --identity and both exact existing profiles')
    app = args.output / 'Vilox Simulator Capture.app'
    if not signed and list(app.glob('**/embedded.provisionprofile')):
        raise ValueError('Refusing unsigned rebuild over an existing provisioned bundle')
    provider = app / 'Contents/Library/SystemExtensions' / (PROVIDER_ID + '.systemextension')
    source_hashes = {str(p.relative_to(ROOT)): hashlib.sha256(p.read_bytes()).hexdigest() for p in [ROOT / 'build.py', *sorted((ROOT / 'Sources').glob('*.swift'))]}
    build_identity = hashlib.sha256(''.join(k + ':' + v + '\n' for k, v in sorted(source_hashes.items())).encode()).hexdigest()
    # Version changes advertise an update to SystemExtensions; full signed
    # identity and executable hashes, rather than this bounded display version,
    # are the configure admission proof.
    version_number = int(build_identity[:8], 16) % 99990000 + 10000
    bundle_version = f'{version_number // 10000}.{version_number // 100 % 100}.{version_number % 100}'
    common = {'CFBundleVersion': bundle_version, 'CFBundleShortVersionString': '0.1.0', 'LSMinimumSystemVersion': '15.0', 'ViloxBuildIdentity': build_identity}
    write_plist(app / 'Contents/Info.plist', common | {'CFBundleIdentifier': HOST_ID, 'CFBundleName': 'Vilox Simulator Capture', 'CFBundleExecutable': 'ViloxSimulatorCapture', 'CFBundlePackageType': 'APPL', 'NSSystemExtensionUsageDescription': 'Capture only explicitly selected iOS simulator app TCP flows for this Vilox session.'})
    write_plist(provider / 'Contents/Info.plist', common | {'CFBundleIdentifier': PROVIDER_ID, 'CFBundleName': 'Vilox Simulator Capture Provider', 'CFBundleExecutable': 'ViloxSimulatorCaptureProvider', 'CFBundlePackageType': 'SYSX', 'NSSystemExtensionUsageDescription': 'Capture only explicitly selected iOS simulator app TCP flows for this Vilox session.', 'NetworkExtension': {'NEMachServiceName': 'UNSIGNED.' + HOST_ID + '.service', 'NEProviderClasses': {'com.apple.networkextension.app-proxy': 'ViloxSimulatorCaptureProvider.SimulatorCaptureProvider'}}})
    identity_source = args.output / 'BuildIdentity.swift'
    identity_source.write_text('let buildIdentity = ' + json.dumps(build_identity) + '\n')
    for bundle, executable, source, frameworks in [(app, 'ViloxSimulatorCapture', 'Controller.swift', ['NetworkExtension', 'SystemExtensions']), (provider, 'ViloxSimulatorCaptureProvider', 'Provider.swift', ['NetworkExtension', 'Network', 'Security'])]:
        destination = bundle / 'Contents/MacOS' / executable
        destination.parent.mkdir(parents=True, exist_ok=True)
        command = ['xcrun', 'swiftc', '-parse-as-library', '-O', '-target', 'arm64-apple-macos15.0', '-module-name', executable]
        for framework in frameworks: command += ['-framework', framework]
        command += [str(ROOT / 'Sources/Configuration.swift'), str(ROOT / 'Sources' / source), str(identity_source), '-o', str(destination)]
        subprocess.run(command, check=True)
    # Prepared entitlement manifests are reviewable even when no usable profile
    # exists. They are never claimed to confer OS capability by themselves.
    for name, host in [('host', True), ('provider', False)]:
        entitlements = {NE_KEY: ['app-proxy-provider'], GROUP_KEY: ['TEAMID.' + HOST_ID]}
        if host: entitlements[INSTALL_KEY] = True
        write_plist(args.output / (name + '.development.entitlements'), entitlements)
    manifest = {'format': 'vilox-ios-simulator-capture-build/v1', 'app': str(app.resolve()), 'architecture': 'arm64', 'minimumMacOS': '15.0', 'signedWithProvisioningProfiles': signed,
                'activated': False, 'installed': False, 'captureVerified': False,
                'buildIdentity': build_identity, 'bundleVersion': bundle_version, 'sourceSHA256': source_hashes}
    (args.output / 'build.json').write_text(json.dumps(manifest, indent=2) + '\n')
    write_plist(app / 'Contents/Resources/build.plist', manifest)
    (app / 'Contents/Resources/build.json').write_text(json.dumps(manifest, indent=2) + '\n')
    if signed:
        host_team, host_e = check_profile(args.host_profile, HOST_ID, args.identity, True)
        provider_team, provider_e = check_profile(args.provider_profile, PROVIDER_ID, args.identity, False)
        if host_team != provider_team: raise ValueError('Host and provider must have the same Team ID')
        info_path = provider / 'Contents/Info.plist'
        info = plistlib.loads(info_path.read_bytes())
        info['NetworkExtension']['NEMachServiceName'] = provider_team + '.' + HOST_ID + '.service'
        write_plist(info_path, info)
        for bundle, source, name, entitlements in [(provider, args.provider_profile, 'provider', provider_e), (app, args.host_profile, 'host', host_e)]:
            shutil.copyfile(source, bundle / 'Contents/embedded.provisionprofile')
            path = args.output / (name + '.signing.entitlements')
            write_plist(path, entitlements)
            subprocess.run(['codesign', '--force', '--sign', args.identity, '--entitlements', str(path), str(bundle)], check=True)
        subprocess.run(['codesign', '--verify', '--deep', '--strict', str(app)], check=True)
    print(json.dumps(manifest, indent=2))


if __name__ == '__main__':
    main()
