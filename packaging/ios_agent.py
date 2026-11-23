#!/usr/bin/env python3
"""Build and freeze the real iOS Agent delivery; never access developer accounts."""
from pathlib import Path
import argparse
import datetime
import hashlib
import json
import os
import plistlib
import re
import shutil
import subprocess
import tempfile

FORMAT = 'vilox-ios-agent-delivery/v1'
MANIFEST = 'vilox-ios-agent-delivery.json'
COMPONENTS = (
    ('agent', 'dev.vilox.agent', 'ViloxAgent.app'),
    ('packet-tunnel', 'dev.vilox.agent.packet-tunnel', 'ViloxAgent.app/PlugIns/ViloxPacketTunnel.appex'),
    ('runner', 'dev.vilox.automation.xctrunner', 'ViloxAutomation-Runner.app'),
    ('automation-test', 'dev.vilox.automation', 'ViloxAutomation-Runner.app/PlugIns/ViloxAutomation.xctest'),
)
APP_GROUP = 'group.dev.vilox.agent'
PROCESS_ENTITLEMENTS = {
    'agent': 'AgentApp/Agent.entitlements',
    'packet-tunnel': 'PacketTunnel/PacketTunnel.entitlements',
    'runner': 'Runner/AppGroup.entitlements',
}


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def source_identity(source):
    return {p.relative_to(source).as_posix(): digest(p) for p in sorted(source.rglob('*'))
            if p.is_file() and not any(part in {'build', 'DerivedData', '__pycache__', '.DS_Store'}
                                       for part in p.relative_to(source).parts)}


def validate_source_inputs(source):
    required = ('AgentApp/ViloxAgentApp.swift', 'AgentApp/TunnelController.swift',
                'PacketTunnel/PacketTunnelProvider.swift', 'PacketTunnel/PacketCarrier.swift',
                'Shared/PacketCapturePlan.swift', 'Shared/CaptureJournal.swift',
                'AgentApp/PacketCaptureControl.swift', 'AgentApp/AgentControlMailbox.swift',
                'Vilox.xcodeproj/project.pbxproj')
    if any(not (source / name).is_file() for name in required):
        raise RuntimeError('The authored Agent, extension and Runner bridge source graph is incomplete')
    for relative, extension in [('AgentApp/Agent.entitlements', True),
                                ('PacketTunnel/PacketTunnel.entitlements', True),
                                ('Runner/AppGroup.entitlements', False)]:
        value = plistlib.loads((source / relative).read_bytes())
        if ('group.dev.vilox.agent' not in value.get('com.apple.security.application-groups', [])
                or extension and 'packet-tunnel-provider' not in value.get(
                    'com.apple.developer.networking.networkextension', [])):
            raise RuntimeError('iOS Agent source entitlement contract differs: ' + relative)
    info = plistlib.loads((source / 'PacketTunnel/Info.plist').read_bytes())
    if info.get('NSExtension', {}).get('NSExtensionPointIdentifier') != 'com.apple.networkextension.packet-tunnel':
        raise RuntimeError('iOS PacketTunnel extension point differs')
    project = (source / 'Vilox.xcodeproj/project.pbxproj').read_text()
    for token in ('com.apple.product-type.application', 'com.apple.product-type.app-extension',
                  'com.apple.product-type.bundle.ui-testing', 'Embed App Extensions'):
        if token not in project:
            raise RuntimeError('The generated iOS target/embed graph is incomplete: ' + token)
    return {'format': FORMAT, 'sourceSHA256': source_identity(source),
            'targets': ['ViloxAgent', 'ViloxPacketTunnel', 'ViloxAutomation']}


