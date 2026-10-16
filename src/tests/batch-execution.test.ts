import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm,writeFile,readFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {request as httpRequest,createServer} from 'node:http';
import {networkInterfaces} from 'node:os';
import {createScenario,RuleSchema,type TestPlan,type Scenario,type TestReport} from '@vilox/wright';
import type {Device,Observation,Action} from '@vilox/device/protocol';
import {ActionRejectedError,type Driver,type DeviceAllocator} from '@vilox/device/integration';
import {Service} from '../service.js';
import {Store} from '../store.js';
import {readTraffic} from '../traffic.js';
import {NetworkWorker,type NetworkWorkerOptions} from '../network.js';

const appId='dev.vilox.batch.fixture';
const request=(projectId:string)=>({projectId,title:'Prepared Search',goal:'Search with the selected Mock',cases:[{id:'search',title:'Search',goal:'The selected Mock responds',steps:[{id:'request',title:'Request the prepared result',action:{type:'back'}}],checks:[{id:'app',kind:'foreground',description:'The selected App',expected:appId},{id:'mock',kind:'mock_hit',description:'The selected Search preset',target:'search',ruleId:'search',expected:1,operator:'equals'}]}]});
async function response(proxy:string,peer?:string){
 const destination=new URL('http://'+proxy);
 return new Promise<Buffer>((resolve,reject)=>{
  const req=httpRequest({hostname:destination.hostname,port:destination.port,localAddress:peer,path:'http://fixture.invalid/search',headers:{Connection:'close'}},res=>{const chunks:Buffer[]=[];res.on('data',chunk=>chunks.push(Buffer.from(chunk)));res.on('error',reject);res.on('end',()=>resolve(Buffer.concat(chunks)));});req.on('error',reject);req.setTimeout(5000,()=>req.destroy(Error('fixture request timed out')));req.end();
 });
}
class BatchDriver implements Driver {
 calls=0;closed=0;identityReads=0;attachments=0;restorations=0;recordingStarts=0;recordingStops=0;proxy=':0';target='';peer?:string;directProxy?:string;received:number[]=[];
 reject=false;unknown=false;failClose=false;actWork?:()=>Promise<void>;prepareWork?:()=>Promise<void>;readWork?:()=>Promise<number>;closeWork?:()=>void;
 environmentValues:Record<string,string>={appearance:'yes',fontScale:'1.0'};
 environmentWrites:{setting:string;value:string}[]=[];environmentAtActions:Record<string,string>[]=[];environmentWriteWork?: (setting:string,value:string)=>Promise<void>;
 constructor(readonly device:Device){}
 platformTransport={platform:'android' as const,shell:async(args:string[])=>{
  if(args.slice(0,3).join(' ')==='cmd uimode night'){
   if(args.length===3)return Buffer.from('Night mode: '+this.environmentValues.appearance);
   await this.environmentWriteWork?.('appearance',args[3]!);this.environmentWrites.push({setting:'appearance',value:args[3]!});this.environmentValues.appearance=args[3]!;return Buffer.alloc(0);
  }
  if(args[0]==='settings'&&args[2]==='system'&&args[3]==='font_scale'){
   if(args[1]==='get')return Buffer.from(this.environmentValues.fontScale??'null');
   const value=args[1]==='delete'?'null':args[4]!;await this.environmentWriteWork?.('fontScale',value);this.environmentWrites.push({setting:'fontScale',value});this.environmentValues.fontScale=value;return Buffer.alloc(0);
  }
  if(args.join(' ')==='settings get global http_proxy')return Buffer.from(this.proxy);
  if(args.slice(0,4).join(' ')==='settings put global http_proxy'){this.proxy=args[4]!;if(this.proxy===':0')this.restorations++;else this.attachments++;return Buffer.alloc(0);}
  throw Error('Unexpected shell '+args.join(' '));
 },adb:async(args:string[])=>{
  if(args.slice(0,2).join(' ')==='reverse tcp:0'){this.target=args[2]!;return Buffer.from('45111');}
  if(args.join(' ')==='reverse --list')return Buffer.from(this.target?'fixture tcp:45111 '+this.target:'');
  if(args.join(' ')==='reverse --remove tcp:45111'){this.target='';return Buffer.alloc(0);}
  throw Error('Unexpected ADB '+args.join(' '));
 }};
 async appIdentity(){this.identityReads++;return{appId,contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}};}
 async prepare(){await this.prepareWork?.();}
 async launch(){}
 async observe():Promise<Observation>{return{id:'obs_'+crypto.randomUUID(),deviceId:this.device.id,appId,at:new Date().toISOString(),width:200,height:300,tree:'{}',treeComplete:true,elements:[]};}
 async act(_action:Action){this.calls++;this.environmentAtActions.push({...this.environmentValues});if(this.actWork)await this.actWork();if(this.reject)throw new ActionRejectedError('Known rejection');if(this.unknown)throw Error('Native ACK unavailable');if(this.readWork){this.received.push(await this.readWork());return;}const wire=await response(this.directProxy??'127.0.0.1:'+this.target.slice(4),this.peer);this.received.push(JSON.parse(wire.toString()).preset);}
 async close(){this.closed++;if(this.failClose)throw Error('Owned driver shutdown unavailable');this.closeWork?.();}
 createRecording(){return{start:async()=>{this.recordingStarts++;},quiesce:()=>{},stop:async()=>{this.recordingStops++;return{artifacts:[],source:'fixture',mode:'native' as const,completeness:'complete' as const};}};}
}
async function fixture(devices:Device[]=[{id:'batch-android',name:'Android fixture',platform:'android',kind:'simulator',status:'device'}]){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-batch-')),store=new Store(root),drivers=new Map(devices.map(device=>[device.id,new BatchDriver(device)]));let acquired=0,released=0,opened=0;
 const allocator:DeviceAllocator={list:async()=>devices,open:device=>{opened++;return drivers.get(device.id)!;},acquire:async()=>{acquired++;return async()=>{released++;};}};
 const service=new Service(store,{deviceAllocator:allocator,profilePlugins:[],modelFactory:()=>undefined}),workers:NetworkWorker[]=[],workerCalls:{workerId:string;route:string}[]=[];
 (service as any).createNetworkWorker=(runId?:string,options?:NetworkWorkerOptions)=>{const worker=new NetworkWorker(store,runId,{...options,upstreamEnv:async()=>({})}),call=worker.call.bind(worker);worker.call=async<T>(route:string,body?:unknown,signal?:AbortSignal)=>{workerCalls.push({workerId:worker.id,route});return call<T>(route,body,signal);};workers.push(worker);return worker;};
 await service.init();
 return{root,store,service,drivers,workers,workerCalls,counts:()=>({acquired,released,opened}),close:async()=>{for(const driver of drivers.values())driver.failClose=false;await service.close();for(const worker of workers)await worker.stop();store.close();await rm(root,{recursive:true,force:true});}};
}
async function prepare(f:Awaited<ReturnType<typeof fixture>>,projectId='batch',platform='android',networkRoute?:unknown){
 const project={id:projectId,name:projectId,platform,appId,networkRoute};
 const plan=await f.service.call<TestPlan>('plan.create',{project,request:request(projectId)});
 const presets:Scenario[]=[];
 for(let index=0;index<50;index++){const scenario=createScenario(projectId,'Preset '+index,[RuleSchema.parse({id:'search',host:'fixture.invalid',path:'/search',method:'GET',body:{preset:index}})],[],['search']);await f.service.call('scenario.save',scenario);presets.push(scenario);}
 return{plan,presets};
}

