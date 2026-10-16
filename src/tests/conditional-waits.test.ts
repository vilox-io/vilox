import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm,mkdir,writeFile} from 'node:fs/promises';
import {setTimeout as pause} from 'node:timers/promises';
import {pathToFileURL} from 'node:url';
import path from 'node:path';
import os from 'node:os';
import {CaseExecutor,CaseSchema,CheckSchema,EvidenceCollector,ProjectSchema,RunSpecSchema,StepActionSchema,TargetWaitError,VerdictEngine,WrightCorePolicy,RunCoordinator,TestPlanSchema,collectFromConfig,evaluate,waitForLocatorState,type NetworkObservation,type Observation,type Check} from '@vilox/wright';
import {UnknownActionOutcomeError,type Driver,type Device,type Action,type DeviceSession,type DeviceAllocator} from '@vilox/device/integration';
import {CodeWorker} from '../../packages/wright/dist/authoring/worker-client.js';
import type {TrafficProvider} from '../../packages/wright/dist/runtime-ports.js';
import {Store} from '../store.js';

const device:Device={id:'conditional-fixture',platform:'android',name:'Conditional fixture',kind:'simulator',status:'device'};
const appId='dev.vilox.conditional';
const project=ProjectSchema.parse({id:'conditional',name:'Conditional',appId,platform:'android',updatedAt:new Date().toISOString()});
const failure={id:'offline',description:'The declared network error page is visible',selector:{resourceId:'network_error'}};
const element={id:'offline-node',resourceId:'network_error',text:'Network unavailable',description:'',clickable:false,className:'Text',packageName:appId,visible:true,enabled:true,bounds:[0,0,80,30] as [number,number,number,number]};
let sequence=0;
const frame=(elements:Observation['elements']=[],extra:Partial<Observation>={}):Observation=>({id:'obs_'+ ++sequence,deviceId:device.id,appId,at:new Date().toISOString(),width:100,height:100,tree:'{}',treeComplete:true,elements,...extra});
const network=(flows:NetworkObservation['flows']=[],extra:Partial<NetworkObservation>={}):NetworkObservation=>({flows,inflight:0,droppedFlows:0,observedRequestsComplete:true,...extra});
const eventCheck=(extra:Partial<Check>={})=>CheckSchema.parse({id:'event',kind:'event_count',description:'At least one exact click upload',target:'https://fixture.invalid/events',direction:'request',field:'/uploads',eventFilters:{'/marker':'current'},eventFields:{'/event':'click'},operator:'gte',expected:1,...extra});
const upload=(extra:Partial<NetworkObservation['flows'][number]>={}):NetworkObservation['flows'][number]=>({id:'upload',scenarioId:'current',startedAt:new Date().toISOString(),url:'https://fixture.invalid/events',method:'POST',status:0,complete:false,requestComplete:true,truncated:false,requestJson:{uploads:[{marker:'current',event:'click'}]},...extra});

test('Locator deadline preserves the last target diagnostic instead of a final native budget error',async()=>{
 let reads=0;const last=frame();
 await assert.rejects(waitForLocatorState(async()=>{reads++;if(reads>1){await pause(10);throw Object.assign(Error('Native observation exceeded its 0 ms budget'),{code:'TIMEOUT'});}return last;},{resourceId:'result'},{state:'visible',timeoutMs:25,deadline:Date.now()+25,appId}),error=>{
  assert.ok(error instanceof TargetWaitError);assert.equal(error.diagnostic.observationId,last.id);assert.equal(error.diagnostic.reason,'not_found');assert.match(error.message,/Locator state visible/);return true;
 });
 assert.ok(reads<=2);
});

test('declared failure is checked in the same frame before success and never needs a complete absence proof',async()=>{
 let reads=0;const observation=frame([element,{...element,id:'result',resourceId:'result'}],{treeComplete:false});
 await assert.rejects(waitForLocatorState(async()=>{reads++;return observation;},{resourceId:'result'},{state:'visible',timeoutMs:20000,appId,failOn:[failure]}),error=>{
  assert.ok(error instanceof TargetWaitError);assert.equal(error.diagnostic.reason,'failure_condition');assert.equal(error.diagnostic.failureCondition?.id,'offline');assert.equal(error.diagnostic.observationId,observation.id);assert.deepEqual(error.diagnostic.candidateRefs,['offline-node']);return true;
 });assert.equal(reads,1);
});

