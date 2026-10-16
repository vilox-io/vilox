import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import {createServer} from 'node:http';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import os from 'node:os';
import path from 'node:path';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {collectObservation,UnknownActionOutcomeError,type Driver,type ObservationOptions,type AndroidChannelState,type AndroidChannelReceipt,type AndroidChannelReconcileInput} from '@vilox/device/integration';
import type {Device,Action,Observation} from '@vilox/device/protocol';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {operationError} from '../errors.js';
import {runtimeIdentity} from '../runtime-identity.js';

const device:Device={id:'connection-service-fixture',platform:'android',kind:'simulator',name:'Fixture',status:'device'};
class FixtureDriver implements Driver {
 readonly device=device;reads=0;inputs=0;repairs=0;failClose=false;unknown=false;
 channel:AndroidChannelState={version:1,deviceId:device.id,ownerPid:process.pid,generation:1,local:'tcp:10001',helper:{instance:'exact-helper',collectorRevision:38},phase:'ready',unknownRequests:[],reconciliations:[]};
 async launch(){}async attach(){}
 async observe(options:ObservationOptions={}){this.reads++;return collectObservation(options,async input=>({id:'frame_'+this.reads,deviceId:device.id,appId:'dev.vilox.demo',at:new Date().toISOString(),width:100,height:100,rotation:0,tree:input.tree===false?'':'{}',treeComplete:true,treeScope:'all-unfiltered-windows',elements:[]}));}
 async act(_input:Action,_observation:Observation){this.inputs++;if(this.unknown)throw new UnknownActionOutcomeError('Input response lost');}
 connectionState(){return structuredClone(this.channel);}
 async reconcileConnection(input:AndroidChannelReconcileInput){this.repairs++;const receipt:AndroidChannelReceipt={...input,healthRequestId:'fixture_health',status:'proved',from:this.channel.local!,to:'tcp:10002',generation:2,startedAt:new Date().toISOString(),finishedAt:new Date().toISOString(),nativeQuiescent:true,inputReplayed:false,businessOutcome:'unchanged',retiredPrevious:true,candidateCleanupPending:false};this.channel.generation=2;this.channel.local=receipt.to;this.channel.reconciliations.push(receipt);return receipt;}
 async close(){if(this.failClose)throw Error('Retained native cleanup');}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
async function fixture(work:(f:{service:Service;store:Store;driver:FixtureDriver;released:()=>number})=>Promise<void>){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-connection-service-')),store=new Store(root),driver=new FixtureDriver();let releases=0;
 const service=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>[device],open:(_device,ownership)=>{driver.channel.sessionId=ownership!.sessionId;return driver;},acquire:async()=>async()=>{releases++;}}});
 await service.init();try{await work({service,store,driver,released:()=>releases});}finally{driver.failClose=false;await service.close();store.close();await rm(root,{recursive:true,force:true});}
}
const request=(id:string)=>({id,requestId:'repair_service',expectedGeneration:1,expectedHelperInstance:'exact-helper'});
test('connection state reads the exact existing owner without native collection; recovery retains original unknown barrier',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.driver.unknown=true;
 await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false}));const reads=f.driver.reads;
 const state:any=await f.service.call('connection.state',{id:started.nativeSessionId});assert.equal(state.liveOwner,true);assert.equal(state.nativeSessionId,started.nativeSessionId);assert.equal(f.driver.reads,reads);assert.equal(state.outcomeUnknown,true);
 const result:any=await f.service.call('connection.reconcile',request(started.sessionId));assert.equal(result.released,false);assert.equal(result.requiresObservation,true);assert.equal(result.outcomeUnknown,true);assert.equal(result.receipt.nativeQuiescent,true);assert.equal(f.released(),0);assert.equal(f.driver.reads,reads);
 await f.service.call('debug.observe',{sessionId:started.sessionId,screenshot:false});await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false}),/outcome is unknown/);assert.equal(f.driver.inputs,1);
 const events=await f.store.events(started.sessionId);assert.ok(events.some(e=>e.type==='android_channel_reconciliation_requested'));assert.ok(events.some(e=>e.type==='android_channel_reconciled'));
}));
test('reconciliation also invalidates old targets when no input outcome was lost',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});await f.service.call('connection.reconcile',request(started.sessionId));
 await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false}),/fresh observation/);assert.equal(f.driver.inputs,0);
}));
test('retained cleanup may reconcile the same session but ordinary operations remain fenced until separate cleanup',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.driver.failClose=true;await assert.rejects(f.service.call('debug.close',{sessionId:started.sessionId}));
 assert.equal((await f.service.call<any>('connection.reconcile',request(started.nativeSessionId))).receipt.status,'proved');assert.equal(f.released(),0);
 await assert.rejects(f.service.call('debug.observe',{sessionId:started.sessionId,screenshot:false}),/cleanup_failed/);f.driver.failClose=false;assert.equal((await f.service.call<any>('cleanup.retry',{id:started.sessionId})).released,true);assert.equal(f.released(),1);
}));
test('missing owner, invalid requests and changed runtime reject before repair dispatch',async()=>fixture(async f=>{
 await assert.rejects(f.service.call('connection.reconcile',request('departed_owner')),(error:any)=>error.code==='RECOVERY_REQUIRED');assert.equal(f.driver.repairs,0);
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});for(const change of [{expectedGeneration:0},{expectedHelperInstance:''},{requestId:'../escape'},{replay:true}])await assert.rejects(f.service.call('connection.reconcile',{...request(started.sessionId),...change}));
 const old=(f.service as any).assertCurrentRuntime;(f.service as any).assertCurrentRuntime=async()=>{throw Object.assign(Error('Runtime changed'),{code:'RUNTIME_CHANGED'});};
 try{await assert.rejects(f.service.call('connection.reconcile',request(started.sessionId)),(error:any)=>error.code==='RUNTIME_CHANGED');}finally{(f.service as any).assertCurrentRuntime=old;}
 assert.equal(f.driver.repairs,0);
}));
test('cold connection state is durable history only and cannot acquire or dispatch on a departed owner',async()=>fixture(async f=>{
 const id='session_departed';await f.store.put('native-drivers',id,{id,sessionId:id,deviceId:device.id,ownerPid:2147483647,kind:'local-driver',backend:'android',state:'closing',active:[],uncertain:true,children:[],background:[]});
 const state:any=await f.service.call('connection.state',{id});assert.equal(state.liveOwner,false);assert.equal(state.channel,undefined);assert.equal(state.uncertain,true);assert.equal(f.driver.reads,0);
 await assert.rejects(f.service.call('connection.reconcile',request(id)),(error:any)=>error.code==='RECOVERY_REQUIRED');assert.equal(f.driver.repairs,0);
}));
test('transport diagnostics survive client error envelopes and never prescribe automatic input retry',()=>{
 for(const code of ['HELPER_REQUEST_NOT_SENT','HELPER_CONNECTION_CLOSED','HELPER_RESPONSE_UNCONFIRMED']){const result=operationError(Object.assign(Error('Helper transport'),{code,diagnostic:{generation:8,helperInstance:'exact',stage:'write_attempted'}}));assert.equal(result.code,code);assert.equal((result.details as any).generation,8);assert.equal(result.retryable,false);assert.equal(result.nextActions[0]!.operation,'connection.state');assert.equal(result.nextActions[1]!.operation,'connection.reconcile');assert.ok(result.nextActions.every(next=>next.automatic===false));}
});
test('real CLI and plugin MCP use the same explicit existing-owner connection contracts',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-connection-clients-')),store=new Store(root),buildId=await runtimeIdentity(),calls:Array<{method:string;input:any}>=[],exec=promisify(execFile);
 const server=createServer(async(req,res)=>{const chunks:Buffer[]=[];for await(const chunk of req)chunks.push(Buffer.from(chunk));const call=JSON.parse(Buffer.concat(chunks).toString());res.setHeader('Content-Type','application/json');if(call.method==='service.info'){res.end(JSON.stringify({product:{apiVersion:1},buildId}));return;}calls.push(call);res.end(JSON.stringify({liveOwner:true,receipt:{status:'proved'},released:false}));});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const port=(server.address() as {port:number}).port,cli=path.resolve('dist/cli.js'),client=new Client({name:'connection-clients',version:'1.0.0'});let connected=false;
 try{await store.init();await store.put('runtime','service',{url:'http://127.0.0.1:'+port,token:'isolated-fixture-'.repeat(4)});const input=request('debug_fixture'),file=path.join(root,'recovery.json');await writeFile(file,JSON.stringify(input));
  await exec(process.execPath,[cli,'connection','state',input.id,'--home',root],{timeout:30000});await exec(process.execPath,[cli,'connection','reconcile','--file',file,'--home',root],{timeout:30000});
  await client.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe'}));connected=true;assert.ok((await client.listTools()).tools.some(tool=>tool.name==='vilox_connection'));
  for(const args of [{operation:'state',id:input.id},{operation:'reconcile',...input}]){const result=await client.callTool({name:'vilox_connection',arguments:args});assert.notEqual(result.isError,true);}
  assert.deepEqual(calls.map(call=>call.method),['connection.state','connection.reconcile','connection.state','connection.reconcile']);assert.deepEqual(calls[1]!.input,input);assert.deepEqual(calls[3]!.input,input);
  const before=calls.length;assert.equal((await client.callTool({name:'vilox_connection',arguments:{operation:'reconcile',id:input.id}})).isError,true);assert.equal(calls.length,before);
 }finally{if(connected)await client.close();store.close();await new Promise<void>(resolve=>server.close(()=>resolve()));await rm(root,{recursive:true,force:true});}
});
