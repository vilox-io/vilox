import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {ExecutionQueue,workflowQueueDispatcher,type QueueDispatcher,type QueueJob,type QueueJobSpec,type QueueInput} from '../queue.js';
import {Store,id} from '../store.js';import {ProjectSchema,SuiteSchema,type Device} from '../contracts.js';import {freezeExecution} from '../execution-package.js';import {createScenario} from '../scenarios.js';import type {Workflows} from '../workflows.js';

const phone=(key:string):Device=>({id:key,name:key,platform:'android',kind:'physical',status:'device'});
function deferred<T=void>(){let resolve!:(value?:T|PromiseLike<T>)=>void;const promise=new Promise<T>(r=>{resolve=value=>r(value as T)});return{promise,resolve};}
function tracker(){const starts:QueueJob[]=[],waiters:{count:number;resolve:()=>void}[]=[];return{starts,add(job:QueueJob){starts.push(job);for(const waiter of [...waiters])if(starts.length>=waiter.count){waiter.resolve();waiters.splice(waiters.indexOf(waiter),1);}},waitFor(count:number){return starts.length>=count?Promise.resolve():new Promise<void>(resolve=>waiters.push({count,resolve}));}};}
class SnapshotGateStore extends Store{
 pauseSnapshot?:{entered:ReturnType<typeof deferred<void>>;release:ReturnType<typeof deferred<void>>};
 override async get<T>(folder:string,key:string):Promise<T>{if(folder==='queue-inputs'&&this.pauseSnapshot){const gate=this.pauseSnapshot;this.pauseSnapshot=undefined;gate.entered.resolve();await gate.release.promise;}return super.get<T>(folder,key);}
}

