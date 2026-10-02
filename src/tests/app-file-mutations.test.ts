import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp,rm} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {HostSessions} from '../sessions.js';import {Store,id} from '../store.js';import {ProjectSchema,type Device} from '../contracts.js';
import type {Driver} from '../devices.js';import {startServer} from '../server.js';import {taskMethods} from '../task-methods.js';
import {AppFileMutationLedger} from '../../packages/device/dist/app-file-mutation-ledger.js';
import {DeviceLock} from '../devices.js';
import type {AppFileMutationOptions} from '@vela/device/protocol';
const request:AppFileMutationOptions={mutationId:'mutation_'+'c'.repeat(32),operation:'mkdir',path:'cache/owned',parents:false,timeoutMs:5000};
const missing='mutation_'+'d'.repeat(32);
test('a refused device lease cannot close/recover foreign file resources; successor cleans only under its acquired lease',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-files-lease-')),store=new Store(root);await store.init();
 const device:Device={id:id('lease-device'),name:'Lease fixture',platform:'android',kind:'simulator',status:'device'},owner=new DeviceLock(),contender=new DeviceLock();let recovered=0,closed=0,observed=0;
 const driver:Driver={device,launch:async()=>{},act:async()=>{},startCapture:async()=>async()=>[],observe:async()=>{observed++;return{id:id('obs'),deviceId:device.id,appId:'app.test',at:new Date().toISOString(),width:100,height:100,tree:'',elements:[]};},recoverFileResources:async()=>{recovered++;await assert.rejects(contender.acquire(store,device.id),/owned by another/);},close:async()=>{closed++;await assert.rejects(contender.acquire(store,device.id),/owned by another/);}};
 const sessions=new HostSessions(store,undefined,()=>driver),project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test',maxActions:100,timeoutSeconds:600});
 try{
  await owner.acquire(store,device.id);await assert.rejects(sessions.create(project,device,[],undefined,undefined,false,true),/owned by another/);assert.deepEqual({recovered,closed,observed},{recovered:0,closed:0,observed:0});await assert.rejects(contender.acquire(store,device.id),/owned by another/);
  await owner.release();const created=await sessions.create(project,device,[],undefined,undefined,false,true);assert.equal(recovered,1);await sessions.finish(created.run.id);assert.equal(closed,1);await contender.acquire(store,device.id);await contender.release();
 }finally{await owner.release();await contender.release();await sessions.close();await rm(root,{recursive:true,force:true});}
});
test('HTTP mutation/readback routes validate strict requests and phase ownership before reaching the session',async()=>{
 const methods=['session.files.mutate','session.files.pending','session.files.outcome','session.files.ack'];
 for(const phase of ['analyze','plan','variants'])for(const method of methods)assert.equal(taskMethods(phase).has(method),false);
 for(const phase of ['discover','run'])for(const method of methods)assert.equal(taskMethods(phase).has(method),true);
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-file-mutation-http-')),app=await startServer(root),calls:unknown[]=[];
 app.service.sessions.mutateFiles=async(runId,request)=>{calls.push({runId,request});return{fixture:'mutation'} as any;};
 app.service.sessions.pendingFileMutations=async(runId)=>{calls.push({runId});return{outcomes:[]};};
 app.service.sessions.fileMutationOutcome=async(runId,mutationId)=>{calls.push({runId,mutationId});return{outcome:undefined};};
 app.service.sessions.acknowledgeFileMutation=async(runId,mutationId,acceptUnknown)=>{calls.push({runId,mutationId,acceptUnknown});return{fixture:'ack'} as any;};
 const call=(method:string,input:unknown)=>fetch(app.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+app.token,'Content-Type':'application/json'},body:JSON.stringify({method,input})});
 try{
  for(const [method,input] of [['session.files.mutate',{runId:'owned',request}],['session.files.pending',{runId:'owned'}],['session.files.outcome',{runId:'owned',mutationId:missing}],['session.files.ack',{runId:'owned',mutationId:missing,acceptUnknown:true}]] as const)assert.equal((await call(method,input)).status,200);
  assert.deepEqual(calls,[{runId:'owned',request},{runId:'owned'},{runId:'owned',mutationId:missing},{runId:'owned',mutationId:missing,acceptUnknown:true}]);
  for(const [method,input] of [['session.files.mutate',{runId:'owned',request:{...request,parents:undefined}}],['session.files.mutate',{runId:'owned',request:{...request,recursive:true}}],['session.files.pending',{runId:'owned',request}],['session.files.outcome',{runId:'owned',mutationId:'bad'}],['session.files.ack',{runId:'owned',mutationId:missing,acceptUnknown:false}]] as const)assert.equal((await call(method,input)).status,400);
  assert.equal(calls.length,4);
 }finally{await app.close();await rm(root,{recursive:true,force:true});}
});

