import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {setTimeout as pause} from 'node:timers/promises';
import {
  ProjectSchema,CheckSchema,CaseSchema,TestPlanSchema,RunSpecSchema,RunAttemptSchema,TestReportSchema,executeSuite,type SuiteHost,WrightCorePolicy,RunCoordinator,ExplorationCoordinator,
  evaluate,evaluateSuite,boundedModelContext,summarizeModelUsage,reviseGoalPlan,recordSemanticReplay,verifySemanticReplay,
  modelObservation,test as velaTest,collectDefinitions,executeDefinition,
  type ArtifactStore,type RunEvent,type Observation,type Project,type StepAction,type WrightModel,
} from '@vela/wright';
import {ActionRejectedError,DeviceReservation,OwnedDeviceAcquisition,type Device,type Driver,type DeviceAllocator} from '@vela/device/integration';
import {SuiteLifecycle} from '../../packages/wright/dist/authoring/dsl.js';
import {WorkerFixtures} from '../../packages/wright/dist/authoring/fixtures.js';

function receipt(observation:Observation,text:string){observation.elements.push({id:'receipt',parentId:'panel',text,description:'',resourceId:'receipt',className:'Text',clickable:false,visible:true,enabled:true,bounds:[10,80,90,110]});return observation;}
const device:Device={id:'delivery-device',name:'Delivery fixture',platform:'android',kind:'simulator',status:'device'};
const project=ProjectSchema.parse({id:'delivery',name:'Delivery',appId:'dev.vela.demo',platform:'android',updatedAt:new Date().toISOString()});
function frame(id='frame',clock='10:00'):Observation{return{id,deviceId:device.id,appId:project.appId,at:new Date().toISOString(),width:100,height:200,tree:'{}',treeComplete:true,elements:[{id:'panel',text:'',description:'',resourceId:'panel',className:'View',clickable:false,visible:true,enabled:true,bounds:[0,0,100,200]},{id:'go',parentId:'panel',text:'Go',description:'',resourceId:'go',className:'Button',clickable:true,visible:true,enabled:true,bounds:[10,30,90,70]},{id:'clock',text:clock,description:'',resourceId:'clock',className:'Text',clickable:false,visible:true,enabled:true,bounds:[0,0,70,20]}]};}
class MemoryStore implements ArtifactStore{
 records=new Map<string,unknown>();eventsByOwner=new Map<string,RunEvent[]>();seq=0;
 file(...parts:string[]){return '/tmp/vela-delivery/'+parts.join('/');}
 async put(kind:string,key:string,value:unknown){this.records.set(kind+'/'+key,structuredClone(value));}
 async get<T>(kind:string,key:string){if(!this.records.has(kind+'/'+key))throw Object.assign(Error('missing'),{code:'ENOENT'});return structuredClone(this.records.get(kind+'/'+key)) as T;}
 async event(ownerId:string,type:string,data:unknown){const event={id:'event_'+ ++this.seq,ownerId,type,data,at:new Date().toISOString()};const events=this.eventsByOwner.get(ownerId)??[];events.push(event);this.eventsByOwner.set(ownerId,events);return event;}
 async events(ownerId:string){return this.eventsByOwner.get(ownerId)??[];}
 async blob(ownerId:string,name:string){return ownerId+'/'+name;}
}
class DemoDriver implements Driver{
 readonly device=device;reads=0;actions=0;closes=0;delay=0;clock='10:00';effect=true;
 async launch(){}
 async observe(){this.reads++;if(this.reads>1&&this.delay)await pause(this.delay);return receipt(frame('frame_'+this.reads,this.clock),this.actions&&this.effect?'Submitted':'Pending');}
 async act(){this.actions++;}
 async close(){this.closes++;}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
 async appIdentity(){return{appId:project.appId,contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'b'.repeat(64),files:1}};}
}
function allocator(driver:DemoDriver):DeviceAllocator{return{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}};}
function plan(steps:StepAction[]=[],checks:unknown[]=[{id:'front',kind:'foreground',description:'Foreground',expected:project.appId}]){return TestPlanSchema.parse({id:'plan',requestId:'request',projectId:project.id,project:{appId:project.appId,platform:project.platform},title:'Delivery',sourceHash:'a'.repeat(64),createdAt:new Date().toISOString(),cases:[{id:'case',title:'Case',goal:'Test',steps:steps.map((action,index)=>({id:'step_'+index,title:'Step',action})),checks}]});}
function spec(p:ReturnType<typeof plan>,more:object={}){return RunSpecSchema.parse({id:'run_'+crypto.randomUUID(),projectId:project.id,planId:p.id,caseIds:['case'],deviceId:device.id,appId:project.appId,platform:project.platform,createdAt:new Date().toISOString(),...more});}