test('an explicitly shared batch environment is applied once, verified per input and restored after the last input',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;
 try{
  const {plan,presets}=await prepare(f),result:any=await f.service.call('run.batch',{environmentScope:'batch',runs:presets.slice(0,3).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id,environment:{appearance:'light',fontScale:1.3}})),timeoutMs:5000});
  assert.equal(result.verdict,'passed',JSON.stringify(result));assert.equal(result.reports.length,3);assert.equal(result.cleanup.status,'complete');
  assert.deepEqual(driver.environmentAtActions,Array(3).fill({appearance:'no',fontScale:'1.3'}));
  assert.deepEqual(driver.environmentWrites.filter(w=>w.setting==='fontScale').map(w=>w.value),['1.3','1.0']);
  assert.deepEqual(driver.environmentWrites.filter(w=>w.setting==='appearance').map(w=>w.value),['no','yes']);
  assert.deepEqual(driver.environmentValues,{appearance:'yes',fontScale:'1.0'});assert.equal(driver.identityReads,3);assert.equal(f.counts().released,1);
  const borrowed=[];for(const item of result.reports){const event=(await f.store.events(item.attemptId)).find(e=>e.type==='environment_prepared')!;assert.equal((event.data as any).scope,'batch');borrowed.push((event.data as any).reused);assert.equal((await f.store.events(item.attemptId)).filter(e=>e.type==='environment_restored').length,0);}
  assert.deepEqual(borrowed,[false,true,true]);const events=await f.store.events(result.id);assert.equal(events.filter(e=>e.type==='batch_environment_prepared').length,1);assert.equal(events.filter(e=>e.type==='batch_environment_restored').length,1);
 }finally{await f.close();}
});