async function queueFixture(options:{caseCount?:number;sceneVariants?:number;captureOnly?:boolean;store?:Store;discover?:()=>Promise<Device[]>;dispatcher?:QueueDispatcher}={}){
 const store=options.store??new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-queue-')));await store.init();
 const project=ProjectSchema.parse({id:'queue-project',name:'Queue fixture',appId:'fixture.app',platform:'android'});
 await store.put('projects',project.id,project);const source={id:'queue-source',name:'queue-source',hash:'queue-source-v1',topics:[{id:'topic',text:'fixture'}]};await store.put('sources',source.id,source);
 const packages:{suiteId:string;executionPackageId:string;scenarioIds:string[];caseId:string;captureNetwork:boolean}[]=[];
 for(let i=0;i<(options.caseCount??1);i++){
  const caseId=`case-${i}`,suite=SuiteSchema.parse({id:`suite-${i}`,title:`Suite ${i}`,projectId:project.id,sourceHash:source.hash,sourceName:source.name,createdAt:'fixture',cases:[{id:caseId,title:caseId,goal:'verify fixture',steps:['open'],checks:[{id:'check',kind:'ui_text',description:'text visible',expected:'fixture'}],sourceIds:['topic'],resourceKeys:[],resourceBasis:'fixture case is isolated'}],coverage:[{sourceId:'topic',caseIds:[caseId],disposition:'covered',reason:'fixture'}]});
  await store.put('suites',suite.id,suite,true);const scenes=[] as Awaited<ReturnType<typeof createScenario>>[];
  for(let variant=0;variant<(options.sceneVariants??0);variant++){const scene=createScenario(project.id,`variant-${variant}`,[],[],[caseId]);await store.put('scenarios',scene.id,scene,true);scenes.push(scene);}
  const captureNetwork=scenes.length>0||options.captureOnly===true,pkg=await freezeExecution(store,project,source.id,suite,scenes,captureNetwork,false);
  packages.push({suiteId:suite.id,executionPackageId:pkg.id,scenarioIds:scenes.map(scene=>scene.id),caseId,captureNetwork});
 }
 const dispatcher=options.dispatcher??{async run(job:QueueJob,_input:QueueInput,_device:Device,onWorkflow:(workflowId:string)=>Promise<void>){await onWorkflow(`workflow-${job.id}`);return{status:'completed' as const,verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}};
 const queue=new ExecutionQueue(store,options.discover??(async()=>[]),dispatcher);
 const spec=(index:number,submissionId:string,laneId=`${submissionId}:lane`,devicePool:Device[]=[],resourceKeys:string[]=[]):QueueJobSpec=>{const frozen=packages[index]!;return{submissionId,laneId,laneKind:'android_regression',caseIds:[frozen.caseId],caseTitle:frozen.caseId,devicePool,resourceKeys,input:{projectId:project.id,sourceId:source.id,suiteId:frozen.suiteId,scenarioIds:frozen.scenarioIds,executionPackageId:frozen.executionPackageId,request:'queue fixture',captureNetwork:frozen.captureNetwork}};};
 return{store,project,source,packages,queue,spec};
}

test('separate submissions run concurrently on distinct devices',async()=>{
 const started=tracker(),release=deferred<void>(),f=await queueFixture({caseCount:2,discover:async()=>[phone('a'),phone('b')],dispatcher:{async run(job,_input,_device,onWorkflow){await onWorkflow(`wf-${job.id}`);started.add(job);await release.promise;return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}}});
 try{await f.queue.enqueue([f.spec(0,'submission-a','lane-a',[phone('a')]),f.spec(1,'submission-b','lane-b',[phone('b')])]);await started.waitFor(2);assert.deepEqual(new Set(started.starts.map(job=>job.device?.id)),new Set(['a','b']));release.resolve();await Promise.all(['submission-a','submission-b'].map(key=>f.queue.waitSubmission(key)));assert.ok((await f.queue.list()).every(job=>job.status==='completed'));}finally{release.resolve();await f.queue.close();}
});

test('two submissions assigned to one device are serialized until dispatch cleanup completes',async()=>{
 const started=tracker(),releases=new Map<string,ReturnType<typeof deferred<void>>>(),f=await queueFixture({caseCount:2,discover:async()=>[phone('shared')],dispatcher:{async run(job,_input,_device,onWorkflow){await onWorkflow(`wf-${job.id}`);started.add(job);const gate=deferred<void>();releases.set(job.caseIds[0]!,gate);await gate.promise;return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}}});
 try{await f.queue.enqueue([f.spec(0,'serial-a','lane-a',[phone('shared')]),f.spec(1,'serial-b','lane-b',[phone('shared')])]);await started.waitFor(1);await new Promise(resolve=>setTimeout(resolve,20));assert.equal(started.starts.length,1);const first=started.starts[0]!.caseIds[0]!;releases.get(first)!.resolve();await started.waitFor(2);const second=started.starts[1]!.caseIds[0]!;assert.notEqual(second,first);assert.deepEqual(new Set([first,second]),new Set(['case-0','case-1']));releases.get(second)!.resolve();await Promise.all(['serial-a','serial-b'].map(key=>f.queue.waitSubmission(key)));}finally{for(const gate of releases.values())gate.resolve();await f.queue.close();}
});

test('named resources serialize across submissions while unrelated resources run and * is exclusive',async()=>{
 const started=tracker(),releases=new Map<string,ReturnType<typeof deferred<void>>>(),f=await queueFixture({caseCount:4,discover:async()=>[phone('d1'),phone('d2'),phone('d3'),phone('d4')],dispatcher:{async run(job,_input,_device,onWorkflow){await onWorkflow(`wf-${job.id}`);started.add(job);const gate=deferred<void>();releases.set(job.caseIds[0]!,gate);await gate.promise;return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}}});
 try{
  await f.queue.enqueue([f.spec(0,'named-a','a',[phone('d1')],['account:shared'])]);await started.waitFor(1);
  await f.queue.enqueue([f.spec(1,'named-b','b',[phone('d2')],['account:shared'])]);await f.queue.enqueue([f.spec(2,'named-c','c',[phone('d3')],['profile:other'])]);await started.waitFor(2);assert.deepEqual(new Set(started.starts.map(job=>job.caseIds[0])),new Set(['case-0','case-2']));
  await f.queue.enqueue([f.spec(3,'wildcard','d',[phone('d4')],['*'])]);await new Promise(resolve=>setTimeout(resolve,20));assert.equal(started.starts.length,2);
  releases.get('case-0')!.resolve();await started.waitFor(3);assert.equal(started.starts[2]!.caseIds[0],'case-1');await new Promise(resolve=>setTimeout(resolve,20));assert.equal(started.starts.length,3);
  releases.get('case-1')!.resolve();await new Promise(resolve=>setTimeout(resolve,20));assert.equal(started.starts.length,3);releases.get('case-2')!.resolve();await started.waitFor(4);assert.equal(started.starts[3]!.caseIds[0],'case-3');releases.get('case-3')!.resolve();
  await Promise.all(['named-a','named-b','named-c','wildcard'].map(key=>f.queue.waitSubmission(key)));
 }finally{for(const gate of releases.values())gate.resolve();await f.queue.close();}
});

test('cancellation during frozen snapshot admission prevents dispatch',async()=>{
 const store=new SnapshotGateStore(await mkdtemp(path.join(os.tmpdir(),'mtest-queue-snapshot-'))),entered=deferred<void>(),release=deferred<void>();store.pauseSnapshot={entered,release};
 let dispatches=0;const f=await queueFixture({store,discover:async()=>[phone('a')],dispatcher:{async run(){dispatches++;return{status:'completed',verdict:'passed',completedCaseIds:['case-0']};},async cancel(){}}});
 try{const [job]=await f.queue.enqueue([f.spec(0,'snapshot','lane',[phone('a')])]);await entered.promise;const cancelling=f.queue.cancelJob(job!.id);release.resolve();await cancelling;assert.equal((await f.queue.list())[0]!.status,'cancelled');assert.equal(dispatches,0);}finally{release.resolve();await f.queue.close();}
});

test('enqueue during an in-flight pump wake is not lost and work starts after the current job completes',async()=>{
 const discoverEntered=deferred<void>(),releaseDiscover=deferred<void>(),started=tracker(),releases=new Map<string,ReturnType<typeof deferred<void>>>();let first=true;
 const f=await queueFixture({caseCount:2,discover:async()=>{if(first){first=false;discoverEntered.resolve();await releaseDiscover.promise;}return[phone('a')];},dispatcher:{async run(job,_input,_device,onWorkflow){await onWorkflow(`wf-${job.id}`);started.add(job);const gate=deferred<void>();releases.set(job.caseIds[0]!,gate);await gate.promise;return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}}});
 try{await f.queue.enqueue([f.spec(0,'wake-a','a',[phone('a')])]);await discoverEntered.promise;await f.queue.enqueue([f.spec(1,'wake-b','b',[phone('a')])]);releaseDiscover.resolve();await started.waitFor(1);releases.get('case-0')!.resolve();await started.waitFor(2);assert.equal(started.starts[1]!.caseIds[0],'case-1');releases.get('case-1')!.resolve();await Promise.all(['wake-a','wake-b'].map(key=>f.queue.waitSubmission(key)));}finally{releaseDiscover.resolve();for(const gate of releases.values())gate.resolve();await f.queue.close();}
});

test('offline assigned devices stay queued and resume only after an explicit wake finds the same device',async()=>{
 let online:Device[]=[],dispatches=0;const f=await queueFixture({discover:async()=>online,dispatcher:{async run(job,_input,_device,onWorkflow){dispatches++;await onWorkflow(`wf-${job.id}`);return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}}});
 try{const waiting=deferred<void>();f.queue.setChanged(job=>{if(job.waitReason==='等待已选设备')waiting.resolve();});const [job]=await f.queue.enqueue([f.spec(0,'offline','lane',[phone('fixed')])]);await waiting.promise;assert.equal((await f.store.get<QueueJob>('queue-jobs',job!.id)).status,'queued');assert.equal(dispatches,0);online=[phone('fixed')];f.queue.wake();await f.queue.waitSubmission('offline');assert.equal((await f.store.get<QueueJob>('queue-jobs',job!.id)).status,'completed');assert.equal(dispatches,1);}finally{await f.queue.close();}
});

test('close waits for dispatcher cancellation and its cleanup before returning',async()=>{
 const started=deferred<void>(),cancelCalled=deferred<void>(),allowCleanup=deferred<void>(),cleanupFinished=deferred<void>();let cleaned=false;
 const f=await queueFixture({discover:async()=>[phone('a')],dispatcher:{async run(job,_input,_device,onWorkflow){await onWorkflow('wf-close');started.resolve();try{await allowCleanup.promise;return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};}finally{cleaned=true;cleanupFinished.resolve();}},async cancel(){cancelCalled.resolve();await cleanupFinished.promise;}}});
 let closeDone=false;
 try{const [job]=await f.queue.enqueue([f.spec(0,'close','lane',[phone('a')])]);await started.promise;const closing=f.queue.close().then(()=>{closeDone=true;});await cancelCalled.promise;assert.equal(closeDone,false);allowCleanup.resolve();await closing;assert.equal(cleaned,true);assert.equal((await f.store.get<QueueJob>('queue-jobs',job!.id)).status,'cancelled');}finally{allowCleanup.resolve();await f.queue.close();}
});