await test('UI assertion includes the first slow sample and cannot accept a late success',async()=>{
 const store=new MemoryStore(),driver=new DemoDriver();driver.delay=120;
 const p=plan([{type:'observe',screenshot:false,tree:true}],[{id:'late',kind:'ui_locator',description:'Go appears',elementSelector:{resourceId:'go'},locatorProperty:'present',expected:true,timeoutMs:30}]);
 const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(driver)}).run(spec(p),project,p);
 assert.notEqual(report.verdict,'passed');assert.equal(report.caseResults[0]!.checks[0]!.verdict,'inconclusive');assert.match(report.caseResults[0]!.checks[0]!.reason,/deadline/);
 const event=(await store.events(report.attemptId)).find(e=>e.type==='assertion_samples')!;
 assert.equal((event.data as any).samples[0].withinBudget,false);assert.ok((event.data as any).samples[0].elapsedMs>=120);
});

await test('element absence has one truth table and incomplete trees cannot prove absence',()=>{
 const check=CheckSchema.parse({id:'absent',kind:'ui_element',description:'Missing',operator:'absent',expected:false,elementSelector:{resourceId:'missing'}});
 assert.equal(evaluate(check,frame(),undefined).verdict,'passed');assert.equal(evaluate({...check,elementSelector:{resourceId:'go'}},frame(),undefined).verdict,'failed');
 assert.equal(evaluate(check,{...frame(),treeComplete:false},undefined).verdict,'inconclusive');
 assert.equal(CheckSchema.safeParse({...check,expected:true}).success,false);assert.equal(CheckSchema.safeParse({...check,elementState:'enabled'}).success,false);
});

await test('later lazy suite fixture resolves a newly selected worker dependency and closes each once',async()=>{
 const events:string[]=[],extended=velaTest.extend<{worker:string;suite:string}>({worker:{scope:'worker',auto:false,deps:[],setup:async(_,use)=>{events.push('worker-start');await use('value');events.push('worker-end');}},suite:{scope:'suite',auto:false,deps:['worker'],setup:async({worker},use)=>{events.push('suite-start:'+worker);await use(worker);events.push('suite-end');}}});
 const definitions=await collectDefinitions(process.cwd(),async()=>{extended('first',async()=>{events.push('first');});extended('later',{fixtures:['suite']},async({suite})=>{assert.equal(suite,'value');events.push('later');});});
 const workers=new WorkerFixtures(),suites=new SuiteLifecycle();
 const runtime={signal:new AbortController().signal,deadline:Date.now()+5000,action:async()=>{},observe:async()=>frame(),check:async()=>{},attach:async()=>{}};
 for(const definition of definitions)await executeDefinition(definition,runtime,{},1000,workers,suites);
 assert.deepEqual(await suites.close(AbortSignal.timeout(1000)),[]);assert.deepEqual(await workers.close(AbortSignal.timeout(1000)),[]);
 assert.deepEqual(events,['first','worker-start','suite-start:value','later','suite-end','worker-end']);
});

