import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Service} from '../service.js';
import {Store} from '../store.js';
import {ExternalHost} from '../external-host.js';
import {HostSessions} from '../sessions.js';
import type {Driver} from '../devices.js';
import {ProjectSchema,DeviceSchema,CaseSchema} from '../contracts.js';
import {digest} from '../store.js';
const claimTask=(service:Service,taskId:string)=>service.call('host.claim',{taskId,executor:'Fixture current host'});

function deferred(){let resolve!:()=>void;const promise=new Promise<void>(done=>{resolve=done;});return{promise,resolve};}
async function until<T>(read:()=>Promise<T>,ready:(value:T)=>boolean){for(let i=0;i<300;i++){const value=await read();if(ready(value))return value;await new Promise(r=>setTimeout(r,10));}throw Error('Fixture did not reach expected state');}
async function fixture(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-stage2-external-')),store=new Store(root),service=new Service(store);await service.init();
 const project=await service.call('project.save',{name:'external fixture',platform:'android',appId:'example.generic.application'});
 let spawns=0;(service.host as any).options.spawn=()=>{spawns++;throw Error('Unexpected managed worker')};
 return{root,store,service,project,get spawns(){return spawns},async close(){await service.close();await rm(root,{recursive:true,force:true});}};
}
async function prepared(f:Awaited<ReturnType<typeof fixture>>,kind='analyze'){
 await f.store.put('sources','source',{name:'fixture',hash:'hash',topics:[{id:'request',text:'show result',path:[]}],images:{image:'aGVsbG8='}});
 const task=await f.service.call('host.prepare',{executionMode:'external',projectId:f.project.id,sourceId:'source',kind,goal:'show result',captureNetwork:false});
 await f.service.call('host.start',{taskId:task.id,authorizeTaskTools:true});return task;
}
const analysis={summary:'Explicit requirement',requirements:[{id:'r',title:'Result',expected:'show result',basis:'specified',sourceId:'request',quote:'show result'}],risks:[],dataNeeds:[],questions:[],evidenceIds:[]};
function plan(task:any){return{id:'fixture-batch',createdAt:new Date().toISOString(),projectId:task.projectId,title:'Result',sourceHash:task.sourceHash,sourceName:'fixture',planningBatch:true,cases:[{id:'case',platform:'android',title:'Result',goal:'Show result',execution:{launch:'reuse',reason:'Explicit observation only',sourceIds:['request']},sourceIds:['request'],steps:['Observe result'],preconditions:[],unresolved:[],checks:[{id:'check',kind:'ui_text',description:'Result exists',expected:'result',target:'result',sourceIds:['request']}],design:{category:'normal',basis:'requirement',rationale:'Explicit request',dataStrategy:'live',dataGoal:'No generated input',evidenceIds:[]}}],coverage:[{sourceId:'request',disposition:'covered',reason:'Explicit requirement',caseIds:['case']}],requirementCoverage:[{requirementId:'r',disposition:'covered',reason:'Check result',checks:[{caseId:'case',checkId:'check'}]}]};}