test('hidden, offscreen and foreign-package labels do not establish a declared failure',async()=>{
 const result={...element,id:'result',resourceId:'result'};
 for(const bad of [{...element,visible:false},{...element,bounds:[200,200,220,220] as [number,number,number,number]},{...element,packageName:'foreign.app'}]){
  const observation=frame([bad,result]);assert.equal(await waitForLocatorState(async()=>observation,{resourceId:'result'},{state:'visible',timeoutMs:1000,appId,failOn:[failure]}),observation);
 }
 await assert.rejects(waitForLocatorState(async()=>frame([element,result],{appId:'foreign.app'}),{resourceId:'result'},{state:'visible',timeoutMs:1000,appId,failOn:[failure]}),/Foreground/);
});

test('failure filters requiring complete scope cannot establish success from an incomplete scope',async()=>{
 const observation=frame([{...element,resourceId:'result'}],{treeComplete:false});
 await assert.rejects(waitForLocatorState(async()=>observation,{resourceId:'result'},{state:'visible',timeoutMs:20,appId,failOn:[{...failure,selector:{kind:'filter',locator:{resourceId:'network_error'},hasNotText:'Dismissed'}}]}),error=>{
  assert.ok(error instanceof TargetWaitError);assert.equal(error.diagnostic.reason,'tree_unavailable');return true;
 });
});

test('native transport errors remain native errors and a closed Helper ends the wait immediately',async()=>{
 const transport=Error('USB disconnected');await assert.rejects(waitForLocatorState(async()=>{throw transport;},{resourceId:'result'},{state:'visible',timeoutMs:1000,appId}),error=>error===transport);
 let reads=0;await assert.rejects(waitForLocatorState(async()=>{reads++;return frame([],{treeError:'Connection closed',treeErrorCode:'HELPER_CONNECTION_CLOSED'});},{resourceId:'result'},{state:'visible',timeoutMs:20000,appId}),/connection closed/);assert.equal(reads,1);
});

test('conditional network waits require positive lower bounds and preserve exact-count observation contracts',()=>{
 assert.ok(eventCheck({timeoutMs:1000,pollIntervalMs:100}));
 for(const extra of [{operator:'equals',expected:1},{operator:'lte',expected:1},{expected:0},{expected:1.5},{direction:'response'},{field:''},{target:''}])assert.throws(()=>eventCheck({...extra as Partial<Check>,timeoutMs:1000}));
 assert.equal(eventCheck({operator:'equals',expected:1}).timeoutMs,undefined);
 assert.throws(()=>StepActionSchema.parse({type:'wait_for',selector:{resourceId:'result'},failOn:[failure,failure]}),/unique/);
});

test('complete positive event requests prove a lower bound while unrelated responses remain in flight',()=>{
 const current=network([upload()],{inflight:1,observedRequestsComplete:false});
 assert.equal(evaluate(eventCheck(),undefined,current).verdict,'passed');
 assert.equal(evaluate(eventCheck({operator:'equals'}),undefined,current).verdict,'inconclusive');
 assert.equal(evaluate(eventCheck(),undefined,network([upload({requestComplete:false})],{inflight:1,observedRequestsComplete:false})).verdict,'inconclusive');
 assert.equal(evaluate(eventCheck(),undefined,network([upload()],{archiveError:'Unconfirmed archive'})).verdict,'inconclusive');
 assert.equal(evaluate(eventCheck(),undefined,network([upload({requestJson:{uploads:[{marker:'previous',event:'click'}]}})])).verdict,'failed');
 assert.equal(evaluate(eventCheck(),undefined,network([upload({requestJson:{uploads:[{marker:'current',event:'wrong'}]}})])).verdict,'failed');
});