await test('a late acquisition cleanup failure is retained and a later close truly retries it',async()=>{
 const store=new MemoryStore(),driver=new DemoDriver();let releaseGate!:()=>void,fail=true,retained:unknown,releases=0;
 const gate=new Promise<void>(resolve=>{releaseGate=resolve;});const acquisition=new OwnedDeviceAcquisition({list:async()=>[device],open:()=>driver,acquire:async()=>{await gate;return async()=>{releases++;if(fail)throw Error('release interrupted');};}},store,device);
 await assert.rejects(acquisition.close({timeoutMs:15,onCleanupFailure:session=>{retained=session;}}),/pending/);assert.equal(acquisition.settled,false);
 releaseGate();await acquisition.result;await pause(10);assert.ok(retained);assert.equal(releases,1);
 fail=false;await acquisition.close({timeoutMs:100,onCleanupFailure:session=>{retained=session;}});assert.equal(releases,2);assert.equal(driver.closes,1);
});

await test('semantic anchors tolerate unrelated clock/list/layout changes but reject changed targets and scopes',()=>{
 const before=receipt(frame(),'Pending'),after=receipt(frame('after'),'Submitted');const semantic=recordSemanticReplay({type:'tap',selector:{resourceId:'go'},timeoutMs:500},before,after)!;assert.ok(semantic);
 const dynamic=receipt(frame('dynamic','11:20'),'Pending');dynamic.elements[1]!.bounds=[20,50,90,90];dynamic.elements.push({...dynamic.elements[2]!,id:'item',resourceId:'inserted',text:'Inserted'});
 assert.equal(verifySemanticReplay(semantic,dynamic,'before'),true);assert.equal(verifySemanticReplay(semantic,dynamic,'after'),false);const succeeded=structuredClone(dynamic);succeeded.elements.find(element=>element.resourceId==='receipt')!.text='Submitted';assert.equal(verifySemanticReplay(semantic,succeeded,'after'),true);
 assert.equal(recordSemanticReplay({type:'tap',selector:{resourceId:'go'},timeoutMs:500},before,structuredClone(before)),undefined);
 assert.equal(verifySemanticReplay(semantic,{...dynamic,elements:[...dynamic.elements,{...dynamic.elements[1]!,id:'other-go'}]},'before'),false);
 dynamic.elements[0]!.resourceId='another-panel';assert.equal(verifySemanticReplay(semantic,dynamic,'before'),false);
});

await test('semantic replay uses the recorded family while strict replay retains exact identity',async()=>{
 const store=new MemoryStore(),p=plan([{type:'agent',goal:'Tap Go',constraints:[],maxDecisions:3,strategy:'direct',allowUnchangedRepeat:false,maxModelCalls:5,cache:'semantic'}]);
 let calls=0;const model:WrightModel={plan:async()=>[],decide:async()=>++calls%2?{status:'action',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:500},rationale:'Go'}:{status:'done',summary:'Done'}};
 const first=new DemoDriver();assert.equal((await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(first),model,environmentSignature:'engine'}).run(spec(p),project,p)).verdict,'passed');assert.equal(calls,2);
 const second=new DemoDriver();second.clock='11:00';const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(second),model,environmentSignature:'engine'}).run(spec(p),project,p);assert.equal(report.verdict,'passed');assert.equal(calls,2);assert.equal(second.actions,1);
 const failed=new DemoDriver();failed.clock='11:30';failed.effect=false;const missing=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(failed),model,environmentSignature:'engine'}).run(spec(p),project,p);assert.notEqual(missing.verdict,'passed');assert.equal(failed.actions,1);assert.equal(calls,2);assert.equal((await store.events(missing.attemptId)).some(event=>event.type==='agent_replay_completed'),false);assert.equal(missing.caseResults[0]!.outcome,'action_unknown');
 const strict=new DemoDriver();strict.clock='12:00';const blocked=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(strict),model,environmentSignature:'engine'}).run(spec(p,{agentCache:'strict'}),project,p);assert.notEqual(blocked.verdict,'passed');assert.equal(strict.actions,0);assert.equal(calls,2);
});