def component_code_role(bundle, role):
    info = plistlib.loads((bundle / 'Info.plist').read_bytes())
    executable = bundle / info['CFBundleExecutable']
    headers = subprocess.run(['xcrun', 'otool', '-hv', str(executable)],
                             check=True, capture_output=True, text=True).stdout
    types = {line.split()[4] for line in headers.splitlines() if line.startswith('MH_MAGIC')}
    expected = 'BUNDLE' if role == 'automation-test' else 'EXECUTE'
    if types != {expected}:
        raise RuntimeError('iOS delivery Mach-O role differs: ' + role)
    if role == 'automation-test' and (bundle / 'embedded.mobileprovision').exists():
        raise RuntimeError('XCTest loadable code must not carry a process provisioning profile')
    platform = {'iPhoneOS': 'IOS', 'iPhoneSimulator': 'IOSSIMULATOR'}.get(
        next(iter(info.get('CFBundleSupportedPlatforms', [])), ''))
    if platform is None or len(info.get('CFBundleSupportedPlatforms', [])) != 1:
        raise RuntimeError('iOS delivery product platform differs: ' + role)
    build = subprocess.run(['xcrun', 'vtool', '-show-build', str(executable)],
                           check=True, capture_output=True, text=True).stdout
    platforms = re.findall(r'^\s*platform\s+(\S+)', build, re.MULTILINE)
    if not platforms or set(platforms) != {platform}:
        raise RuntimeError('iOS delivery Mach-O platforms differ: ' + role)


def decode_profile(path):
    result = subprocess.run(['security', 'cms', '-D', '-i', str(path)],
                            check=True, capture_output=True)
    return plistlib.loads(result.stdout)


def profile_process(profile, bundle_id, role):
    teams = profile.get('TeamIdentifier', [])
    allowed = profile.get('Entitlements', {})
    devices = profile.get('ProvisionedDevices')
    if (len(teams) != 1 or profile.get('ApplicationIdentifierPrefix') != teams
            or allowed.get('application-identifier') != teams[0] + '.' + bundle_id
            or allowed.get('com.apple.developer.team-identifier') != teams[0]
            or allowed.get('com.apple.security.application-groups') != [APP_GROUP]
            or allowed.get('get-task-allow') is not True
            or profile.get('ProvisionsAllDevices', False) is not False
            or not isinstance(devices, list) or not devices
            or any(not isinstance(device, str) or not device for device in devices)
            or len(set(devices)) != len(devices)
            or profile['ExpirationDate'].replace(tzinfo=datetime.timezone.utc) <= datetime.datetime.now(datetime.timezone.utc)):
        raise RuntimeError('iOS development profile ownership/device/capability differs: ' + role)
    return teams[0]


def authorized_entitlements(claims, allowed, role):
    for key, claim in claims.items():
        permitted = allowed.get(key)
        if (isinstance(claim, list) and (not isinstance(permitted, list) or any(item not in permitted for item in claim))
                or not isinstance(claim, list) and claim != permitted):
            raise RuntimeError('iOS process entitlement is not authorized: ' + role + ':' + key)


def physical_signing_inputs(identity=None, agent_profile=None, packet_tunnel_profile=None,
                            runner_profile=None, device_udids=()):
    profiles = {'agent': agent_profile, 'packet-tunnel': packet_tunnel_profile, 'runner': runner_profile}
    if not identity and not any(profiles.values()) and not device_udids:
        return None
    if (not identity or identity == '-' or not identity.strip() or not all(profiles.values())
            or not device_udids or any(not isinstance(device, str) or not device for device in device_udids)
            or len(set(device_udids)) != len(device_udids)):
        raise ValueError('Physical iOS signing requires one explicit certificate identity, all three profiles and unique device UDIDs')
    return {'identity': identity, 'profiles': {role: Path(path).resolve(strict=True) for role, path in profiles.items()},
            'deviceUDIDs': list(device_udids)}