test('concurrent device groups retain independent environment originals and restoration',async()=>{
 const devices:Device[]=[{id:'batch-a',name:'A',platform:'android',kind:'simulator',status:'device'},{id:'batch-b',name:'B',platform:'android',kind:'simulator',status:'device'}],f=await fixture(devices);
 try{
  const a=f.drivers.get('batch-a')!,b=f.drivers.get('batch-b')!;b.environmentValues={appearance:'auto',fontScale:'1.1'};
  const pa=await prepare(f,'a'),pb=await prepare(f,'b'),runs=[0,1].flatMap(i=>[{planId:pa.plan.id,deviceId:a.device.id,scenarioId:pa.presets[i]!.id,environment:{appearance:'light',fontScale:1.3}},{planId:pb.plan.id,deviceId:b.device.id,scenarioId:pb.presets[i]!.id,environment:{appearance:'light',fontScale:1.3}}]);
  const result:any=await f.service.call('run.batch',{environmentScope:'batch',runs,timeoutMs:5000});assert.equal(result.verdict,'passed',JSON.stringify(result));assert.equal(result.reports.length,4);
  assert.deepEqual(a.environmentValues,{appearance:'yes',fontScale:'1.0'});assert.deepEqual(b.environmentValues,{appearance:'auto',fontScale:'1.1'});assert.equal(a.environmentWrites.length,4);assert.equal(b.environmentWrites.length,4);assert.equal(f.counts().released,2);
 }finally{await f.close();}
});

test('the default batch contract still restores settings between inputs requiring run scope',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;try{
  const {plan,presets}=await prepare(f),result:any=await f.service.call('run.batch',{runs:presets.slice(0,2).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id,environment:{fontScale:1.3}})),timeoutMs:5000});
  assert.equal(result.verdict,'passed');assert.deepEqual(driver.environmentWrites.map(w=>w.value),['1.3','1.0','1.3','1.0']);
  for(const r of result.reports)assert.equal((await f.store.events(r.attemptId)).filter(e=>e.type==='environment_restored').length,1);
 }finally{await f.close();}
});

test('shared environment groups restore before a different or absent setting, including exact absent originals',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;driver.environmentValues.fontScale='null';try{
  const {plan,presets}=await prepare(f),environments=[{fontScale:1.3},{fontScale:1.3},undefined,{fontScale:1.5}];
  const result:any=await f.service.call('run.batch',{environmentScope:'batch',runs:environments.map((environment,i)=>({planId:plan.id,deviceId:driver.device.id,scenarioId:presets[i]!.id,environment})),timeoutMs:5000});
  assert.equal(result.verdict,'passed',JSON.stringify(result));assert.deepEqual(driver.environmentAtActions.map(v=>v.fontScale),['1.3','1.3','null','1.5']);assert.deepEqual(driver.environmentWrites.map(w=>w.value),['1.3','null','1.5','null']);assert.equal(driver.environmentValues.fontScale,'null');
 }finally{await f.close();}
});

test('an external environment edit stops later inputs and cannot be overwritten during cleanup',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;try{
  const {plan,presets}=await prepare(f);driver.actWork=async()=>{driver.environmentValues.fontScale='2.4';};
  const result:any=await f.service.call('run.batch',{environmentScope:'batch',stopOnFailure:false,runs:presets.slice(0,3).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id,environment:{fontScale:1.3}})),timeoutMs:5000});
  assert.equal(driver.calls,1);assert.equal(result.unexecuted.length,1);assert.equal(result.cleanup.status,'failed');assert.equal(result.verdict,'inconclusive');assert.equal(driver.environmentValues.fontScale,'2.4');assert.deepEqual(driver.environmentWrites.map(w=>w.value),['1.3']);assert.equal(f.counts().released,0);
  driver.environmentValues.fontScale='1.3';const pending=(await f.service.state()).pendingCleanup.find(c=>c.deviceId===driver.device.id)!;await f.service.call('cleanup.retry',{id:pending.id});assert.equal(driver.environmentValues.fontScale,'1.0');assert.equal(f.counts().released,1);
 }finally{driver.environmentValues.fontScale='1.3';await f.close();}
});

test('a partial shared environment write is restored and stops dispatch even when stopOnFailure is false',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;try{
  const {plan,presets}=await prepare(f);driver.environmentWriteWork=async(setting,value)=>{if(setting==='fontScale'&&value==='1.3')throw Error('Native write rejected');};
  const result:any=await f.service.call('run.batch',{environmentScope:'batch',stopOnFailure:false,runs:presets.slice(0,2).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id,environment:{appearance:'light',fontScale:1.3}})),timeoutMs:5000});
  assert.equal(driver.calls,0);assert.equal(result.unexecuted.length,1);assert.equal(result.cleanup.status,'complete');assert.deepEqual(driver.environmentValues,{appearance:'yes',fontScale:'1.0'});assert.equal(f.counts().released,1);assert.notEqual(result.verdict,'passed');
 }finally{driver.environmentWriteWork=undefined;await f.close();}
});