await test('fallback replay never retries an acknowledged input whose expected effect is missing',async()=>{
 const store=new MemoryStore(),p=plan([{type:'agent',goal:'Tap Go',constraints:[],maxDecisions:3,strategy:'direct',allowUnchangedRepeat:false,maxModelCalls:5,cache:'fallback'}]);
 let calls=0;const model:WrightModel={plan:async()=>[],decide:async()=>++calls%2?{status:'action',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:500},rationale:'Go'}:{status:'done',summary:'Done'}};
 const first=new DemoDriver();assert.equal((await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(first),model,environmentSignature:'engine'}).run(spec(p),project,p)).verdict,'passed');assert.equal(calls,2);
 const second=new DemoDriver();second.effect=false;
 const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(second),model,environmentSignature:'engine'}).run(spec(p),project,p);
 assert.equal(second.actions,1);assert.equal(calls,2);assert.equal(report.verdict,'inconclusive');assert.equal(report.caseResults[0]!.outcome,'action_unknown');
 const events=await store.events(report.attemptId);assert.ok(events.some(event=>event.type==='agent_replay_stale'));assert.equal(events.some(event=>event.type==='agent_replay_resume'),false);
});

await test('plan revisions preserve frozen obligations and completed prefixes',()=>{
 const original={subgoals:[{id:'open',goal:'Open page',successCriteria:'Page is open'},{id:'submit',goal:'Submit',successCriteria:'Receipt exists'}],unresolved:[]};
 assert.equal(reviseGoalPlan(original,original,{...original,subgoals:[original.subgoals[0]!,{...original.subgoals[1]!,goal:'Use alternate submit button'}]},['open']).subgoals[1]!.goal,'Use alternate submit button');
 assert.throws(()=>reviseGoalPlan(original,original,{...original,subgoals:[original.subgoals[0]!,{...original.subgoals[1]!,successCriteria:'Button visible'}]},['open']),/weaken/);
 assert.throws(()=>reviseGoalPlan(original,original,{...original,subgoals:[...original.subgoals].reverse()},['open']),/prefix/);
});

await test('bounded context preserves every completed side effect and usage absence remains unknown',()=>{
 const history=Array.from({length:40},(_,index)=>({action:{type:'tap',selector:{resourceId:'target_'+index}},outcome:'completed' as const,result:{text:'x'.repeat(10000)}}));
 const context=boundedModelContext(project,modelObservation(frame()),history);assert.equal(context.context.ledger.length,40);assert.equal(context.history.length,8);assert.equal(context.context.compacted,true);assert.ok(JSON.stringify(context).length<20000);assert.equal(history[0]!.result.text.length,10000);
 const missing=summarizeModelUsage(1,[{durationMs:5,usageStatus:'unavailable'}]);assert.equal(missing.usageStatus,'unavailable');assert.equal(missing.inputTokens,undefined);assert.equal(missing.unavailableCalls,1);assert.equal(missing.reservedTokens,undefined);assert.equal(missing.reservedCostUsd,undefined);
 const reservations=summarizeModelUsage(2,[{usageStatus:'unavailable',unsettledReservation:{tokens:100,costUpperBoundUsd:.01},budget:{reservedTokens:200}},{usageStatus:'unavailable',unsettledReservation:{tokens:150,costUpperBoundUsd:.02},budget:{reservedTokens:350}}]);assert.equal(reservations.reservedTokens,250);assert.equal(reservations.reservedCostUsd,.03);
 const partial=summarizeModelUsage(2,[{inputTokens:10,outputTokens:5,usageStatus:'known'},{usageStatus:'unavailable'}]);assert.equal(partial.usageStatus,'partial');assert.equal(partial.inputTokens,undefined);assert.equal(partial.measuredInputTokens,10);
});