def physical_signing_configuration(source, inputs):
    identities = subprocess.run(['security', 'find-identity', '-v', '-p', 'codesigning'],
                                check=True, capture_output=True, text=True).stdout
    matches = [(sha, name) for sha, name in re.findall(r'([A-F0-9]{40}) "([^"\n]+)"', identities)
               if sha.casefold() == inputs['identity'].casefold() or name == inputs['identity']]
    if len(matches) != 1:
        raise RuntimeError('Physical iOS signing requires one exact existing valid certificate identity')
    identity, _ = matches[0]
    selected, team, certificate = {}, None, None
    bundle_ids = {role: bundle_id for role, bundle_id, _ in COMPONENTS}
    for role, path in inputs['profiles'].items():
        raw = path.read_bytes()
        # Decode the same immutable profile bytes which will be embedded after
        # compilation, rather than reselecting a file during signing.
        with tempfile.TemporaryDirectory(prefix='vilox-ios-profile-') as directory:
            frozen = Path(directory) / 'profile.mobileprovision'
            frozen.write_bytes(raw)
            profile = decode_profile(frozen)
        actual_team = profile_process(profile, bundle_ids[role], role)
        certs = [cert for cert in profile.get('DeveloperCertificates', [])
                 if hashlib.sha1(cert).hexdigest().upper() == identity]
        if (len(certs) != 1
                or not set(inputs['deviceUDIDs']).issubset(profile['ProvisionedDevices'])
                or team is not None and actual_team != team
                or certificate is not None and certs[0] != certificate):
            raise RuntimeError('Physical iOS profiles must match the selected certificate and Team and cover every configured device: ' + role)
        team, certificate = actual_team, certs[0]
        claims = plistlib.loads((source / PROCESS_ENTITLEMENTS[role]).read_bytes())
        if (claims.get('com.apple.security.application-groups') != [APP_GROUP]
                or claims.get('com.apple.developer.networking.networkextension', []) !=
                ([] if role == 'runner' else ['packet-tunnel-provider'])):
            raise RuntimeError('Physical iOS source capability differs: ' + role)
        claims.update({'application-identifier': team + '.' + bundle_ids[role],
                       'com.apple.developer.team-identifier': team, 'get-task-allow': True})
        authorized_entitlements(claims, profile['Entitlements'], role)
        selected[role] = {'bytes': raw, 'sha256': hashlib.sha256(raw).hexdigest(), 'claims': claims,
                          'deviceUDIDs': profile['ProvisionedDevices']}
    subject = subprocess.run(['openssl', 'x509', '-inform', 'DER', '-noout', '-subject', '-nameopt', 'RFC2253'],
                             input=certificate, check=True, capture_output=True).stdout.decode()
    if re.findall(r'(?:^|,)OU=([^,\r\n]+)', subject.removeprefix('subject=').strip()) != [team]:
        raise RuntimeError('Physical iOS certificate Team differs from the exact profiles')
    return {'identity': identity, 'team': team, 'deviceUDIDs': inputs['deviceUDIDs'], 'profiles': selected}


def sign_physical_products(source, products, configuration):
    root = products / 'Debug-iphoneos'
    with tempfile.TemporaryDirectory(prefix='vilox-ios-signing-') as directory:
        claims_root = Path(directory)
        for role, _, relative in COMPONENTS:
            bundle = root / relative
            component_code_role(bundle, role)
            if plistlib.loads((bundle / 'Info.plist').read_bytes()).get('CFBundleSupportedPlatforms') != ['iPhoneOS']:
                raise RuntimeError('Physical signing cannot sign a simulator product: ' + role)
            if role in configuration['profiles']:
                profile = configuration['profiles'][role]
                (bundle / 'embedded.mobileprovision').write_bytes(profile['bytes'])
                (claims_root / (role + '.plist')).write_bytes(plistlib.dumps(profile['claims']))
        # Nested loadable code has no process profile or Agent entitlements.
        # Sign inner containers first, never --deep-sign the ownership graph.
        nested = sorted((path for path in root.rglob('*') if path.suffix in ('.framework', '.dylib')),
                        key=lambda path: len(path.parts), reverse=True)
        for path in nested:
            subprocess.run(['codesign', '--force', '--sign', configuration['identity'], '--timestamp=none', str(path)], check=True)
            if actual_entitlements(path):
                raise RuntimeError('Nested iOS loadable code must not claim process entitlements: ' + str(path))
        by_role = {role: relative for role, _, relative in COMPONENTS}
        for role in ('automation-test', 'packet-tunnel', 'agent', 'runner'):
            claims = ([] if role == 'automation-test' else
                      ['--generate-entitlement-der', '--entitlements', str(claims_root / (role + '.plist'))])
            subprocess.run(['codesign', '--force', '--sign', configuration['identity'], '--timestamp=none',
                            *claims, str(root / by_role[role])], check=True)
        environment = dict(os.environ)
        environment.pop('CODE_SIGNING_ALLOWED', None)
        environment.pop('PLATFORM_NAME', None)
        subprocess.run(['python3', str(source / 'brand-runner.py'), '--products', str(root), '--check-only'],
                       check=True, env=environment)


