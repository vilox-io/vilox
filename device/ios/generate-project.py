#!/usr/bin/env python3
"""Deterministic local Xcode project. It never registers IDs, devices, profiles or certificates."""
from pathlib import Path
import argparse,hashlib,plistlib,json,re
ROOT=Path(__file__).resolve().parent
parser=argparse.ArgumentParser();parser.add_argument('--app-group',default='');args=parser.parse_args()
if args.app_group and not re.fullmatch(r'group\.[A-Za-z0-9.-]+',args.app_group):raise SystemExit('Explicit App Group identifier must start with group.')
for folder in ['Runner','Mobile']:
    (ROOT/folder/'AppGroup.entitlements').write_bytes(plistlib.dumps({'com.apple.security.application-groups':[args.app_group]} if args.app_group else {}))
ID=lambda s:hashlib.sha256(s.encode()).hexdigest()[:24].upper()
q=lambda s:json.dumps(str(s))
objects={}
def add(key,body):objects[ID(key)]=body;return ID(key)
shared=['Shared/RuntimeIdentity.swift','Shared/NativeIdentity.swift','Shared/JSONValue.swift','Shared/FenceFile.swift','Shared/Journal.swift','Shared/JournalDigest.swift','Shared/Generated.swift']
mobile=['Shared/JSONValue.swift','Shared/FenceFile.swift','Mobile/ViloxMobile.swift'];runner=['Runner/NativeEvents.m','Runner/NativeReadError.swift','Runner/NativeExecutor.swift','Runner/NativeServer.swift','Runner/ViloxAutomationTests.swift']
files=list(dict.fromkeys(shared+mobile+runner))+['Runner/NativeEvents.h','Runner/Bridging.h','Demo/ContentView.swift','Demo/ViloxDemoApp.swift','Demo/ProxyAuthentication.swift','Demo/BusinessView.swift','Demo/NetworkClient.swift','Demo/hybrid.html','Shared/schema.json','Assets.xcassets']
for f in files:add('ref:'+f,f'isa = PBXFileReference; lastKnownFileType = {"folder.assetcatalog" if f.endswith(".xcassets") else "text.json" if f.endswith("json") else "sourcecode.c.objc" if f.endswith(".m") else "sourcecode.c.h" if f.endswith(".h") else "text.html" if f.endswith(".html") else "sourcecode.swift"}; path = {q(f)}; sourceTree = "<group>";')
products=[];targets=[];configs=[]
for target,typ,bundle,sources in [('ViloxMobile','application','dev.vilox.mobile',mobile),('ViloxAutomation','bundle.ui-testing','dev.vilox.mobile',shared+runner),('ViloxDemo','application','dev.vilox.demo',['Demo/ContentView.swift','Demo/ViloxDemoApp.swift','Demo/ProxyAuthentication.swift','Demo/BusinessView.swift','Demo/NetworkClient.swift'])]:
 ext='app' if typ=='application' else 'xctest';prod=add('product:'+target,f'isa = PBXFileReference; explicitFileType = {"wrapper.application" if ext=="app" else "wrapper.cfbundle"}; path = {target}.{ext}; sourceTree = BUILT_PRODUCTS_DIR;');products.append(prod)
 build=[]
 for f in sources:build.append(add('build:'+target+f,f'isa = PBXBuildFile; fileRef = {ID("ref:"+f)};'))
 phase=add('sources:'+target,'isa = PBXSourcesBuildPhase; buildActionMask = 2147483647; files = ('+','.join(build)+'); runOnlyForDeploymentPostprocessing = 0;')
 resourceFiles=['Shared/schema.json']+(['Assets.xcassets'] if typ=='application' else [])+(['Demo/hybrid.html'] if target=='ViloxDemo' else [])
 resourceRefs=[add('resource:'+target+f,f'isa = PBXBuildFile; fileRef = {ID("ref:"+f)};') for f in resourceFiles]
 resources=add('resources:'+target,'isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = ('+','.join(resourceRefs)+'); runOnlyForDeploymentPostprocessing = 0;')
 frameworks=add('frameworks:'+target,'isa = PBXFrameworksBuildPhase; buildActionMask = 2147483647; files = (); runOnlyForDeploymentPostprocessing = 0;')
 names=[]
 for name in ['Debug','Release']:
  settings={'PRODUCT_NAME':target,'MARKETING_VERSION':'1.9.0','CURRENT_PROJECT_VERSION':'1900000','PRODUCT_BUNDLE_IDENTIFIER':bundle,'SWIFT_VERSION':'5.0','IPHONEOS_DEPLOYMENT_TARGET':'17.0','SDKROOT':'iphoneos','TARGETED_DEVICE_FAMILY':'1,2','CODE_SIGN_STYLE':'Manual','GENERATE_INFOPLIST_FILE':'YES','INFOPLIST_KEY_CFBundleDisplayName':'Vilox Mobile' if target in ['ViloxMobile','ViloxAutomation'] else 'Vilox Demo','INFOPLIST_KEY_VILOXAppGroup':'$(VILOX_APP_GROUP)','VILOX_APP_GROUP':args.app_group,'ENABLE_USER_SCRIPT_SANDBOXING':'YES','SWIFT_OPTIMIZATION_LEVEL':'-Onone' if name=='Debug' else '-O'}
  if typ=='application':settings['ASSETCATALOG_COMPILER_APPICON_NAME']='AppIcon'
  if target in ['ViloxMobile','ViloxAutomation']:settings['CODE_SIGN_ENTITLEMENTS']=('Mobile' if target=='ViloxMobile' else 'Runner')+'/AppGroup.entitlements'
  if typ=='bundle.ui-testing':settings.update(TEST_TARGET_NAME='ViloxMobile',SWIFT_OBJC_BRIDGING_HEADER='Runner/Bridging.h',CLANG_ENABLE_OBJC_ARC='YES')
  if target=='ViloxDemo':settings.update(INFOPLIST_FILE='Demo/Info.plist',GENERATE_INFOPLIST_FILE='NO')
  names.append(add('cfg:'+target+name,'isa = XCBuildConfiguration; name = '+name+'; buildSettings = {'+''.join(q(k)+' = '+q(v)+';' for k,v in settings.items())+'};'))
 cfg=add('cfglist:'+target,'isa = XCConfigurationList; buildConfigurations = ('+','.join(names)+'); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release;')
 deps=[]
 if typ=='bundle.ui-testing':
  proxy=add('proxy:Mobile',f'isa = PBXContainerItemProxy; containerPortal = {ID("project")}; proxyType = 1; remoteGlobalIDString = {ID("target:ViloxMobile")}; remoteInfo = ViloxMobile;')
  deps.append(add('dependency:Mobile',f'isa = PBXTargetDependency; target = {ID("target:ViloxMobile")}; targetProxy = {proxy};'))
 targets.append(add('target:'+target,f'isa = PBXNativeTarget; buildConfigurationList = {cfg}; buildPhases = ({phase},{frameworks},{resources}); buildRules = (); dependencies = ('+','.join(deps)+f'); name = {target}; productName = {target}; productReference = {prod}; productType = "com.apple.product-type.{typ}";'))
