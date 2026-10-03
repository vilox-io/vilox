import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {Store,id} from '../store.js';
import {HostSessions} from '../sessions.js';
import {Service} from '../service.js';
import {waitForTarget} from '@vela/device/selectors';
import {ProjectSchema,CheckSchema,RuleSchema,type Observation,type Device} from '../contracts.js';
import {createScenario} from '../scenarios.js';
import type {Driver} from '../devices.js';

async function fixture(checks:unknown[]=[],requiredMock=false){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-workflow-perf-')));await store.init();
 const device:Device={id:id('fixture'),name:'isolated workflow fixture',platform:'android',kind:'simulator',status:'device'};
 let reads=0,snapshots=0,verifications=0;
 const actions:{type:string;observation:Observation}[]=[];
 const driver:Driver={device,validatesCurrentContext:true,launch:async()=>{},startCapture:async()=>async()=>[],
  observe:async options=>{
   reads++;
   return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.fixture',width:100,height:200,tree:options?.tree===false?'':'<hierarchy/>',elements:options?.tree===false?[]:[{id:'target-'+reads,text:actions.length?'arrived':'open',description:'',resourceId:'target',className:'Button',clickable:true,enabled:true,visible:true,bounds:[0,0,100,40]}],screenshot:options?.screenshot?Buffer.from('fixture image').toString('base64'):undefined};
  },
  act:async(action,observed)=>{
   // Model the independent native revalidation which the host must retain.
   const fresh=await driver.observe({screenshot:false});assert.equal(fresh.appId,observed.appId);
   actions.push({type:action.type,observation:observed});
  },
 };
 const project=ProjectSchema.parse({id:'p',name:'fixture',appId:'app.fixture'});
 const rule=RuleSchema.parse({id:'input',host:'api.fixture',path:'/view',method:'GET',body:{},required:true});
 const scenario=createScenario(project.id,'fixture',requiredMock?[rule]:[]);
 const network={info:{proxy:{host:'127.0.0.1',port:1}},activate:async()=>{},snapshot:async()=>{snapshots++;return{scenarioId:scenario.id,flows:[],inflight:0,droppedFlows:0};},stop:async()=>{}};
 const proxy={attach:async()=>{},verify:async()=>{verifications++;},restore:async()=>{}};
 const sessions=new HostSessions(store,undefined,()=>driver,()=>network as any,()=>proxy as any);
 const created=await sessions.create(project,device,checks.map(check=>CheckSchema.parse(check)),undefined,{scenario,configureDeviceProxy:true});
 return{store,driver,sessions,created,scenario,network,proxy,actions,reads:()=>reads,snapshots:()=>snapshots,verifications:()=>verifications};
}

