import assert from 'node:assert/strict';
import {execFile as callback} from 'node:child_process';
import {mkdtemp,mkdir,writeFile,rm,readFile,access} from 'node:fs/promises';
import {promisify,parseArgs} from 'node:util';
import os from 'node:os';import path from 'node:path';import {fileURLToPath} from 'node:url';

const exec=promisify(callback),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),temporary=await mkdtemp(path.join(os.tmpdir(),'vela-package-contract-'));
const packages=path.join(temporary,'packages'),project=path.join(temporary,'consumer');await mkdir(packages);await mkdir(project);
const {values}=parseArgs({options:{clean:{type:'boolean'},keep:{type:'boolean'},report:{type:'string'},archives:{type:'string'}}});
const cache=path.join(temporary,'npm-cache'),configuration=path.join(temporary,'npmrc');
await mkdir(cache);await writeFile(configuration,'registry=https://registry.npmjs.org\n');
const installEnvironment={...process.env,...(values.clean?{npm_config_cache:cache,npm_config_userconfig:configuration,npm_config_registry:'https://registry.npmjs.org',npm_config_offline:'false'}:{})};
let passed=false;
try{
 const archives=[];
 for(const directory of ['packages/device','packages/wright','packages/profile-bilibili','.']){
  const manifest=JSON.parse(await readFile(path.join(root,directory,'package.json'),'utf8'));
  let archive,files;
  if(values.archives){
   archive=path.join(path.resolve(values.archives),manifest.name.replace(/^@/,'').replace('/','-')+'-'+manifest.version+'.tgz');
   files=(await exec('tar',['-tzf',archive],{timeout:30000,maxBuffer:4*1024*1024})).stdout.trim().split('\n').map(name=>name.replace(/^package\//,''));
  }else{
   const result=JSON.parse((await exec('npm',['pack','--json','--pack-destination',packages],{cwd:path.join(root,directory),timeout:120000,maxBuffer:4*1024*1024})).stdout)[0];
   files=result.files.map(file=>file.path);archive=path.join(packages,result.filename);
  }
  assert.ok(files.some(file=>file.startsWith('dist/')));
  assert.equal(files.some(file=>/\.(?:p12|p8|mobileprovision|cer|key|pem|csr|keystore|jks)$|(?:^|\/)\.env(?:\.|$)|(?:^|\/)ios-wda\/physical(?:\/|$)/i.test(file)||file.startsWith('output/')),false,'Package contains signing material, environment credentials or private physical Runner products');
  archives.push(archive);
 }
 await writeFile(path.join(project,'package.json'),JSON.stringify({name:'vela-package-consumer',private:true,type:'module'}));
 await exec('npm',['install',...archives,...(values.clean?['--registry=https://registry.npmjs.org']:[])],{cwd:project,env:installEnvironment,timeout:300000,maxBuffer:4*1024*1024});
 await writeFile(path.join(project,'contract.vela.mjs'),`import {test,expect} from '@vela/wright';test('consumer',async()=>{await expect({n:1}).toEqual({n:1});});\n`);
 await writeFile(path.join(project,'vela.config.mjs'),`export default {testDir:'.',targets:[{name:'consumer',project:{id:'consumer',name:'Consumer',platform:'android',appId:'dev.vela.demo'}}]};\n`);
 const env={...process.env,VELA_HOME:path.join(temporary,'workspace')};
 for(const key of ['VELA_DEVICE_ASSETS','VELA_IOS_WDA_ROOT','VELA_HELPER_APK','VELA_NETWORK_BINARY'])delete env[key];
 const cli=path.join(project,'node_modules/@vela/workbench/dist/cli.js');
 const listed=JSON.parse((await exec(process.execPath,[cli,'list','--config',path.join(project,'vela.config.mjs')],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.equal(listed.length,1);assert.equal(listed[0].title,'consumer');
 const nativeCheck="import {main} from './node_modules/@vela/workbench/dist/workbench-cli.js';import {helperArtifact} from './node_modules/@vela/workbench/dist/helper-install.js';import {readFile} from 'node:fs/promises';import {nativeAsset,wdaAvailable} from '@vela/device/integration';await main(['status']);const helper=await helperArtifact();const inventory=JSON.parse(await readFile(nativeAsset('inventory.json'),'utf8'));if(helper.sha256!==inventory.files.find(file=>file.path==='vela-helper.apk').sha256||!await wdaAvailable('simulator'))throw Error('CLI lost shipped native resources');await readFile(nativeAsset('ios-wda/source/scripts/build-ios-wda.mjs'));console.log('native-main verified');";
 const startup=await exec(process.execPath,['--input-type=module','-e',nativeCheck],{cwd:project,env,timeout:30000,maxBuffer:2*1024*1024});
 assert.match(startup.stdout,/native-main verified/);
 const prepare=await exec(process.execPath,[cli,'setup','harmony','--prepare','--output',path.join(temporary,'harmony-prepare')],{cwd:project,env,timeout:30000,maxBuffer:2*1024*1024});
 const prepared=JSON.parse(prepare.stdout.trim().split('\n').at(-1));assert.equal(prepared.prepared,true);assert.equal(prepared.bundleId,'dev.vela.helper');await access(path.join(prepared.project,'entry/src/ohosTest/ets/test/Capture.test.ets'));
 assert.equal(await access(path.join(env.VELA_HOME,'runtime/owner.json')).then(()=>true,()=>false),false,'Installed CLI left its owned service lease');
 const result=await exec(process.execPath,['--input-type=module','-e',"import {ActionSchema} from '@vela/device';import {FrameRecording,DeviceTunnel} from '@vela/device/integration';import {expect,Locator,Screen,VisualTarget,compareScreenshots,ScreenshotOptionsSchema,StepActionSchema,defineConfig,ProjectSchema} from '@vela/wright';if(!ActionSchema||!expect.poll||!expect.soft||!Locator.prototype.check||!Locator.prototype.uncheck||!VisualTarget.prototype.tap||typeof expect(new Screen({})).toHaveScreenshot!=='function'||!compareScreenshots||!ScreenshotOptionsSchema||!StepActionSchema||!FrameRecording||!DeviceTunnel||!defineConfig)throw Error('Missing public entry');ProjectSchema.parse({id:'route',name:'Route',platform:'ios',appId:'dev.vela.demo',updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'127.0.0.1',port:18990}});console.log('entries verified')"],{cwd:project,env,timeout:15000});
 assert.match(result.stdout,/entries verified/);passed=true;const report={passed,packages:archives.length,sourceCollection:true,installedServiceStartup:true,nativeResourcesAfterCli:true,bundledIosBuildSource:true,bundledHarmonyPreparation:true,consumerOutsideRepository:true,installationFromEmptyCache:Boolean(values.clean),publicRegistry:Boolean(values.clean),temporary,archives};
 if(values.report){await mkdir(path.dirname(path.resolve(values.report)),{recursive:true});await writeFile(path.resolve(values.report),JSON.stringify(report,null,2)+'\n');}
 console.log(JSON.stringify(report));
}finally{if(passed&&!values.keep)await rm(temporary,{recursive:true,force:true});else console.error('Package evidence retained at '+temporary);}
