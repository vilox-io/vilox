#!/usr/bin/env python3
"""Deterministic Xcode targets; never register IDs, devices, profiles or certificates."""
from pathlib import Path
import hashlib
import json

ROOT = Path(__file__).resolve().parent
ID = lambda value: hashlib.sha256(value.encode()).hexdigest()[:24].upper()
q = lambda value: json.dumps(str(value))
objects = {}

def add(key, body):
    objects[ID(key)] = body
    return ID(key)

shared = ['Shared/JSONValue.swift', 'Shared/Generated.swift', 'Shared/NativeIdentity.swift',
          'Shared/PacketCapturePlan.swift', 'Shared/CaptureJournal.swift', 'Shared/NativeNetworkFacts.swift']
runner = ['Runner/ExecutionSession.swift', 'Runner/NativeSelector.swift', 'Runner/NativeEvents.m',
          'Runner/NativeReadError.swift', 'Runner/NativeExecutor.swift', 'Runner/NativeServer.swift',
          'Runner/ViloxAutomationTests.swift']
agent = ['AgentApp/ViloxAgentApp.swift', 'AgentApp/TunnelController.swift',
         'AgentApp/AgentControlMailbox.swift', 'AgentApp/PacketCaptureControl.swift']
provider = ['PacketTunnel/PacketTunnelProvider.swift', 'PacketTunnel/PacketCarrier.swift']
target_specs = [
    ('ViloxAutomation', 'bundle.ui-testing', 'dev.vilox.automation', shared + runner, '16.0'),
    ('ViloxAgent', 'application', 'dev.vilox.agent', shared + agent, '16.0'),
    ('ViloxPacketTunnel', 'app-extension', 'dev.vilox.agent.packet-tunnel', shared + provider, '16.0'),
]
extra = ['Runner/NativeEvents.h', 'Runner/Bridging.h', 'Runner/AppGroup.entitlements',
         'AgentApp/Info.plist', 'AgentApp/Agent.entitlements', 'PacketTunnel/Info.plist',
         'PacketTunnel/PacketTunnel.entitlements', 'Shared/schema.json', 'Assets.xcassets']
files = list(dict.fromkeys(shared + runner + agent + provider + extra))
for path in files:
    kind = ('folder.assetcatalog' if path.endswith('.xcassets') else 'text.plist.entitlements' if path.endswith('.entitlements')
            else 'text.plist.xml' if path.endswith('.plist') else 'text.json' if path.endswith('.json')
            else 'sourcecode.c.objc' if path.endswith('.m') else 'sourcecode.c.h' if path.endswith('.h') else 'sourcecode.swift')
    add('ref:' + path, f'isa = PBXFileReference; lastKnownFileType = {kind}; path = {q(path)}; sourceTree = "<group>";')