test('a batch shares adjacent read boundaries while retaining native guards and fresh final evidence',async()=>{
 const f=await fixture();const before=f.reads();
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'back'},{type:'back'},{type:'back'}]);
  assert.equal(result.status,'completed');assert.equal(f.actions.length,3);
  assert.equal(f.reads()-before,7,'three host pre-reads, three native guards and one final read');
  assert.notEqual(result.observation?.id,f.actions.at(-1)!.observation.id);
  assert.equal(result.observation?.elements[0]?.text,'arrived');
  const steps=(await f.store.events(f.created.run.id)).filter(event=>event.type==='batch_step_completed').map(event=>event.data as any);
  assert.deepEqual(steps.map(step=>step.observationDeferred),[true,true,false]);
  assert.ok(steps.every(step=>Number.isFinite(step.elapsedMs)&&step.elapsedMs>=0));
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('standalone actions still return a fresh post-dispatch observation',async()=>{
 const f=await fixture();const before=f.reads();
 try{
  const result=await f.sessions.act(f.created.run.id,{type:'back',observationId:f.created.observation.id});
  assert.equal(f.reads()-before,2);assert.equal(f.actions.length,1);
  assert.notEqual(result.id,f.created.observation.id);assert.equal(result.elements[0]?.text,'arrived');
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('a recent owned tree saves the first target read while retaining a new stability read and native guard',async()=>{
 const f=await fixture(),before=f.reads();
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'tap',selector:{resourceId:'target'}}]);
  assert.equal(result.status,'completed');assert.equal(f.actions.length,1);
  assert.equal(f.reads()-before,3,'one new stability read, one native guard and one post-action read');
  assert.notEqual(f.actions[0]!.observation.id,f.created.observation.id);
  assert.notEqual(result.observation?.id,f.actions[0]!.observation.id);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('old, future, screenshot-only and failed trees cannot seed target stability',async()=>{
 const f=await fixture();
 try{
  for(const change of [{at:new Date(Date.now()-2000).toISOString()},{at:new Date(Date.now()+10000).toISOString()},{tree:''},{treeError:'closed',treeErrorCode:'HELPER_CONNECTION_CLOSED'},{treeErrorCode:'HELPER_CONNECTION_CLOSED'}]){
   const initial={...f.sessions.get(f.created.run.id).observation!,...change};let reads=0;
   await waitForTarget(async()=>{reads++;return f.driver.observe({screenshot:false});},{resourceId:'target'},{timeoutMs:2000,actionable:true,appId:'app.fixture',initialObservation:initial});
   assert.equal(reads,2);
  }
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('service incremental views preserve the full observation archive and reject output options before dispatch',async()=>{
 const f=await fixture(),service=new Service(f.store);
 (service as any).sessions=f.sessions;
 try{
  const before=f.sessions.get(f.created.run.id).observation!.id;
  const result=await service.call('session.observe',{runId:f.created.run.id,screenshot:false,detail:'changes',baseObservationId:before});
  assert.equal(result.view,'changes');
  const current=f.sessions.get(f.created.run.id).observation!;
  const archived=(await f.store.events(f.created.run.id)).find(e=>e.type==='observation'&&(e.data as any).id===current.id)!.data as any;
  assert.deepEqual(archived.elements,current.elements);assert.equal('changes'in archived,false);
  await assert.rejects(service.call('session.act',{runId:f.created.run.id,detail:'bogus',action:{type:'back',observationId:current.id}}));
  assert.equal(f.actions.length,0);
  const image=await service.call('session.observe',{runId:f.created.run.id,screenshot:true,tree:false,detail:'changes',baseObservationId:current.id});
  assert.equal(image.changes.mode,'full');assert.equal(image.changes.reason,'semantic_evidence_unavailable');assert.equal(image.elements.length,0);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('a checkpoint after a deferred action uses its own post-action evidence',async()=>{
 const f=await fixture([{id:'arrival',kind:'ui_text',description:'arrival',expected:'arrived',phase:'after_step',stepIndex:0}]);
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'tap',selector:{resourceId:'target'}},{type:'check',checkId:'arrival'}]);
  assert.equal(result.status,'completed');assert.equal(f.actions.length,1);
  assert.equal(result.results[1]?.check?.verdict,'passed');
  assert.deepEqual(result.results[1]?.check?.evidenceIds,[result.observation?.id]);
  assert.notEqual(result.observation?.id,f.actions[0]!.observation.id);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('typing retains the observation after focus was actually dispatched',async()=>{
 const f=await fixture();
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'type',selector:{resourceId:'target'},text:'value'},{type:'observe'}]);
  assert.equal(result.status,'completed');assert.deepEqual(f.actions.map(action=>action.type),['tap','type']);
  assert.equal(f.actions[1]!.observation.elements[0]?.text,'arrived');
  assert.notEqual(f.actions[1]!.observation.id,f.actions[0]!.observation.id);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('an observation failure after deferred dispatch is not retried or replaced by an old tree',async()=>{
 const f=await fixture();const observe=f.driver.observe;let failedReads=0;
 f.driver.observe=async options=>{if(f.actions.length){failedReads++;throw Error('collector unavailable');}return observe(options);};
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'tap',selector:{resourceId:'target'}},{type:'wait_for',selector:{text:'arrived'}}]);
  assert.equal(result.status,'paused');assert.equal(result.completedSteps,1);assert.equal(f.actions.length,1);
  assert.equal(failedReads,1);assert.equal(result.observation,undefined);assert.match(result.observationError!,/unavailable/);
  assert.equal(f.sessions.get(f.created.run.id).recoveryRequired,true);
  assert.ok((await f.store.events(f.created.run.id)).some(event=>event.type==='post_action_observation_error'));
 }finally{f.driver.observe=observe;await f.sessions.cancel(f.created.run.id);}
});

test('a lost dispatch reply pauses without replaying or publishing pre-action state',async()=>{
 const f=await fixture();const act=f.driver.act;
 f.driver.act=async(action,observed)=>{await act(action,observed);throw Error('reply lost');};
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'tap',selector:{resourceId:'target'}},{type:'wait_for',selector:{text:'arrived'}}]);
  assert.equal(result.status,'paused');assert.equal(f.actions.length,1);assert.equal(result.observation,undefined);
  assert.equal(f.sessions.get(f.created.run.id).recoveryRequired,true);
  await assert.rejects(f.sessions.act(f.created.run.id,{type:'back',observationId:f.created.observation.id}),/结果不确定/);
  assert.equal(f.actions.length,1);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('a checkpoint read failure after deferred dispatch retains uncertainty without an automatic read retry',async()=>{
 const f=await fixture([{id:'arrival',kind:'ui_text',description:'arrival',expected:'arrived',requiresMock:false,phase:'after_step',stepIndex:0}]);
 const observe=f.driver.observe;let failedReads=0;
 f.driver.observe=async options=>{if(f.actions.length){failedReads++;throw Error('checkpoint collector unavailable');}return observe(options);};
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'tap',selector:{resourceId:'target'}},{type:'check',checkId:'arrival'}]);
  assert.equal(result.status,'paused');assert.equal(result.completedSteps,1);assert.equal(f.actions.length,1);
  assert.equal(failedReads,1);assert.equal(result.observation,undefined);assert.equal(f.sessions.get(f.created.run.id).recoveryRequired,true);
 }finally{f.driver.observe=observe;await f.sessions.cancel(f.created.run.id);}
});