await test('Explore retains an asynchronous in-flight session write through cleanup and never reports it complete',async()=>{
 let releaseWrite!:()=>void;const gate=new Promise<void>(resolve=>{releaseWrite=resolve;});
 class SlowStore extends MemoryStore{writes=0;override async put(kind:string,key:string,value:unknown){if(kind==='device-sessions'&&++this.writes===2){await gate;}await super.put(kind,key,value);}}
 const store=new SlowStore(),driver=new DemoDriver();let pending:Promise<void>|undefined,modelCalls=0,releases=0;
 const devices={...allocator(driver),acquire:async()=>async()=>{releases++;}};
 const coordinator=new ExplorationCoordinator(store,new WrightCorePolicy(),{decide:async()=>{modelCalls++;return{status:'done',summary:'done'};}},{deviceAllocator:devices,onCleanupPending:(_id,_device,completion)=>{pending=completion;}});
 const trace=await coordinator.explore({projectId:project.id,deviceId:device.id,goal:'No calls after acquire timeout',allocationTimeoutMs:100,cleanupTimeoutMs:100},project);
 assert.equal(trace.cleanup.status,'failed');assert.equal(trace.status,'unknown');assert.ok(pending);assert.equal(releases,0);assert.equal(modelCalls,0);
 releaseWrite();await pending;assert.equal(releases,1);assert.equal(modelCalls,0);
});

await test('a planned Agent revises its path, preserves the checkpoint history, and independently checks the original goal',async()=>{
 const store=new MemoryStore(),driver=new DemoDriver();let plans=0,decisions=0;const reviews:string[]=[];
 const original={subgoals:[{id:'open',goal:'Open page',successCriteria:'Page open'}],unresolved:[]};
 const model:WrightModel={plan:async()=>[],planTask:async input=>{plans++;if(plans===2){assert.equal(input.revisionReason,'Alternate route');assert.deepEqual(input.frozenSuccessCriteria,[{id:'open',successCriteria:'Page open'}]);return{...original,subgoals:[{...original.subgoals[0]!,goal:'Open alternate page'}]};}return original;},decide:async()=>++decisions===1?{status:'replan',reason:'Alternate route'}:decisions===2?{status:'action',rationale:'Open',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:500}}:{status:'done',summary:'done'},review:async input=>{reviews.push(input.expectation);return{observationId:input.observation.id,verdict:'passed',reason:'Observed',evidence:'Visible'};}};
 // Reviewer pixels are required even with a deterministic fixture reviewer.
 const png='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII=';
 const observe=driver.observe.bind(driver);driver.observe=async()=>({...await observe(),screenshot:png});
 const p=plan([{type:'agent',goal:'Original frozen goal',constraints:[],maxDecisions:5,strategy:'planned',allowUnchangedRepeat:false,maxModelCalls:10,cache:'off'}]);
 const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(driver),model}).run(spec(p),project,p);
 assert.equal(report.verdict,'passed');assert.equal(plans,2);assert.deepEqual(reviews,['Page open','Original frozen goal']);assert.equal(driver.actions,1);
 assert.equal((await store.events(report.attemptId)).filter(event=>event.type==='agent_plan_revised').length,1);
});

await test('acknowledged Agent input with unavailable result observation never re-enters the model',async()=>{
 const store=new MemoryStore(),driver=new DemoDriver();let calls=0;const observe=driver.observe.bind(driver);driver.observe=async()=>{if(driver.actions)throw new ActionRejectedError('Result observation unavailable');return observe();};
 const model:WrightModel={plan:async()=>[],decide:async()=>{calls++;return{status:'action',rationale:'Go once',action:{type:'tap',selector:{resourceId:'go'},timeoutMs:500}};}};
 const p=plan([{type:'agent',goal:'Go once',constraints:[],maxDecisions:3,strategy:'direct',allowUnchangedRepeat:false,maxModelCalls:3,cache:'off'}]);
 const report=await new RunCoordinator(store,new WrightCorePolicy(),{deviceAllocator:allocator(driver),model}).run(spec(p),project,p);
 assert.equal(driver.actions,1);assert.equal(calls,1);assert.equal(report.caseResults[0]!.outcome,'action_unknown');assert.equal(report.verdict,'inconclusive');
});