def actual_entitlements(bundle):
    result = subprocess.run(['codesign', '-d', '--entitlements', ':-', str(bundle)],
                            check=True, capture_output=True)
    return plistlib.loads(result.stdout) if result.stdout.strip() else {}


def process_entitlements(bundle, role, mode, certificate):
    entitlement = actual_entitlements(bundle)
    if role == 'automation-test':
        # XCTest runs inside the Runner process. Giving its MH_BUNDLE a
        # separate application identity/capability claim is not provisioning it.
        if entitlement:
            raise RuntimeError('XCTest loadable code must not claim process entitlements')
        return
    if entitlement.get('com.apple.security.application-groups') != [APP_GROUP]:
        raise RuntimeError('iOS process lacks its actual App Group entitlement: ' + role)
    network = entitlement.get('com.apple.developer.networking.networkextension', [])
    if network != ([] if role == 'runner' else ['packet-tunnel-provider']):
        raise RuntimeError('iOS process Network Extension entitlement differs: ' + role)
    profile_path = bundle / 'embedded.mobileprovision'
    if mode == 'ad-hoc':
        if profile_path.exists():
            raise RuntimeError('Ad-hoc iOS process must not borrow a phone profile: ' + role)
        return
    if not profile_path.is_file():
        raise RuntimeError('Certificate-signed iOS process requires its profile: ' + role)
    profile = decode_profile(profile_path)
    authorized = profile.get('Entitlements', {})
    bundle_id = plistlib.loads((bundle / 'Info.plist').read_bytes())['CFBundleIdentifier']
    team = profile_process(profile, bundle_id, role)
    if (entitlement.get('application-identifier') != authorized['application-identifier']
            or entitlement.get('com.apple.developer.team-identifier') != team
            or certificate not in profile.get('DeveloperCertificates', [])):
        raise RuntimeError('iOS process signature/profile ownership differs: ' + role)
    authorized_entitlements(entitlement, authorized, role)
    return profile


def signature(bundle, role, *, unsigned_build=False, profile_records=None):
    component_code_role(bundle, role)
    result = subprocess.run(['codesign', '-dvv', str(bundle)], capture_output=True, text=True)
    if result.returncode:
        if 'code object is not signed at all' not in result.stderr:
            raise RuntimeError('iOS bundle signature could not be inspected: ' + str(bundle))
        return {'signatureMode': 'unsigned', 'signerSHA256': '', 'profileSHA256': ''}
    mode = 'ad-hoc' if 'Signature=adhoc' in result.stderr else 'certificate'
    if unsigned_build:
        if mode == 'certificate':
            raise RuntimeError('Unexpected certificate signature in an explicitly unsigned build: ' + str(bundle))
        # CODE_SIGNING_ALLOWED=NO still permits ld to emit an ad-hoc
        # CodeDirectory for a Mach-O slice. It has no sealed bundle resources
        # and cannot establish an installable signed application.
        if 'linker-signed' in result.stderr:
            return {'signatureMode': 'unsigned', 'signerSHA256': '', 'profileSHA256': '',
                    'linkerSignatureObserved': True}
    subprocess.run(['codesign', '--verify', '--deep', '--strict', str(bundle)], check=True,
                   capture_output=True)
    signer = ''
    certificate = None
    if mode == 'certificate':
        with tempfile.TemporaryDirectory(prefix='vilox-agent-signer-') as temporary:
            prefix = str(Path(temporary) / 'certificate')
            subprocess.run(['codesign', '-d', '--extract-certificates=' + prefix, str(bundle)],
                           check=True, capture_output=True)
            certificate = Path(prefix + '0').read_bytes()

            signer = hashlib.sha256(certificate).hexdigest()
            subject = subprocess.run(['openssl', 'x509', '-inform', 'DER', '-noout', '-subject',
                                      '-nameopt', 'RFC2253'], input=certificate,
                                     check=True, capture_output=True).stdout.decode()
            teams = re.findall(r'(?:^|,)OU=([^,\r\n]+)', subject.removeprefix('subject=').strip())
            directory_teams = re.findall(r'^TeamIdentifier=(.+)$', result.stderr, re.MULTILINE)
            if len(teams) != 1 or directory_teams != teams:
                raise RuntimeError('Actual CodeDirectory Team differs from signing certificate: ' + role)
    elif re.findall(r'^TeamIdentifier=(.+)$', result.stderr, re.MULTILINE) != ['not set']:
        raise RuntimeError('Ad-hoc iOS code must not claim a signing Team: ' + role)
    actual_profile = process_entitlements(bundle, role, mode, certificate)
    if actual_profile is not None and profile_records is not None:
        profile_records[role] = actual_profile
    profile = bundle / 'embedded.mobileprovision'
    return {'signatureMode': mode, 'signerSHA256': signer,
            'profileSHA256': digest(profile) if profile.is_file() else ''}