test('restart preserves completed history, blocks stale owned records and quarantines same-device jobs until review',async()=>{
 const f=await queueFixture({caseCount:3,discover:async()=>[]});let second:ExecutionQueue|undefined;
 try{
  const submission='restart',created=await f.queue.enqueue([f.spec(0,submission,'lane-0',[phone('a')]),f.spec(1,submission,'lane-1',[phone('b')]),f.spec(2,submission,'lane-2',[phone('a')])]);await f.queue.close();
  const [completed,queued,interrupted]=created,completedRecord={...completed!,status:'completed' as const,verdict:'passed',completedCaseIds:['case-0']};await f.store.put('queue-jobs',completedRecord.id,completedRecord);
  const completedRun={id:'historical-run',status:'completed',verdict:'passed',results:[]};await f.store.put('runs',completedRun.id,completedRun);
  const attempt={id:id('queue_attempt'),jobId:interrupted!.id,number:1,status:'running' as const,startedAt:new Date(Date.now()-2000).toISOString(),deviceId:'a'};await f.store.put('queue-attempts',attempt.id,attempt);
  const run={id:'interrupted-run',projectId:f.project.id,suiteId:f.packages[2]!.suiteId,caseId:'case-2',device:phone('a'),startedAt:'interrupted-start',status:'running',verdict:'inconclusive',results:[{caseId:'case-2',scenarioId:null,status:'completed',verdict:'failed',checks:[{checkId:'check',verdict:'failed'}]}]};await f.store.put('runs',run.id,run);
  const task={id:'interrupted-task',kind:'run',status:'running',queueJobId:interrupted!.id,projectId:f.project.id,sourceId:f.source.id,suiteId:f.packages[2]!.suiteId,device:phone('a'),ownedRunIds:[run.id]};await f.store.put('tasks',task.id,task);await f.store.put('proxy-leases','proxy-stuck',{id:'proxy-stuck',runId:run.id,deviceId:'a',state:'conflict',previous:'manual proxy',remote:'tcp:8080',target:'tcp:9999'});
  const workflow={id:'interrupted-workflow',status:'running',queueJobId:interrupted!.id,projectId:f.project.id,device:phone('a'),createdAt:new Date(Date.now()-3000).toISOString(),taskIds:[task.id],activeTaskId:task.id,runIds:[run.id],verdict:'passed'};await f.store.put('workflows',workflow.id,workflow);
  const interruptedRecord={...interrupted!,status:'running' as const,device:phone('a'),attemptIds:[attempt.id],workflowId:workflow.id,workflowIds:[workflow.id]};await f.store.put('queue-jobs',interruptedRecord.id,interruptedRecord);
  const completedBefore=await f.store.get('queue-jobs',completedRecord.id),historyBefore=await f.store.get('runs',completedRun.id),runs=tracker();second=new ExecutionQueue(f.store,async()=>[phone('a'),phone('b')],{async run(job,_input,_device,onWorkflow){runs.add(job);await onWorkflow(`wf-restart-${job.id}`);return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}});await second.initialize();
  assert.deepEqual(await f.store.get('queue-jobs',completedRecord.id),completedBefore);assert.deepEqual(await f.store.get('runs',completedRun.id),historyBefore);
  const firstRecovered=(await second.list()).find(job=>job.id===interrupted!.id)!;assert.equal(firstRecovered.status,'needs_review');assert.equal(firstRecovered.verdict,'failed');assert.match(firstRecovered.waitReason??'',/proxy-leases\/proxy-stuck/);assert.equal((await f.store.get<any>('queue-attempts',attempt.id)).status,'interrupted');assert.equal((await f.store.get<any>('tasks',task.id)).status,'blocked');assert.equal((await f.store.get<any>('workflows',workflow.id)).status,'blocked');assert.equal((await f.store.get<any>('runs',run.id)).status,'blocked');assert.equal((await f.store.get<any>('runs',run.id)).verdict,'failed');
  await second.waitSubmission(submission);assert.equal((await f.store.get<QueueJob>('queue-jobs',queued!.id)).status,'completed');assert.equal((await f.store.get<QueueJob>('queue-jobs',interrupted!.id)).status,'needs_review');assert.deepEqual(runs.starts.map(job=>job.id),[queued!.id]);
  await assert.rejects(second.continue(interrupted!.id,{action:'retry',confirmedNoUnknownEffect:true}),/代理尚未验证恢复/);
  await assert.rejects(second.continue(interrupted!.id,{action:'skip'}),/代理尚未验证恢复/);
  assert.notEqual((await f.store.get<any>('proxy-leases','proxy-stuck')).state,'manual_recovery_acknowledged');
  assert.equal((await f.store.get<QueueJob>('queue-jobs',interrupted!.id)).status,'needs_review');
  const lease=await f.store.get<any>('proxy-leases','proxy-stuck');await f.store.put('proxy-leases',lease.id,{...lease,state:'restored'});
  await second.continue(interrupted!.id,{action:'retry',confirmedNoUnknownEffect:true});await second.waitSubmission(submission);assert.equal((await f.store.get<QueueJob>('queue-jobs',interrupted!.id)).status,'completed');assert.equal(runs.starts.length,2);
 }finally{await second?.close();await f.queue.close();}
});