class FixtureDriver implements Driver {
 readonly device=device;reads=0;actions=0;unknown=false;observed=frame();
 async prepare(){}async launch(){}async close(){}
 async observe(){this.reads++;return{...this.observed,id:'obs_'+ ++sequence,at:new Date().toISOString()};}
 async act(_action:Action){this.actions++;if(this.unknown)throw new UnknownActionOutcomeError('Native ACK unavailable');}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'complete' as const})};}
}
async function fixture(){const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-conditional-waits-')),store=new Store(directory);await store.init();const driver=new FixtureDriver(),spec=RunSpecSchema.parse({id:'conditional_run',projectId:project.id,planId:'plan',caseIds:['case'],deviceId:device.id,platform:'android',appId,caseTimeoutMs:3000,caseMaxActions:4,createdAt:new Date().toISOString()});return{directory,store,driver,spec,close:async()=>{store.close();await rm(directory,{recursive:true,force:true});}};}

test('a declared error page ends its planned case as failed without replaying the completed action',async()=>{
 const f=await fixture();try{
  f.driver.observed=frame([element]);const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project);
  const testCase=CaseSchema.parse({id:'case',title:'Error page',goal:'Wait for the requested result',steps:[{id:'submit',title:'Submit once',action:{type:'back'}},{id:'ready',title:'Result or declared error',action:{type:'wait_for',selector:{resourceId:'result'},timeoutMs:20000,failOn:[failure]}},{id:'later',title:'Must not run',action:{type:'back'}}],checks:[{id:'app',kind:'foreground',description:'Selected App',expected:appId}]});
  const result=await executor.execute(testCase);assert.equal(result.verdict,'failed');assert.equal(result.outcome,undefined);assert.equal(f.driver.actions,1);assert.match(result.error!,/declared network error page/i);
  const event=(await f.store.events(f.spec.id)).find(e=>e.type==='locator_wait_failed');assert.ok(event);assert.equal((event.data as any).diagnostic.failureCondition.id,'offline');assert.ok((event.data as any).observationId);
 }finally{await f.close();}
});

test('an unknown submitted action remains inconclusive and does not proceed to a declared failure wait',async()=>{
 const f=await fixture();try{
  f.driver.unknown=true;f.driver.observed=frame([element]);
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project);
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Unknown input',goal:'Never reinterpret or replay an unknown action',steps:[{id:'submit',title:'Submit once',action:{type:'back'}},{id:'ready',title:'Result or declared error',action:{type:'wait_for',selector:{resourceId:'result'},failOn:[failure]}}],checks:[{id:'app',kind:'foreground',description:'Selected App',expected:appId}]}));
  assert.equal(result.verdict,'inconclusive');assert.equal(result.outcome,'action_unknown');assert.equal(f.driver.actions,1);assert.equal((await f.store.events(f.spec.id)).filter(e=>e.type==='locator_wait_started').length,0);
 }finally{await f.close();}
});

test('adjacent immediate Locator assertions share one fresh complete phase snapshot',async()=>{
 const f=await fixture();try{
  f.driver.observed=frame([element]);const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project);
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'One phase snapshot',goal:'Consistent assertions from fresh complete evidence',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'count',kind:'ui_locator',description:'One node',elementSelector:{resourceId:'network_error'},locatorProperty:'count',expected:1},{id:'visible',kind:'ui_locator',description:'Visible node',elementSelector:{resourceId:'network_error'},locatorProperty:'visible',expected:true}]}));
  assert.equal(result.verdict,'passed');assert.equal(f.driver.reads,3,'Admission, explicit observe and one fresh assertion phase');assert.equal(result.checks[0]!.evidenceIds[0],result.checks[1]!.evidenceIds[0]);
  const samples=(await f.store.events(f.spec.id)).filter(e=>e.type==='assertion_samples');assert.deepEqual(samples.map(e=>(e.data as any).sharedObservation),[false,true]);
 }finally{await f.close();}
});

test('a device mutation starts a new assertion phase and cannot reuse the preceding snapshot',async()=>{
 const f=await fixture();try{
  f.driver.observed=frame([element]);f.driver.act=async()=>{f.driver.actions++;f.driver.observed=frame([{...element,resourceId:'result'}]);};
  const check=(id:string,resourceId:string,expected:number,afterStepId:string)=>({id,kind:'ui_locator',description:id,phase:'after_step',afterStepId,elementSelector:{resourceId},locatorProperty:'count',expected});
  const result=await new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project).execute(CaseSchema.parse({id:'case',title:'Mutation boundary',goal:'No stale assertions',steps:[{id:'old',title:'Before',action:{type:'observe',screenshot:false,tree:true}},{id:'change',title:'Change once',action:{type:'back'}}],checks:[check('old_one','network_error',1,'old'),check('old_again','network_error',1,'old'),check('new_one','result',1,'change'),check('old_gone','network_error',0,'change')]}));
  assert.equal(result.verdict,'passed');assert.equal(f.driver.actions,1);assert.equal(result.checks[0]!.evidenceIds[0],result.checks[1]!.evidenceIds[0]);assert.notEqual(result.checks[1]!.evidenceIds[0],result.checks[2]!.evidenceIds[0]);
 }finally{await f.close();}
});