def matching_process_profiles(profiles):
    if (set(profiles) != set(PROCESS_ENTITLEMENTS)
            or len({tuple(profile['TeamIdentifier']) for profile in profiles.values()}) != 1):
        raise RuntimeError('iOS Agent, PacketTunnel and Runner profiles must authorize the same Team')


def freeze(source, products, destination, kind, *, source_build_verified=False, signing_intent=None):
    """Copy exact products, then derive identities from that retained copy."""
    if source_build_verified:
        if signing_intent not in ('unsigned', 'simulator-ad-hoc', 'physical-certificate'):
            raise RuntimeError('Current-source delivery requires its explicit signing intent')
    elif signing_intent is not None:
        raise RuntimeError('External products cannot claim a current-source signing recipe')
    signing_intent = signing_intent or 'external-products'
    descriptors = list(products.glob('*.xctestrun'))
    if len(descriptors) != 1:
        raise RuntimeError('Exactly one hostless ViloxAutomation xctestrun is required')
    suffix = 'Debug-iphoneos' if kind == 'physical' else 'Debug-iphonesimulator'
    destination.mkdir(parents=True, exist_ok=False)
    target = destination / suffix
    target.mkdir()
    for name in ('ViloxAgent.app', 'ViloxAutomation-Runner.app'):
        shutil.copytree(products / suffix / name, target / name, symlinks=True)
    shutil.copy2(descriptors[0], destination / descriptors[0].name)
    components, profiles = [], {}
    for role, bundle_id, relative in COMPONENTS:
        bundle = target / relative
        info = plistlib.loads((bundle / 'Info.plist').read_bytes())
        executable = info.get('CFBundleExecutable', '')
        if (info.get('CFBundleIdentifier') != bundle_id or not executable
                or Path(executable).name != executable):
            raise RuntimeError('iOS delivery bundle identity differs: ' + role)
        component = {'role': role, 'bundleId': bundle_id,
                     'path': bundle.relative_to(destination).as_posix(),
                     'executableSHA256': digest(bundle / executable),
                     **signature(bundle, role, unsigned_build=signing_intent == 'unsigned', profile_records=profiles)}
        components.append(component)
    modes = {c['signatureMode'] for c in components}
    state = 'signed' if modes == {'certificate'} else 'ad-hoc' if modes == {'ad-hoc'} else 'unsigned'
    if signing_intent == 'simulator-ad-hoc' and (kind != 'simulator' or state != 'ad-hoc'):
        raise RuntimeError('Simulator delivery requires four fully signed ad-hoc components')
    if signing_intent == 'unsigned' and state != 'unsigned':
        raise RuntimeError('Explicitly unsigned build unexpectedly produced a signed delivery')
    if signing_intent == 'physical-certificate' and (kind != 'physical' or state != 'signed'):
        raise RuntimeError('Physical certificate delivery requires four certificate-signed iPhoneOS components')
    if state == 'signed' and len({c['signerSHA256'] for c in components}) != 1:
        raise RuntimeError('iOS process and loadable XCTest must use the same signing certificate')
    if state == 'signed':
        matching_process_profiles(profiles)
    value = {'format': FORMAT, 'descriptor': descriptors[0].name, 'signingState': state,
             'sourceSHA256': source_identity(source), 'components': components,
             'buildProvenance': {'mode': 'current-source-build' if source_build_verified
                                 else 'external-products-source-unverified',
                                 'sourceBuildVerified': source_build_verified,
                                 'signingIntent': signing_intent}}
    (destination / MANIFEST).write_text(json.dumps(value, indent=2, sort_keys=True) + '\n')
    verify(destination)
    return value