test('external plan-only work waits without a worker, claims both phases, and advances only after cleanup',async()=>{
 const f=await fixture();let release:ReturnType<typeof deferred>|undefined;
 try{
  const work=await f.service.call('work.create',{executionMode:'external',projectId:f.project.id,goal:'show result',planOnly:true,authorizeTaskTools:true});
  const mission=await f.store.get<any>('missions',work.entries[0].id);
  const task=await until(()=>f.store.list<any>('tasks'),rows=>rows.some(t=>t.toolsAuthorizedAt));const first=task[0]!;
  assert.equal(first.status,'pending');assert.equal(first.executionMode,'external');assert.equal(f.spawns,0);
  await assert.rejects(f.service.call('research.save',{taskId:first.id,analysis}),/claim token/);
  await assert.rejects(f.service.call('host.complete',{taskId:first.id,summary:'skip analysis'}),/claim token/);
  const claim=await claimTask(f.service,first.id);const credentials={_taskId:first.id,_taskClaimToken:claim.taskClaimToken};
  assert.equal((await f.service.call('host.task',credentials)).executionMode,'external');
  const report=await f.service.call('research.save',{...credentials,taskId:first.id,analysis});
  release=deferred();const entered=deferred(),original=(f.service as any).cleanupHostTask.bind(f.service);
  (f.service as any).cleanupHostTask=async(id:string)=>{if(id===first.id){entered.resolve();await release!.promise;}await original(id);};
  const completing=f.service.call('host.complete',{...credentials,taskId:first.id,analysisId:report.id,summary:'Analyzed'});await entered.promise;
  assert.equal((await f.store.get<any>('tasks',first.id)).status,'running');assert.equal((await f.store.list('tasks')).length,1);
  release.resolve();await completing;
  const next=await until(()=>f.store.list<any>('tasks'),rows=>rows.some(t=>t.kind==='plan'&&t.toolsAuthorizedAt));const second=next.find(t=>t.kind==='plan')!;
  assert.equal(second.executionMode,'external');const secondClaim=await claimTask(f.service,second.id);const nextScope={_taskId:second.id,_taskClaimToken:secondClaim.taskClaimToken};
  const secondTask=await f.service.call('host.task',nextScope),source=await f.store.get<any>('sources',secondTask.sourceId);const suite=await f.service.call('suite.import',{...nextScope,sourceId:secondTask.sourceId,suite:plan({...secondTask,sourceHash:source.hash})});
  await f.service.call('host.complete',{...nextScope,taskId:second.id,suiteIds:[suite.id],summary:'Planned'});await f.service.missions.wait(mission.id);
  const finished=await f.store.get<any>('missions',mission.id);assert.equal(finished.status,'planned');assert.equal(finished.executionMode,'external');assert.equal(f.spawns,0);
  await assert.rejects(f.service.call('source.read',credentials),/claim token/);
  await assert.rejects(f.service.call('work.continue',{id:work.id,executionMode:'managed'}),/Execution mode/);
  const device={id:'fixture-device',platform:'android' as const,kind:'physical' as const,name:'Fixture',status:'device' as const};(f.service.missions as any).executor.devices=async()=>[device];
  const execution=await f.service.missions.executePlan(finished.id,device,{captureNetwork:false,autoData:false,allowAccountActions:false});
  const executionTasks=await until(()=>f.store.list<any>('tasks'),rows=>rows.some(t=>t.missionId===execution.id&&t.toolsAuthorizedAt));
  assert.equal(execution.executionMode,'external');assert.equal(executionTasks.find(t=>t.missionId===execution.id)!.executionMode,'external');assert.equal(f.spawns,0);
 }finally{release?.resolve();await f.close();}
});

test('claims are exclusive and task-scoped; images and unscoped completion cannot bypass credentials',async()=>{
 const f=await fixture();try{
  const task=await prepared(f),attempts=await Promise.allSettled([claimTask(f.service,task.id),claimTask(f.service,task.id)]);
  assert.equal(attempts.filter(x=>x.status==='fulfilled').length,1);const claim=(attempts.find(x=>x.status==='fulfilled') as PromiseFulfilledResult<any>).value;
  assert.ok(claim.taskClaimToken.length>=40);const saved=await f.store.get<any>('tasks',task.id);assert.notEqual(saved.externalClaim.tokenHash,claim.taskClaimToken);assert.ok(!JSON.stringify(saved).includes(claim.taskClaimToken));
  const scope={_taskId:task.id,_taskClaimToken:claim.taskClaimToken};
  await assert.rejects(claimTask(f.service,task.id),/claimed/);
  await assert.rejects(f.service.call('source.read',{_taskId:task.id,_taskClaimToken:'wrong'}),/claim token/);
  await assert.rejects(f.service.call('host.complete',{taskId:task.id,_taskClaimToken:claim.taskClaimToken,summary:'bad'}));
  assert.equal((await f.store.get<any>('tasks',task.id)).status,'running');assert.equal((await f.service.call('source.image',{...scope,sourceId:'source',image:'image'})).data,'aGVsbG8=');
  await f.store.put('sources','foreign',{images:{image:'Zm9yZWlnbg=='}});
  await assert.rejects(f.service.call('source.image',{...scope,sourceId:'foreign',image:'image'}),/来源/);
  await f.store.put('runs','foreign',{id:'foreign'});await assert.rejects(f.service.call('run.image',{...scope,path:'runs/foreign/screen.png'}));
  await assert.rejects(f.service.call('project.save',{...scope,name:'overwrite',platform:'android',appId:'tv.danmaku.bili'}),/授权范围/);
  const report=await f.service.call('research.save',{...scope,taskId:task.id,analysis});await f.service.call('host.complete',{taskId:task.id,_taskClaimToken:claim.taskClaimToken,analysisId:report.id,summary:'done'});
  await assert.rejects(f.service.call('source.read',scope),/claim token/);
  const managed=await f.service.call('host.prepare',{projectId:f.project.id,sourceId:'source',kind:'analyze',goal:'managed default'});assert.equal(managed.executionMode,'managed');await assert.rejects(claimTask(f.service,managed.id));
 }finally{await f.close();}
});

