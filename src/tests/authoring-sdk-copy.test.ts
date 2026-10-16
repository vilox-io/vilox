import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,cp,readFile,writeFile,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {collectFromConfig} from '@vilox/wright';
import {CodeWorker} from '../../packages/wright/dist/authoring/worker-client.js';

test('project and Service SDK copies use one public DSL and freeze the selected package identity',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-project-sdk-')),sdk=path.join(root,'node_modules/@vilox/wright');let worker:CodeWorker|undefined;
 try{
  await mkdir(sdk,{recursive:true});await cp('packages/wright/dist',path.join(sdk,'dist'),{recursive:true});await cp('packages/wright/package.json',path.join(sdk,'package.json'));
  const config=path.join(root,'vilox.config.mjs');await writeFile(config,"export default {testDir:'.',reporters:[],targets:[{name:'local',project:{id:'sdk-copy',name:'SDK copy',platform:'android',appId:'dev.vilox.demo'}}]};");
  await writeFile(path.join(root,'copy.vilox.mjs'),"import {test,expect} from '@vilox/wright';test('normal project import',async({device})=>{await device.back();await expect('current').toBe('current');});");
  const collected=await collectFromConfig(config),selected=collected.cases[0]!;assert.equal(collected.cases.length,1);assert.ok(collected.bundle.inputs.some(file=>file.url.endsWith('/node_modules/@vilox/wright/package.json')));
  worker=new CodeWorker({bundle:collected.bundle,config,selection:{}});const actions:unknown[]=[];
  await worker.execute(selected.id,selected.codeHash!,{signal:new AbortController().signal,deadline:Date.now()+10000,action:async(_title,action)=>{actions.push(action);},check:async()=>{},event:async()=>{},assertValue:async value=>{assert.equal(value.verdict,'passed');},observe:async()=>{throw Error('No device observation requested');}},true);assert.deepEqual(actions,[{type:'back'}]);await worker.close();worker=undefined;
  const manifest=JSON.parse(await readFile(path.join(sdk,'package.json'),'utf8'));await writeFile(path.join(sdk,'package.json'),JSON.stringify({...manifest,version:'0.0.0'}));await assert.rejects(collectFromConfig(config),/differs from Service/);
 }finally{await worker?.close();await rm(root,{recursive:true,force:true});}
});