test('batch cancellation during an environment write drains the owned work and restores before release',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;let finish!:()=>void;const work=new Promise<void>(resolve=>{finish=resolve;});let started!:()=>void;const entered=new Promise<void>(resolve=>{started=resolve;});
 try{
  const {plan,presets}=await prepare(f);driver.environmentWriteWork=async(setting,value)=>{if(setting==='fontScale'&&value==='1.3'){started();await work;}};
  const pending=f.service.call<any>('run.batch',{environmentScope:'batch',runs:presets.slice(0,2).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id,environment:{fontScale:1.3}})),timeoutMs:5000});await entered;
  const operation=(await f.service.state()).activeOperations.find(o=>o.kind==='batch')!;await f.service.call('operation.cancel',{id:operation.id});assert.equal(f.counts().released,0);finish();
  const result=await pending;assert.equal(result.status,'cancelled');assert.notEqual(result.verdict,'passed');assert.equal(result.cleanup.status,'complete');assert.equal(driver.calls,0);assert.equal(driver.environmentValues.fontScale,'1.0');assert.equal(f.counts().released,1);
 }finally{finish();driver.environmentWriteWork=undefined;await f.close();}
});

test('shared environment restoration failure prevents an overall pass and retains recoverable ownership',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;try{
  const {plan,presets}=await prepare(f);driver.environmentWriteWork=async(setting,value)=>{if(setting==='fontScale'&&value==='1.0')throw Error('Restore write rejected');};
  const result:any=await f.service.call('run.batch',{environmentScope:'batch',runs:presets.slice(0,2).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id,environment:{fontScale:1.3}})),timeoutMs:5000});
  assert.ok(result.reports.every((r:any)=>r.verdict==='passed'));assert.equal(result.verdict,'inconclusive');assert.equal(result.cleanup.status,'failed');assert.equal(f.counts().released,0);
  driver.environmentWriteWork=undefined;const pending=(await f.service.state()).pendingCleanup.find(c=>c.deviceId===driver.device.id)!;await f.service.call('cleanup.retry',{id:pending.id});assert.equal(driver.environmentValues.fontScale,'1.0');assert.equal(f.counts().released,1);
 }finally{driver.environmentWriteWork=undefined;await f.close();}
});

test('official batch entry executes fifty prepared Mock inputs with one native session, one listener and exact per-attempt evidence',async t=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;
 try{
  const {plan,presets}=await prepare(f),runs=[...presets,presets[0]!].map(scenario=>({planId:plan.id,deviceId:driver.device.id,scenarioId:scenario.id}));
  const result:any=await f.service.call('run.batch',{runs,timeoutMs:60000});
  assert.equal(result.status,'completed',JSON.stringify(result));assert.equal(result.verdict,'passed');assert.equal(result.reports.length,51);assert.equal(result.unexecuted.length,0);assert.equal(result.cleanup.status,'complete');
  assert.equal(result.phase,'finished');assert.ok(result.timings.preparationMs>=0);assert.ok(result.timings.executionMs>0);assert.ok(result.timings.finalizationMs>=0);assert.ok(result.timings.totalMs>=result.timings.preparationMs+result.timings.executionMs+result.timings.finalizationMs);
  assert.deepEqual(f.counts(),{acquired:1,released:1,opened:1});assert.equal(driver.closed,1);assert.equal(driver.attachments,1);assert.equal(driver.restorations,1);assert.equal(driver.identityReads,51,'Every input still validates installed App identity');
  assert.deepEqual(driver.received,[...Array.from({length:50},(_,i)=>i),0]);assert.equal(f.workers.length,1);assert.equal(f.workerCalls.filter(c=>c.route==='/sessions/prepare').length,51);assert.equal(f.workerCalls.filter(c=>c.route==='/sessions/activate').length,51);
  const generations=new Set<number>(),activation:number[]=[],firstAction:number[]=[];
  for(const item of result.reports){
   const report=await f.service.call<TestReport>('report.get',{id:item.reportId});assert.equal(report.verdict,'passed');
   const bundle:any=await f.store.get('evidence-bundles',report.evidenceBundleId),flows=await readTraffic(f.store,report.attemptId);assert.equal(bundle.networkFlowIds.length,1);assert.equal(flows.length,1);assert.equal(flows[0]!.scenarioId,presets[item.index%50]!.id);generations.add(flows[0]!.scopeGeneration!);
   const events=await f.store.events(report.attemptId),activated:any=events.find(e=>e.type==='mock_activated');assert.ok(activated);assert.equal(flows[0]!.scopeGeneration,activated.data.scopeGeneration);
   const persisted:any=events.find(e=>e.type==='report_persisted');assert.equal(persisted.data.reportId,report.id);assert.ok(persisted.data.durationMs>=0);
   if(item.index){const intent=events.find(e=>e.type==='mock_activation_requested')!,action=events.find(e=>e.type==='action_intent'&&(e.data as any).action.type==='back')!;activation.push(activated.data.durationMs);firstAction.push(Date.parse(action.at)-Date.parse(intent.at));}
   const archived=f.store.file('artifacts',report.attemptId,'network',`flow_${flows[0]!.id}.json`);assert.equal(JSON.parse(await readFile(archived,'utf8')).scenarioId,flows[0]!.scenarioId);
  }
  assert.equal(generations.size,51);assert.equal((await f.service.call<any>('batch.get',{id:result.id})).reports.length,51);assert.equal((await f.service.state()).deviceReservations.length,0);
  const finished:any=(await f.store.events(result.id)).find(e=>e.type==='batch_finished');assert.deepEqual(finished.data.timings,result.timings);
  const median=(values:number[])=>values.sort((a,b)=>a-b)[Math.floor(values.length/2)]!;t.diagnostic(JSON.stringify({inputs:51,totalInputDurationMs:result.reports.reduce((sum:number,r:any)=>sum+r.durationMs,0),hotActivationMedianMs:median(activation),hotActivationToFirstInputMedianMs:median(firstAction)}));
 }finally{await f.close();}
});