test('timed assertions reacquire observations and break immediate snapshot sharing',async()=>{
 const f=await fixture();try{
  let reads=0;f.driver.observe=async()=>{f.driver.reads++;return frame(reads++>=4?[element,{...element,id:'ready',resourceId:'result'}]:[element]);};
  const count=(id:string,resourceId:string)=>({id,kind:'ui_locator',description:id,elementSelector:{resourceId},locatorProperty:'count',expected:1});
  const result=await new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project).execute(CaseSchema.parse({id:'case',title:'Timed boundary',goal:'Fresh timed samples',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[count('initial','network_error'),{...count('timed','result'),timeoutMs:1000},count('later','result')]}));
  assert.equal(result.verdict,'passed');assert.notEqual(result.checks[0]!.evidenceIds[0],result.checks[1]!.evidenceIds[0]);assert.notEqual(result.checks[1]!.evidenceIds[0],result.checks[2]!.evidenceIds[0]);
  const timed:any=(await f.store.events(f.spec.id)).find(e=>e.type==='assertion_samples'&&(e.data as any).checkId==='timed');assert.equal(timed.data.samples.length,2);assert.equal(timed.data.sharedObservation,undefined);assert.equal(timed.data.polling.source,'native');assert.equal(timed.data.polling.attempts,2);assert.equal(timed.data.polling.reason,'matched');
 }finally{await f.close();}
});

test('shared partial or foreign-App evidence cannot establish absence or a passing UI scope',async()=>{
 for(const extra of [{treeComplete:false},{appId:'foreign.app'}]){
  const f=await fixture();try{
   f.driver.observed=frame([element],extra);const checks=[{id:'visible',kind:'ui_locator',description:'Observed node',elementSelector:{resourceId:'network_error'},locatorProperty:'visible',expected:true},{id:'absent',kind:'ui_locator',description:'Proven absence',elementSelector:{resourceId:'missing'},locatorProperty:'count',expected:0}];
   const result=await new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project).execute(CaseSchema.parse({id:'case',title:'Scope proof',goal:'Missing evidence stays inconclusive',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks}));
   assert.notEqual(result.verdict,'passed');if(extra.treeComplete===false)assert.equal(result.checks[1]!.verdict,'inconclusive');
  }finally{await f.close();}
 }
});

test('pure planned network assertions do not acquire a redundant final UI tree',async()=>{
 const f=await fixture();try{
  const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>network([upload()])};
  const result=await new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,traffic,undefined,project).execute(CaseSchema.parse({id:'case',title:'Network phase',goal:'Complete positive event',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[eventCheck()]}));
  assert.equal(result.verdict,'passed');assert.equal(f.driver.reads,2);
 }finally{await f.close();}
});

test('network polling ends on fresh matching evidence without extra UI captures and retains sample IDs',async()=>{
 const f=await fixture();try{
  let snapshots=0;const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>network(++snapshots===1?[]:[upload()],{inflight:1,observedRequestsComplete:false})};
  const collector=new EvidenceCollector(f.store,f.spec.id),executor=new CaseExecutor(f.driver,collector,new VerdictEngine(new WrightCorePolicy()),f.spec,traffic,undefined,project,undefined,undefined,async(_case,runtime)=>{
   const before=f.driver.reads;await runtime.check(eventCheck({timeoutMs:2000,pollIntervalMs:100}));assert.equal(f.driver.reads,before);
  });
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Await complete click',goal:'At least one current click',mode:'code',source:{file:'conditional.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}));
  assert.equal(result.verdict,'passed',JSON.stringify(result));assert.equal(snapshots,2);
  const event=(await f.store.events(f.spec.id)).find(e=>e.type==='assertion_samples')!;assert.equal((event.data as any).source,'network');assert.equal((event.data as any).samples.length,2);assert.deepEqual((event.data as any).samples.at(-1).evidenceIds,['upload']);assert.ok(result.checks[0]!.evidenceIds.includes(event.id));
 }finally{await f.close();}
});