def verify(root):
    value = json.loads((root / MANIFEST).read_text())
    if value.get('format') != FORMAT or len(value.get('components', [])) != len(COMPONENTS):
        raise RuntimeError('Invalid iOS Agent delivery manifest')
    provenance = value.get('buildProvenance', {})
    if (provenance.get('mode') not in ('current-source-build', 'external-products-source-unverified')
            or provenance.get('sourceBuildVerified') is not
            (provenance.get('mode') == 'current-source-build')
            or provenance.get('signingIntent') not in
            (('unsigned', 'simulator-ad-hoc', 'physical-certificate') if provenance['sourceBuildVerified'] else ('external-products',))):
        raise RuntimeError('Invalid iOS Agent build provenance')
    unsigned_build = provenance['signingIntent'] == 'unsigned'
    declared = {c['role']: c for c in value['components']}
    profiles = {}
    for role, bundle_id, _ in COMPONENTS:
        component = declared[role]
        relative = Path(component['path'])
        if relative.is_absolute() or '..' in relative.parts or component['bundleId'] != bundle_id:
            raise RuntimeError('Invalid iOS Agent component path or bundle')
        bundle = root / relative
        info = plistlib.loads((bundle / 'Info.plist').read_bytes())
        observed_signature = signature(bundle, role, unsigned_build=unsigned_build, profile_records=profiles)
        if (info['CFBundleIdentifier'] != bundle_id
                or digest(bundle / info['CFBundleExecutable']) != component['executableSHA256']
                or observed_signature != {k: component.get(k) for k in observed_signature}):
            raise RuntimeError('iOS Agent product changed: ' + role)
        if provenance['signingIntent'] == 'physical-certificate' and info.get('CFBundleSupportedPlatforms') != ['iPhoneOS']:
            raise RuntimeError('Physical certificate delivery requires actual iPhoneOS products')
    agent = Path(declared['agent']['path'])
    runner = Path(declared['runner']['path'])
    if (Path(declared['packet-tunnel']['path']) != agent / 'PlugIns/ViloxPacketTunnel.appex'
            or Path(declared['automation-test']['path']) != runner / 'PlugIns/ViloxAutomation.xctest'):
        raise RuntimeError('iOS Agent embed graph differs')
    descriptor = Path(value['descriptor'])
    if descriptor.name != str(descriptor) or descriptor.suffix != '.xctestrun' or not (root / descriptor).is_file():
        raise RuntimeError('iOS Agent xctestrun missing')
    modes = {component['signatureMode'] for component in value['components']}
    state = 'signed' if modes == {'certificate'} else 'ad-hoc' if modes == {'ad-hoc'} else 'unsigned'
    if (value.get('signingState') != state
            or provenance['signingIntent'] == 'simulator-ad-hoc' and state != 'ad-hoc'
            or provenance['signingIntent'] == 'physical-certificate' and state != 'signed'
            or unsigned_build and state != 'unsigned'):
        raise RuntimeError('iOS Agent delivery signing state differs from actual components')
    if state == 'signed' and len({c['signerSHA256'] for c in value['components']}) != 1:
        raise RuntimeError('iOS process and loadable XCTest must use the same signing certificate')
    if state == 'signed':
        matching_process_profiles(profiles)
    return value


