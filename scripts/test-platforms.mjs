import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {mkdir,mkdtemp,writeFile} from 'node:fs/promises';
import {parseArgs} from 'node:util';
import {fileURLToPath} from 'node:url';
import path from 'node:path';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const {values}=parseArgs({options:{target:{type:'string',multiple:true},output:{type:'string'},'hdc-path':{type:'string'},long:{type:'boolean'}}});
const targets=(values.target??[]).map(value=>{const split=value.indexOf('=');return{platform:value.slice(0,split),id:value.slice(split+1)};});
assert.deepEqual(targets.map(target=>target.platform).sort(),['android','harmony','ios'],'Provide exactly one explicit target for each platform');
assert.ok(targets.every(target=>target.id&&!target.id.startsWith('-')),'Each platform needs an explicit device ID');
const parent=path.resolve(values.output??path.join(root,'output/platform-acceptance'));
await mkdir(parent,{recursive:true});const output=await mkdtemp(path.join(parent,'run-'));
const env={...process.env,VELA_DEVICE_ASSETS:process.env.VELA_DEVICE_ASSETS??path.join(root,'bin'),VELA_IOS_WDA_ROOT:process.env.VELA_IOS_WDA_ROOT??path.join(root,'bin/ios-wda')};
if(values['hdc-path'])env.VELA_HDC_PATH=path.resolve(values['hdc-path']);
const evidence={status:'running',targets,long:Boolean(values.long),stages:[]};
const save=()=>writeFile(path.join(output,'platforms.json'),JSON.stringify(evidence,null,2));
try{
 for(const [name,script] of [['ui','test-device-acceptance.mjs'],['verification','test-verification-devices.mjs'],['network','test-network-devices.mjs'],['media','test-media-devices.mjs']]){
  const args=[path.join(root,'scripts',script),...targets.flatMap(target=>['--target',`${target.platform}=${target.id}`]),'--output',path.join(output,name),...(name==='media'&&values.long?['--long']:[])];
  const stage={name,output:path.join(output,name),status:'running'};evidence.stages.push(stage);await save();
  await new Promise((resolve,reject)=>{const child=spawn(process.execPath,args,{cwd:root,env,stdio:'inherit'});child.once('error',reject);child.once('close',(code,signal)=>{if(code===0)resolve();else reject(new Error(`${name} acceptance exited with ${signal??code}`));});});
  stage.status='passed';await save();
 }
 evidence.status='passed';
}catch(error){evidence.status='failed';evidence.stages.at(-1).status='failed';evidence.error=error instanceof Error?error.message:String(error);throw error;}
finally{await save();console.log(JSON.stringify({status:evidence.status,evidence:path.join(output,'platforms.json')}));}