test('a network snapshot arriving after the assertion budget cannot pass',async()=>{
 const f=await fixture();try{
  const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>{await pause(80);return network([upload()]);}};
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,traffic,undefined,project);
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Late event',goal:'Evidence must arrive in time',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[eventCheck({timeoutMs:20})]}));
  assert.equal(result.verdict,'inconclusive');assert.equal(result.checks[0]!.verdict,'inconclusive');assert.match(result.checks[0]!.reason,/assertion deadline/);await pause(90);
 }finally{await f.close();}
});

async function authored(f:Awaited<ReturnType<typeof fixture>>,body:string){
 // These cases verify IPC/evidence semantics; individual waits retain their
 // declared limits while process startup and teardown have a separate allowance.
 f.spec.caseTimeoutMs=15000;
 const directory=path.join(f.directory,'code');await mkdir(directory);
 const config=path.join(directory,'vilox.config.mjs'),api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
 await writeFile(config,'export default '+JSON.stringify({testDir:'.',testMatch:['authored.vilox.mjs'],reporters:[],teardownTimeoutMs:5000,targets:[{name:'fixture',project:{id:project.id,name:project.name,platform:project.platform,appId}}]}));
 await writeFile(path.join(directory,'authored.vilox.mjs'),`import {test} from ${JSON.stringify(api)};test('Authored conditional wait',async({screen,network,device})=>{${body}});`);
 const collected=await collectFromConfig(config),selected=collected.cases[0]!,worker=new CodeWorker({bundle:collected.bundle,config,selection:{},teardownTimeoutMs:5000});
 return{selected,worker,execute:(_case:unknown,runtime:import('@vilox/wright').TestRuntime)=>worker.execute(selected.id,selected.codeHash!,runtime,true)};
}

test('declared failure retains the failed verdict through a real authored Worker IPC boundary',async()=>{
 const f=await fixture();let code:Awaited<ReturnType<typeof authored>>|undefined;
 try{
  f.driver.observed=frame([element]);
  code=await authored(f,"await screen.getByTestId('result').waitFor({timeoutMs:20000,failOn:[{id:'offline',description:'The declared network error page is visible',locator:screen.getByTestId('network_error')}]});await device.back();");
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project,undefined,undefined,code.execute);
  const result=await executor.execute(code.selected);assert.equal(result.codeCleanup,'complete');assert.equal(result.verdict,'failed',JSON.stringify(result));assert.equal(f.driver.actions,0);
  const failed:any=(await f.store.events(f.spec.id)).find(event=>event.type==='locator_wait_failed');assert.equal(failed.data.diagnostic.failureCondition.id,'offline');assert.ok(failed.data.observationId);
 }finally{await code?.worker.close();await f.close();}
});

test('authored conditional and network readiness APIs traverse real Worker IPC with scoped evidence and no network-only UI read',async()=>{
 const f=await fixture();let code:Awaited<ReturnType<typeof authored>>|undefined;
 try{
  f.driver.observed=frame([{...element,id:'result',resourceId:'result'}]);let snapshots=0;
  const hit=upload({id:'hit',url:'https://fixture.invalid/search',ruleId:'search',complete:true,status:200});
  const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>network(++snapshots===1?[]:[hit,upload()],{inflight:1,observedRequestsComplete:false})};
  code=await authored(f,"await screen.getByTestId('result').waitFor({failOn:[{id:'offline',description:'Network error page',locator:screen.getByTestId('network_error')}]});await network.expectMock('search',1,{timeoutMs:2000,intervalMs:100});await network.expectCount('https://fixture.invalid/search',1,'gte',{timeoutMs:2000});await network.expectEvents('https://fixture.invalid/events','/uploads',1,{operator:'gte',filters:{'/marker':'current'},fields:{'/event':'click'},timeoutMs:2000});");
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,traffic,undefined,project,undefined,undefined,code.execute);
  const result=await executor.execute(code.selected);assert.equal(result.verdict,'passed',JSON.stringify(result));assert.equal(result.checks.length,3);assert.equal(f.driver.reads,2);assert.equal(snapshots,4);
  const samples=(await f.store.events(f.spec.id)).filter(event=>event.type==='assertion_samples');assert.equal(samples.length,3);assert.ok(samples.every(event=>(event.data as any).source==='network'));assert.ok(result.checks.every(check=>check.evidenceIds.length>1));
 }finally{await code?.worker.close();await f.close();}
});