test('needs-review jobs quarantine matching resources but allow unrelated work until explicit skip',async()=>{
 const f=await queueFixture({caseCount:3,discover:async()=>[]});let second:ExecutionQueue|undefined;
 try{
  const [review]=await f.queue.enqueue([f.spec(0,'review-known','review',[phone('a')],['account:shared'])]);await f.queue.close();
  const attempt={id:id('queue_attempt'),jobId:review!.id,number:1,status:'interrupted' as const,startedAt:'interrupted',deviceId:'a'};await f.store.put('queue-attempts',attempt.id,attempt);await f.store.put('queue-jobs',review!.id,{...review!,status:'needs_review',device:phone('a'),attemptIds:[attempt.id],resourceKeys:['account:shared']});
  const started=tracker(),waiting=deferred<void>();second=new ExecutionQueue(f.store,async()=>[phone('b')],{async run(job,_input,_device,onWorkflow){started.add(job);await onWorkflow(`wf-${job.id}`);return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}});second.setChanged(job=>{if(job.caseTitle==='case-1'&&job.waitReason?.includes('中断任务'))waiting.resolve();});await second.initialize();
  await second.enqueue([f.spec(1,'pending-shared','shared',[phone('b')],['account:shared']),f.spec(2,'pending-independent','independent',[phone('b')],['profile:other'])]);await started.waitFor(1);await second.waitSubmission('pending-independent');await waiting.promise;
  assert.deepEqual(started.starts.map(job=>job.caseIds[0]),['case-2']);assert.equal((await second.list()).find(job=>job.caseTitle==='case-1')?.status,'queued');
  await second.continue(review!.id,{action:'skip'});await second.waitSubmission('pending-shared');assert.deepEqual(started.starts.map(job=>job.caseIds[0]),['case-2','case-1']);
 }finally{await second?.close();await f.queue.close();}
});

