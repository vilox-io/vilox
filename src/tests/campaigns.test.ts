import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {Campaigns,type CampaignLaneInput,type Campaign} from '../campaigns.js';
import {Store,id} from '../store.js';import {ProjectSchema,SuiteSchema,RuleSchema,type Device} from '../contracts.js';
import type {Workflows,Workflow} from '../workflows.js';
import {Service} from '../service.js';

const android=(id:string):Device=>({id,name:id,platform:'android',kind:'physical',status:'device'});
const iphone:Device={id:'iphone',name:'iPhone',platform:'ios',kind:'simulator',status:'booted'};
async function fixture(count=25,outcome:'passed'|'failed'='passed',iosReady=false){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-campaign-')));await store.init();
 const project=ProjectSchema.parse({id:'android-project',name:'Android',appId:'app.test',platform:'android'});
 const ios=ProjectSchema.parse({id:'ios-project',name:'iOS',appId:'app.test',platform:'ios'});
 await store.put('projects',project.id,project);await store.put('projects',ios.id,ios);
 await store.put('sources','source',{hash:'hash',topics:[{id:'topic'}]});
 const cases=Array.from({length:count},(_,i)=>({id:`case-${i}`,title:`case ${i}`,goal:'show',steps:['open'],checks:[{id:'check',kind:'ui_text' as const,description:'show',expected:'ad'}],sourceIds:['topic'],resourceKeys:[],resourceBasis:'isolated read-only card observation'}));
 const suite=SuiteSchema.parse({id:'suite',title:'Regression',projectId:project.id,sourceHash:'hash',sourceName:'source',createdAt:'now',cases,coverage:[{sourceId:'topic',caseIds:cases.map(c=>c.id),disposition:'covered',reason:'test cases'}]});
 await store.put('suites',suite.id,suite);
 let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve});
 const started:string[]=[],startWaiters:{count:number;resolve:()=>void}[]=[];
 const waitForStarted=(count:number)=>started.length>=count?Promise.resolve():new Promise<void>(resolve=>startWaiters.push({count,resolve}));
 const workflows={
  async start(input:any){const key=id('workflow'),taskId=id('task');started.push(input.device.id);for(const waiter of [...startWaiters])if(started.length>=waiter.count){waiter.resolve();startWaiters.splice(startWaiters.indexOf(waiter),1);}const w={id:key,status:'running',stage:'executing',projectId:input.project.id,sourceId:input.sourceId,request:input.request,preparedSuiteId:input.suiteId,preparedScenarioIds:input.scenarioIds,executionPackageId:input.executionPackageId,queueJobId:input.queueJobId,device:input.device,rules:[],generateVariants:false,captureNetwork:input.captureNetwork,coldStart:true,verdict:'inconclusive',taskIds:[taskId],suiteIds:[input.suiteId],scenarioIds:[...input.scenarioIds],runIds:[]};await store.put('workflows',key,w);return w;},
  async wait(key:string){
   await gate;
   const w=await store.get<any>('workflows',key),suite=await store.get<any>('suites',w.suiteIds[0]),taskId=w.taskIds[0],scenarioIds=w.scenarioIds.length?w.scenarioIds:[null],runIds:string[]=[];
   for(const testCase of suite.cases)for(const scenarioId of scenarioIds){
    const runId=id('run');runIds.push(runId);
    const scenario=scenarioId?await store.get('scenarios',scenarioId):undefined;
    await store.put('runs',runId,{id:runId,projectId:suite.projectId,suiteId:suite.id,device:w.device,startedAt:new Date().toISOString(),status:'completed',verdict:outcome,results:[{caseId:testCase.id,scenarioId,status:'completed',verdict:outcome,checks:testCase.checks.map((check:any)=>({checkId:check.id,verdict:outcome}))}]});
    await store.put(`runs/${runId}`,'contract',{project:await store.get('projects',suite.projectId),case:testCase,scenario,checks:testCase.checks,executionMode:'host-driven'});
   }
   await store.put('tasks',taskId,{id:taskId,kind:'run',queueJobId:w.queueJobId,projectId:w.projectId,sourceId:w.sourceId,suiteId:suite.id,executionPackageId:w.executionPackageId,scenarioIds:w.scenarioIds,device:w.device,status:'completed',ownedRunIds:runIds,runIds});
   await store.put('workflows',key,{...w,status:'completed',stage:'finished',verdict:outcome,runIds});
  },
  async cancel(){release();},
 } as unknown as Workflows;
 let connected:Device[]=[android('a1'),android('a2'),android('a3'),android('a4'),{...iphone,status:iosReady?'device':'booted'},{id:'h1',name:'Harmony',platform:'harmony',kind:'physical',status:'connected'}];
 const campaigns=new Campaigns(store,workflows,async()=>connected);
 const regression:CampaignLaneInput={kind:'android_regression',projectId:project.id,sourceId:'source',request:'full regression',devices:[android('a1'),android('a2'),android('a3')],suiteIds:[suite.id],expectedCaseIds:cases.map(c=>c.id)};
 const daily:CampaignLaneInput={kind:'daily_mock',projectId:project.id,sourceId:'source',request:'daily mock',device:android('a4'),suiteIds:[suite.id],rules:[RuleSchema.parse({id:'daily',host:'api.test',path:'/feed',body:{ad_info:{title:'test'}}})]};
 return{store,campaigns,regression,daily,started,release,waitForStarted,setConnected:(devices:Device[])=>{connected=devices;}};
}