test('a timed network acquisition keeps the device owned and fences the next case until cleanup settles',async()=>{
 const f=await fixture();let release!:()=>void,retained:DeviceSession|undefined,snapshots=0,closed=false,released=false;
 const gate=new Promise<void>(resolve=>{release=resolve;});
 const allocator:DeviceAllocator={list:async()=>[device],open:()=>f.driver,acquire:async()=>async()=>{released=true;}};
 const traffic:TrafficProvider={start:async()=>{},close:async()=>{closed=true;},snapshot:async()=>{if(++snapshots===2)await gate;return network([]);}};
 try{
  const plan=TestPlanSchema.parse({id:'plan',requestId:'request',projectId:project.id,project:{appId,platform:'android'},title:'Network acquisition ownership',sourceHash:'b'.repeat(64),createdAt:new Date().toISOString(),cases:[
   {id:'case',title:'Network budget',goal:'Wait for the current event',steps:[{id:'observe',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[eventCheck({timeoutMs:20})]},
   {id:'later',title:'Must not run',goal:'Do not overlap a pending sample',steps:[{id:'back',title:'Back',action:{type:'back'}}],checks:[{id:'app',kind:'foreground',description:'Selected App',expected:appId}]},
  ]});
  const spec=RunSpecSchema.parse({...f.spec,caseIds:['case','later'],captureNetwork:true,cleanupTimeoutMs:100});
  const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:allocator,trafficFactory:()=>traffic,onCleanupFailure:(_attempt,session)=>{retained=session;}}).run(spec,project,plan);
  assert.equal(report.caseResults[0]!.verdict,'inconclusive');assert.match(report.caseResults[1]!.error!,/native work has not settled/i);assert.equal(f.driver.actions,0);assert.ok(retained);assert.equal(released,false);assert.equal(closed,false);
  release();await retained.close({timeoutMs:2000});assert.equal(closed,true);assert.equal(released,true);assert.equal(f.driver.actions,0);
 }finally{release();await retained?.close({timeoutMs:2000});await f.close();}
});


test('a final network acquisition timeout preserves the last TLS diagnostic and evidence',async()=>{
 const f=await fixture();try{
  let snapshots=0;const failure={id:'tls_failure',scenarioId:'current',host:'fixture.invalid:443',kind:'tls_handshake' as const,reason:'certificate_rejected' as const,firstAt:new Date().toISOString(),lastAt:new Date().toISOString(),count:1};
  const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>{if(++snapshots===1)return network([],{interceptionFailures:[failure]});await pause(600);return network([upload()]);}};
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,traffic,undefined,project);
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Preserve TLS failure',goal:'Capture the prerequisite failure without masking it',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[eventCheck({timeoutMs:350,pollIntervalMs:100})]}));
  const check=result.checks[0]!;assert.equal(check.verdict,'inconclusive');assert.match(check.reason,/TLS/);assert.equal((check.actual as any).interceptionFailures[0].reason,'certificate_rejected');assert.ok(check.evidenceIds.includes('intercept_tls_failure'));
  const event=(await f.store.events(f.spec.id)).find(event=>event.type==='assertion_samples')!,samples=(event.data as any).samples;
  assert.equal(samples.length,2);assert.match(samples[0].reason,/TLS/);assert.equal(samples[1].code,'TIMEOUT');assert.equal(samples[1].withinBudget,false);assert.match(samples[1].reason,/acquisition reached/);assert.ok(check.evidenceIds.includes(event.id));
  await pause(600);
 }finally{await f.close();}
});

test('a final Locator acquisition timeout preserves the last failed target sample as inconclusive',async()=>{
 const f=await fixture();try{
  const original=f.driver.observe.bind(f.driver);f.driver.observe=async()=>{if(f.driver.reads>=4){await pause(600);return original();}return original();};
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project);
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Preserve Locator failure',goal:'Retain valid absent-target diagnostics separately from acquisition',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'visible',kind:'ui_locator',description:'Result visible',elementSelector:{resourceId:'result'},locatorProperty:'visible',expected:true,timeoutMs:350}]}));
  const check=result.checks[0]!;assert.equal(check.verdict,'inconclusive');assert.equal((check.actual as any).count,0);assert.ok(check.evidenceIds.some(id=>id.startsWith('obs_')));assert.doesNotMatch(check.reason,/acquisition/);
  const event=(await f.store.events(f.spec.id)).find(event=>event.type==='assertion_samples')!,samples=(event.data as any).samples;assert.equal(samples[0].verdict,'failed');assert.equal(samples.at(-1).code,'TIMEOUT');assert.match(samples.at(-1).reason,/acquisition reached/);assert.ok(check.evidenceIds.includes(event.id));await pause(600);
 }finally{await f.close();}
});