test('unknown interrupted device and resource scope quarantines every pending device until explicit review',async()=>{
 const f=await queueFixture({caseCount:2,discover:async()=>[]});let second:ExecutionQueue|undefined;
 try{
  const [review]=await f.queue.enqueue([f.spec(0,'review-unknown','review',[phone('a')],['unknown'])]);await f.queue.close();
  const attempt={id:id('queue_attempt'),jobId:review!.id,number:1,status:'interrupted' as const,startedAt:'interrupted'};await f.store.put('queue-attempts',attempt.id,attempt);const unknown={...review!,status:'needs_review' as const,device:undefined,resourceKeys:undefined,attemptIds:[attempt.id]};await f.store.put('queue-jobs',review!.id,unknown);
  const started=tracker(),waiting=deferred<void>();second=new ExecutionQueue(f.store,async()=>[phone('b')],{async run(job,_input,_device,onWorkflow){started.add(job);await onWorkflow(`wf-${job.id}`);return{status:'completed',verdict:'passed',completedCaseIds:job.caseIds};},async cancel(){}});second.setChanged(job=>{if(job.caseTitle==='case-1'&&job.waitReason?.includes('中断任务'))waiting.resolve();});await second.initialize();
  await second.enqueue([f.spec(1,'pending-unknown','pending',[phone('b')],['unrelated'])]);await waiting.promise;assert.equal(started.starts.length,0);
  await second.continue(review!.id,{action:'skip'});await second.waitSubmission('pending-unknown');assert.equal(started.starts.length,1);
 }finally{await second?.close();await f.queue.close();}
});