test('external run completion retains deterministic run ownership and aggregate verdict checks',async()=>{
 const f=await fixture();try{
  await f.store.put('suites','suite',{id:'suite',projectId:f.project.id,title:'fixture',sourceHash:'hash',sourceName:'fixture',cases:[{id:'case',title:'fixture',sourceIds:['request'],steps:[],checks:[{id:'check',kind:'ui_text',description:'result',expected:'result',target:'result',sourceIds:['request']}]}],coverage:[]});
  const task=await f.service.call('host.prepare',{executionMode:'external',kind:'run',projectId:f.project.id,suiteId:'suite',device:{id:'fixture',kind:'physical',platform:'android',name:'Fixture',status:'device'},goal:'run',captureNetwork:false});await f.service.call('host.start',{taskId:task.id,authorizeTaskTools:true});
  const claim=await claimTask(f.service,task.id),scope={_taskId:task.id,_taskClaimToken:claim.taskClaimToken};
  const suite=await f.store.get<any>('suites','suite'),contract={project:f.project,case:suite.cases[0],checks:suite.cases[0].checks};const run={id:'owned',projectId:f.project.id,suiteId:'suite',device:task.device,contractHash:digest(contract),status:'completed',verdict:'failed',caseId:'case',cleanup:{status:'complete'},results:[{caseId:'case',scenarioId:null,status:'completed',verdict:'failed',checks:[{checkId:'check',verdict:'failed'}]}]};await f.store.put('runs','owned',run);await f.store.put('runs/owned','contract',contract);await f.store.put('tasks',task.id,{...await f.store.get<any>('tasks',task.id),ownedRunIds:['owned']});
  await assert.rejects(f.service.call('host.complete',{...scope,taskId:task.id,runIds:['foreign'],verdict:'passed',summary:'fake'}),/不属于/);
  const result=await f.service.call('host.complete',{...scope,taskId:task.id,runIds:['owned'],verdict:'passed',summary:'Caller cannot override failure'});assert.equal(result.verdict,'failed');assert.equal((await f.store.get<any>('tasks',task.id)).verdict,'failed');
 }finally{await f.close();}
});

async function ownerFixture(cleanup:(id:string)=>Promise<void>){const root=await mkdtemp(path.join(os.tmpdir(),'vela-stage2-owner-')),store=new Store(root);await store.init();const host=new ExternalHost(store,cleanup),task={id:'task',executionMode:'external',externalOwnerId:host.ownerId,status:'pending',toolsAuthorizedAt:'fixture'};await store.put('tasks','task',task);host.register(task.id);const claim=await host.claim('task','Fixture');return{root,store,host,token:claim.taskClaimToken,async close(){await host.close();await rm(root,{recursive:true,force:true});}};}

test('cancellation during completion drain aborts in-flight work, revokes ownership, and never validates',async()=>{
 const operation=deferred();let cleaned=0,validated=0;const f=await ownerFixture(async()=>{cleaned++;operation.resolve();});
 try{
  const entered=deferred();const running=f.host.operation('task',f.token,async()=>{entered.resolve();await operation.promise;});await entered.promise;
  const completing=f.host.complete('task',f.token,async()=>{validated++;return{status:'completed',verdict:'passed'}});
  const cancelled=f.host.cancel('task');await Promise.all([running,completing,cancelled,f.host.wait('task')]);
  assert.ok(cleaned>=1);assert.equal(validated,0);const saved=await f.store.get<any>('tasks','task');assert.equal(saved.status,'blocked');assert.equal(saved.externalClaim.status,'revoked');
  assert.throws(()=>f.host.operation('task',f.token,async()=>{}),/claim/);
 }finally{await f.close();}
});

test('cancellation during terminal publication awaits the newly started cleanup before releasing a waiter',async()=>{
 const cleanup=deferred(),cleanupEntered=deferred(),publication=deferred(),publicationEntered=deferred();let cleanups=0;
 const f=await ownerFixture(async()=>{if(++cleanups===2){cleanupEntered.resolve();await cleanup.promise;}}),put=f.store.put.bind(f.store);let held=false,settled=false;
 (f.store as any).put=async(area:string,key:string,value:any,...rest:any[])=>{if(area==='tasks'&&value.status==='completed'&&!held){held=true;publicationEntered.resolve();await publication.promise;}return put(area,key,value,...rest);};
 try{
  const completing=f.host.complete('task',f.token,async()=>({status:'completed',verdict:'passed'}));void completing.then(()=>{settled=true;});await publicationEntered.promise;
  const cancelled=f.host.cancel('task');await cleanupEntered.promise;publication.resolve();await new Promise(done=>setTimeout(done,10));assert.equal(settled,false);
  cleanup.resolve();await Promise.all([completing,cancelled,f.host.wait('task')]);assert.equal((await f.store.get<any>('tasks','task')).status,'blocked');
 }finally{publication.resolve();cleanup.resolve();await f.close();}
});