test('scroll search retains bounded progress and two stable target reads without intermediate captures',async()=>{
 const f=await fixture();const observe=f.driver.observe,before=f.reads();
 f.driver.observe=async options=>{
  const observation=await observe(options);
  return{...observation,elements:[{id:'container',text:'',description:'',resourceId:'list',className:'RecyclerView',clickable:false,scrollable:true,visible:true,bounds:[0,0,100,200] as [number,number,number,number]},...(f.actions.length>=2?[{...observation.elements[0]!,parentId:'container',text:'found'}]:[])]};
 };
 try{
  const result=await f.sessions.batch(f.created.run.id,[{type:'scroll_to',selector:{text:'found'},container:{resourceId:'list'},maxSwipes:3,timeoutMs:3000}]);
  assert.equal(result.status,'completed');assert.deepEqual(f.actions.map(action=>action.type),['swipe','swipe']);
  assert.equal(result.observation?.elements[1]?.text,'found');assert.equal(f.reads()-before,6);
  const progress=(await f.store.events(f.created.run.id)).filter(event=>event.type==='scroll_progress').map(event=>(event.data as any).swipes);
  assert.deepEqual(progress,[1,2]);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('cancellation between deferred dispatch and its next read releases ownership without a second action',async()=>{
 const f=await fixture();const event=f.store.event.bind(f.store);let cancellation:Promise<unknown>|undefined;
 f.store.event=async(runId,type,data)=>{
  const saved=await event(runId,type,data);
  if(type==='batch_step_completed'&&(data as any).index===0)cancellation=f.sessions.cancel(runId,'fixture cancellation');
  return saved;
 };
 const result=await f.sessions.batch(f.created.run.id,[{type:'back'},{type:'back'}]);
 await cancellation;assert.equal(result.status,'paused');assert.equal(result.completedSteps,1);assert.equal(f.actions.length,1);
 assert.equal(f.sessions.has(f.created.run.id),false);
 assert.equal((await f.store.get<any>('runs',f.created.run.id)).status,'cancelled');
});

test('UI-only checkpoints keep proxy verification without exporting unconsumed traffic',async()=>{
 const f=await fixture([{id:'ui',kind:'foreground',description:'foreground',expected:'app.fixture',requiresMock:false,phase:'after_step',stepIndex:0}]);
 const s=f.sessions.get(f.created.run.id);s.scenario=f.scenario;s.network=f.network as any;s.proxy=f.proxy as any;
 try{
  const result=await f.sessions.checkpoint(f.created.run.id,'ui');
  assert.equal(result.verdict,'passed');assert.equal(f.snapshots(),0);assert.equal(f.verifications(),1);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('dependent UI checkpoints still collect traffic and block when required Mock input is absent',async()=>{
 const f=await fixture([{id:'ui',kind:'foreground',description:'dependent foreground',expected:'app.fixture',requiresMock:true,phase:'after_step',stepIndex:0}],true);
 const s=f.sessions.get(f.created.run.id);s.scenario=f.scenario;s.network=f.network as any;s.proxy=f.proxy as any;
 try{
  const result=await f.sessions.checkpoint(f.created.run.id,'ui');
  assert.equal(f.snapshots(),1);assert.equal(result.verdict,'blocked');assert.match(result.reason,/Mock/);
 }finally{await f.sessions.cancel(f.created.run.id);}
});

test('network checkpoints and required final Mock checks retain their full snapshots',async()=>{
 const f=await fixture([{id:'network',kind:'network_count',description:'outgoing traffic',direction:'request',target:'https://api.fixture/view',operator:'equals',expected:1,requiresMock:false,phase:'after_step',stepIndex:0}],true);
 const s=f.sessions.get(f.created.run.id);s.scenario=f.scenario;s.network=f.network as any;s.proxy=f.proxy as any;
 await f.sessions.checkpoint(f.created.run.id,'network');assert.equal(f.snapshots(),1);
 const run=await f.sessions.finish(f.created.run.id);assert.equal(f.snapshots(),2);
 assert.ok(run.results[0]!.checks.some(check=>check.checkId==='required_input'));
});

test('non-run task state loads only its owned artifacts and preserves existing published fields',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-scoped-state-perf-')));await store.init();
 const service=new Service(store),at='2026-10-02T00:00:00.000Z';
 await store.put('projects','p',ProjectSchema.parse({id:'p',name:'own',appId:'app.fixture'}));
 const task={id:'task',kind:'plan',status:'running',projectId:'p',missionId:'mission',analysisId:'analysis',suiteId:'suite',scenarioIds:['scene','scene'],ownedRunIds:['own'],evidenceRunIds:['evidence','own']};
 await store.put('tasks','task',task);await store.put('tasks','foreign',{id:'foreign',kind:'plan',status:'running'});
 await store.put('missions','mission',{id:'mission',status:'running',activeTaskId:'task'});
 await store.put('analyses','analysis',{id:'analysis',requirements:['preserve me']});
 await store.put('suites','suite',{id:'suite',projectId:'p',createdAt:at,cases:[]});
 await store.put('scenarios','scene',{id:'scene',projectId:'p',createdAt:at,rules:[],data:'preserve me'});
 for(const key of ['own','evidence','foreign'])await store.put('runs',key,{id:key,startedAt:at,results:[]});
 await store.event('task','host_event',{type:'item.completed',item:{type:'mcp_tool_call',tool:'vela_save_suite'}});
 await store.event('own','observation',{id:'frame',screenshot:'owned.png'});
 const global=await service.state();
 const expected={missions:global.missions,analyses:global.analyses,baselines:[],projects:global.projects,suites:global.suites,scenarios:global.scenarios,runs:global.runs.filter(run=>run.id!=='foreign'),tasks:[task],network:null};
 const reads:string[]=[],get=store.get.bind(store),list=store.list.bind(store),events=store.events.bind(store);
 store.get=async(folder,key)=>{assert.notEqual(key,'foreign');reads.push(folder+'/'+key);return get(folder,key);};
 store.list=async folder=>{assert.equal(folder,'baselines','task state must not enumerate unrelated workspace artifacts');return list(folder);};
 store.events=async key=>{assert.ok(['task','own'].includes(key));return events(key);};
 assert.deepEqual(await service.call('state',{_taskId:'task'}),expected);
 assert.equal(reads.filter(key=>key==='scenarios/scene').length,1);assert.equal(reads.filter(key=>key==='runs/own').length,1);
});

test('optional absent task artifacts stay absent without masking malformed owned artifacts',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-scoped-state-missing-')));await store.init();
 const service=new Service(store);
 await store.put('projects','p',ProjectSchema.parse({id:'p',name:'own',appId:'app.fixture'}));
 await store.put('tasks','task',{id:'task',kind:'analyze',status:'running',projectId:'p',analysisId:'not-saved-yet',ownedRunIds:[]});
 const result=await service.call('state',{_taskId:'task'});assert.deepEqual(result.analyses,[]);assert.equal(result.projects.length,1);
 const get=store.get.bind(store);store.get=async(folder,key)=>{if(folder==='analyses')throw new SyntaxError('malformed analysis');return get(folder,key);};
 await assert.rejects(service.call('state',{_taskId:'task'}),/malformed analysis/);
});