test('three Android devices shard one regression while a fourth executes daily Mock',async()=>{
 const f=await fixture(60);const campaign=await f.campaigns.start([f.regression,f.daily]);
 await f.waitForStarted(4);
 assert.deepEqual(new Set(f.started),new Set(['a1','a2','a3','a4']));
 f.release();await f.campaigns.wait(campaign.id);
 const result=await f.store.get<Campaign>('campaigns',campaign.id);
 assert.equal(result.status,'completed');assert.equal(result.verdict,'passed');
 assert.equal(result.lanes[0]!.batchSuiteIds.length,60);assert.equal(result.lanes[0]!.completedCaseIds.length,60);
 assert.equal(result.lanes[0]!.workflowIds.length,60);assert.deepEqual(result.lanes[0]!.workers.map(w=>w.completedCaseIds.length),[20,20,20]);
});

test('cases without an isolation basis stay exclusive even with three phones',async()=>{
 const f=await fixture(60);const suite=await f.store.get<any>('suites','suite');
 for(const c of suite.cases){delete c.resourceKeys;delete c.resourceBasis;}
 await f.store.put('suites','suite',suite);
 const campaign=await f.campaigns.start([f.regression]);
 await f.waitForStarted(1);
 await new Promise(resolve=>setTimeout(resolve,20));
 assert.equal(f.started.length,1);
 f.release();await f.campaigns.wait(campaign.id);
 const result=await f.store.get<Campaign>('campaigns',campaign.id);
 assert.equal(result.status,'completed');assert.equal(result.lanes[0]!.completedCaseIds.length,60);
});

test('iOS slot remains explicit and Android failure survives a partial campaign',async()=>{
 const f=await fixture(1,'failed');const ios:CampaignLaneInput={kind:'ios_regression',projectId:'ios-project',sourceId:'source',request:'iOS regression',device:iphone,suiteIds:['ios-suite'],expectedCaseIds:['ios-case']};
 const source=await f.store.get<any>('sources','source');
 await f.store.put('suites','ios-suite',SuiteSchema.parse({id:'ios-suite',title:'iOS',projectId:'ios-project',sourceHash:source.hash,sourceName:'source',createdAt:'now',cases:[{id:'ios-case',title:'case',goal:'show',steps:['open'],checks:[{id:'check',kind:'ui_text',description:'show',expected:'ad'}],sourceIds:['topic']}],coverage:[{sourceId:'topic',caseIds:['ios-case'],disposition:'covered',reason:'case'}]}));
 const campaign=await f.campaigns.start([f.regression,ios]);f.release();await f.campaigns.wait(campaign.id);
 const result=await f.store.get<Campaign>('campaigns',campaign.id);
 assert.equal(result.status,'partial');assert.equal(result.verdict,'failed');
 assert.equal(result.lanes[1]!.status,'waiting_driver');assert.equal(result.lanes[1]!.completedCaseIds.length,0);
});

