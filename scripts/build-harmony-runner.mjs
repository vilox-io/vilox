import {execFile} from 'node:child_process';
import {promisify,parseArgs} from 'node:util';
import {mkdir,mkdtemp,readFile,writeFile,copyFile,rm} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {createRequire} from 'node:module';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
const root=fileURLToPath(new URL('../',import.meta.url));
const {values}=parseArgs({options:{'signing-project':{type:'string'},'bundle-id':{type:'string'},'json5-module':{type:'string'},output:{type:'string'},prepare:{type:'boolean'}}});
const JSON5=createRequire(import.meta.url)(values['json5-module']??'json5');
const bundleId=values['bundle-id']??'dev.vela.helper';if(!/^[A-Za-z0-9_.-]+$/.test(bundleId))throw Error('Invalid runner bundle ID');
if(values.prepare&&(!values.output||values['signing-project']))throw Error('Preparation requires --output NEW_DIRECTORY without --signing-project');
if(!values.output)await mkdir(path.join(root,'bin'),{recursive:true});
const parent=values.output?path.resolve(values.output):await mkdtemp(path.join(root,'bin','harmony-runner-build-'));
if(values.output)await mkdir(parent); // Explicit outputs must be new; preserve every existing directory.
const project=await mkdtemp(path.join(parent,'source-'));
const sourceFiles=Object.fromEntries(await Promise.all(['harmony-runner/Capture.test.ets','scripts/build-harmony-runner.mjs'].map(async name=>[name,createHash('sha256').update(await readFile(path.join(root,name))).digest('hex')])));
const buildId=createHash('sha256').update(JSON.stringify({bundleId,sourceFiles})).digest('hex');
const put=async(name,data)=>{const file=path.join(project,name);await mkdir(path.dirname(file),{recursive:true});await writeFile(file,typeof data==='string'?data:JSON.stringify(data,null,2)+'\n',{mode:name==='build-profile.json5'?0o600:0o644});};
const profile={app:{products:[{name:'default',targetSdkVersion:'6.1.1(24)',compatibleSdkVersion:'6.0.0(20)',runtimeOS:'HarmonyOS'}],buildModeSet:[{name:'debug'},{name:'release'}]},modules:[{name:'entry',srcPath:'./entry',targets:[{name:'default',applyToProducts:['default']}]}]};
if(values['signing-project']){const signing=JSON5.parse(await readFile(path.join(path.resolve(values['signing-project']),'build-profile.json5'),'utf8')),configs=signing.app?.signingConfigs,name=signing.app?.products?.[0]?.signingConfig;if(!Array.isArray(configs)||!name||!configs.some(config=>config.name===name))throw Error('Signing project must select its signing configuration');profile.app.signingConfigs=configs;profile.app.products[0].signingConfig=name;}
await put('build-profile.json5',profile);await put('AppScope/app.json5',{app:{bundleName:bundleId,vendor:'Vela',versionCode:1,versionName:'1.0.0',icon:'$media:icon',label:'$string:app_name'}});
await put('AppScope/resources/base/element/string.json',{string:[{name:'app_name',value:'Vela Helper'}]});
await put('AppScope/resources/base/media/icon.svg','<svg xmlns="http://www.w3.org/2000/svg" width="128" height="128"><rect width="128" height="128" rx="24" fill="#2563EB"/><path d="M28 28l36 72 36-72" fill="none" stroke="#fff" stroke-width="12"/></svg>');
await put('oh-package.json5',{modelVersion:'6.0.0',name:'vela-harmony-runner',version:'1.0.0',dependencies:{},devDependencies:{'@ohos/hypium':'1.0.11'}});
await put('hvigorfile.ts',"import {appTasks} from '@ohos/hvigor-ohos-plugin';export default {system:appTasks,plugins:[]};\n");await put('hvigor/hvigor-config.json5',{modelVersion:'6.0.0',dependencies:{}});
await put('entry/build-profile.json5',{apiType:'stageMode',targets:[{name:'default'},{name:'ohosTest'}]});await put('entry/oh-package.json5',{name:'entry',version:'1.0.0',dependencies:{}});
await put('entry/hvigorfile.ts',"import {hapTasks} from '@ohos/hvigor-ohos-plugin';export default {system:hapTasks,plugins:[]};\n");
for(const mode of ['main','ohosTest']){
 await put(`entry/src/${mode}/resources/base/element/color.json`,{color:[{name:'background',value:'#FFFFFF'}]});
 await put(`entry/src/${mode}/resources/base/profile/main_pages.json`,{src:['pages/Index']});
}
await put('entry/src/main/module.json5',{module:{name:'entry',type:'entry',mainElement:'EntryAbility',deviceTypes:['phone','tablet'],deliveryWithInstall:true,installationFree:false,pages:'$profile:main_pages',requestPermissions:[{name:'ohos.permission.INTERNET'}],abilities:[{name:'EntryAbility',srcEntry:'./ets/entryability/EntryAbility.ets',exported:true,startWindowIcon:'$media:icon',startWindowBackground:'$color:background',skills:[{entities:['entity.system.home'],actions:['ohos.want.action.home']}]}]}});
await put('entry/src/main/ets/entryability/EntryAbility.ets',"import {UIAbility} from '@kit.AbilityKit';import {window} from '@kit.ArkUI';export default class EntryAbility extends UIAbility {onWindowStageCreate(stage:window.WindowStage):void {stage.loadContent('pages/Index');}}\n");
await put('entry/src/main/ets/pages/Index.ets',"@Entry @Component struct Index {build() {Column(){Text('Vela Helper');Text('Read-only official TestKit screen capture')}}}\n");
await put('entry/src/ohosTest/module.json5',{module:{name:'entry_test',type:'feature',mainElement:'TestAbility',deviceTypes:['phone','tablet'],deliveryWithInstall:true,installationFree:false,requestPermissions:[{name:'ohos.permission.INTERNET'}],abilities:[{name:'TestAbility',srcEntry:'./ets/testability/TestAbility.ets',exported:true,startWindowIcon:'$media:icon',startWindowBackground:'$color:background'}]}});
await put('entry/src/ohosTest/ets/testability/TestAbility.ets',"import {UIAbility} from '@kit.AbilityKit';import {abilityDelegatorRegistry} from '@kit.TestKit';import {Hypium} from '@ohos/hypium';import captureTest from '../test/Capture.test';export default class TestAbility extends UIAbility {onCreate():void {Hypium.hypiumTest(abilityDelegatorRegistry.getAbilityDelegator(),abilityDelegatorRegistry.getArguments(),captureTest);}}\n");
await put('entry/src/ohosTest/ets/testrunner/VelaScreenRunner.ets',"import TestRunner from '@ohos.application.testRunner';import {abilityDelegatorRegistry} from '@kit.TestKit';export default class VelaScreenRunner implements TestRunner {onPrepare():void {} onRun():void {void abilityDelegatorRegistry.getAbilityDelegator().startAbility({bundleName:abilityDelegatorRegistry.getArguments().bundleName,abilityName:'TestAbility'});}}\n");
await put('entry/src/ohosTest/ets/test/BuildIdentity.ets',`export const BUILD_ID='${buildId}';export const BUNDLE_ID='${bundleId}';\n`);
await put('entry/src/ohosTest/ets/test/Capture.test.ets',await readFile(path.join(root,'harmony-runner/Capture.test.ets'),'utf8'));
if(values.prepare){console.log(JSON.stringify({project,bundleId,buildId,prepared:true}));process.exit(0);}
await promisify(execFile)(process.env.VELA_OHPM_PATH??'/Applications/DevEco-Studio.app/Contents/tools/ohpm/bin/ohpm',['install'],{cwd:project,timeout:120000,maxBuffer:4*1024*1024});
const build=await promisify(execFile)(process.env.VELA_HVIGOR_PATH??'/Applications/DevEco-Studio.app/Contents/tools/hvigor/bin/hvigorw',['--mode','module','-p','product=default','-p','module=entry@ohosTest','assembleHap','--no-daemon'],{cwd:project,env:{...process.env,DEVECO_SDK_HOME:process.env.DEVECO_SDK_HOME??'/Applications/DevEco-Studio.app/Contents/sdk'},timeout:600000,maxBuffer:8*1024*1024});
await writeFile(path.join(parent,'build.log'),build.stdout+'\n'+build.stderr);
const signed=Boolean(values['signing-project']),built=path.join(project,'entry/build/default/outputs/ohosTest/entry-ohosTest-'+(signed?'signed':'unsigned')+'.hap');
const bytes=await readFile(built),hap=path.join(parent,'vela-screen-'+(signed?'signed':'unsigned')+'.hap');await copyFile(built,hap);
const entryBuild=await promisify(execFile)(process.env.VELA_HVIGOR_PATH??'/Applications/DevEco-Studio.app/Contents/tools/hvigor/bin/hvigorw',['--mode','module','-p','product=default','-p','module=entry@default','assembleHap','--no-daemon'],{cwd:project,env:{...process.env,DEVECO_SDK_HOME:process.env.DEVECO_SDK_HOME??'/Applications/DevEco-Studio.app/Contents/sdk'},timeout:600000,maxBuffer:8*1024*1024});
await writeFile(path.join(parent,'build.log'),build.stdout+'\n'+build.stderr+'\n'+entryBuild.stdout+'\n'+entryBuild.stderr);
const entryBytes=await readFile(path.join(project,'entry/build/default/outputs/default/entry-default-'+(signed?'signed':'unsigned')+'.hap')),entryFile='vela-helper-'+(signed?'signed':'unsigned')+'.hap';await writeFile(path.join(parent,entryFile),entryBytes);
const manifest={schema:1,protocol:1,backend:'official-testkit-screen',bundleId,moduleName:'entry_test',runner:'VelaScreenRunner',buildId,signed,hap:path.basename(hap),bytes:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex'),entryHap:{file:entryFile,bytes:entryBytes.length,sha256:createHash('sha256').update(entryBytes).digest('hex')},sourceFiles};
const file=path.join(parent,'manifest.json');await writeFile(file,JSON.stringify(manifest,null,2)+'\n');console.log(JSON.stringify({manifest:file,hap,bundleId,signed,buildId}));
await rm(project,{recursive:true,force:false});
