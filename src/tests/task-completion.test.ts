import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Store,digest} from '../store.js';
import {Service} from '../service.js';

async function fixture(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-completion-')),store=new Store(root);await store.init();
 const api=new Service(store);
 const project=await api.call('project.save',{id:'p',name:'fixture',appId:'tv.danmaku.bili'});
 const source=await api.call('source.import',{name:'case.txt',base64:Buffer.from('页面显示标题').toString('base64')});
 const suite=await api.call('suite.import',{sourceId:source.sourceId,suite:{id:'s',title:'fixture',projectId:'p',sourceHash:source.hash,sourceName:source.name,createdAt:new Date().toISOString(),cases:[{id:'c',title:'title',goal:'show title',steps:['open'],sourceIds:['text'],checks:[{id:'v',kind:'ui_text',description:'title visible',expected:'标题'}]}],coverage:[{sourceId:'text',caseIds:['c'],reason:'requirement'}]}});
 const device={id:'fixture-simulator',platform:'android',kind:'simulator',name:'fixture only',status:'device'};
 const task=await api.call('host.prepare',{projectId:'p',sourceId:source.sourceId,kind:'run',suiteId:'s',device,captureNetwork:false});
 const contract={project,case:suite.cases[0],checks:suite.cases[0].checks};
 const run:any={id:'r',projectId:'p',suiteId:'s',caseId:'c',device,startedAt:new Date().toISOString(),status:'completed',verdict:'passed',contractHash:digest(contract),results:[{caseId:'c',scenarioId:null,status:'completed',verdict:'passed',checks:[{checkId:'v',verdict:'passed',description:'title visible',reason:'observed',evidenceIds:['observation']}]}]};
 await store.put('tasks',task.id,{...task,ownedRunIds:['r']});
 await store.put('runs/r','contract',contract);await store.put('runs','r',run);
 return{store,api,run,task,contract,async save(){await store.put('runs','r',run)},complete:()=>api.call('host.complete',{taskId:task.id,runIds:['r'],summary:'done'}),async close(){await api.close();await rm(root,{recursive:true,force:true})}};
}

test('task completion cannot pass a missing frozen checkpoint',async()=>{
 const f=await fixture();try{f.run.results[0].checks=[];await f.save();await assert.rejects(f.complete(),/检查/);assert.equal((await f.store.get<any>('tasks',f.task.id)).status,'pending');}finally{await f.close()}
});
test('task verdict retains a failed checkpoint even if cached run and case verdicts say passed',async()=>{
 const f=await fixture();try{f.run.results[0].checks[0].verdict='failed';await f.save();assert.equal((await f.complete()).verdict,'failed');}finally{await f.close()}
});