test('a cleanup progress write failure still closes the owned native session and network worker',async()=>{
 const f=await fixture();try{
  const {plan,presets}=await prepare(f),put=f.store.put.bind(f.store);let rejected=false;
  f.store.put=async(kind,key,value,immutable)=>{if(kind==='batch-results'&&(value as any).phase==='cleanup'&&!rejected){rejected=true;throw Error('Progress write rejected');}return put(kind,key,value,immutable);};
  const result:any=await f.service.call('run.batch',{runs:[{planId:plan.id,deviceId:'batch-android',scenarioId:presets[0]!.id}],timeoutMs:5000});
  assert.equal(result.status,'failed');assert.equal(result.verdict,'inconclusive');assert.equal(result.cleanup.status,'complete');assert.equal(f.drivers.get('batch-android')!.closed,1);assert.equal(f.counts().released,1);assert.match(result.error,/Progress write rejected/);
  await assert.rejects(f.workers[0]!.call('/health'));
 }finally{await f.close();}
});

test('prepared PB responses use one compiled graph and keep their wire payload and verdicts through the official batch entry',async()=>{
 const f=await fixture(),driver=f.drivers.get('batch-android')!;
 try{
  const source=path.join(f.root,'batch.proto');await writeFile(source,'syntax="proto3";package fixture;message Input{} message Output{int32 preset=1;} service Search{rpc Find(Input)returns(Output);}');
  const plan=await f.service.call<TestPlan>('plan.create',{project:{id:'pb-wire',name:'PB wire',platform:'android',appId,schemaPath:source},request:request('pb-wire')}),presets:Scenario[]=[];
  for(const preset of [1,49]){const scene=createScenario('pb-wire','PB '+preset,[RuleSchema.parse({id:'search',host:'fixture.invalid',path:'/fixture.Search/Find',method:'POST',protocol:'grpc',body:{preset}})],[],['search']);await f.service.call('scenario.save',scene);presets.push(scene);}
  driver.readWork=async()=>{
   const port=Number(driver.target.slice(4)),body=await new Promise<Buffer>((resolve,reject)=>{const req=httpRequest({hostname:'127.0.0.1',port,path:'http://fixture.invalid/fixture.Search/Find',method:'POST',headers:{'Content-Type':'application/grpc',Connection:'close'}},res=>{const chunks:Buffer[]=[];res.on('data',chunk=>chunks.push(Buffer.from(chunk)));res.on('error',reject);res.on('end',()=>resolve(Buffer.concat(chunks)));});req.on('error',reject);req.end(Buffer.alloc(5));});
   const decoded=await f.workers.at(-1)!.call<{json:{preset:number}}>('/decode',{method:'/fixture.Search/Find',body:body.toString('base64'),encoding:'',request:false});return decoded.json.preset;
  };
  const result:any=await f.service.call('run.batch',{runs:presets.map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id})),timeoutMs:10000});assert.equal(result.verdict,'passed',JSON.stringify(result));assert.deepEqual(driver.received,[1,49]);assert.equal(f.workerCalls.filter(c=>c.route==='/schema/export').length,1);assert.equal(f.workerCalls.filter(c=>c.route==='/schema').length,1);assert.equal(f.workerCalls.filter(c=>c.route==='/sessions/prepare').length,3);
 }finally{await f.close();}
});