async function fixture(run:(f:any)=>Promise<void>){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-file-mutation-')),store=new Store(root);await store.init();
 const device:Device={id:id('no-device'),name:'Controlled host fixture',platform:'android',kind:'simulator',status:'device'},appId='app.test',scope={deviceId:device.id,appId,platform:'android' as const},ledger=new AppFileMutationLedger(scope,path.join(root,'ledger'));
 const binding={...scope,containerIdentity:'501:1:2',helperSha256:'a'.repeat(64),resourceId:'files_'+'b'.repeat(32),nativeOwner:'owned_native',uid:501};
 let launches=0,unresolved=false,mode='complete',entered:()=>void=()=>{},release:()=>void=()=>{},closed=false;
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,appId,at:new Date().toISOString(),width:100,height:100,tree:'',elements:[]}),act:async()=>{throw Error('UI dispatch forbidden');},startCapture:async()=>async()=>[],close:async()=>{assert.equal(unresolved,false);closed=true;},reconnect:async()=>{},assertQuiescent:()=>{if(unresolved)throw Error('owned native cleanup pending');},
  mutateFiles:async(_app,input,signal)=>{const first=await ledger.begin(input,binding);if(!first.created)return first.outcome;launches++;
   if(mode==='foreign')return{...first.outcome,binding:{...binding,deviceId:'foreign'}};
   if(mode==='hold'){unresolved=true;entered();await new Promise<void>(resolve=>{release=resolve;signal!.addEventListener('abort',()=>resolve(),{once:true});});return ledger.unknown(input.mutationId,first.ownerToken,'cancelled after native launch');}
   if(mode==='unknown'){unresolved=true;return ledger.unknown(input.mutationId,first.ownerToken,'native completion unavailable');}
   return ledger.complete(input.mutationId,first.ownerToken,{protocol:1,operation:'mkdir',path:input.path,parents:false,atomic:false,completed:true});},
  fileMutationOutcome:async(_app,id)=>ledger.outcome(id),pendingFileMutations:async()=>ledger.pending(),acknowledgeFileMutation:async(_app,id,accept)=>ledger.acknowledge(id,accept,async()=>{unresolved=false;})};
 const project=ProjectSchema.parse({id:'p',name:'p',appId,maxActions:100,timeoutSeconds:600});await store.put('projects',project.id,project);
 const sessions=new HostSessions(store,undefined,()=>driver),created=await sessions.create(project,device,[],undefined,undefined,false,true),runId=created.run.id;
 try{await run({sessions,runId,store,ledger,driver,set mode(value:string){mode=value;},get launches(){return launches;},get closed(){return closed;},wait:()=>new Promise<void>(resolve=>{entered=resolve;}),release:()=>release(),clear:()=>{unresolved=false;}});}finally{unresolved=false;release();await sessions.close();await rm(root,{recursive:true,force:true});}
}
test('lost completed host result is inspected by original ID without dispatch or recovery erasure',()=>fixture(async f=>{
 const original=f.store.event.bind(f.store);let lost=true;f.store.event=async(runId:string,type:string,data:unknown)=>{if(lost&&type==='app_files_mutation_result'){lost=false;throw Error('controlled result event write failure');}return original(runId,type,data);};
 await assert.rejects(f.sessions.mutateFiles(f.runId,request),/controlled result event/);assert.equal(f.launches,1);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);
 assert.deepEqual(await f.sessions.pendingFileMutations(f.runId),{outcomes:[]});const lookup=await f.sessions.fileMutationOutcome(f.runId,request.mutationId);assert.equal(lookup.outcome.state,'completed');assert.equal(f.launches,1);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);
 assert.deepEqual(await f.sessions.fileMutationOutcome(f.runId,missing),{outcome:undefined});await f.sessions.recover(f.runId);await f.sessions.mutateFiles(f.runId,request);assert.equal(f.launches,1);
}));
test('unknown host outcomes keep cleanup/ack reachable, preserve original state and forbid new changes until explicit recovery',()=>fixture(async f=>{
 f.mode='unknown';const result=await f.sessions.mutateFiles(f.runId,request);assert.equal(result.state,'unknown');assert.equal(f.sessions.get(f.runId).recoveryRequired,true);
 await assert.rejects(f.sessions.mutateFiles(f.runId,{...request,mutationId:missing}),/恢复/);assert.equal((await f.sessions.pendingFileMutations(f.runId)).outcomes.length,1);
 await assert.rejects(f.sessions.acknowledgeFileMutation(f.runId,missing,true));assert.equal(f.sessions.get(f.runId).recoveryRequired,true);
 const ack=await f.sessions.acknowledgeFileMutation(f.runId,request.mutationId,true);assert.equal(ack.state,'unknown');assert.equal(ack.endedAt,result.endedAt);assert.ok(ack.acknowledgedAt);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);assert.deepEqual((await f.sessions.pendingFileMutations(f.runId)).outcomes,[]);
 await f.sessions.recover(f.runId);const repeat=await f.sessions.mutateFiles(f.runId,request);assert.equal(repeat.state,'unknown');assert.equal(f.launches,1);
}));
test('host pending/outcome inspection stays readonly during live native mutation and cannot release or clear its owner',()=>fixture(async f=>{
 f.mode='hold';const entered=f.wait(),mutation=f.sessions.mutateFiles(f.runId,request);await entered;
 assert.equal((await f.sessions.pendingFileMutations(f.runId)).outcomes[0].state,'intent');assert.equal((await f.sessions.fileMutationOutcome(f.runId,request.mutationId)).outcome.state,'intent');assert.equal(f.sessions.get(f.runId).busy,true);assert.equal(f.launches,1);
 await assert.rejects(f.sessions.acknowledgeFileMutation(f.runId,request.mutationId,true),/正在执行/);await assert.rejects(f.sessions.mutateFiles(f.runId,{...request,mutationId:missing}),/正在执行/);f.release();assert.equal((await mutation).state,'unknown');await f.sessions.acknowledgeFileMutation(f.runId,request.mutationId,true);
}));
test('foreign host mutation receipt remains uncertain and cannot be delivered as completion',()=>fixture(async f=>{
 f.mode='foreign';await assert.rejects(f.sessions.mutateFiles(f.runId,request),/does not belong/);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);assert.equal((await f.sessions.pendingFileMutations(f.runId)).outcomes[0].state,'intent');
}));