test('duplicate device or incomplete frozen scope is rejected before any workflow starts',async()=>{
 const f=await fixture(1);
 await assert.rejects(f.campaigns.start([f.regression,{...f.daily,device:android('a1')}]),/同一设备/);
 await assert.rejects(f.campaigns.start([{...f.regression,expectedCaseIds:[]}]),/冻结用例清单/);
 assert.deepEqual(f.started,[]);assert.deepEqual(await f.store.list('campaigns'),[]);
});

test('queue recovery leaves archived terminal campaigns byte-for-byte equivalent and only blocks interrupted legacy work',async()=>{
 const f=await fixture(1),archived=[
  {id:'archived-passed',status:'completed',verdict:'passed',lanes:[{kind:'android_regression',status:'completed',verdict:'passed',completedCaseIds:['case-0'],endedAt:'old'}]},
  {id:'archived-failed',status:'partial',verdict:'failed',lanes:[{kind:'android_regression',status:'partial',verdict:'failed',completedCaseIds:['case-0'],summary:'known failure',endedAt:'old'}]},
  {id:'archived-blocked',status:'blocked',verdict:'blocked',lanes:[{kind:'android_regression',status:'blocked',verdict:'blocked',summary:'old blocker',endedAt:'old'}]},
  {id:'archived-cancelled',status:'cancelled',verdict:'blocked',lanes:[{kind:'android_regression',status:'cancelled',verdict:'blocked',completedCaseIds:[],endedAt:'old'}]},
 ].map(c=>({createdAt:'old',ownerPid:1,...c}));
 for(const campaign of archived)await f.store.put('campaigns',campaign.id,campaign);
 const interrupted={id:'legacy-running',createdAt:'old',ownerPid:1,status:'running',verdict:'failed',lanes:[{kind:'android_regression',status:'running',verdict:'failed',completedCaseIds:['case-0'],summary:'known failure'}]};
 await f.store.put('campaigns',interrupted.id,interrupted);
 await f.campaigns.recover();
 for(const campaign of archived)assert.deepEqual(await f.store.get('campaigns',campaign.id),campaign);
 const recovered=await f.store.get<any>('campaigns',interrupted.id);assert.equal(recovered.status,'blocked');assert.equal(recovered.verdict,'failed');assert.equal(recovered.lanes[0].status,'blocked');assert.equal(recovered.lanes[0].verdict,'failed');assert.deepEqual(recovered.lanes[0].completedCaseIds,['case-0']);
 await f.campaigns.close();
});

test('campaign lifecycle remains queued or running while scope is pending and cancellations never imply completion',async()=>{
 const f=await fixture(2);f.setConnected([]);
 const campaign=await f.campaigns.start([{...f.regression,devices:[android('a1')]}]),jobs=await f.campaigns.queue.list();
 assert.equal(jobs.length,2);
 // This reducer test edits persisted jobs directly; stop the worker before injecting states.
 await f.campaigns.queue.close();
 const first={...jobs[0]!,status:'completed' as const,completedCaseIds:['case-0'],verdict:'failed',summary:'known failed verdict'};
 const second=jobs[1]!;await f.store.put('queue-jobs',first.id,first);
 let saved=await f.store.get<Campaign>('campaigns',campaign.id);saved.endedAt='obsolete';saved.lanes[0]!.endedAt='obsolete';await f.store.put('campaigns',campaign.id,saved);
 await (f.campaigns as any).refreshCampaign(campaign.id);
 let current=await f.store.get<Campaign>('campaigns',campaign.id);
 assert.equal(current.status,'queued');assert.equal(current.verdict,'failed');assert.equal(current.lanes[0]!.status,'queued');assert.equal(current.lanes[0]!.verdict,'failed');assert.equal(current.endedAt,undefined);assert.equal(current.lanes[0]!.endedAt,undefined);
 await f.store.put('queue-jobs',second.id,{...second,status:'running',device:android('a1')});await (f.campaigns as any).refreshCampaign(campaign.id);
 current=await f.store.get<Campaign>('campaigns',campaign.id);assert.equal(current.status,'running');assert.equal(current.verdict,'failed');assert.equal(current.lanes[0]!.status,'running');assert.equal(current.lanes[0]!.verdict,'failed');assert.equal(current.lanes[0]!.endedAt,undefined);
 await f.store.put('queue-jobs',second.id,{...second,status:'cancelled',waitReason:'cancelled'});await (f.campaigns as any).refreshCampaign(campaign.id);
 current=await f.store.get<Campaign>('campaigns',campaign.id);assert.equal(current.status,'partial');assert.equal(current.lanes[0]!.status,'partial');assert.deepEqual(current.lanes[0]!.completedCaseIds,['case-0']);assert.equal(current.lanes[0]!.verdict,'failed');assert.ok(current.lanes[0]!.summary?.includes('1 项已取消并保留为未执行'));assert.ok(current.endedAt);assert.ok(current.lanes[0]!.endedAt);
 await f.campaigns.close();
});