test('every required Mock is compiled before the first device action, and a failed preparation cannot dispatch a later input',async()=>{
 const f=await fixture();
 try{const {plan,presets}=await prepare(f),invalid=createScenario('batch','Missing PB method',[RuleSchema.parse({id:'search',host:'fixture.invalid',path:'/fixture.Missing/Find',method:'POST',protocol:'grpc',body:{preset:1}})],[],['search']);await f.service.call('scenario.save',invalid);
  const result:any=await f.service.call('run.batch',{runs:[presets[0]!,invalid].map(s=>({planId:plan.id,deviceId:'batch-android',scenarioId:s.id})),timeoutMs:5000,stopOnFailure:false});assert.equal(result.status,'failed');assert.equal(result.reports.length,0);assert.equal(result.unexecuted.length,2);assert.equal(f.drivers.get('batch-android')!.calls,0);assert.equal(result.cleanup.status,'complete');assert.equal(f.counts().acquired,0);
 }finally{await f.close();}
});

test('attempt recordings are closed exactly once without closing the batch Driver between inputs',async()=>{
 const f=await fixture();
 try{const {plan,presets}=await prepare(f),driver=f.drivers.get('batch-android')!,result:any=await f.service.call('run.batch',{runs:presets.slice(0,2).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id,captureVideo:true})),timeoutMs:5000});assert.equal(result.verdict,'passed');assert.equal(driver.recordingStarts,2);assert.equal(driver.recordingStops,2);assert.equal(driver.closed,1);}
 finally{await f.close();}
});

test('plan batch freezes imported PB once and rejects tampered descriptors without a compilation shortcut for mutable sources',async()=>{
 const f=await fixture();
 try{
  const dependency=path.join(f.root,'detail.proto'),source=path.join(f.root,'search.proto');await writeFile(dependency,'syntax="proto3";package fixture;message Detail{string name=1;}');await writeFile(source,'syntax="proto3";package fixture;import "detail.proto";message Input{} message Output{Detail detail=1;} service Search{rpc Find(Input)returns(Output);}');
  const project={id:'pb',name:'PB',platform:'android',appId,schemaPath:source},output=await f.service.call<{plans:TestPlan[]}>('plan.batch',{project,requests:[request('pb'),request('pb'),request('pb')]});
  assert.equal(new Set(output.plans.map(p=>p.projectSnapshot!.schemaPath)).size,1);assert.equal(f.workerCalls.filter(c=>c.route==='/schema/export').length,1);
  const pinned=output.plans[0]!.projectSnapshot!;
  await f.service.call('plan.create',{project:pinned,request:request('pb')});assert.equal(f.workerCalls.filter(c=>c.route==='/schema/export').length,1);
  await writeFile(dependency,'syntax="proto3";package fixture;message Detail{int64 name=1;}');const changed=await f.service.call<TestPlan>('plan.create',{project,request:request('pb')});assert.notEqual(changed.projectSnapshot!.schemaSnapshot!.hash,pinned.schemaSnapshot!.hash);
  await writeFile(pinned.schemaPath!,Buffer.from('tampered'));await assert.rejects(f.service.call('plan.create',{project:pinned,request:request('pb')}),/descriptor differs/);
 }finally{await f.close();}
});

test('the complete batch is validated before the first device is acquired',async()=>{
 const f=await fixture();
 try{const {plan,presets}=await prepare(f),result:any=await f.service.call('run.batch',{runs:[{planId:plan.id,deviceId:'batch-android',scenarioId:presets[0]!.id},{planId:plan.id,deviceId:'batch-android',caseIds:['missing']}],timeoutMs:5000});assert.equal(result.status,'failed');assert.equal(result.unexecuted.length,2);assert.equal(f.counts().acquired,0);assert.equal(f.workers.length,0);}
 finally{await f.close();}
});

test('an unknown native action always stops later inputs even when stopOnFailure is disabled',async()=>{
 const f=await fixture();
 try{
  const {plan,presets}=await prepare(f),driver=f.drivers.get('batch-android')!,get=f.store.get.bind(f.store);let stoppedBeforeRead=false;
  f.store.get=async<T>(kind:string,key:string)=>{const record=await get<T>(kind,key);if(kind==='run-attempts'&&(record as {endedAt?:string}).endedAt){const operation=[...(f.service as any).activeOperations.values()].find((item:any)=>item.kind==='batch');stoppedBeforeRead=operation?.controller.signal.aborted;}return record;};
  driver.unknown=true;const result:any=await f.service.call('run.batch',{runs:presets.slice(0,3).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id})),timeoutMs:5000,stopOnFailure:false});assert.equal(result.reports.length,1);assert.equal(result.unexecuted.length,2);assert.equal(driver.calls,1);assert.equal(stoppedBeforeRead,true,'An unknown result must stop all lanes before asynchronous report bookkeeping');assert.equal((await f.service.call<TestReport>('report.get',{id:result.reports[0].reportId})).caseResults[0]!.outcome,'action_unknown');assert.equal(f.counts().released,1);
 }
 finally{await f.close();}
});