products, targets = [], []
for target, typ, bundle, sources, minimum in target_specs:
    ext, kind = ('app', 'wrapper.application') if typ == 'application' else ('appex', 'wrapper.app-extension') if typ == 'app-extension' else ('xctest', 'wrapper.cfbundle')
    product = add('product:' + target, f'isa = PBXFileReference; explicitFileType = {kind}; path = {target}.{ext}; sourceTree = BUILT_PRODUCTS_DIR;')
    products.append(product)
    builds = [add('build:' + target + path, f'isa = PBXBuildFile; fileRef = {ID("ref:" + path)};') for path in sources]
    source_phase = add('sources:' + target, 'isa = PBXSourcesBuildPhase; buildActionMask = 2147483647; files = (' + ','.join(builds) + '); runOnlyForDeploymentPostprocessing = 0;')
    resource_files = ['Shared/schema.json'] + ([] if typ == 'app-extension' else ['Assets.xcassets'])
    resources = [add('resource:' + target + path, f'isa = PBXBuildFile; fileRef = {ID("ref:" + path)};') for path in resource_files]
    resource_phase = add('resources:' + target, 'isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = (' + ','.join(resources) + '); runOnlyForDeploymentPostprocessing = 0;')
    framework_builds = []
    for framework in ['Network.framework', 'Security.framework', 'NetworkExtension.framework']:
        reference = add('framework-ref:' + framework, f'isa = PBXFileReference; lastKnownFileType = wrapper.framework; name = {framework}; path = System/Library/Frameworks/{framework}; sourceTree = SDKROOT;')
        framework_builds.append(add('framework-build:' + target + framework, f'isa = PBXBuildFile; fileRef = {reference};'))
    framework_phase = add('frameworks:' + target, 'isa = PBXFrameworksBuildPhase; buildActionMask = 2147483647; files = (' + ','.join(framework_builds) + '); runOnlyForDeploymentPostprocessing = 0;')
    phases, dependencies = [source_phase, framework_phase, resource_phase], []
    if typ == 'application':
        proxy = add('provider-proxy', f'isa = PBXContainerItemProxy; containerPortal = {ID("project")}; proxyType = 1; remoteGlobalIDString = {ID("target:ViloxPacketTunnel")}; remoteInfo = ViloxPacketTunnel;')
        dependencies.append(add('provider-dependency', f'isa = PBXTargetDependency; target = {ID("target:ViloxPacketTunnel")}; targetProxy = {proxy};'))
        embedded = add('provider-embed', f'isa = PBXBuildFile; fileRef = {ID("product:ViloxPacketTunnel")}; settings = {{ ATTRIBUTES = (RemoveHeadersOnCopy,); }};')
        phases.append(add('provider-embed-phase', f'isa = PBXCopyFilesBuildPhase; buildActionMask = 2147483647; dstPath = ""; dstSubfolderSpec = 13; files = ({embedded}); name = "Embed App Extensions"; runOnlyForDeploymentPostprocessing = 0;'))
    configurations = []
    for name in ['Debug', 'Release']:
        settings = {'PRODUCT_NAME': target, 'MARKETING_VERSION': '1.1.1', 'CURRENT_PROJECT_VERSION': '4',
                    'PRODUCT_BUNDLE_IDENTIFIER': bundle, 'SWIFT_VERSION': '5.0', 'IPHONEOS_DEPLOYMENT_TARGET': minimum,
                    'SDKROOT': 'iphoneos', 'TARGETED_DEVICE_FAMILY': '1,2', 'CODE_SIGN_STYLE': 'Manual',
                    'ENABLE_USER_SCRIPT_SANDBOXING': 'YES', 'ENABLE_DEBUG_DYLIB': 'NO',
                    'SWIFT_OPTIMIZATION_LEVEL': '-Onone' if name == 'Debug' else '-O'}
        if typ == 'bundle.ui-testing':
            settings.update(GENERATE_INFOPLIST_FILE='YES', INFOPLIST_KEY_CFBundleDisplayName='Vilox Automation',
                            ASSETCATALOG_COMPILER_APPICON_NAME='AppIcon',
                            SWIFT_OBJC_BRIDGING_HEADER='Runner/Bridging.h', CLANG_ENABLE_OBJC_ARC='YES')
        elif typ == 'application':
            settings.update(GENERATE_INFOPLIST_FILE='NO', INFOPLIST_FILE='AgentApp/Info.plist',
                            CODE_SIGN_ENTITLEMENTS='AgentApp/Agent.entitlements', ASSETCATALOG_COMPILER_APPICON_NAME='AppIcon',
                            LD_RUNPATH_SEARCH_PATHS='$(inherited) @executable_path/Frameworks')
        else:
            settings.update(GENERATE_INFOPLIST_FILE='NO', INFOPLIST_FILE='PacketTunnel/Info.plist',
                            CODE_SIGN_ENTITLEMENTS='PacketTunnel/PacketTunnel.entitlements', APPLICATION_EXTENSION_API_ONLY='YES',
                            SKIP_INSTALL='YES', LD_RUNPATH_SEARCH_PATHS='$(inherited) @executable_path/Frameworks @executable_path/../../Frameworks')
        configurations.append(add('cfg:' + target + name, 'isa = XCBuildConfiguration; name = ' + name + '; buildSettings = {' + ''.join(q(key) + ' = ' + q(value) + ';' for key, value in settings.items()) + '};'))
    cfg = add('cfglist:' + target, 'isa = XCConfigurationList; buildConfigurations = (' + ','.join(configurations) + '); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release;')
    targets.append(add('target:' + target, f'isa = PBXNativeTarget; buildConfigurationList = {cfg}; buildPhases = (' + ','.join(phases) + '); buildRules = (); dependencies = (' + ','.join(dependencies) + f'); name = {target}; productName = {target}; productReference = {product}; productType = "com.apple.product-type.{typ}";'))