test('Harmony has an independent reserved slot without claiming execution',async()=>{
 const f=await fixture(1);
 const project=ProjectSchema.parse({id:'harmony-project',name:'Harmony',appId:'app.test',platform:'harmony'});
 await f.store.put('projects',project.id,project);
 await f.store.put('suites','harmony-suite',SuiteSchema.parse({id:'harmony-suite',title:'Harmony',projectId:project.id,sourceHash:'hash',sourceName:'source',createdAt:'now',cases:[{id:'h-case',title:'case',goal:'show',steps:['open'],checks:[{id:'check',kind:'ui_text',description:'show',expected:'ad'}],sourceIds:['topic']}],coverage:[{sourceId:'topic',caseIds:['h-case'],disposition:'covered',reason:'case'}]}));
 const lane:CampaignLaneInput={kind:'harmony_regression',projectId:project.id,sourceId:'source',request:'Harmony regression',suiteIds:['harmony-suite'],expectedCaseIds:['h-case'],device:{id:'h1',name:'Harmony',platform:'harmony',kind:'physical',status:'connected'}};
 const campaign=await f.campaigns.start([lane]);await f.campaigns.wait(campaign.id);
 const result=await f.store.get<Campaign>('campaigns',campaign.id);
 assert.equal(result.status,'partial');assert.equal(result.lanes[0]!.status,'waiting_driver');assert.equal(result.lanes[0]!.verdict,'inconclusive');
 assert.deepEqual(f.started,[]);
});

test('generated regression data requires platform field evidence before any device task',async()=>{
 const f=await fixture(1);const suite=await f.store.get<any>('suites','suite');
 suite.cases[0].design={category:'boundary',basis:'requirement',rationale:'source',dataStrategy:'generated',dataGoal:'vary title',evidenceIds:[]};
 await f.store.put('suites','suite',suite);
 const withRule={...f.regression,rules:[RuleSchema.parse({id:'r',host:'api.test',path:'/feed',body:{title:'x'}})]};
 await assert.rejects(f.campaigns.start([withRule]),/字段消费映射/);
 assert.deepEqual(f.started,[]);
});

test('daily mock cannot apply a saved scenario to unbound cases',async()=>{
 const f=await fixture(2);
 await f.store.put('scenarios','single',{id:'single',projectId:'android-project',caseIds:['case-0'],rules:f.daily.rules});
 await assert.rejects(f.campaigns.start([{...f.daily,scenarioId:'single'}]),/恰好绑定/);
 assert.deepEqual(f.started,[]);
});

test('an existing Android project cannot be relabeled iOS',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-platform-')));const service=new Service(store);await service.init();
 await service.call('project.save',{id:'p',name:'App',appId:'app.test',platform:'android'});
 await assert.rejects(service.call('project.save',{id:'p',name:'App',appId:'app.test',platform:'ios'}),/独立项目/);
 assert.equal((await store.get<any>('projects','p')).platform,'android');await service.close();
});

 test('ready iOS simulator executes UI-only regression without pretending network is supported',async()=>{
 const f=await fixture(1,'passed',true);
 const original=await f.store.get<any>('suites','suite');const suite={...original,id:'ios-ready-suite',projectId:'ios-project'};await f.store.put('suites',suite.id,suite);
 const lane:CampaignLaneInput={kind:'ios_regression',projectId:'ios-project',sourceId:'source',request:'UI only',device:{...iphone,status:'device'},suiteIds:[suite.id],expectedCaseIds:['case-0']};
 const started=await f.campaigns.start([lane]);f.release();await f.campaigns.wait(started.id);const completed=await f.store.get<Campaign>('campaigns',started.id);assert.equal(completed.status,'completed');assert.equal(completed.lanes[0]!.captureNetwork,false);
 });
