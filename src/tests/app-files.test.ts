import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';import {createHash} from 'node:crypto';
import {HostSessions} from '../sessions.js';import {Store,id} from '../store.js';import {ProjectSchema,type Device} from '../contracts.js';import type {Driver} from '../devices.js';
import {AppFileCancelledError,ActionRejectedError} from '@vela/device/integration';
import {taskMethods} from '../task-methods.js';
import {startServer} from '../server.js';

test('file lifecycle tools are confined to device phases and HTTP routes preserve their inputs',async()=>{
 for(const phase of ['analyze','plan','variants'])for(const method of ['session.files.prepare','session.files.release'])assert.equal(taskMethods(phase).has(method),false);
 for(const phase of ['discover','run'])for(const method of ['session.files.prepare','session.files.release'])assert.equal(taskMethods(phase).has(method),true);
 const app=await startServer(await mkdtemp(path.join(os.tmpdir(),'vela-host-file-http-'))),calls:unknown[]=[];
 app.service.sessions.prepareFiles=async(id,input)=>{calls.push({id,input});return{fixture:'prepare'} as any;};
 app.service.sessions.releaseFiles=async(id)=>{calls.push({id});return{fixture:'release'} as any;};
 try{
  for(const [method,input,expected] of [['session.files.prepare',{runId:'owned',options:{timeoutMs:25000}},{fixture:'prepare'}],['session.files.release',{runId:'owned'},{fixture:'release'}]] as const){
   const response=await fetch(app.url+'/api/call',{method:'POST',headers:{'Content-Type':'application/json',Authorization:'Bearer '+app.token},body:JSON.stringify({method,input})});assert.equal(response.status,200);assert.deepEqual(await response.json(),expected);
  }
  assert.deepEqual(calls,[{id:'owned',input:{timeoutMs:25000}},{id:'owned'}]);
 }finally{await app.close();}
});

for(const platform of ['android','harmony'] as const)test(`HostSessions ${platform} lifecycle validates identity, serializes mutation and keeps cleanup reachable without clearing recovery`,async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-host-files-lifecycle-')));await store.init();const device:Device={id:id('file-lifecycle'),name:'No-device fixture',platform,kind:'simulator',status:'device'},appId='app.test',source=platform==='android'?'android-run-as':'harmony-debug-bundle';
 let unresolved=false,mode:'valid'|'foreign'|'unknown'|'hold'='valid',releaseCount=0,prepareCount=0,resolveHeld!:()=>void,entered!:()=>void;
 const prepared={protocol:1 as const,appId,deviceId:device.id,source,preparationId:'files_'+'c'.repeat(32),containerIdentity:'501:1:2',helperSha256:'a'.repeat(64),temporaryDirectory:'vela-files_'+'c'.repeat(32),prepared:true as const,warnings:['fixture'],...(platform==='harmony'?{temporaryScope:'device-staging'}:{})};
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId,width:100,height:100,tree:'',elements:[]}),act:async()=>{throw Error('File lifecycle must not mutate UI');},startCapture:async()=>async()=>[],close:async()=>{},reconnect:async()=>{},
  assertQuiescent:()=>{if(unresolved)throw new Error('file ownership unresolved');},
  prepareFiles:async()=>{prepareCount++;if(mode==='unknown'){unresolved=true;throw new Error('delayed prepare unresolved');}if(mode==='hold'){entered();await new Promise<void>(resolve=>{resolveHeld=resolve;});}return{...prepared,appId:mode==='foreign'?'foreign':appId} as any;},
  releaseFiles:async()=>{releaseCount++;unresolved=false;return{protocol:1,appId,deviceId:device.id,source,preparationIds:[prepared.preparationId],released:true};}
 };
 const project=ProjectSchema.parse({id:'p',name:'p',appId,platform});await store.put('projects',project.id,project);
 const sessions=new HostSessions(store,undefined,()=>driver),created=await sessions.create(project,device,[],undefined,undefined,false,true),runId=created.run.id;
 try{
  assert.equal((await sessions.prepareFiles(runId)).source,source);
  mode='foreign';await assert.rejects(sessions.prepareFiles(runId),/不属于/);assert.equal(sessions.get(runId).recoveryRequired,true);
  await sessions.releaseFiles(runId);assert.equal(sessions.get(runId).recoveryRequired,true);await assert.rejects(sessions.prepareFiles(runId),ActionRejectedError);await sessions.recover(runId);assert.equal(sessions.get(runId).recoveryRequired,false);
  mode='unknown';await assert.rejects(sessions.prepareFiles(runId),/delayed prepare unresolved/);await assert.rejects(sessions.observe(runId),/file ownership unresolved/);await assert.rejects(sessions.prepareFiles(runId),/file ownership unresolved/);
  await sessions.releaseFiles(runId);assert.equal(unresolved,false);assert.equal(sessions.get(runId).recoveryRequired,true);await sessions.recover(runId);
  mode='hold';const started=new Promise<void>(resolve=>{entered=resolve;}),preparing=sessions.prepareFiles(runId);await started;
  const before=releaseCount;await assert.rejects(sessions.releaseFiles(runId),ActionRejectedError);assert.equal(releaseCount,before);resolveHeld();await preparing;
  const owned=sessions.get(runId),token=Symbol();owned.batchToken=token;await assert.rejects(sessions.releaseFiles(runId),/受控步骤/);delete owned.batchToken;
  owned.cancelReason='ending fixture';await assert.rejects(sessions.releaseFiles(runId),ActionRejectedError);delete owned.cancelReason;await sessions.releaseFiles(runId);
  assert.equal(prepareCount,4);const events=await store.events(runId);assert.equal(events.filter(event=>event.type==='action').length,0);
  assert.equal(events.filter(event=>event.type==='app_files_prepare_error').length,2);assert.ok(events.filter(event=>event.type==='app_files_prepare_error').every(event=>(event.data as {dispatched?:unknown}).dispatched==='unknown'));
  assert.equal(events.filter(event=>event.type==='app_files_release_result').length,3);
 }finally{resolveHeld?.();await sessions.close();}
});

