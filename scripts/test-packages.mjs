import assert from 'node:assert/strict';
import {execFile as callback} from 'node:child_process';
import {mkdtemp,mkdir,writeFile,rm} from 'node:fs/promises';
import {promisify} from 'node:util';
import os from 'node:os';import path from 'node:path';import {fileURLToPath} from 'node:url';

const exec=promisify(callback),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),temporary=await mkdtemp(path.join(os.tmpdir(),'vela-package-contract-'));
const packages=path.join(temporary,'packages'),project=path.join(temporary,'consumer');await mkdir(packages);await mkdir(project);
let passed=false;
try{
 const archives=[];
 for(const directory of ['packages/device','packages/wright','packages/profile-bilibili','.']){
  const result=JSON.parse((await exec('npm',['pack','--json','--pack-destination',packages],{cwd:path.join(root,directory),timeout:120000,maxBuffer:4*1024*1024})).stdout)[0];
  assert.ok(result.files.some(file=>file.path.startsWith('dist/')));assert.equal(result.files.some(file=>file.path.includes('keystore')||file.path.startsWith('output/')),false);
  archives.push(path.join(packages,result.filename));
 }
 await writeFile(path.join(project,'package.json'),JSON.stringify({name:'vela-package-consumer',private:true,type:'module'}));
 await exec('npm',['install',...archives],{cwd:project,timeout:120000,maxBuffer:4*1024*1024});
 await writeFile(path.join(project,'contract.vela.mjs'),`import {test,expect} from '@vela/wright';test('consumer',async()=>{await expect({n:1}).toEqual({n:1});});\n`);
 await writeFile(path.join(project,'vela.config.mjs'),`export default {testDir:'.',targets:[{name:'consumer',project:{id:'consumer',name:'Consumer',platform:'android',appId:'dev.vela.demo'}}]};\n`);
 const env={...process.env,VELA_HOME:path.join(temporary,'workspace')};delete env.VELA_DEVICE_ASSETS;delete env.VELA_IOS_WDA_ROOT;
 const cli=path.join(project,'node_modules/@vela/workbench/dist/cli.js');
 const listed=JSON.parse((await exec(process.execPath,[cli,'list','--config',path.join(project,'vela.config.mjs')],{cwd:project,env,timeout:30000,maxBuffer:1024*1024})).stdout);
 assert.equal(listed.length,1);assert.equal(listed[0].title,'consumer');
 const result=await exec(process.execPath,['--input-type=module','-e',"import {ActionSchema} from '@vela/device';import {FrameRecording,DeviceTunnel} from '@vela/device/integration';import {expect,Locator,Screen,VisualTarget,compareScreenshots,ScreenshotOptionsSchema,StepActionSchema,defineConfig,ProjectSchema} from '@vela/wright';if(!ActionSchema||!expect.poll||!expect.soft||!Locator.prototype.check||!Locator.prototype.uncheck||!VisualTarget.prototype.tap||typeof expect(new Screen({})).toHaveScreenshot!=='function'||!compareScreenshots||!ScreenshotOptionsSchema||!StepActionSchema||!FrameRecording||!DeviceTunnel||!defineConfig)throw Error('Missing public entry');ProjectSchema.parse({id:'route',name:'Route',platform:'ios',appId:'dev.vela.demo',updatedAt:new Date().toISOString(),networkRoute:{mode:'app-proxy',host:'127.0.0.1',port:18990}});console.log('entries verified')"],{cwd:project,env,timeout:15000});
 assert.match(result.stdout,/entries verified/);passed=true;console.log(JSON.stringify({passed,packages:archives.length,sourceCollection:true,consumerOutsideRepository:true}));
}finally{if(passed)await rm(temporary,{recursive:true,force:true});else console.error('Package failure evidence retained at '+temporary);}
