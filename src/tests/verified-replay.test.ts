import test from 'node:test';import assert from 'node:assert/strict';import {mkdtemp} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {Store,digest} from '../store.js';import {ProjectSchema,SuiteSchema} from '../contracts.js';import {freezeExecution} from '../execution-package.js';import {seedVersionWork} from './support/selected-build-fixtures.js';import {recordReplay,runReplay,replayOutcome,canReplanUnstartedReplay} from '../verified-replay.js';
async function fixture(){const s=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-replay-')));await s.init();const p=ProjectSchema.parse({id:'p',name:'p',appId:'tv.danmaku.bili'});await s.put('projects','p',p);const source={name:'req',hash:'h',topics:[{id:'r',text:'show title'}],images:{}};await s.put('sources','s',source);const suite=SuiteSchema.parse({id:'suite',projectId:'p',title:'t',sourceHash:'h',sourceName:'req',createdAt:'now',coverage:[{sourceId:'r',caseIds:['c'],reason:'r'}],cases:[{id:'c',title:'title',goal:'show title',steps:['show'],checks:[{id:'check',kind:'ui_text',description:'show',expected:'title',phase:'after_step',stepIndex:0}],sourceIds:['r']}]});await s.put('suites',suite.id,suite);const pkg=await freezeExecution(s,p,'s',suite,[],false,false);const contract={project:p,case:suite.cases[0],checks:suite.cases[0]!.checks};await s.put('runs/r','contract',contract);await s.put('runs','r',{id:'r',projectId:'p',suiteId:suite.id,caseId:'c',status:'completed',verdict:'passed',results:[],contractHash:digest(contract)});await s.put('tasks','t',{id:'t',projectId:'p',kind:'run',executionPackageId:pkg.id,ownedRunIds:['r']});return s}
test('successful batches retain their checks once despite final check events being re-emitted',async()=>{const s=await fixture();await s.event('r','batch_started',{steps:[{type:'tap',selector:{text:'button'}},{type:'check',checkId:'check'}]});await s.event('r','check',{checkId:'check',verdict:'passed'});await s.event('r','batch_completed',{completedSteps:2});await s.event('r','check',{checkId:'check',verdict:'passed'});const r=await recordReplay(s,'r');assert.equal(r.steps.length,2);assert.equal(r.steps[0].selector.text,'button');assert.equal(r.allowAccountActions,false)});
test('raw coordinates and uncertain operations never become an unattended replay',async()=>{const s=await fixture();await s.event('r','action',{status:'dispatched',action:{type:'tap_point',observationId:'old',x:.5,y:.5}});await assert.rejects(recordReplay(s,'r'),/重新规划/)});

test('paused replay records an absolute cursor and preserves failed-resolution diagnostics without replaying mutations',async()=>{
 const s=await fixture();
 const steps=Array.from({length:12},()=>({type:'observe',screenshot:false}));
 await s.event('r','batch_started',{steps});await s.event('r','batch_completed',{completedSteps:12});
 await s.event('r','batch_started',{steps:[{type:'back'},{type:'wait_for',selector:{text:'home'},timeoutMs:100}]});await s.event('r','batch_completed',{completedSteps:2});
 const replay=await recordReplay(s,'r'),calls:string[]=[];
 const failure={code:'TARGET_NOT_READY',dispatched:false,diagnostic:{reason:'not_found',observationId:'fresh'}};
 const sessions={create:async()=>{const run={...await s.get<any>('runs','r'),id:'new',status:'running',verdict:'inconclusive'};await s.put('runs','new',run);await s.put('runs/new','contract',await s.get('runs/r','contract'));return{run}},batch:async()=>{calls.push('batch');return calls.length===1?{status:'completed',completedSteps:12}:{status:'paused',completedSteps:1,reason:'home missing',failure,observation:{id:'fresh'}}},cancel:async(_id:string,reason:string)=>{calls.push('cancel');assert.match(reason,/home missing/);await s.put('runs','new',{...await s.get<any>('runs','new'),status:'cancelled',verdict:'blocked'})},finish:async()=>{throw Error('must not finish a paused replay')}};
 const run=await runReplay(s,sessions as any,replay.id,{id:'emulator-test',platform:'android',name:'test',kind:'simulator',status:'device'});
 assert.equal(run.verdict,'blocked');assert.deepEqual(calls,['batch','batch','cancel']);
 const event=(await s.events('new')).find(e=>e.type==='replay_paused');assert.ok(event);
 assert.deepEqual(event.data,{replayId:replay.id,sourceRunId:'r',batchOffset:12,completedSteps:13,totalSteps:14,reason:'home missing',failure,observationId:'fresh'});
});

test('public replay cannot take a device reserved during a workbench handoff',async()=>{
 const {Service}=await import('../service.js');const s=await fixture(),service=new Service(s);
 const checked:string[]=[];service.works.reserved=(deviceId,owner)=>{checked.push(deviceId);assert.equal(owner,undefined);return deviceId==='reserved-simulator'};
 let created=false;service.sessions.create=async()=>{created=true;throw Error('must not reach device session')};
 try{
  await assert.rejects(service.call('replay.run',{id:'unused',device:{id:'reserved-simulator',platform:'android',kind:'simulator',name:'reserved',status:'device'},authorizeTaskTools:true}),/设备正在交接/);
  assert.deepEqual(checked,['reserved-simulator']);assert.equal(created,false);
  assert.deepEqual(await s.list('verified-replays'),[]);
 }finally{await service.close()}
});

test('fast regression separates a completed assertion failure from blocked and cancelled execution',()=>{
 const passed={status:'completed',verdict:'passed'} as const,failed={status:'completed',verdict:'failed'} as const;
 assert.equal(replayOutcome([passed],1,false).verdict,'passed');
 assert.equal(replayOutcome([failed],1,false).status,'completed');
 assert.equal(replayOutcome([failed],1,false).verdict,'failed');
 const blocked=replayOutcome([{status:'cancelled',verdict:'blocked',error:'starting page missing'}],1,false);
 assert.equal(blocked.status,'blocked');assert.equal(blocked.verdict,'inconclusive');assert.match(blocked.summary,/starting page missing/);
 assert.equal(replayOutcome([passed],2,false).status,'blocked');
 assert.equal(replayOutcome([],0,false).status,'blocked');
 assert.equal(replayOutcome([passed],1,true).status,'cancelled');
 assert.equal(replayOutcome([passed],1,true).verdict,'inconclusive');
 assert.equal(replayOutcome([failed],2,true).verdict,'failed');
});

test('planner handoff requires proven zero actions, a failed initial resolution and successful cleanup',()=>{
 const run={status:'cancelled',verdict:'blocked',cleanup:{status:'complete'}} as any;
 const event={id:'e',at:'now',type:'replay_paused',data:{completedSteps:0,batchOffset:0,failure:{code:'TARGET_NOT_READY',dispatched:false}}};
 assert.equal(canReplanUnstartedReplay(run,[event]),true);
 for(const type of ['action','action_intent','action_error'])assert.equal(canReplanUnstartedReplay(run,[{...event,type},event]),false);
 for(const data of [{...event.data,completedSteps:1},{...event.data,batchOffset:12},{...event.data,failure:undefined},{...event.data,failure:{code:'TARGET_NOT_READY',dispatched:true}}])assert.equal(canReplanUnstartedReplay(run,[{...event,data}]),false);
 assert.equal(canReplanUnstartedReplay({...run,cleanup:{status:'failed'}},[event]),false);
 assert.equal(canReplanUnstartedReplay({...run,verdict:'failed'},[event]),false);
 assert.equal(canReplanUnstartedReplay(run,[]),false);
 assert.equal(canReplanUnstartedReplay(run,[event,event]),false);
});

test('version regression hands an untouched blocked first replay to the frozen mission once',async()=>{
 const {VersionRuns}=await import('../version-runs.js');const s=await fixture();await seedVersionWork(s,'w','p');
 const original=await s.get<any>('runs','r');original.results=[];await s.put('runs','r',original);
 await s.event('r','batch_started',{steps:[{type:'tap',selector:{text:'home'}}]});await s.event('r','batch_completed',{completedSteps:1});
 const task=await s.get<any>('tasks','t'),device={id:'sim',platform:'android',kind:'simulator',status:'device',name:'test'};
 const mission={id:'reference',projectId:'p',executionPackageId:task.executionPackageId,runIds:['r'],device,status:'completed',gaps:[],timeline:[],taskIds:[]};await s.put('missions','reference',mission);
 let handoffs=0,batches=0;
 const missions={replay:async(key:string,selected:any,options:any)=>{handoffs++;assert.equal(key,'reference');assert.equal(selected.id,'sim');assert.deepEqual(options.caseIds,['c']);assert.equal(options.allowAccountActions,false);const child={...mission,id:'child',runIds:[]};await s.put('missions','child',child);return child},wait:async()=>{},cancel:async()=>{}};
 const sessions={create:async()=>{const run={...original,id:'candidate',status:'running',verdict:'inconclusive'};await s.put('runs','candidate',run);await s.put('runs/candidate','contract',await s.get('runs/r','contract'));return{run}},batch:async()=>{batches++;return{status:'paused',completedSteps:0,reason:'home absent',failure:{code:'TARGET_NOT_READY',dispatched:false},observation:{id:'fresh'}}},cancel:async()=>{await s.put('runs','candidate',{...original,id:'candidate',status:'cancelled',verdict:'blocked',cleanup:{status:'complete'},error:'home absent'})}};
 const versions=new VersionRuns(s,missions as any,sessions as any);
 try{const started=await versions.start({workId:'w',referenceMissionId:'reference',devices:[device]});await versions.wait(started.id);assert.equal(handoffs,1);assert.equal(batches,1);const result=await s.get<any>('version-runs',started.id);assert.equal(result.missionIds.length,2);assert.notEqual(result.verdict,'passed');assert.ok((await s.events('candidate')).some(e=>e.type==='replay_handoff'));}finally{await versions.close()}
});

test('replay validates every saved chunk before creating a session or dispatching actions',async()=>{
 for(const tail of [{type:'invented'},{type:'check',checkId:'foreign'}]){
  const store=await fixture();await store.event('r','batch_started',{steps:[{type:'observe',screenshot:false}]});await store.event('r','batch_completed',{completedSteps:1});
  const replay=await recordReplay(store,'r');
  const {id,hash,createdAt,...value}=replay;
  const changed={...value,steps:[...Array.from({length:12},()=>({type:'back'})),tail]};
  await store.put('verified-replays',id,{...changed,id,createdAt,hash:digest(changed)});
  let creates=0;
  await assert.rejects(runReplay(store,{create:async()=>{creates++;throw Error('unexpected session')}} as any,id,{id:'emulator-test',name:'test',platform:'android',kind:'simulator',status:'device'}));
  assert.equal(creates,0);
 }
});

test('a passed run cannot promote incomplete or contradictory batch receipts into replay',async()=>{
 for(const completedSteps of [undefined,0,1,3,'2']){
  const store=await fixture();
  await store.event('r','batch_started',{steps:[{type:'tap',selector:{text:'button'}},{type:'check',checkId:'check'}]});
  await store.event('r','batch_completed',{completedSteps});
  await assert.rejects(recordReplay(store,'r'),/完成步数与记录不一致/);
  assert.deepEqual(await store.list('verified-replays'),[]);
 }
});


test('same-session visual anchors are never saved as cross-run replay instructions',async()=>{
 const s=await fixture();const steps=[{type:'tap_visual',anchorId:'anchor-old'},{type:'wait_for_visual',anchorId:'anchor-next'}];
 await s.event('r','batch_started',{steps});await s.event('r','batch_completed',{completedSteps:2});
 await assert.rejects(recordReplay(s,'r'),/视觉锚点仅在原会话/);
 assert.deepEqual(await s.list('verified-replays'),[]);
});