test('batch cancellation retains the native owner while its dispatched action settles',async()=>{
 const f=await fixture();let finish!:()=>void,entered!:()=>void;
 try{
  const {plan,presets}=await prepare(f),driver=f.drivers.get('batch-android')!,gate=new Promise<void>(resolve=>{finish=resolve;}),started=new Promise<void>(resolve=>{entered=resolve;});driver.actWork=async()=>{entered();await gate;};
  const pending=f.service.call<any>('run.batch',{runs:presets.slice(0,2).map(s=>({planId:plan.id,deviceId:driver.device.id,scenarioId:s.id})),timeoutMs:10000,cleanupTimeoutMs:100});await started;
  const state=await f.service.state(),operation=state.activeOperations.find(o=>o.kind==='batch')!;await f.service.call('operation.cancel',{id:operation.id});
  const result=await pending;assert.equal(result.status,'cancelled');assert.equal(result.cleanup.status,'failed');assert.equal(result.reports.length,1);assert.equal(result.unexecuted.length,1);assert.equal(f.counts().released,0);assert.equal(driver.closed,0);
  finish();const current=await f.service.state(),cleanup=current.pendingCleanup.find((c:any)=>c.deviceId===driver.device.id);assert.ok(cleanup);await f.service.call('cleanup.retry',{id:cleanup.id});assert.equal(f.counts().released,1);assert.equal(driver.calls,1);
 }finally{finish?.();await f.close();}
});

test('Android and iOS batch lanes run concurrently on one listener with independent Mock receipts and evidence',async t=>{
 const lan=Object.values(networkInterfaces()).flatMap(value=>value??[]).find(value=>value.family==='IPv4'&&!value.internal)?.address;
 if(!lan){t.skip('A second assigned TCP peer is unavailable');return;}
 const portServer=createServer();await new Promise<void>(resolve=>portServer.listen(0,'127.0.0.1',resolve));const port=(portServer.address() as {port:number}).port;await new Promise<void>(resolve=>portServer.close(()=>resolve()));
 const devices:Device[]=[{id:'a',name:'Android fixture',platform:'android',kind:'simulator',status:'device'},{id:'b',name:'iOS fixture',platform:'ios',kind:'simulator',status:'device'}],f=await fixture(devices);
 try{
  const a=f.drivers.get('a')!,b=f.drivers.get('b')!;a.peer='127.0.0.1';b.peer=lan;a.directProxy=b.directProxy='127.0.0.1:'+port;
  const route={mode:'app-proxy',host:'0.0.0.0',port,allowedClients:['127.0.0.1',lan]},first=await prepare(f,'a','android',{...route,clientIp:a.peer}),second=await prepare(f,'b','ios',{...route,clientIp:b.peer});
  let arrived=0,open!:()=>void;const barrier=new Promise<void>(resolve=>{open=resolve;});for(const driver of [a,b])driver.actWork=async()=>{if(++arrived===2)open();await barrier;};
  const runs=[{planId:first.plan.id,deviceId:'a',scenarioId:first.presets[0]!.id},{planId:second.plan.id,deviceId:'b',scenarioId:second.presets[49]!.id},{planId:first.plan.id,deviceId:'a',scenarioId:first.presets[1]!.id}];
  const get=f.store.get.bind(f.store);let completedReads=0,releaseReads!:()=>void;const completedReadsBarrier=new Promise<void>(resolve=>{releaseReads=resolve;});
  f.store.get=async<T>(kind:string,key:string)=>{const record=await get<T>(kind,key);if(kind==='run-attempts'&&(record as {endedAt?:string}).endedAt&&completedReads<2){if(++completedReads===2)releaseReads();await completedReadsBarrier;}return record;};
  const result:any=await f.service.call('run.batch',{runs,timeoutMs:10000});assert.equal(result.verdict,'passed',JSON.stringify(result));assert.equal(f.workers.length,1);assert.equal(arrived,3);assert.deepEqual(a.received,[0,1]);assert.deepEqual(b.received,[49]);assert.deepEqual(f.counts(),{acquired:2,released:2,opened:2});
  const completed=(await f.store.events(result.id)).filter(event=>event.type==='batch_run_completed').map(event=>event.data as {index:number}).sort((left,right)=>left.index-right.index);
  assert.deepEqual(completed,result.reports,'Concurrent completions must retain each lane\'s report and attempt identity exactly once');
  for(const item of result.reports){const report=await f.service.call<TestReport>('report.get',{id:item.reportId}),flows=await readTraffic(f.store,report.attemptId);assert.equal(flows.length,1);assert.equal(flows[0]!.clientAddress,item.deviceId==='a'?a.peer:b.peer);}
 }finally{await f.close();}
});