framework_refs = [ID('framework-ref:' + item) for item in ['Network.framework', 'Security.framework', 'NetworkExtension.framework']]
main = add('main', 'isa = PBXGroup; children = (' + ','.join([ID('ref:' + path) for path in files] + framework_refs + [ID('products')]) + '); sourceTree = "<group>";')
add('products', 'isa = PBXGroup; children = (' + ','.join(products) + '); name = Products; sourceTree = "<group>";')
project_cfgs = [add('projectcfg:' + name, f'isa = XCBuildConfiguration; name = {name}; buildSettings = {{ CLANG_ENABLE_MODULES = YES; }};') for name in ['Debug', 'Release']]
project_cfg = add('projectcfglist', 'isa = XCConfigurationList; buildConfigurations = (' + ','.join(project_cfgs) + '); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release;')
add('project', f'isa = PBXProject; attributes = {{ LastUpgradeCheck = 2700; }}; buildConfigurationList = {project_cfg}; compatibilityVersion = "Xcode 14.0"; developmentRegion = en; knownRegions = (en,Base); mainGroup = {main}; productRefGroup = {ID("products")}; projectDirPath = ""; projectRoot = ""; targets = (' + ','.join(targets) + ');')
project = ROOT / 'Vilox.xcodeproj'
project.mkdir(exist_ok=True)
(project / 'project.pbxproj').write_text('// !$*UTF8*$!\n{ archiveVersion = 1; classes = {}; objectVersion = 56; objects = {\n' + ''.join(f'{key} = {{{value}}};\n' for key, value in objects.items()) + f'}}; rootObject = {ID("project")}; }}\n')
schemes = project / 'xcshareddata/xcschemes'
schemes.mkdir(parents=True, exist_ok=True)
for target, typ, _, _, _ in target_specs:
    if typ == 'app-extension':
        continue
    ext = 'app' if typ == 'application' else 'xctest'
    reference = f'<BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID("target:" + target)}" BuildableName="{target}.{ext}" BlueprintName="{target}" ReferencedContainer="container:Vilox.xcodeproj"/>'
    post = '' if typ == 'application' else f'<PostActions><ExecutionAction ActionType="Xcode.IDEStandardExecutionActionsCore.ExecutionActionType.ShellScriptAction"><ActionContent title="Brand execution component and verify wrapper entitlement" scriptText="/usr/bin/env python3 &quot;$SRCROOT/brand-runner.py&quot; --products &quot;$BUILT_PRODUCTS_DIR&quot;"><EnvironmentBuildable>{reference}</EnvironmentBuildable></ActionContent></ExecutionAction></PostActions>'
    action = f'<LaunchAction buildConfiguration="Debug" selectedDebuggerIdentifier="Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier="Xcode.IDEFoundation.Launcher.LLDB" launchStyle="0" useCustomWorkingDirectory="NO" ignoresPersistentStateOnLaunch="NO" debugDocumentVersioning="YES" debugServiceExtension="internal" allowLocationSimulation="YES"><BuildableProductRunnable runnableDebuggingMode="0">{reference}</BuildableProductRunnable></LaunchAction>' if typ == 'application' else f'<TestAction buildConfiguration="Debug" selectedDebuggerIdentifier="Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier="Xcode.IDEFoundation.Launcher.LLDB" shouldUseLaunchSchemeArgsEnv="YES"><Testables><TestableReference skipped="NO">{reference}</TestableReference></Testables></TestAction>'
    (schemes / (target + '.xcscheme')).write_text(f'<?xml version="1.0" encoding="UTF-8"?><Scheme LastUpgradeVersion="2700" version="1.3"><BuildAction parallelizeBuildables="YES" buildImplicitDependencies="YES"><BuildActionEntries><BuildActionEntry buildForTesting="YES" buildForRunning="YES" buildForProfiling="YES" buildForArchiving="YES" buildForAnalyzing="YES">{reference}</BuildActionEntry></BuildActionEntries>{post}</BuildAction>{action}</Scheme>')
print('Generated Agent application, embedded packet extension and independent hostless UI-test executor; no signing/account operations.')