test('cleanup failure settles waiters and retains a retryable owner',async()=>{
 let fail=true;const f=await ownerFixture(async()=>{if(fail)throw Error('fixture cleanup failure')});
 try{
  const waited=assert.rejects(f.host.wait('task'),/cleanup failure/);
  await assert.rejects(f.host.complete('task',f.token,async()=>({status:'completed',verdict:'failed'})),/cleanup failure/);await waited;
  const failed=await f.store.get<any>('tasks','task');assert.equal(failed.status,'blocked');assert.equal(failed.verdict,'failed');assert.equal(failed.externalClaim.status,'revoked');
  await assert.rejects(f.host.close(),/cleanup is incomplete/);fail=false;await f.host.close();assert.equal((await f.store.get<any>('tasks','task')).executorCleanup.status,'complete');
 }finally{fail=false;await f.close();}
});

test('restart revokes claimed and unclaimed interrupted external tasks without reassignment',async()=>{
 const f=await fixture();try{
  const task=await prepared(f),claim=await claimTask(f.service,task.id);const pending=await prepared(f);
  const replacement=new ExternalHost(f.store,async()=>{});await replacement.recover();
  for(const id of [task.id,pending.id]){const saved=await f.store.get<any>('tasks',id);assert.equal(saved.status,'blocked');assert.match(saved.error,/no actions will be replayed/);await assert.rejects(replacement.claim(id,'Fixture'),/unavailable/);}
  await assert.rejects(f.service.call('source.read',{_taskId:task.id,_taskClaimToken:claim.taskClaimToken}),/claim token/);
 }finally{await f.close();}
});

test('actual mission cancellation and service shutdown settle external ownership without a worker',async()=>{
 for(const action of ['cancel','shutdown']){
  const f=await fixture();try{
   const work=await f.service.call('work.create',{executionMode:'external',projectId:f.project.id,goal:'show result',planOnly:true,authorizeTaskTools:true});
   const rows=await until(()=>f.store.list<any>('tasks'),tasks=>tasks.some(t=>t.toolsAuthorizedAt)),task=rows[0]!,claim=await claimTask(f.service,task.id);
   if(action==='cancel'){await f.service.call('mission.cancel',{missionId:work.entries[0].id});assert.equal((await f.store.get<any>('missions',work.entries[0].id)).status,'cancelled');await assert.rejects(f.service.call('source.read',{_taskId:task.id,_taskClaimToken:claim.taskClaimToken,sourceId:task.sourceId}),/claim/);}
   else{await f.service.close();await assert.rejects(f.service.call('host.tasks'),/shutdown/);}
   const saved=await f.store.get<any>('tasks',task.id);assert.equal(saved.status,'blocked');assert.equal(saved.externalClaim.status,'revoked');assert.equal(saved.executorCleanup.status,'complete');assert.equal(f.spawns,0);
  }finally{await f.close();}
 }
});

test('external visual checks preserve evidence and never invoke the managed reviewer',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-stage2-visual-')),store=new Store(root);await store.init();let reviewed=0,closed=0,observations=0;
 const driver:Driver={device:DeviceSchema.parse({id:'device',kind:'physical',name:'Fixture',platform:'android',status:'device'}),launch:async()=>{},startCapture:async()=>async()=>[],observe:async()=>({id:'obs_'+(++observations),deviceId:'device',at:new Date().toISOString(),tree:'<hierarchy/>',elements:[],width:100,height:100,screenshot:Buffer.from('fixture image').toString('base64'),appId:'fixture.app'}),act:async()=>{},close:async()=>{closed++;}} as Driver;
 const sessions=new HostSessions(store,async(_id,_project,check)=>{reviewed++;return{checkId:check.id,description:check.description,verdict:'passed',reason:'must not run',evidenceIds:[]};},()=>driver);
 try{
  const testCase=CaseSchema.parse({id:'case',title:'Visual',goal:'No clipping',sourceIds:['request'],steps:['Observe visual'],checks:[{id:'visual',kind:'visual',description:'No clipping',expected:'No clipping',sourceIds:['request']}]});
  const session=await sessions.create(ProjectSchema.parse({id:'project',name:'Fixture',platform:'android',appId:'fixture.app'}),DeviceSchema.parse({id:'device',kind:'physical',name:'Fixture',platform:'android',status:'device'}),testCase.checks,{suiteId:'suite',testCase},undefined,false,false,{executionMode:'external'});
  const run=await sessions.finish(session.run.id);assert.equal(reviewed,0);assert.equal(closed,1);assert.equal(run.verdict,'inconclusive');assert.equal((run as any).hostExecutionMode,'external');assert.match(run.results[0]!.checks[0]!.reason!,/External visual review required/);assert.ok(run.results[0]!.checks[0]!.evidenceIds.length);
  assert.equal((await store.get<any>('runs/'+run.id,'contract')).hostExecutionMode,'external');assert.equal((await store.events(run.id)).filter(e=>e.type==='visual_review_required').length,1);
 }finally{await sessions.close();await rm(root,{recursive:true,force:true});}
});
