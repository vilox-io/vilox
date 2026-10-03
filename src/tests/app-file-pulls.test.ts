import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp,rm,readFile,readdir,writeFile} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';import {createHash,randomBytes} from 'node:crypto';import {createRequire} from 'node:module';
import fsPromises from 'node:fs/promises';
import {startServer} from '../server.js';import {id} from '../store.js';import {ProjectSchema,type Device} from '../contracts.js';import type {Driver} from '../devices.js';import {ActionRejectedError} from '../devices.js';import {taskMethods} from '../task-methods.js';import {modelToolResult} from '../model-view.js';
import {AppFilePullRequest,type AppFilePullOptions,type AppFilePullOutcome} from '@vela/device/protocol';
import {appFilePullRequestHash} from '../../packages/device/dist/app-file-pull-store.js';
const {saveFilePull}=createRequire(import.meta.url)('../../electron/file-pull-export.cjs');
const sha=(bytes:Buffer)=>createHash('sha256').update(bytes).digest('hex');
const request:AppFilePullOptions={transferId:'transfer_'+'c'.repeat(32),operation:'pull',path:'cache/whole.bin',timeoutMs:5000},other='transfer_'+'d'.repeat(32);
async function fixture(run:(f:any)=>Promise<void>,bytes=randomBytes(2*1024*1024+7)){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-host-pull-')),app=await startServer(root),store=app.service.store,sessions=app.service.sessions;
 const device:Device={id:id('no-device'),name:'Controlled host pull fixture',platform:'android',kind:'simulator',status:'device'},appId='app.test',scope={deviceId:device.id,appId,platform:'android' as const};
 const binding={...scope,containerIdentity:'501:1:2',helperSha256:'a'.repeat(64),resourceId:'files_'+'b'.repeat(32),nativeOwner:'owned_native',uid:501},outcomes=new Map<string,AppFilePullOutcome>();let launches=0,reads=0,mode='complete',chunkMode='',entered=()=>{},release=()=>{};
 const driver:Driver={device,launch:async()=>{},act:async()=>{throw Error('UI dispatch forbidden');},startCapture:async()=>async()=>[],close:async()=>{},reconnect:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,appId,at:new Date().toISOString(),width:100,height:100,tree:'',elements:[]}),
  pullFile:async(_app,input,signal)=>{
   input=AppFilePullRequest.parse(input);const previous=outcomes.get(input.transferId);if(previous){if(previous.requestHash!==appFilePullRequestHash(input))throw new ActionRejectedError('original request mismatch');return previous;}
   launches++;const intent:AppFilePullOutcome={version:1,request:input,requestHash:appFilePullRequestHash(input),binding,startedAt:new Date().toISOString(),state:'intent'};outcomes.set(input.transferId,intent);
   if(mode==='hold'){entered();await new Promise<void>(resolve=>{release=resolve;signal!.addEventListener('abort',()=>resolve(),{once:true});});}
   const result:AppFilePullOutcome=mode==='unknown'||mode==='hold'?{...intent,state:'unknown',endedAt:new Date().toISOString(),reason:'native completion unavailable'}:{...intent,state:'completed',endedAt:new Date().toISOString(),result:{protocol:1,operation:'pull',path:input.path,phase:'end',fileIdentity:'501:1:3',observedSize:String(bytes.length),bytes:String(bytes.length),sha256:sha(bytes),changedDuringRead:false,atomic:false,completed:true,truncated:false},artifact:{id:input.transferId,fileIdentity:'501:1:4',bytes:String(bytes.length),sha256:sha(bytes)}};
   outcomes.set(input.transferId,result);return mode==='foreign'?{...result,binding:{...binding,deviceId:'foreign'}}:result;
  },
  filePullOutcome:async(_app,transfer)=>outcomes.get(transfer),pendingFilePulls:async()=>[...outcomes.values()].filter(value=>value.state!=='completed'&&!value.acknowledgedAt),
  acknowledgeFilePull:async(_app,transfer,accept)=>{assert.equal(accept,true);const value=outcomes.get(transfer);if(!value||value.state==='completed')throw new ActionRejectedError('no unknown');const updated={...value,acknowledgedAt:new Date().toISOString()};outcomes.set(transfer,updated);return updated;},
  removeFilePullArtifact:async(_app,transfer)=>{const value=outcomes.get(transfer);if(!value||value.state!=='completed'&&!value.acknowledgedAt)throw new ActionRejectedError('no retained artifact');const updated={...value,artifactRemovedAt:new Date().toISOString()};outcomes.set(transfer,updated);return updated;},
  readFilePullChunk:async(_app,transfer,offset,maxBytes)=>{reads++;const at=Number(offset),data=Buffer.from(bytes.subarray(at,at+maxBytes));if(chunkMode==='whole'&&at===0&&data.length)data[0]=data[0]!^1;return{id:chunkMode==='foreign'?other:transfer,offset,bytes:data.length,nextOffset:String(at+data.length),eof:at+data.length===bytes.length,data:data.toString('base64'),sha256:chunkMode==='hash'?'0'.repeat(64):sha(data)};}
 };
 (sessions as any).makeDriver=()=>driver;const project=ProjectSchema.parse({id:'p',name:'p',appId,maxActions:100,timeoutSeconds:600});await store.put('projects',project.id,project);const created=await sessions.create(project,device,[],undefined,undefined,false,true),runId=created.run.id;
 const call=(method:string,input:unknown)=>fetch(app.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+app.token,'Content-Type':'application/json'},body:JSON.stringify({method,input})});
 try{await run({app,store,sessions,runId,root,bytes,call,driver,outcomes,set mode(value:string){mode=value;},set chunkMode(value:string){chunkMode=value;},get launches(){return launches;},get reads(){return reads;},wait:()=>new Promise<void>(resolve=>{entered=resolve;}),release:()=>release()});}
 finally{release();await app.close();await rm(root,{recursive:true,force:true});}
}
test('lost completed host pull result remains inspectable by original ID without replay',()=>fixture(async f=>{
 const event=f.store.event.bind(f.store);let lost=true;f.store.event=async(runId:string,type:string,data:unknown)=>{if(lost&&type==='app_file_pull_result'){lost=false;throw Error('controlled result event loss');}return event(runId,type,data);};
 await assert.rejects(f.sessions.pullFile(f.runId,request),/result event loss/);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);assert.equal(f.launches,1);
 assert.equal((await f.sessions.filePullOutcome(f.runId,request.transferId)).outcome.state,'completed');assert.deepEqual(await f.sessions.pendingFilePulls(f.runId),{outcomes:[]});assert.equal(f.launches,1);
 assert.deepEqual(await f.sessions.filePullOutcome(f.runId,other),{outcome:undefined});await f.sessions.recover(f.runId);await f.sessions.pullFile(f.runId,request);assert.equal(f.launches,1);
}));
test('unknown pull ACK and cleanup preserve uncertainty until explicit recovery',()=>fixture(async f=>{
 f.mode='unknown';const original=await f.sessions.pullFile(f.runId,request);await assert.rejects(f.sessions.pullFile(f.runId,{...request,transferId:other}),/恢复/);
 await assert.rejects(f.sessions.acknowledgeFilePull(f.runId,other,true));assert.equal(f.sessions.get(f.runId).recoveryRequired,true);
 const ack=await f.sessions.acknowledgeFilePull(f.runId,request.transferId,true);assert.equal(ack.state,'unknown');assert.equal(ack.endedAt,original.endedAt);assert.ok(ack.acknowledgedAt);
 assert.equal(f.sessions.get(f.runId).recoveryRequired,true);assert.equal((await f.sessions.pendingFilePulls(f.runId)).outcomes.length,0);await f.sessions.removeFilePullArtifact(f.runId,request.transferId);await f.sessions.recover(f.runId);assert.equal((await f.sessions.pullFile(f.runId,request)).state,'unknown');assert.equal(f.launches,1);
}));
test('exact active pull can be cancelled without ending scene or cancelling a different ID',()=>fixture(async f=>{
 f.mode='hold';const entered=f.wait(),running=f.sessions.pullFile(f.runId,request);await entered;
 assert.equal((await f.sessions.pendingFilePulls(f.runId)).outcomes[0].state,'intent');await assert.rejects(f.sessions.cancelFilePull(f.runId,other),/可取消/);
 await assert.rejects(f.sessions.acknowledgeFilePull(f.runId,request.transferId,true),/正在执行/);await assert.rejects(f.sessions.removeFilePullArtifact(f.runId,request.transferId),/正在执行/);
 assert.deepEqual(await f.sessions.cancelFilePull(f.runId,request.transferId),{cancelRequested:true});assert.equal((await running).state,'unknown');assert.equal(f.sessions.has(f.runId),true);assert.equal(f.sessions.get(f.runId).busy,false);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);
}));
test('foreign receipts and corrupt chunks cannot be delivered as host completion',()=>fixture(async f=>{
 f.mode='foreign';await assert.rejects(f.sessions.pullFile(f.runId,request),/does not belong/);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);
 for(const value of ['foreign','hash']){f.chunkMode=value;await assert.rejects(f.sessions.readFilePullChunk(f.runId,{transferId:request.transferId,offset:'0',maxBytes:64}),/chunk does not match/);}
}));
test('streamed export waits for consumer, locks finish/remove, and verifies entire hash',()=>fixture(async f=>{
 await f.sessions.pullFile(f.runId,request);let enter!:()=>void,release!:()=>void;const entered=new Promise<void>(resolve=>{enter=resolve;}),held=new Promise<void>(resolve=>{release=resolve;});
 const exporting=f.sessions.exportFilePull(f.runId,request.transferId,async(outcome:any,chunks:AsyncIterable<Buffer>)=>{assert.equal(outcome.artifact.bytes,String(f.bytes.length));const hash=createHash('sha256');let count=0;for await(const chunk of chunks){assert.ok(chunk.length<=65536);if(count++===0){enter();await held;}hash.update(chunk);}return hash.digest('hex');});
 await entered;assert.equal(f.reads,1,'consumer backpressure must prevent a second read');assert.throws(()=>f.sessions.finish(f.runId),/正在执行/);await assert.rejects(f.sessions.removeFilePullArtifact(f.runId,request.transferId),/正在执行/);assert.equal((await f.sessions.filePullOutcome(f.runId,request.transferId)).outcome.state,'completed');release();assert.equal(await exporting,sha(f.bytes));assert.equal(f.sessions.get(f.runId).busy,false);
 f.chunkMode='whole';await assert.rejects(f.sessions.exportFilePull(f.runId,request.transferId,async(_outcome:any,chunks:AsyncIterable<Buffer>)=>{for await(const _ of chunks){};}),/SHA256/);
 await assert.rejects(f.sessions.exportFilePull(f.runId,request.transferId,async()=>{}),/未读取/);assert.equal(f.sessions.get(f.runId).busy,false);
}));
test('export abort keeps lease until held consumer settles and does not rewrite completed receipt',()=>fixture(async f=>{
 await f.sessions.pullFile(f.runId,request);const abort=new AbortController();let enter!:()=>void,release!:()=>void;const entered=new Promise<void>(resolve=>{enter=resolve;}),held=new Promise<void>(resolve=>{release=resolve;});
 const exporting=f.sessions.exportFilePull(f.runId,request.transferId,async(_outcome:any,chunks:AsyncIterable<Buffer>)=>{for await(const _ of chunks){enter();await held;}},abort.signal),rejected=assert.rejects(exporting,/controlled abort/);
 await entered;abort.abort(Error('controlled abort'));assert.equal(f.sessions.get(f.runId).busy,true);assert.throws(()=>f.sessions.finish(f.runId),/正在执行/);release();await rejected;assert.equal(f.sessions.get(f.runId).busy,false);assert.equal((await f.sessions.filePullOutcome(f.runId,request.transferId)).outcome.state,'completed');
}));
test('standalone host chunk read keeps ownership until actual IO settles',()=>fixture(async f=>{
 await f.sessions.pullFile(f.runId,request);const read=f.driver.readFilePullChunk.bind(f.driver);let enter!:()=>void,release!:()=>void;const entered=new Promise<void>(resolve=>{enter=resolve;}),held=new Promise<void>(resolve=>{release=resolve;});
 f.driver.readFilePullChunk=async(...args:any[])=>{enter();await held;return read(...args);};
 const reading=f.sessions.readFilePullChunk(f.runId,{transferId:request.transferId,offset:'0',maxBytes:32});await entered;
 try{assert.equal(f.sessions.get(f.runId).busy,true);assert.throws(()=>f.sessions.finish(f.runId),/正在执行/);await assert.rejects(f.sessions.removeFilePullArtifact(f.runId,request.transferId),/正在执行/);assert.equal((await f.sessions.filePullOutcome(f.runId,request.transferId)).outcome.state,'completed');}finally{release();}
 assert.equal((await reading).bytes,32);assert.equal(f.sessions.get(f.runId).busy,false);
}));
test('HTTP pull routes enforce strict payloads, task phase and run ownership',()=>fixture(async f=>{
 const methods=['session.files.pull','session.files.pull.pending','session.files.pull.outcome','session.files.pull.chunk','session.files.pull.ack','session.files.pull.remove','session.files.pull.cancel'];
 for(const phase of ['analyze','plan','variants'])for(const method of methods)assert.equal(taskMethods(phase).has(method),false);
 for(const phase of ['discover','run'])for(const method of methods)assert.equal(taskMethods(phase).has(method),true);
 await f.store.put('tasks','foreign',{id:'foreign',kind:'run',status:'running',ownedRunIds:[]});await f.store.put('tasks','plan',{id:'plan',kind:'plan',status:'running',ownedRunIds:[f.runId]});
 assert.equal((await f.call('session.files.pull',{runId:f.runId,request,_taskId:'foreign'})).status,400);assert.equal((await f.call('session.files.pull',{runId:f.runId,request,_taskId:'plan'})).status,400);assert.equal(f.launches,0);
 assert.equal((await f.call('session.files.pull',{runId:f.runId,request:{...request,preview:true}})).status,400);assert.equal((await f.call('session.files.pull',{runId:f.runId,request})).status,200);
 assert.equal((await f.call('session.files.pull.pending',{runId:f.runId,extra:true})).status,400);assert.equal((await f.call('session.files.pull.chunk',{runId:f.runId,transferId:request.transferId,offset:'00',maxBytes:64})).status,400);
 assert.equal((await f.call('session.files.pull.ack',{runId:f.runId,transferId:request.transferId,acceptUnknown:false})).status,400);
 const chunk=await (await f.call('session.files.pull.chunk',{runId:f.runId,transferId:request.transferId,offset:'0',maxBytes:65536})).json();assert.equal(modelToolResult('session.files.pull.chunk',chunk),chunk);assert.equal(Buffer.from(chunk.data,'base64').length,65536);
 const url=f.app.url+'/api/files/pull/export',body=JSON.stringify({runId:f.runId,transferId:request.transferId});assert.equal((await fetch(url,{method:'POST',body})).status,401);
 assert.equal((await fetch(url,{method:'POST',headers:{Authorization:'Bearer '+f.app.token,Origin:'https://foreign.test'},body})).status,403);
 for(const extra of [{_taskId:'foreign'},{destination:'/tmp/unowned'},{_taskId:'plan'}])assert.equal((await fetch(url,{method:'POST',headers:{Authorization:'Bearer '+f.app.token},body:JSON.stringify({runId:f.runId,transferId:request.transferId,...extra})})).status,400);
}));
test('actual HTTP export and native writer save exact whole bytes and refuse existing destinations',()=>fixture(async f=>{
 const outcome=await f.sessions.pullFile(f.runId,request),target=path.join(f.root,'saved ; literal.bin'),backend={url:f.app.url,token:f.app.token};
 const saved=await saveFilePull({backend,runId:f.runId,outcome,destination:target});assert.equal(saved.state,'saved');assert.equal(sha(await readFile(target)),sha(f.bytes));assert.equal((await readFile(target)).length,f.bytes.length);
 await assert.rejects(saveFilePull({backend,runId:f.runId,outcome,destination:target}),/已存在/);assert.equal(sha(await readFile(target)),sha(f.bytes));assert.equal((await readdir(f.root)).some((name:string)=>name.startsWith('.vela-export-')),false);
 f.chunkMode='whole';const corrupt=path.join(f.root,'must-not-publish.bin');await assert.rejects(saveFilePull({backend,runId:f.runId,outcome,destination:corrupt}));await assert.rejects(readFile(corrupt),{code:'ENOENT'});assert.equal((await readdir(f.root)).some((name:string)=>name.startsWith('.vela-export-')),false);
}));
test('HTTP and native export preserve exact empty-file completion',()=>fixture(async f=>{
 const outcome=await f.sessions.pullFile(f.runId,request),target=path.join(f.root,'empty.bin');await saveFilePull({backend:{url:f.app.url,token:f.app.token},runId:f.runId,outcome,destination:target});assert.equal((await readFile(target)).length,0);assert.equal(sha(await readFile(target)),outcome.artifact.sha256);
},Buffer.alloc(0)));
for(const bytes of [randomBytes(65537),Buffer.alloc(0)])test(`HTTP ${bytes.length?'nonempty':'empty'} export completes only after evidence and operation ownership settle`,()=>fixture(async f=>{
 await f.sessions.pullFile(f.runId,request);const event=f.store.event.bind(f.store);let enter!:()=>void,release!:()=>void,response:any,finishedBusy:boolean|undefined,completed=false;
 const entered=new Promise<void>(resolve=>{enter=resolve;}),held=new Promise<void>(resolve=>{release=resolve;});
 f.store.event=async(runId:string,type:string,data:unknown)=>{if(type==='app_file_pull_export_result'){enter();await held;}return event(runId,type,data);};
 f.app.server.prependListener('request',(req:any,res:any)=>{if(req.url==='/api/files/pull/export'){response=res;res.once('finish',()=>{finishedBusy=f.sessions.get(f.runId).busy;});}});
 const exporting=fetch(f.app.url+'/api/files/pull/export',{method:'POST',headers:{Authorization:'Bearer '+f.app.token,'Content-Type':'application/json'},body:JSON.stringify({runId:f.runId,transferId:request.transferId})}).then(async res=>{assert.equal(res.status,200);const result=Buffer.from(await res.arrayBuffer());completed=true;return result;});
 try{await entered;assert.equal(f.sessions.get(f.runId).busy,true);assert.equal(response.writableEnded,false,'HTTP completion must wait for the paused evidence write');assert.equal(completed,false);}
 finally{release();}
 assert.deepEqual(await exporting,bytes);assert.equal(finishedBusy,false);assert.equal(f.sessions.get(f.runId).busy,false);
 assert.equal((await f.call('session.files.pull.remove',{runId:f.runId,transferId:request.transferId})).status,200,'immediate successor request must see the released owner');
},bytes));
test('HTTP client disconnect retains export ownership until its paused evidence settles',()=>fixture(async f=>{
 await f.sessions.pullFile(f.runId,request);const event=f.store.event.bind(f.store),exportFilePull=f.app.service.exportFilePull.bind(f.app.service),abort=new AbortController();let enter!:()=>void,release!:()=>void,closed!:()=>void,settled!:()=>void;
 const entered=new Promise<void>(resolve=>{enter=resolve;}),held=new Promise<void>(resolve=>{release=resolve;}),disconnected=new Promise<void>(resolve=>{closed=resolve;}),done=new Promise<void>(resolve=>{settled=resolve;});
 f.store.event=async(runId:string,type:string,data:unknown)=>{if(type==='app_file_pull_export_result'){enter();await held;}return event(runId,type,data);};
 f.app.service.exportFilePull=(...args:any[])=>{const pending=exportFilePull(...args);void pending.finally(settled).catch(()=>{});return pending;};
 f.app.server.prependListener('request',(req:any,res:any)=>{if(req.url==='/api/files/pull/export')res.once('close',closed);});
 const rejected=assert.rejects(fetch(f.app.url+'/api/files/pull/export',{method:'POST',headers:{Authorization:'Bearer '+f.app.token},body:JSON.stringify({runId:f.runId,transferId:request.transferId}),signal:abort.signal}).then(res=>res.arrayBuffer()));
 try{await entered;abort.abort();await disconnected;assert.equal(f.sessions.get(f.runId).busy,true);await assert.rejects(f.sessions.removeFilePullArtifact(f.runId,request.transferId),/正在执行/);}
 finally{abort.abort();release();}
 await done;await rejected;assert.equal(f.sessions.get(f.runId).busy,false);assert.equal((await f.sessions.filePullOutcome(f.runId,request.transferId)).outcome.state,'completed');
 assert.equal((await f.call('session.files.pull.remove',{runId:f.runId,transferId:request.transferId})).status,200);
},randomBytes(65537)));
test('native export removes its empty temporary directory when file creation fails',()=>fixture(async f=>{
 const outcome=await f.sessions.pullFile(f.runId,request),open=fsPromises.open,target=path.join(f.root,'must-not-create.bin');
 fsPromises.open=(async(...args:Parameters<typeof open>)=>{if(String(args[0]).includes(path.sep+'.vela-export-')&&path.basename(String(args[0]))==='data')throw Object.assign(Error('controlled file creation failure'),{code:'ENOSPC'});return open(...args);}) as typeof open;
 try{await assert.rejects(saveFilePull({backend:{url:f.app.url,token:f.app.token},runId:f.runId,outcome,destination:target}),/controlled file creation failure/);}finally{fsPromises.open=open;}
 await assert.rejects(readFile(target),{code:'ENOENT'});assert.equal((await readdir(f.root)).some((name:string)=>name.startsWith('.vela-export-')),false);
}));