await test('evaluation cannot price an unmetered model call as free',()=>{
 const time=new Date().toISOString(),sourceHash='a'.repeat(64),model=summarizeModelUsage(1,[{usageStatus:'unavailable',inputTokens:7,usageComplete:false,durationMs:3}]);
 const report={schemaVersion:'vela-suite-report-1',sourceHash,runner:{name:'vela',version:'1.0.0'},startedAt:time,finishedAt:time,status:'passed',exitCode:0,tests:[{id:'case',title:'Case',titlePath:['Case'],tags:[],attempts:[{target:'android',platform:'android',deviceId:'device',verdict:'passed',status:'completed',cleanup:'complete',model,checks:[],artifacts:[]}]}],summary:{total:1,passed:1,failed:0,inconclusive:0,skipped:0}};
 const result=evaluateSuite(report,{name:'Delivery',sourceHash,cases:[{id:'case',target:'android',expected:'passed'}],pricing:{inputUsdPerMillion:10,outputUsdPerMillion:20}});
 assert.equal(result.performance.inputTokens,null);assert.equal(result.performance.outputTokens,null);assert.equal(result.performance.estimatedCostUsd,null);assert.equal(result.performance.usageComplete,false);assert.equal(model.measuredInputTokens,7);
});

await test('suite postprocessing failures retain actual execution identity and available usage',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-suite-artifact-failure-'));
 try{
  const config=path.join(root,'vela.config.mjs'),api=import.meta.resolve('@vela/wright');
  await writeFile(config,`export default {testDir:'.',reporters:[],targets:[{name:'local',project:{id:'delivery',name:'Delivery',platform:'android',appId:'dev.vela.demo'}}]};`);
  await writeFile(path.join(root,'case.vela.mjs'),`import {test} from ${JSON.stringify(api)}; test('Artifact reporting',{id:'case_artifact'},async()=>{});`);
  const now=new Date().toISOString();
  const report=TestReportSchema.parse({id:'report_actual',attemptId:'attempt_actual',projectId:project.id,planId:'plan_actual',verdict:'passed',caseResults:[{caseId:'case_artifact',scenarioId:null,status:'completed',verdict:'passed',checks:[],codeCleanup:'complete'}],evidenceBundleId:'evidence_actual',summary:{total:1,passed:1,failed:0,blocked:0,inconclusive:0},regressions:[],createdAt:now});
  const attempt=RunAttemptSchema.parse({id:report.attemptId,specId:'spec_actual',projectId:project.id,planId:report.planId,device,status:'completed',verdict:'passed',results:report.caseResults,startedAt:now,endedAt:now,cleanup:{status:'complete',updatedAt:now}});
  const events=[{type:'case_started',data:{caseId:'case_artifact'}},{type:'model_call_started',data:{}},{type:'model_call_completed',data:{usageStatus:'known',usageComplete:true,inputTokens:10,outputTokens:5,durationMs:3}},{type:'case_completed',data:{caseId:'case_artifact'}}].map((event,index)=>({...event,id:'event_'+index,ownerId:attempt.id,at:now}));
  for(const unavailable of [false,true]){
   const host:SuiteHost={allocate:async()=>new DeviceReservation(device,'session_actual',async()=>{},()=>{}),executeCode:async()=>report,call:async<T>(method:string):Promise<T>=>{
    if(method==='plan.create')return{id:'plan_actual'} as T;
    if(method==='run.get')return attempt as T;
    if(method==='run.events'){if(unavailable)throw Error('Usage events unavailable');return events as T;}
    if(method==='evidence.get')return{artifacts:['actual/trace.png']} as T;
    if(method==='artifact.describe')throw Error('Artifact lookup interrupted');
    throw Error('Unexpected method '+method);
   }};
   const result=await executeSuite(host,config),actual=result.report.tests[0]!.attempts[0]!;
   assert.equal(result.report.status,'inconclusive');assert.equal(actual.deviceId,device.id);assert.equal(actual.attemptId,'attempt_actual');assert.equal(actual.reportId,'report_actual');assert.equal(actual.cleanup,'complete');
   if(unavailable){assert.equal(actual.model.usageStatus,'unavailable');assert.equal(actual.model.calls,undefined);assert.equal(actual.model.inputTokens,undefined);}
   else{assert.equal(actual.model.calls,1);assert.equal(actual.model.inputTokens,10);assert.equal(actual.model.outputTokens,5);}
  }
 }finally{await rm(root,{recursive:true,force:true});}
});