test('frozen scenario integrity is checked before a queued job reaches dispatch',async()=>{
 let online:Device[]=[],dispatches=0;const f=await queueFixture({sceneVariants:1,discover:async()=>online,dispatcher:{async run(){dispatches++;return{status:'completed',verdict:'passed',completedCaseIds:['case-0']};},async cancel(){}}});
 try{const [job]=await f.queue.enqueue([f.spec(0,'frozen','lane',[phone('a')])]),sceneId=f.packages[0]!.scenarioIds[0]!;await f.store.put('scenarios',sceneId,{...await f.store.get<any>('scenarios',sceneId),notes:'tampered'});online=[phone('a')];f.queue.wake();await f.queue.waitSubmission('frozen');const blocked=await f.store.get<QueueJob>('queue-jobs',job!.id);assert.equal(blocked.status,'blocked');assert.match(blocked.waitReason??'',/Mock 场景已变化|Mock 被修改/);assert.equal(dispatches,0);}finally{await f.queue.close();}
});

test('a dispatcher cannot complete a queue item with foreign case IDs',async()=>{
 const f=await queueFixture({discover:async()=>[phone('a')],dispatcher:{async run(job,_input,_device,onWorkflow){await onWorkflow('wf-foreign-case');return{status:'completed',verdict:'passed',completedCaseIds:['some-other-case']};},async cancel(){}}});
 try{const [job]=await f.queue.enqueue([f.spec(0,'foreign-case','lane',[phone('a')])]);await f.queue.waitSubmission('foreign-case');const result=await f.store.get<QueueJob>('queue-jobs',job!.id);assert.equal(result.status,'blocked');assert.deepEqual(result.completedCaseIds,[]);assert.equal(result.verdict,'blocked');}finally{await f.queue.close();}
});

