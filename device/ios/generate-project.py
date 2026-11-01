#!/usr/bin/env python3
"""Deterministic local Xcode project. It never registers IDs, devices, profiles or certificates."""
from pathlib import Path
import hashlib,plistlib,json
ROOT=Path(__file__).resolve().parent
for folder in ['Runner']:
    (ROOT/folder/'AppGroup.entitlements').write_bytes(plistlib.dumps({}))
ID=lambda s:hashlib.sha256(s.encode()).hexdigest()[:24].upper()
q=lambda s:json.dumps(str(s))
objects={}
def add(key,body):objects[ID(key)]=body;return ID(key)
shared=['Shared/JSONValue.swift','Shared/Generated.swift','Shared/NativeIdentity.swift']
runner=['Runner/ExecutionSession.swift','Runner/NativeSelector.swift','Runner/NativeEvents.m','Runner/NativeReadError.swift','Runner/NativeExecutor.swift','Runner/NativeServer.swift','Runner/ViloxAutomationTests.swift']
demo=['Demo/ContentView.swift','Demo/ViloxDemoApp.swift','Demo/ExecutionProbeView.swift','Demo/ProxyAuthentication.swift','Demo/BusinessView.swift','Demo/NetworkClient.swift']
files=list(dict.fromkeys(shared+runner))+['Runner/NativeEvents.h','Runner/Bridging.h',*demo,'Demo/hybrid.html','Shared/schema.json','Assets.xcassets']
for f in files:add('ref:'+f,f'isa = PBXFileReference; lastKnownFileType = {"folder.assetcatalog" if f.endswith(".xcassets") else "text.json" if f.endswith("json") else "sourcecode.c.objc" if f.endswith(".m") else "sourcecode.c.h" if f.endswith(".h") else "text.html" if f.endswith(".html") else "sourcecode.swift"}; path = {q(f)}; sourceTree = "<group>";')
products=[];targets=[];configs=[]
for target,typ,bundle,sources in [('ViloxAutomation','bundle.ui-testing','dev.vilox.automation',shared+runner),('ViloxDemo','application','dev.vilox.demo',demo)]:
 ext='app' if typ=='application' else 'xctest';prod=add('product:'+target,f'isa = PBXFileReference; explicitFileType = {"wrapper.application" if ext=="app" else "wrapper.cfbundle"}; path = {target}.{ext}; sourceTree = BUILT_PRODUCTS_DIR;');products.append(prod)
 build=[]
 for f in sources:build.append(add('build:'+target+f,f'isa = PBXBuildFile; fileRef = {ID("ref:"+f)};'))
 phase=add('sources:'+target,'isa = PBXSourcesBuildPhase; buildActionMask = 2147483647; files = ('+','.join(build)+'); runOnlyForDeploymentPostprocessing = 0;')
 resourceFiles=['Shared/schema.json','Assets.xcassets']+(['Demo/hybrid.html'] if target=='ViloxDemo' else [])
 resourceRefs=[add('resource:'+target+f,f'isa = PBXBuildFile; fileRef = {ID("ref:"+f)};') for f in resourceFiles]
 resources=add('resources:'+target,'isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = ('+','.join(resourceRefs)+'); runOnlyForDeploymentPostprocessing = 0;')
 frameworks=add('frameworks:'+target,'isa = PBXFrameworksBuildPhase; buildActionMask = 2147483647; files = (); runOnlyForDeploymentPostprocessing = 0;')
 names=[]
 for name in ['Debug','Release']:
  settings={'PRODUCT_NAME':target,'MARKETING_VERSION':'1.1.1','CURRENT_PROJECT_VERSION':'4','PRODUCT_BUNDLE_IDENTIFIER':bundle,'SWIFT_VERSION':'5.0','IPHONEOS_DEPLOYMENT_TARGET':'16.0','SDKROOT':'iphoneos','TARGETED_DEVICE_FAMILY':'1,2','CODE_SIGN_STYLE':'Manual','GENERATE_INFOPLIST_FILE':'YES','INFOPLIST_KEY_CFBundleDisplayName':'Vilox Agent' if target=='ViloxAutomation' else 'Vilox Demo','ENABLE_USER_SCRIPT_SANDBOXING':'YES','SWIFT_OPTIMIZATION_LEVEL':'-Onone' if name=='Debug' else '-O'}
  settings['ASSETCATALOG_COMPILER_APPICON_NAME']='AppIcon'
  if target=='ViloxAutomation':settings['CODE_SIGN_ENTITLEMENTS']='Runner/AppGroup.entitlements'
  if typ=='bundle.ui-testing':settings.update(SWIFT_OBJC_BRIDGING_HEADER='Runner/Bridging.h',CLANG_ENABLE_OBJC_ARC='YES')
  if target=='ViloxDemo':settings.update(INFOPLIST_FILE='Demo/Info.plist',GENERATE_INFOPLIST_FILE='NO')
  names.append(add('cfg:'+target+name,'isa = XCBuildConfiguration; name = '+name+'; buildSettings = {'+''.join(q(k)+' = '+q(v)+';' for k,v in settings.items())+'};'))
 cfg=add('cfglist:'+target,'isa = XCConfigurationList; buildConfigurations = ('+','.join(names)+'); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release;')
 deps=[]
 targets.append(add('target:'+target,f'isa = PBXNativeTarget; buildConfigurationList = {cfg}; buildPhases = ({phase},{frameworks},{resources}); buildRules = (); dependencies = ('+','.join(deps)+f'); name = {target}; productName = {target}; productReference = {prod}; productType = "com.apple.product-type.{typ}";'))