test('HostSessions files reject foreign captures and cancellation retains the driver until cleanup',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-host-files-')));await store.init();const device:Device={id:id('host-files'),name:'No-device fixture',platform:'android',kind:'simulator',status:'device'};
 let mode:'foreign'|'valid'|'cancel'='foreign',entered!:()=>void,stopped=false,closed=false;const started=new Promise<void>(resolve=>{entered=resolve;});
 const bytes=Buffer.from([0,255,128]);const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[]}),act:async()=>{throw Error('File reads must not mutate UI');},startCapture:async()=>async()=>[],close:async()=>{closed=true;},files:async(appId,request,signal)=>{
  if(mode==='cancel'){entered();await new Promise<void>(resolve=>signal!.addEventListener('abort',()=>resolve(),{once:true}));await new Promise(resolve=>setTimeout(resolve,20));stopped=true;throw new AppFileCancelledError('stopped');}
  const at=new Date().toISOString();return{protocol:1,operation:'read',path:request.path,atomic:false,truncated:false,data:bytes.toString('base64'),bytes:bytes.length,sha256:createHash('sha256').update(bytes).digest('hex'),observedSize:bytes.length,changedDuringRead:false,
   appId:mode==='foreign'?'foreign':appId,deviceId:device.id,source:'android-run-as',scope:'app-data',containerIdentity:'10195:1:2',helperSha256:'a'.repeat(64),startedAt:at,endedAt:at,warnings:['non-atomic fixture']};
 }};
 const sessions=new HostSessions(store,undefined,()=>driver),created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[],undefined,undefined,false,true),request={operation:'read',path:'cache/binary'};
 try{
  await assert.rejects(sessions.files(created.run.id,request),/不属于/);mode='valid';const result=await sessions.files(created.run.id,request);assert.ok(result.operation==='read');assert.equal(result.bytes,3);assert.equal((await store.events(created.run.id)).filter(event=>event.type==='app_files_result').length,1);
  mode='cancel';const reading=sessions.files(created.run.id,request);await started;assert.equal(closed,false);const cancelled=sessions.cancel(created.run.id);await assert.rejects(reading,AppFileCancelledError);await cancelled;assert.equal(stopped,true);assert.equal(closed,true);
  const events=await store.events(created.run.id);assert.equal(events.filter(event=>event.type==='action').length,0);assert.equal(events.filter(event=>event.type==='app_files_error').length,2);
 }finally{await sessions.close();}
});