async function workflowEvidenceFixture(badRun?:'project'|'suite'|'device'|'task'|'contract',sceneVariants=0,omitVariant=false,options:{captureOnly?:boolean;unknownCapture?:'rules'|'result-id';badChecks?:'missing'|'mismatched';failedCheck?:boolean}={}){
 const f=await queueFixture({sceneVariants,captureOnly:options.captureOnly});let sequence=0;
 const workflows={
  async start(input:any){const workflowId=`workflow-evidence-${++sequence}`,taskId=`task-evidence-${sequence}`,w={id:workflowId,status:'running',stage:'executing',createdAt:new Date().toISOString(),projectId:input.project.id,sourceId:input.sourceId,request:input.request,device:input.device,preparedSuiteId:input.suiteId,executionPackageId:input.executionPackageId,queueJobId:input.queueJobId,taskIds:[taskId],suiteIds:[input.suiteId],scenarioIds:[...input.scenarioIds],runIds:[],verdict:'inconclusive'};await f.store.put('workflows',workflowId,w);return w;},
  async wait(workflowId:string){
   const w=await f.store.get<any>('workflows',workflowId),taskId=w.taskIds[0],pkg=f.packages[0]!,suite=await f.store.get<any>('suites',pkg.suiteId),testCase=suite.cases[0],device=w.device;
   const sceneIds=w.scenarioIds.length?(omitVariant?w.scenarioIds.slice(0,1):w.scenarioIds):[null],runs:any[]=[],runIds:string[]=[];
   const task={id:taskId,kind:'run',status:'completed',queueJobId:badRun==='task'?'foreign-job':w.queueJobId,projectId:w.projectId,sourceId:w.sourceId,suiteId:w.preparedSuiteId,executionPackageId:w.executionPackageId,scenarioIds:w.scenarioIds,device,ownedRunIds:runIds};
   for(const [index,sceneId] of sceneIds.entries()){
    const runId=`run-evidence-${sequence}-${index}`,scenario=sceneId?await f.store.get<any>('scenarios',sceneId):options.captureOnly?createScenario(f.project.id,'capture-only',[]):undefined;
    if(options.unknownCapture==='rules'&&scenario)scenario.rules=[{id:'unknown-rule'}];
    const resultScenarioId=options.unknownCapture==='result-id'&&scenario?`${scenario.id}-unknown`:scenario?.id??null;
    const checks=options.badChecks==='missing'?[]:options.badChecks==='mismatched'?[{checkId:'other-check',verdict:'passed'}]:[{checkId:'check',verdict:options.failedCheck?'failed':'passed'}];
    const run={id:runId,projectId:badRun==='project'?'foreign-project':w.projectId,suiteId:badRun==='suite'?'foreign-suite':suite.id,caseId:pkg.caseId,device:badRun==='device'?phone('foreign-device'):device,startedAt:'fixture',status:'completed',verdict:'passed',results:[{caseId:pkg.caseId,scenarioId:resultScenarioId,status:'completed',verdict:'passed',checks}]};
    const contract={project:await f.store.get('projects',f.project.id),case:badRun==='contract'?{...testCase,id:'foreign-case'}:testCase,scenario,checks:testCase.checks,executionMode:'host-driven'};
    runIds.push(runId);runs.push(run);await f.store.put('runs',runId,run);await f.store.put(`runs/${runId}`,'contract',contract);
   }
   task.ownedRunIds=runIds;await f.store.put('tasks',taskId,task);await f.store.put('workflows',workflowId,{...w,status:'completed',stage:'finished',verdict:'passed',runIds});
  },
  async cancel(){}
 } as unknown as Workflows;
 const dispatcher=workflowQueueDispatcher(f.store,workflows),pkg=f.packages[0]!,job:QueueJob={id:`job-evidence-${badRun??'variants'}-${sceneVariants}-${omitVariant}-${JSON.stringify(options)}`,submissionId:'evidence',laneId:'lane-evidence',laneKind:'android_regression',projectId:f.project.id,platform:f.project.platform,caseIds:[pkg.caseId],caseTitle:pkg.caseId,createdAt:'now',updatedAt:'now',status:'queued',devicePool:[phone('a')],resourceKeys:[],inputId:'unused',attemptIds:[],workflowIds:[],completedCaseIds:[]},input:QueueInput={projectId:f.project.id,sourceId:f.source.id,suiteId:pkg.suiteId,scenarioIds:pkg.scenarioIds,executionPackageId:pkg.executionPackageId,request:'evidence',captureNetwork:pkg.captureNetwork};
 return{...f,dispatcher,job,input};
}