test('complete matching evidence passes without changing the frozen contract',async()=>{
 const f=await fixture();try{assert.equal((await f.complete()).verdict,'passed');assert.deepEqual(await f.store.get('runs/r','contract'),f.contract);}finally{await f.close()}
});
for(const fault of ['unknown-check','device-platform','unowned','contract-hash','contract-app','changed-case','unexpected-scene','foreign-case'] as const)test(`task completion rejects ${fault}`,async()=>{
 const f=await fixture();try{
  if(fault==='unknown-check')f.run.results[0].checks[0].checkId='not-in-plan';
  if(fault==='device-platform')f.run.device.platform='ios';
  if(fault==='unowned')await f.store.put('tasks',f.task.id,{...f.task,ownedRunIds:[]});
  if(fault==='contract-hash')f.run.contractHash='wrong';
  if(fault==='contract-app'){f.contract.project.appId='other.app';await f.store.put('runs/r','contract',f.contract);f.run.contractHash=digest(f.contract)}
  if(fault==='changed-case'){f.contract.case.goal='changed after freezing';await f.store.put('runs/r','contract',f.contract);f.run.contractHash=digest(f.contract)}
  if(fault==='unexpected-scene')f.run.results[0].scenarioId='unselected';
  if(fault==='foreign-case')f.run.results.push({...f.run.results[0],caseId:'foreign'});
  await f.save();await assert.rejects(f.complete());assert.equal((await f.store.get<any>('tasks',f.task.id)).status,'pending');
 }finally{await f.close()}
});
test('blocked partial execution and failed cleanup cannot be reported as passed',async()=>{
 for(const fault of ['partial','cleanup'] as const){const f=await fixture();try{
  if(fault==='partial'){f.run.results[0].status='blocked';f.run.results[0].checks=[];}else f.run.cleanup={status:'failed',updatedAt:'now',reason:'proxy restore failed'};
  await f.save();assert.equal((await f.complete()).verdict,'blocked');
 }finally{await f.close()}}
});
test('repeat checks retain an earlier failure rather than replacing it with the last pass',async()=>{
 const f=await fixture();try{f.run.results[0].checks.unshift({...f.run.results[0].checks[0],verdict:'failed'});await f.save();assert.equal((await f.complete()).verdict,'failed');}finally{await f.close()}
});
test('only a frozen empty capture scene can count as a live case',async()=>{
 for(const withRules of [false,true]){const f=await fixture();try{
  const task=await f.api.call('host.prepare',{projectId:'p',sourceId:f.task.sourceId,kind:'run',suiteId:'s',device:f.task.device,captureNetwork:true,configureDeviceProxy:true});
  const scene=await f.api.call('scenario.create',{projectId:'p',name:'capture',rules:withRules?[{id:'rule',host:'fixture.test',path:'/feed',body:{}}]:[],caseIds:[]});
  const contract={...f.contract,scenario:scene};f.run.contractHash=digest(contract);f.run.results[0].scenarioId=scene.id;
  await f.store.put('runs/r','contract',contract);await f.save();await f.store.put('tasks',task.id,{...task,ownedRunIds:['r']});
  const complete=()=>f.api.call('host.complete',{taskId:task.id,runIds:['r'],summary:'done'});
  if(withRules)await assert.rejects(complete(),/数据场景/);else assert.equal((await complete()).verdict,'passed');
 }finally{await f.close()}}
});
test('completing selected Mock execution preserves its input scene identity',async()=>{
 const f=await fixture();try{
  const scene=await f.api.call('scenario.create',{projectId:'p',name:'input',rules:[],caseIds:['c']});
  const task=await f.api.call('host.prepare',{projectId:'p',sourceId:f.task.sourceId,kind:'run',suiteId:'s',device:f.task.device,scenarioIds:[scene.id],captureNetwork:true,configureDeviceProxy:true});
  const contract={...f.contract,scenario:scene};f.run.contractHash=digest(contract);f.run.results[0].scenarioId=scene.id;
  await f.store.put('runs/r','contract',contract);await f.save();await f.store.put('tasks',task.id,{...task,ownedRunIds:['r']});
  const done=await f.api.call('host.complete',{taskId:task.id,runIds:['r'],summary:'done'});
  assert.equal(done.verdict,'passed');assert.deepEqual(done.scenarioIds,[scene.id]);
 }finally{await f.close()}
});
test('mandatory Mock hit checks are required evidence and their failures override a stale pass',async()=>{
 for(const hit of ['passed','failed','missing']){const f=await fixture();try{
  const scene=await f.api.call('scenario.create',{projectId:'p',name:'input',rules:[{id:'feed',host:'fixture.test',path:'/feed',body:{title:'test'},required:true}],caseIds:['c']});
  const task=await f.api.call('host.prepare',{projectId:'p',sourceId:f.task.sourceId,kind:'run',suiteId:'s',device:f.task.device,scenarioIds:[scene.id],captureNetwork:true,configureDeviceProxy:true});
  const contract={...f.contract,scenario:scene};f.run.contractHash=digest(contract);f.run.results[0].scenarioId=scene.id;
  if(hit!=='missing')f.run.results[0].checks.push({...f.run.results[0].checks[0],checkId:'required_feed',verdict:hit});
  await f.store.put('runs/r','contract',contract);await f.save();await f.store.put('tasks',task.id,{...task,ownedRunIds:['r']});
  const complete=()=>f.api.call('host.complete',{taskId:task.id,runIds:['r'],summary:'done'});
  if(hit==='missing')await assert.rejects(complete(),/检查/);else assert.equal((await complete()).verdict,hit);
 }finally{await f.close()}}
});
