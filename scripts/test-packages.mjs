import assert from 'node:assert/strict';
import {execFile as callback} from 'node:child_process';
import {mkdtemp,mkdir,writeFile,rm,readFile,access,readdir} from 'node:fs/promises';
import {promisify,parseArgs} from 'node:util';
import os from 'node:os';import path from 'node:path';import {fileURLToPath} from 'node:url';
import {releaseProfile,packageDirectories,stageProduct,packProduct,assertSafePackageFiles,artifactIdentity} from './pack-product.mjs';

const exec=promisify(callback),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),temporary=await mkdtemp(path.join(os.tmpdir(),'vilox-package-contract-'));
const packages=path.join(temporary,'packages'),project=path.join(temporary,'consumer');await mkdir(packages);await mkdir(project);
const {values}=parseArgs({options:{profile:{type:'string',default:'core'},clean:{type:'boolean'},keep:{type:'boolean'},report:{type:'string'},archives:{type:'string'}}});
const profile=releaseProfile(values.profile);
const cache=path.join(temporary,'npm-cache'),configuration=path.join(temporary,'npmrc'),globalConfiguration=path.join(temporary,'global-npmrc');
await mkdir(cache);await writeFile(configuration,'registry=https://registry.npmjs.org\n');await writeFile(globalConfiguration,'');
const installEnvironment={...process.env};
if(values.clean){
 for(const key of Object.keys(installEnvironment))if(/^npm_config_/i.test(key))delete installEnvironment[key];
 Object.assign(installEnvironment,{npm_config_cache:cache,npm_config_userconfig:configuration,npm_config_globalconfig:globalConfiguration,npm_config_registry:'https://registry.npmjs.org',npm_config_offline:'false'});
}
let passed=false,stage,stopConsumer;
const report={schema:1,status:'running',profile,startedAt:new Date().toISOString(),host:{platform:process.platform,arch:process.arch,node:process.version},consumerOutsideRepository:true,installationFromEmptyCache:Boolean(values.clean),publicRegistry:Boolean(values.clean),scope:'Same-host installation outside the repository; not a clean-machine or physical-device acceptance.',temporary,artifacts:[]};
try{
 if(!values.archives){stage=await stageProduct({root,profile});await packProduct(stage,packages);}
 const archiveDirectory=values.archives?path.resolve(values.archives):packages;
 const viloxArchives=(await readdir(archiveDirectory)).filter(name=>/^vilox-(device|wright|profile-bilibili|workbench)-.*\.tgz$/.test(name));
 assert.equal(viloxArchives.length,packageDirectories(profile).length,'Archive directory must contain exactly the selected Vilox distribution');
 const archives=[];
 for(const directory of packageDirectories(profile)){
  const manifest=JSON.parse(await readFile(path.join(root,directory,'package.json'),'utf8'));
  const archive=path.join(archiveDirectory,manifest.name.replace(/^@/,'').replace('/','-')+'-'+manifest.version+'.tgz');
  const files=(await exec('tar',['-tzf',archive],{timeout:30000,maxBuffer:4*1024*1024})).stdout.trim().split('\n').map(name=>name.replace(/^package\//,''));
  const packedManifest=JSON.parse((await exec('tar',['-xOf',archive,'package/package.json'],{timeout:30000,maxBuffer:1024*1024})).stdout);
  assert.equal(packedManifest.name,manifest.name);assert.equal(packedManifest.version,manifest.version);
  assert.ok(files.some(file=>file.startsWith('dist/')));
  assertSafePackageFiles(files);
  if(directory==='.'){
   assert.equal(packedManifest.viloxDistribution,profile);
   for(const entry of ['dist/cli.js','dist/mcp.js','skills/vilox-testing/SKILL.md','skills/vilox-testing/assets/vilox-icon.png','NOTICE','LICENSE'])assert.ok(files.includes(entry),'Missing product entry: '+entry);
   if(profile==='core'){
    assert.equal(packedManifest.viloxProfiles,undefined);assert.equal(packedManifest.optionalDependencies?.['@vilox/profile-bilibili'],undefined);
    assert.equal(files.some(file=>file.startsWith('dist/profile-bilibili-plugin.')||file==='docs/BILIBILI_AUTOMATION.md'||file==='skills/vilox-testing/references/bilibili.md'),false,'Core package contains business-only files');
   }else{assert.ok(packedManifest.viloxProfiles?.bilibili);assert.ok(files.includes('dist/profile-bilibili-plugin.js'));}
  }
  if(directory==='packages/device'){assert.ok(files.some(file=>/^assets\/host-ocr\/darwin-(arm64|x64)\/vilox-screen-text$/.test(file)),'Missing shipped host OCR');}
  archives.push(archive);
  report.artifacts.push({...await artifactIdentity(archive),name:manifest.name,version:manifest.version});
 }
 await writeFile(path.join(project,'package.json'),JSON.stringify({name:'vilox-package-consumer',private:true,type:'module'}));
 await exec('npm',['install',...archives,...(values.clean?['--registry=https://registry.npmjs.org']:[])],{cwd:project,env:installEnvironment,timeout:300000,maxBuffer:4*1024*1024});
 await writeFile(path.join(project,'contract.vilox.mjs'),`import {test,expect} from '@vilox/wright';test('consumer',async()=>{await expect({n:1}).toEqual({n:1});});\n`);
 await writeFile(path.join(project,'vilox.config.mjs'),`export default {testDir:'.',targets:[{name:'consumer',project:{id:'consumer',name:'Consumer',platform:'android',appId:'dev.vilox.demo'}}]};\n`);
 const env={...process.env,VILOX_HOME:path.join(temporary,'workspace')};
 for(const key of ['VILOX_DEVICE_ASSETS','VILOX_IOS_WDA_ROOT','VILOX_HELPER_APK','VILOX_NETWORK_BINARY','VILOX_DISABLE_PROFILES','NODE_PATH'])delete env[key];
 const cli=path.join(project,'node_modules/@vilox/workbench/dist/cli.js');
 stopConsumer=()=>exec(process.execPath,[cli,'service','stop'],{cwd:project,env,timeout:40000,maxBuffer:1024*1024});
 if(profile==='core')assert.equal(await access(path.join(project,'node_modules/@vilox/profile-bilibili')).then(()=>true,()=>false),false,'Core consumer installed the Bilibili package');
 const profiles=JSON.parse((await exec(process.execPath,[cli,'profiles'],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.deepEqual(profiles.map(value=>value.id),profile==='bilibili'?['bilibili']:[]);
 const requestFile=path.join(project,'request.json');
 await writeFile(requestFile,JSON.stringify({project:{id:'consumer',name:'Consumer',platform:'android',appId:'dev.vilox.demo'},request:{projectId:'consumer',title:'Core plan',goal:'Check foreground',cases:[{id:'foreground',title:'Foreground',goal:'Selected app is foreground',steps:[{id:'observe',title:'Observe',action:{type:'observe',tree:true,screenshot:true}}],checks:[{id:'foreground',kind:'foreground',description:'Expected foreground',target:'dev.vilox.demo',expected:'dev.vilox.demo'}]}]}}));
 const plan=JSON.parse((await exec(process.execPath,[cli,'plan','--file',requestFile],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.equal(plan.cases.length,1);assert.equal(plan.project.appId,'dev.vilox.demo');
 const listed=JSON.parse((await exec(process.execPath,[cli,'list','--config',path.join(project,'vilox.config.mjs')],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.equal(listed.length,1);assert.equal(listed[0].title,'consumer');
 const nativeCheck="import {main} from './node_modules/@vilox/workbench/dist/workbench-cli.js';import {helperArtifact} from './node_modules/@vilox/workbench/dist/helper-install.js';import {readFile} from 'node:fs/promises';import {nativeAsset,wdaAvailable} from '@vilox/device/integration';await main(['status']);const helper=await helperArtifact();const inventory=JSON.parse(await readFile(nativeAsset('inventory.json'),'utf8'));if(helper.sha256!==inventory.files.find(file=>file.path==='vilox-helper.apk').sha256||!await wdaAvailable('simulator'))throw Error('CLI lost shipped native resources');await readFile(nativeAsset('ios-wda/source/scripts/build-ios-wda.mjs'));console.log('native-main verified');";
 const startup=await exec(process.execPath,['--input-type=module','-e',nativeCheck],{cwd:project,env,timeout:30000,maxBuffer:2*1024*1024});
 assert.match(startup.stdout,/native-main verified/);
 const networkHelp=await exec(path.join(project,'node_modules/@vilox/workbench/bin/vilox-network'),['--help'],{cwd:project,env,timeout:10000});
 assert.match(networkHelp.stdout+networkHelp.stderr,/-proxy/);
 const prepare=await exec(process.execPath,[cli,'setup','harmony','--prepare','--output',path.join(temporary,'harmony-prepare')],{cwd:project,env,timeout:30000,maxBuffer:2*1024*1024});
 const prepared=JSON.parse(prepare.stdout.trim().split('\n').at(-1));assert.equal(prepared.prepared,true);assert.equal(prepared.bundleId,'dev.vilox.helper');await access(path.join(prepared.project,'entry/src/ohosTest/ets/test/Capture.test.ets'));
 assert.equal(await access(path.join(env.VILOX_HOME,'runtime/owner.json')).then(()=>true,()=>false),true,'Installed clients must preserve their shared Service');
 const stopped=JSON.parse((await stopConsumer()).stdout);assert.equal(stopped.state,'stopped');assert.equal(stopped.leaseReleased,true);
 assert.equal(await access(path.join(env.VILOX_HOME,'runtime/owner.json')).then(()=>true,()=>false),false,'Explicit stop did not release the isolated Service');
 const result=await exec(process.execPath,['--input-type=module','-e',"import {ActionSchema} from '@vilox/device';import {FrameRecording,DeviceTunnel,LocalScreenTextProvider,ScreenTextConfigSchema,ScreenTextCaptureSchema} from '@vilox/device/integration';import {expect,Locator,Screen,VisualTarget,ScreenTextTarget,GroundedTextTarget,ScreenTextResultSchema,ScreenTextQuerySchema,compareScreenshots,ScreenshotOptionsSchema,StepActionSchema,defineConfig,ProjectSchema} from '@vilox/wright';if(!ActionSchema||!ScreenTextTarget||!GroundedTextTarget||!ScreenTextResultSchema||!ScreenTextQuerySchema||!Screen.prototype.text||!expect.poll||!expect.soft||!Locator.prototype.check||!Locator.prototype.uncheck||!VisualTarget.prototype.tap||typeof expect(new Screen({})).toHaveScreenshot!=='function'||!compareScreenshots||!ScreenshotOptionsSchema||!StepActionSchema||!FrameRecording||!DeviceTunnel||!LocalScreenTextProvider||!ScreenTextConfigSchema||!ScreenTextCaptureSchema||!defineConfig)throw Error('Missing public entry');ProjectSchema.parse({id:'route',name:'Route',platform:'ios',appId:'dev.vilox.demo',updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'127.0.0.1',port:18990}});console.log('entries verified')"],{cwd:project,env,timeout:15000});
 assert.match(result.stdout,/entries verified/);
 const screenTextConsumer=path.join(project,'screen-text-consumer.mjs');
 await writeFile(screenTextConsumer,`import assert from 'node:assert/strict';import {mkdir,writeFile} from 'node:fs/promises';import path from 'node:path';import {LocalScreenTextProvider,encodePng} from '@vilox/device/integration';const records=[],cleanups=[];const directory=path.resolve('ocr-journal');await mkdir(directory,{recursive:true});const ownership={sessionId:'package-offline-ocr',store:{file:(...parts)=>path.join(directory,...parts),put:async(kind,key,value)=>{records.push(structuredClone(value));await writeFile(path.join(directory,key+'.json'),JSON.stringify(value));},get:async()=>{throw Error('unused');}},retainProcess:async(reference,cleanup)=>{cleanups.push({reference,cleanup});}};const result=await new LocalScreenTextProvider({ownership}).recognize({png:encodePng(200,100,Buffer.alloc(200*100*4,255)),config:{provider:'apple-vision',languages:['en-US'],recognitionLevel:'accurate',revision:3,languageCorrection:false,minimumTextHeight:0},capture:{deviceId:'package-offline-fixture',appId:'package-offline-app',observationId:'package-offline-image',imageSource:'device-screen',captureStartedAt:'2026-01-01T00:00:00Z',captureEndedAt:'2026-01-01T00:00:00Z',logicalGeometry:{width:200,height:100},rotation:0},deadline:Date.now()+30000});if(process.platform==='darwin'&&['arm64','x64'].includes(process.arch)){assert.equal(result.status,'completed',JSON.stringify(result.issue));assert.equal(result.lines.length,0);assert.equal(records.at(-1).state,'closed');assert.equal(cleanups.length,1);await cleanups[0].cleanup();assert.equal(records.at(-1).state,'closed');}else{assert.equal(result.status,'unavailable');assert.equal(records.length,0);}console.log(JSON.stringify({status:result.status,scope:result.scope,helperSha256:result.helperSha256,assetsDigest:result.assetsDigest,lines:result.lines.length,host:result.host,retainedCleanupCallbacks:cleanups.length,ownershipClosed:records.length?records.at(-1).state==='closed':true}));`);
 const screenText=JSON.parse((await exec(process.execPath,[screenTextConsumer],{cwd:project,env,timeout:40000,maxBuffer:1024*1024})).stdout);
 const screenTextSdkConsumer=path.join(project,'screen-text-sdk-consumer.mjs');
 await writeFile(screenTextSdkConsumer,`import assert from 'node:assert/strict';import {Screen,ScreenTextResultSchema,ScreenTextInputSchema,ScreenTextQuerySchema,screenTextConfigHash,groundScreenText,CheckSchema} from '@vilox/wright';const config={provider:'apple-vision',languages:['en-US'],recognitionLevel:'accurate',revision:3,languageCorrection:false,minimumTextHeight:0},query={text:'Fixture',match:'exact',minConfidence:.8},result=ScreenTextResultSchema.parse({protocolVersion:1,resultId:'package-typed-fixture',scope:'screen_text',source:'apple-vision',status:'completed',imageHash:'a'.repeat(64),configHash:screenTextConfigHash(config),config,capture:{deviceId:'package-fixture',appId:'dev.vilox.demo',observationId:'package-frame',imageSource:'device-screen',captureStartedAt:'2026-01-01T00:00:00Z',captureEndedAt:'2026-01-01T00:00:00Z',logicalGeometry:{width:100,height:100},rotation:0},pixelWidth:100,pixelHeight:100,helperSha256:'b'.repeat(64),assetsDigest:'c'.repeat(64),host:{platform:'fixture',arch:'fixture',release:'fixture'},engine:{revision:3,hostVersion:'fixture'},lines:[{id:'package-line',text:'Fixture',confidence:.9,geometry:'full',readonlyOnly:false,bounds:{x:10,y:10,width:20,height:10},rawBounds:{x:10,y:10,width:20,height:10}}],truncated:false,timings:{totalMs:0,validationMs:0,assetsMs:0,recognitionMs:0,cleanupMs:0},limitations:['Typed adapter fixture only; no device or OCR pixel acceptance']});const decision=groundScreenText(result,query,'fixture.png');assert.equal(decision.status,'found');const calls=[];const runtime={signal:new AbortController().signal,deadline:Date.now()+10000,screenText:async request=>{assert.deepEqual(request,{config});calls.push('read');return result;},locateScreenText:async request=>{assert.deepEqual(request,{config,query});calls.push('locate');return decision.target;},screenTextInput:async input=>{calls.push(ScreenTextInputSchema.parse(input).type);},check:async check=>{CheckSchema.parse({id:'positive',...check});calls.push('present');}};const target=new Screen(runtime).text(ScreenTextQuerySchema.parse(query),{config});assert.equal((await target.read()).scope,'screen_text');await target.present();const grounded=await target.locate();await grounded.tap();await grounded.fill('value');assert.deepEqual(calls,['read','present','locate','tap','fill']);assert.equal(grounded.evidence.screenText.configHash,result.configHash);console.log(JSON.stringify({status:'passed',calls,scope:'installed SDK typed adapter fixture; real CaseExecutor/worker route tested separately, no device dispatch'}));`);
 const screenTextSdk=JSON.parse((await exec(process.execPath,[screenTextSdkConsumer],{cwd:project,env,timeout:15000,maxBuffer:1024*1024})).stdout);
 const runtime=(await exec(process.execPath,['--input-type=module','-e',"import {runtimeIdentity} from './node_modules/@vilox/workbench/dist/runtime-identity.js';console.log(await runtimeIdentity());"],{cwd:project,env,timeout:30000})).stdout.trim();
 assert.match(runtime,/^[a-f0-9]{64}$/);
 passed=true;Object.assign(report,{status:'passed',passed,packages:archives.length,profiles:profiles.map(value=>value.id),runtimeId:runtime,sourceCollection:true,installedServiceStartup:true,corePlanWithoutModel:true,nativeResourcesAfterCli:true,bundledIosBuildSource:true,bundledHarmonyPreparation:true,screenTextConsumer:screenText,screenTextSdkConsumer:screenTextSdk,archives});
 console.log(JSON.stringify(report));
}catch(error){report.status='failed';report.failure=String(error.message??error);throw error;}
finally{
 if(stopConsumer&&await access(path.join(temporary,'workspace/runtime/owner.json')).then(()=>true,()=>false))await stopConsumer();
 report.finishedAt=new Date().toISOString();
 if(values.report){await mkdir(path.dirname(path.resolve(values.report)),{recursive:true});await writeFile(path.resolve(values.report),JSON.stringify(report,null,2)+'\n');}
 if(stage)await rm(stage.directory,{recursive:true,force:true});
 if(passed&&!values.keep)await rm(temporary,{recursive:true,force:true});else console.error('Package evidence retained at '+temporary);
}