test('workflow dispatcher ignores foreign project, suite and device runs even when case IDs match',async()=>{
 for(const badRun of ['project','suite','device','task'] as const){const f=await workflowEvidenceFixture(badRun);try{let linked='';const result=await f.dispatcher.run(f.job,f.input,phone('a'),async key=>{linked=key;});assert.ok(linked);assert.equal(result.status,'blocked');assert.deepEqual(result.completedCaseIds,[]);}finally{await f.queue.close();}}
});

test('workflow dispatcher requires matching frozen run contracts and all scene variants',async()=>{
 const incomplete=await workflowEvidenceFixture(undefined,2,true);
 try{const blocked=await incomplete.dispatcher.run(incomplete.job,incomplete.input,phone('a'),async()=>{});assert.equal(blocked.status,'blocked');assert.deepEqual(blocked.completedCaseIds,[]);}finally{await incomplete.queue.close();}
 const complete=await workflowEvidenceFixture(undefined,2,false);
 try{const result=await complete.dispatcher.run(complete.job,complete.input,phone('a'),async()=>{});assert.equal(result.status,'completed');assert.deepEqual(result.completedCaseIds,['case-0']);}finally{await complete.queue.close();}
});

test('capture-only runs count as live only with a matching empty frozen scenario contract',async()=>{
 const valid=await workflowEvidenceFixture(undefined,0,false,{captureOnly:true});
 try{const result=await valid.dispatcher.run(valid.job,valid.input,phone('a'),async()=>{});assert.equal(result.status,'completed');assert.deepEqual(result.completedCaseIds,['case-0']);}finally{await valid.queue.close();}
 for(const unknownCapture of ['rules','result-id'] as const){const invalid=await workflowEvidenceFixture(undefined,0,false,{captureOnly:true,unknownCapture});try{const result=await invalid.dispatcher.run(invalid.job,invalid.input,phone('a'),async()=>{});assert.equal(result.status,'blocked');assert.deepEqual(result.completedCaseIds,[]);}finally{await invalid.queue.close();}}
});

test('missing or mismatched frozen checks block completion and known failed checks override stale workflow passes',async()=>{
 for(const badChecks of ['missing','mismatched'] as const){const invalid=await workflowEvidenceFixture(undefined,0,false,{badChecks});try{const result=await invalid.dispatcher.run(invalid.job,invalid.input,phone('a'),async()=>{});assert.equal(result.status,'blocked');assert.deepEqual(result.completedCaseIds,[]);}finally{await invalid.queue.close();}}
 const failed=await workflowEvidenceFixture(undefined,0,false,{failedCheck:true});
 try{const result=await failed.dispatcher.run(failed.job,failed.input,phone('a'),async()=>{});assert.equal(result.status,'completed');assert.deepEqual(result.completedCaseIds,['case-0']);assert.equal(result.verdict,'failed');}finally{await failed.queue.close();}
 const mismatch=await workflowEvidenceFixture('contract');
 try{const result=await mismatch.dispatcher.run(mismatch.job,mismatch.input,phone('a'),async()=>{});assert.equal(result.status,'blocked');assert.deepEqual(result.completedCaseIds,[]);}finally{await mismatch.queue.close();}
});