def build(source, destination, *, kind='physical', derived=None, physical_signing=None):
    if not (source / 'Vilox.xcodeproj/project.pbxproj').is_file():
        raise RuntimeError('Generate the authoritative iOS project before building Agent delivery')
    before = source_identity(source)
    validate_source_inputs(source)
    if physical_signing is not None and kind != 'physical':
        raise ValueError('Physical signing configuration cannot be used for an iOS simulator')
    signing_configuration = physical_signing_configuration(source, physical_signing) if physical_signing is not None else None
    with tempfile.TemporaryDirectory(prefix='vilox-ios-agent-') as temporary:
        derived = derived or Path(temporary) / 'DerivedData'
        sdk = 'iphoneos' if kind == 'physical' else 'iphonesimulator'
        platform = 'iOS' if kind == 'physical' else 'iOS Simulator'
        signing = (['CODE_SIGNING_ALLOWED=NO', 'CODE_SIGNING_REQUIRED=NO'] if kind == 'physical'
                   else ['CODE_SIGNING_ALLOWED=YES', 'CODE_SIGNING_REQUIRED=YES', 'CODE_SIGN_IDENTITY=-',
                         'CODE_SIGN_STYLE=Manual', 'DEVELOPMENT_TEAM=', 'PROVISIONING_PROFILE_SPECIFIER='])
        command = ['xcodebuild', '-quiet', '-project', str(source / 'Vilox.xcodeproj'), '-configuration', 'Debug',
                   '-sdk', sdk, '-destination', 'generic/platform=' + platform, '-derivedDataPath', str(derived),
                   *signing]
        environment = dict(os.environ)
        # Only the explicit delivery configuration supplies phone signing.
        environment.pop('VILOX_RUNNER_SIGNING_IDENTITY', None)
        environment.pop('VILOX_RUNNER_PROFILE', None)
        # Compilation does not run XCTest or install/launch an application.
        for scheme, action in [('ViloxAgent', 'build'), ('ViloxAutomation', 'build-for-testing')]:
            subprocess.run(command + ['-scheme', scheme, action], check=True, env=environment)
        if kind == 'simulator':
            # Xcode's simulator signing may omit these authored capabilities.
            # Sign the actual extension process first, then its containing app;
            # brand-runner owns the distinct Runner process and loadable test.
            for role, relative, entitlements in (
                    ('packet-tunnel', COMPONENTS[1][2], 'PacketTunnel/PacketTunnel.entitlements'),
                    ('agent', COMPONENTS[0][2], 'AgentApp/Agent.entitlements')):
                bundle = derived / 'Build/Products/Debug-iphonesimulator' / relative
                component_code_role(bundle, role)
                subprocess.run(['codesign', '--force', '--sign', '-', '--entitlements',
                                str(source / entitlements), str(bundle)], check=True)
        if signing_configuration is not None:
            sign_physical_products(source, derived / 'Build/Products', signing_configuration)
        if source_identity(source) != before:
            raise RuntimeError('Authoritative iOS source changed during delivery build')
        return freeze(source, derived / 'Build/Products', destination, kind, source_build_verified=True,
                      signing_intent=('physical-certificate' if signing_configuration is not None else
                                      'unsigned' if kind == 'physical' else 'simulator-ad-hoc'))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--kind', choices=['physical', 'simulator'], default='physical')
    parser.add_argument('--products', type=Path,
                        help='freeze existing explicitly built/signed Build/Products without signing')
    parser.add_argument('--sign-identity', help='explicit existing Apple certificate identity for a physical source build')
    parser.add_argument('--agent-profile', type=Path, help='exact Agent development profile')
    parser.add_argument('--packet-tunnel-profile', type=Path, help='exact embedded PacketTunnel development profile')
    parser.add_argument('--runner-profile', type=Path, help='exact XCTest Runner development profile')
    parser.add_argument('--device-udid', action='append', default=[], help='iPhone UDID which every profile must cover; repeat for each intended device')
    parser.add_argument('--check-inputs', action='store_true',
                        help='validate source, entitlement and generated target inputs without building')
    args = parser.parse_args()
    try:
        signing = physical_signing_inputs(args.sign_identity, args.agent_profile, args.packet_tunnel_profile,
                                         args.runner_profile, args.device_udid)
        if signing is not None and (args.kind != 'physical' or args.products is not None):
            parser.error('physical signing options apply only to a physical source build, never --products or simulator')
    except (ValueError, OSError) as error:
        parser.error(str(error))
    result = (validate_source_inputs(args.source) if args.check_inputs else
              freeze(args.source, args.products, args.output, args.kind) if args.products
              else build(args.source, args.output, kind=args.kind, physical_signing=signing))
    if args.check_inputs and signing is not None:
        checked = physical_signing_configuration(args.source, signing)
        result['physicalSigning'] = {'identity': checked['identity'], 'team': checked['team'],
                                    'deviceUDIDs': checked['deviceUDIDs'],
                                    'profiles': {role: {'sha256': value['sha256'], 'deviceUDIDs': value['deviceUDIDs']}
                                                 for role, value in checked['profiles'].items()}}
    print(json.dumps(result))


if __name__ == '__main__':
    main()