test('a shared listener remains owned while a slower platform prepares, even after its first platform finishes',async t=>{
 const lan=Object.values(networkInterfaces()).flatMap(value=>value??[]).find(value=>value.family==='IPv4'&&!value.internal)?.address;
 if(!lan){t.skip('A second assigned TCP peer is unavailable');return;}
 const listener=createServer();await new Promise<void>(resolve=>listener.listen(0,'127.0.0.1',resolve));const port=(listener.address() as {port:number}).port;await new Promise<void>(resolve=>listener.close(()=>resolve()));
 const f=await fixture([{id:'early',name:'Android',platform:'android',kind:'simulator',status:'device'},{id:'late',name:'iOS',platform:'ios',kind:'simulator',status:'device'}]);let open!:()=>void;
 try{
  const a=f.drivers.get('early')!,b=f.drivers.get('late')!,gate=new Promise<void>(resolve=>{open=resolve;});a.peer='127.0.0.1';b.peer=lan;a.directProxy=b.directProxy='127.0.0.1:'+port;a.closeWork=open;b.prepareWork=()=>gate;
  const route={mode:'app-proxy',host:'0.0.0.0',port,allowedClients:['127.0.0.1',lan]},first=await prepare(f,'early','android',{...route,clientIp:a.peer}),second=await prepare(f,'late','ios',{...route,clientIp:b.peer,allowedClients:[lan,'127.0.0.1']});
  const result:any=await f.service.call('run.batch',{runs:[{planId:first.plan.id,deviceId:a.device.id,scenarioId:first.presets[0]!.id},{planId:second.plan.id,deviceId:b.device.id,scenarioId:second.presets[49]!.id}],timeoutMs:10000});
  assert.equal(result.verdict,'passed',JSON.stringify(result));assert.equal(f.workers.length,1);assert.deepEqual(a.received,[0]);assert.deepEqual(b.received,[49]);
 }finally{open?.();await f.close();}
});

test('a failed final Driver close is visible and retains its device until the owned cleanup is retried',async()=>{
 const f=await fixture();
 try{
  const {plan,presets}=await prepare(f),driver=f.drivers.get('batch-android')!;driver.failClose=true;
  const result:any=await f.service.call('run.batch',{runs:[{planId:plan.id,deviceId:driver.device.id,scenarioId:presets[0]!.id}],timeoutMs:5000});
  assert.equal(result.verdict,'inconclusive');assert.equal(result.cleanup.status,'failed');assert.equal(f.counts().released,0);
  const state=await f.service.state(),owned=state.pendingCleanup.find(c=>c.deviceId===driver.device.id)!;assert.ok(owned);driver.failClose=false;await f.service.call('cleanup.retry',{id:owned.id});assert.equal(f.counts().released,1);
 }finally{await f.close();}
});

for(const interruption of ['cancel','journal-failure'] as const)test(`a batch ${interruption} after its final passed input cannot report an overall pass`,async()=>{
 const f=await fixture();let cancellation:Promise<unknown>|undefined;
 try{
  const {plan,presets}=await prepare(f),driver=f.drivers.get('batch-android')!;
  if(interruption==='cancel')driver.closeWork=()=>{const operations=(f.service as any).activeOperations as Map<string,{kind:string}>,operation=[...operations].find(([,value])=>value.kind==='batch')!;cancellation=f.service.call('operation.cancel',{id:operation[0]});};
  else{const event=f.store.event.bind(f.store);f.store.event=async(owner,type,data)=>{if(type==='batch_run_completed')throw Error('Batch completion journal write failed');return event(owner,type,data);};}
  const result:any=await f.service.call('run.batch',{runs:[{planId:plan.id,deviceId:driver.device.id,scenarioId:presets[0]!.id}],timeoutMs:5000});await cancellation;
  assert.equal(result.reports.length,1);assert.equal(result.reports[0].verdict,'passed');assert.equal(result.unexecuted.length,0);assert.equal(result.cleanup.status,'complete');assert.equal(result.verdict,'inconclusive');assert.equal(result.status,interruption==='cancel'?'cancelled':'stopped');assert.equal(f.counts().released,1);
  if(interruption==='journal-failure')assert.match(result.error,/Batch completion journal write failed/);
 }finally{await f.close();}
});