main=add('main','isa = PBXGroup; children = ('+','.join(ID('ref:'+f) for f in files)+','+ID('products')+'); sourceTree = "<group>";')
add('products','isa = PBXGroup; children = ('+','.join(products)+'); name = Products; sourceTree = "<group>";')
for name in ['Debug','Release']:configs.append(add('projectcfg:'+name,f'isa = XCBuildConfiguration; name = {name}; buildSettings = {{ CLANG_ENABLE_MODULES = YES; }};'))
projectcfg=add('projectcfglist','isa = XCConfigurationList; buildConfigurations = ('+','.join(configs)+'); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release;')
add('project',f'isa = PBXProject; attributes = {{ LastUpgradeCheck = 2700;  }}; buildConfigurationList = {projectcfg}; compatibilityVersion = "Xcode 14.0"; developmentRegion = en; knownRegions = (en,Base); mainGroup = {main}; productRefGroup = {ID("products")}; projectDirPath = ""; projectRoot = ""; targets = ('+','.join(targets)+');')
project=ROOT/'Vilox.xcodeproj';project.mkdir(exist_ok=True)
(project/'project.pbxproj').write_text('// !$*UTF8*$!\n{ archiveVersion = 1; classes = {}; objectVersion = 56; objects = {\n'+''.join(f'{k} = {{{v}}};\n' for k,v in objects.items())+f'}}; rootObject = {ID("project")}; }}\n')
schemes=project/'xcshareddata/xcschemes';schemes.mkdir(parents=True,exist_ok=True)
(schemes/'ViloxAutomation.xcscheme').write_text(f'''<?xml version="1.0" encoding="UTF-8"?><Scheme LastUpgradeVersion="2700" version="1.3"><BuildAction parallelizeBuildables="YES" buildImplicitDependencies="YES"><BuildActionEntries><BuildActionEntry buildForTesting="YES" buildForRunning="YES" buildForProfiling="NO" buildForArchiving="NO" buildForAnalyzing="YES"><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxAutomation')}" BuildableName="ViloxAutomation.xctest" BlueprintName="ViloxAutomation" ReferencedContainer="container:Vilox.xcodeproj"/></BuildActionEntry></BuildActionEntries><PostActions><ExecutionAction ActionType="Xcode.IDEStandardExecutionActionsCore.ExecutionActionType.ShellScriptAction"><ActionContent title="Brand Vilox Agent and verify signature" scriptText="/usr/bin/env python3 &quot;$SRCROOT/brand-runner.py&quot; --products &quot;$BUILT_PRODUCTS_DIR&quot;"><EnvironmentBuildable><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxAutomation')}" BuildableName="ViloxAutomation.xctest" BlueprintName="ViloxAutomation" ReferencedContainer="container:Vilox.xcodeproj"/></EnvironmentBuildable></ActionContent></ExecutionAction></PostActions></BuildAction><TestAction buildConfiguration="Debug" selectedDebuggerIdentifier="Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier="Xcode.IDEFoundation.Launcher.LLDB" shouldUseLaunchSchemeArgsEnv="YES"><Testables><TestableReference skipped="NO"><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxAutomation')}" BuildableName="ViloxAutomation.xctest" BlueprintName="ViloxAutomation" ReferencedContainer="container:Vilox.xcodeproj"/></TestableReference></Testables></TestAction></Scheme>''')
print('Generated project and shared UI-test scheme; no signing or account operations.')
(schemes/'ViloxDemo.xcscheme').write_text(f'''<?xml version="1.0" encoding="UTF-8"?><Scheme LastUpgradeVersion="2700" version="1.3"><BuildAction parallelizeBuildables="YES" buildImplicitDependencies="YES"><BuildActionEntries><BuildActionEntry buildForTesting="YES" buildForRunning="YES" buildForProfiling="YES" buildForArchiving="YES" buildForAnalyzing="YES"><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxDemo')}" BuildableName="ViloxDemo.app" BlueprintName="ViloxDemo" ReferencedContainer="container:Vilox.xcodeproj"/></BuildActionEntry></BuildActionEntries></BuildAction></Scheme>''')