main=add('main','isa = PBXGroup; children = ('+','.join(ID('ref:'+f) for f in files)+','+ID('products')+'); sourceTree = "<group>";')
add('products','isa = PBXGroup; children = ('+','.join(products)+'); name = Products; sourceTree = "<group>";')
for name in ['Debug','Release']:configs.append(add('projectcfg:'+name,f'isa = XCBuildConfiguration; name = {name}; buildSettings = {{ CLANG_ENABLE_MODULES = YES; }};'))
projectcfg=add('projectcfglist','isa = XCConfigurationList; buildConfigurations = ('+','.join(configs)+'); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release;')
add('project',f'isa = PBXProject; attributes = {{ LastUpgradeCheck = 2700; TargetAttributes = {{ {ID("target:ViloxAutomation")} = {{ TestTargetID = {ID("target:ViloxMobile")}; }}; }}; }}; buildConfigurationList = {projectcfg}; compatibilityVersion = "Xcode 14.0"; developmentRegion = en; knownRegions = (en,Base); mainGroup = {main}; productRefGroup = {ID("products")}; projectDirPath = ""; projectRoot = ""; targets = ('+','.join(targets)+');')
project=ROOT/'Vilox.xcodeproj';project.mkdir(exist_ok=True)
(project/'project.pbxproj').write_text('// !$*UTF8*$!\n{ archiveVersion = 1; classes = {}; objectVersion = 56; objects = {\n'+''.join(f'{k} = {{{v}}};\n' for k,v in objects.items())+f'}}; rootObject = {ID("project")}; }}\n')
schemes=project/'xcshareddata/xcschemes';schemes.mkdir(parents=True,exist_ok=True)
(schemes/'ViloxAutomation.xcscheme').write_text(f'''<?xml version="1.0" encoding="UTF-8"?><Scheme LastUpgradeVersion="2700" version="1.3"><BuildAction parallelizeBuildables="YES" buildImplicitDependencies="YES"><BuildActionEntries><BuildActionEntry buildForTesting="YES" buildForRunning="YES" buildForProfiling="NO" buildForArchiving="NO" buildForAnalyzing="YES"><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxAutomation')}" BuildableName="ViloxAutomation.xctest" BlueprintName="ViloxAutomation" ReferencedContainer="container:Vilox.xcodeproj"/></BuildActionEntry></BuildActionEntries><PostActions><ExecutionAction ActionType="Xcode.IDEStandardExecutionActionsCore.ExecutionActionType.ShellScriptAction"><ActionContent title="Brand Vilox Mobile and verify signature" scriptText="/usr/bin/env python3 &quot;$SRCROOT/brand-runner.py&quot; --products &quot;$BUILT_PRODUCTS_DIR&quot;"><EnvironmentBuildable><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxAutomation')}" BuildableName="ViloxAutomation.xctest" BlueprintName="ViloxAutomation" ReferencedContainer="container:Vilox.xcodeproj"/></EnvironmentBuildable></ActionContent></ExecutionAction></PostActions></BuildAction><TestAction buildConfiguration="Debug" selectedDebuggerIdentifier="Xcode.DebuggerFoundation.Debugger.LLDB" selectedLauncherIdentifier="Xcode.IDEFoundation.Launcher.LLDB" shouldUseLaunchSchemeArgsEnv="YES"><Testables><TestableReference skipped="NO"><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxAutomation')}" BuildableName="ViloxAutomation.xctest" BlueprintName="ViloxAutomation" ReferencedContainer="container:Vilox.xcodeproj"/></TestableReference></Testables></TestAction></Scheme>''')
print('Generated project and shared UI-test scheme; no signing or account operations.')
(schemes/'ViloxDemo.xcscheme').write_text(f'''<?xml version="1.0" encoding="UTF-8"?><Scheme LastUpgradeVersion="2700" version="1.3"><BuildAction parallelizeBuildables="YES" buildImplicitDependencies="YES"><BuildActionEntries><BuildActionEntry buildForTesting="YES" buildForRunning="YES" buildForProfiling="YES" buildForArchiving="YES" buildForAnalyzing="YES"><BuildableReference BuildableIdentifier="primary" BlueprintIdentifier="{ID('target:ViloxDemo')}" BuildableName="ViloxDemo.app" BlueprintName="ViloxDemo" ReferencedContainer="container:Vilox.xcodeproj"/></BuildActionEntry></BuildActionEntries></BuildAction></Scheme>''')