test('a final visual capture timeout preserves the last review without claiming a completed-window failure',async()=>{
 const f=await fixture();try{
  f.driver.observed=frame([],{screenshot:Buffer.from('fixture pixels').toString('base64')});
  let reviewed=false;const original=f.driver.observe.bind(f.driver);f.driver.observe=async()=>{if(reviewed)await pause(600);return original();};
  const model:import('@vilox/wright').WrightModel={plan:async()=>[],decide:async()=>({status:'done',summary:'unused'}),review:async input=>{reviewed=true;return{observationId:input.observation.id,verdict:'failed',reason:'Fixture image is still a placeholder',evidence:'Placeholder text is visible'};}};
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),new VerdictEngine(new WrightCorePolicy()),f.spec,undefined,undefined,project,undefined,model);
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Preserve review',goal:'Keep review evidence when capture times out',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'visual',kind:'visual',description:'Image loaded',expected:'The final image is loaded',timeoutMs:350,pollIntervalMs:100}]}));
  const check=result.checks[0]!;assert.equal(check.verdict,'inconclusive');assert.equal(check.reason,'Fixture image is still a placeholder');assert.equal((check.actual as any).evidence,'Placeholder text is visible');assert.ok(check.evidenceIds.some(id=>id.startsWith('obs_')));
  const event=(await f.store.events(f.spec.id)).find(event=>event.type==='assertion_samples')!,samples=(event.data as any).samples;assert.equal(samples[0].verdict,'failed');assert.equal(samples.at(-1).code,'TIMEOUT');assert.match(samples.at(-1).reason,/acquisition reached/);await pause(600);
 }finally{await f.close();}
});


test('a late network evaluation sample keeps its own flow IDs while the final check retains the prior diagnostic',async()=>{
 const f=await fixture();try{
  let snapshots=0;const traffic:TrafficProvider={start:async()=>{},close:async()=>{},snapshot:async()=>++snapshots===1?network([],{interceptionFailures:[{id:'tls_failure',scenarioId:'current',host:'fixture.invalid',kind:'tls_handshake',reason:'certificate_rejected',firstAt:new Date().toISOString(),lastAt:new Date().toISOString(),count:1}]}):network([upload()])};
  const verdicts=new VerdictEngine(new WrightCorePolicy()),evaluate=verdicts.evaluate.bind(verdicts);verdicts.evaluate=(check,observation,network)=>{const result=evaluate(check,observation,network);if(network?.flows.length){const until=performance.now()+400;while(performance.now()<until){/* An intentionally slow synchronous oracle crosses the monotonic deadline. */}}return result;};
  const executor=new CaseExecutor(f.driver,new EvidenceCollector(f.store,f.spec.id),verdicts,f.spec,traffic,undefined,project);
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Late sample attribution',goal:'Separate the late flow from the retained diagnostic',steps:[{id:'current',title:'Current UI',action:{type:'observe',screenshot:false,tree:true}}],checks:[eventCheck({timeoutMs:350,pollIntervalMs:100})]}));
  const check=result.checks[0]!;assert.equal(check.verdict,'inconclusive');assert.match(check.reason,/TLS/);assert.ok(check.evidenceIds.includes('intercept_tls_failure'));assert.equal(check.evidenceIds.includes('upload'),false);
  const event=(await f.store.events(f.spec.id)).find(event=>event.type==='assertion_samples')!,samples=(event.data as any).samples;assert.equal(samples.length,2);assert.equal(samples[1].withinBudget,false);assert.equal(samples[1].verdict,'inconclusive');assert.equal(samples[1].evaluatedVerdict,'passed');assert.deepEqual(samples[1].evidenceIds,['upload']);assert.match(samples[1].reason,/after the assertion deadline/);
 }finally{await f.close();}
});
