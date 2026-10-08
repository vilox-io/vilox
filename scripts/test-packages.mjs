import assert from 'node:assert/strict';
import {execFile as callback} from 'node:child_process';
import {mkdtemp,mkdir,writeFile,rm,readFile,access,readdir} from 'node:fs/promises';
import {promisify,parseArgs} from 'node:util';
import os from 'node:os';import path from 'node:path';import {fileURLToPath} from 'node:url';
import {releaseProfile,packageDirectories,stageProduct,packProduct,assertSafePackageFiles,artifactIdentity} from './pack-product.mjs';

const exec=promisify(callback),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),temporary=await mkdtemp(path.join(os.tmpdir(),'vela-package-contract-'));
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
let passed=false,stage;
const report={schema:1,status:'running',profile,startedAt:new Date().toISOString(),host:{platform:process.platform,arch:process.arch,node:process.version},consumerOutsideRepository:true,installationFromEmptyCache:Boolean(values.clean),publicRegistry:Boolean(values.clean),scope:'Same-host installation outside the repository; not a clean-machine or physical-device acceptance.',temporary,artifacts:[]};
try{
 if(!values.archives){stage=await stageProduct({root,profile});await packProduct(stage,packages);}
 const archiveDirectory=values.archives?path.resolve(values.archives):packages;
 const velaArchives=(await readdir(archiveDirectory)).filter(name=>/^vela-(device|wright|profile-bilibili|workbench)-.*\.tgz$/.test(name));
 assert.equal(velaArchives.length,packageDirectories(profile).length,'Archive directory must contain exactly the selected Vela distribution');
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
   assert.equal(packedManifest.velaDistribution,profile);
   for(const entry of ['dist/cli.js','dist/mcp.js','skills/vela-testing/SKILL.md','skills/vela-testing/assets/vela-icon.png','NOTICE','LICENSE'])assert.ok(files.includes(entry),'Missing product entry: '+entry);
   if(profile==='core'){
    assert.equal(packedManifest.velaProfiles,undefined);assert.equal(packedManifest.optionalDependencies?.['@vela/profile-bilibili'],undefined);
    assert.equal(files.some(file=>file.startsWith('dist/profile-bilibili-plugin.')||file==='docs/BILIBILI_AUTOMATION.md'||file==='skills/vela-testing/references/bilibili.md'),false,'Core package contains business-only files');
   }else{assert.ok(packedManifest.velaProfiles?.bilibili);assert.ok(files.includes('dist/profile-bilibili-plugin.js'));}
  }
  archives.push(archive);
  report.artifacts.push({...await artifactIdentity(archive),name:manifest.name,version:manifest.version});
 }
 await writeFile(path.join(project,'package.json'),JSON.stringify({name:'vela-package-consumer',private:true,type:'module'}));
 await exec('npm',['install',...archives,...(values.clean?['--registry=https://registry.npmjs.org']:[])],{cwd:project,env:installEnvironment,timeout:300000,maxBuffer:4*1024*1024});
 await writeFile(path.join(project,'contract.vela.mjs'),`import {test,expect} from '@vela/wright';test('consumer',async()=>{await expect({n:1}).toEqual({n:1});});\n`);
 await writeFile(path.join(project,'vela.config.mjs'),`export default {testDir:'.',targets:[{name:'consumer',project:{id:'consumer',name:'Consumer',platform:'android',appId:'dev.vela.demo'}}]};\n`);
 const env={...process.env,VELA_HOME:path.join(temporary,'workspace')};
 for(const key of ['VELA_DEVICE_ASSETS','VELA_IOS_WDA_ROOT','VELA_HELPER_APK','VELA_NETWORK_BINARY','VELA_DISABLE_PROFILES','NODE_PATH'])delete env[key];
 const cli=path.join(project,'node_modules/@vela/workbench/dist/cli.js');
 if(profile==='core')assert.equal(await access(path.join(project,'node_modules/@vela/profile-bilibili')).then(()=>true,()=>false),false,'Core consumer installed the Bilibili package');
 const profiles=JSON.parse((await exec(process.execPath,[cli,'profiles'],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.deepEqual(profiles.map(value=>value.id),profile==='bilibili'?['bilibili']:[]);
 const requestFile=path.join(project,'request.json');
 await writeFile(requestFile,JSON.stringify({project:{id:'consumer',name:'Consumer',platform:'android',appId:'dev.vela.demo'},request:{projectId:'consumer',title:'Core plan',goal:'Check foreground',cases:[{id:'foreground',title:'Foreground',goal:'Selected app is foreground',steps:[{id:'observe',title:'Observe',action:{type:'observe',tree:true,screenshot:true}}],checks:[{id:'foreground',kind:'foreground',description:'Expected foreground',target:'dev.vela.demo',expected:'dev.vela.demo'}]}]}}));
 const plan=JSON.parse((await exec(process.execPath,[cli,'plan','--file',requestFile],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.equal(plan.cases.length,1);assert.equal(plan.project.appId,'dev.vela.demo');
 const listed=JSON.parse((await exec(process.execPath,[cli,'list','--config',path.join(project,'vela.config.mjs')],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.equal(listed.length,1);assert.equal(listed[0].title,'consumer');
 const nativeCheck="import {main} from './node_modules/@vela/workbench/dist/workbench-cli.js';import {helperArtifact} from './node_modules/@vela/workbench/dist/helper-install.js';import {readFile} from 'node:fs/promises';import {nativeAsset,wdaAvailable} from '@vela/device/integration';await main(['status']);const helper=await helperArtifact();const inventory=JSON.parse(await readFile(nativeAsset('inventory.json'),'utf8'));if(helper.sha256!==inventory.files.find(file=>file.path==='vela-helper.apk').sha256||!await wdaAvailable('simulator'))throw Error('CLI lost shipped native resources');await readFile(nativeAsset('ios-wda/source/scripts/build-ios-wda.mjs'));console.log('native-main verified');";
 const startup=await exec(process.execPath,['--input-type=module','-e',nativeCheck],{cwd:project,env,timeout:30000,maxBuffer:2*1024*1024});
 assert.match(startup.stdout,/native-main verified/);
 const networkHelp=await exec(path.join(project,'node_modules/@vela/workbench/bin/vela-network'),['--help'],{cwd:project,env,timeout:10000});
 assert.match(networkHelp.stdout+networkHelp.stderr,/-proxy/);
 const prepare=await exec(process.execPath,[cli,'setup','harmony','--prepare','--output',path.join(temporary,'harmony-prepare')],{cwd:project,env,timeout:30000,maxBuffer:2*1024*1024});
 const prepared=JSON.parse(prepare.stdout.trim().split('\n').at(-1));assert.equal(prepared.prepared,true);assert.equal(prepared.bundleId,'dev.vela.helper');await access(path.join(prepared.project,'entry/src/ohosTest/ets/test/Capture.test.ets'));
 assert.equal(await access(path.join(env.VELA_HOME,'runtime/owner.json')).then(()=>true,()=>false),false,'Installed CLI left its owned service lease');
 const result=await exec(process.execPath,['--input-type=module','-e',"import {ActionSchema} from '@vela/device';import {FrameRecording,DeviceTunnel} from '@vela/device/integration';import {expect,Locator,Screen,VisualTarget,compareScreenshots,ScreenshotOptionsSchema,StepActionSchema,defineConfig,ProjectSchema} from '@vela/wright';if(!ActionSchema||!expect.poll||!expect.soft||!Locator.prototype.check||!Locator.prototype.uncheck||!VisualTarget.prototype.tap||typeof expect(new Screen({})).toHaveScreenshot!=='function'||!compareScreenshots||!ScreenshotOptionsSchema||!StepActionSchema||!FrameRecording||!DeviceTunnel||!defineConfig)throw Error('Missing public entry');ProjectSchema.parse({id:'route',name:'Route',platform:'ios',appId:'dev.vela.demo',updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'127.0.0.1',port:18990}});console.log('entries verified')"],{cwd:project,env,timeout:15000});
 assert.match(result.stdout,/entries verified/);
 const runtime=(await exec(process.execPath,['--input-type=module','-e',"import {runtimeIdentity} from './node_modules/@vela/workbench/dist/runtime-identity.js';console.log(await runtimeIdentity());"],{cwd:project,env,timeout:30000})).stdout.trim();
 assert.match(runtime,/^[a-f0-9]{64}$/);
 passed=true;Object.assign(report,{status:'passed',passed,packages:archives.length,profiles:profiles.map(value=>value.id),runtimeId:runtime,sourceCollection:true,installedServiceStartup:true,corePlanWithoutModel:true,nativeResourcesAfterCli:true,bundledIosBuildSource:true,bundledHarmonyPreparation:true,archives});
 console.log(JSON.stringify(report));
}catch(error){report.status='failed';report.failure=String(error.message??error);throw error;}
finally{
 report.finishedAt=new Date().toISOString();
 if(values.report){await mkdir(path.dirname(path.resolve(values.report)),{recursive:true});await writeFile(path.resolve(values.report),JSON.stringify(report,null,2)+'\n');}
 if(stage)await rm(stage.directory,{recursive:true,force:true});
 if(passed&&!values.keep)await rm(temporary,{recursive:true,force:true});else console.error('Package evidence retained at '+temporary);
}
