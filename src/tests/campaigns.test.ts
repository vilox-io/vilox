import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {Campaigns,type CampaignLaneInput,type Campaign} from '../campaigns.js';
import {Store,id} from '../store.js';import {ProjectSchema,SuiteSchema,RuleSchema,type Device} from '../contracts.js';
import type {Workflows,Workflow} from '../workflows.js';
import {Service} from '../service.js';

const android=(id:string):Device=>({id,name:id,platform:'android',kind:'physical',status:'device'});
const iphone:Device={id:'iphone',name:'iPhone',platform:'ios',kind:'simulator',status:'booted'};
async function fixture(count=25,outcome:'passed'|'failed'='passed'){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-campaign-')));await store.init();
 const project=ProjectSchema.parse({id:'android-project',name:'Android',appId:'app.test',platform:'android'});
 const ios=ProjectSchema.parse({id:'ios-project',name:'iOS',appId:'app.test',platform:'ios'});
 await store.put('projects',project.id,project);await store.put('projects',ios.id,ios);
 await store.put('sources','source',{hash:'hash',topics:[{id:'topic'}]});
 const cases=Array.from({length:count},(_,i)=>({id:`case-${i}`,title:`case ${i}`,goal:'show',steps:['open'],checks:[{id:'check',kind:'ui_text' as const,description:'show',expected:'ad'}],sourceIds:['topic'],resourceKeys:[],resourceBasis:'isolated read-only card observation'}));
 const suite=SuiteSchema.parse({id:'suite',title:'Regression',projectId:project.id,sourceHash:'hash',sourceName:'source',createdAt:'now',cases,coverage:[{sourceId:'topic',caseIds:cases.map(c=>c.id),disposition:'covered',reason:'test cases'}]});
 await store.put('suites',suite.id,suite);
 let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve});
 const started:string[]=[];
 const workflows={
  async start(input:{suiteId?:string;device:Device}){const key=id('workflow');started.push(input.device.id);const w={id:key,status:'running',suiteIds:[input.suiteId],verdict:'inconclusive'};await store.put('workflows',key,w);return w;},
  async wait(key:string){await gate;const w=await store.get<Workflow>('workflows',key);await store.put('workflows',key,{...w,status:'completed',verdict:outcome});},
  async cancel(){release();},
 } as unknown as Workflows;
 const campaigns=new Campaigns(store,workflows,async()=>[android('a1'),android('a2'),android('a3'),android('a4'),iphone,{id:'h1',name:'Harmony',platform:'harmony',kind:'physical',status:'connected'}]);
 const regression:CampaignLaneInput={kind:'android_regression',projectId:project.id,sourceId:'source',request:'full regression',devices:[android('a1'),android('a2'),android('a3')],suiteIds:[suite.id],expectedCaseIds:cases.map(c=>c.id)};
 const daily:CampaignLaneInput={kind:'daily_mock',projectId:project.id,sourceId:'source',request:'daily mock',device:android('a4'),suiteIds:[suite.id],rules:[RuleSchema.parse({id:'daily',host:'api.test',path:'/feed',body:{ad_info:{title:'test'}}})]};
 return{store,campaigns,regression,daily,started,release};
}

test('three Android devices shard one regression while a fourth executes daily Mock',async()=>{
 const f=await fixture(60);const campaign=await f.campaigns.start([f.regression,f.daily]);
 for(let i=0;i<100&&f.started.length<4;i++)await new Promise(resolve=>setTimeout(resolve,5));
 assert.deepEqual(new Set(f.started),new Set(['a1','a2','a3','a4']));
 f.release();await f.campaigns.wait(campaign.id);
 const result=await f.store.get<Campaign>('campaigns',campaign.id);
 assert.equal(result.status,'completed');assert.equal(result.verdict,'passed');
 assert.equal(result.lanes[0]!.batchSuiteIds.length,3);assert.equal(result.lanes[0]!.completedCaseIds.length,60);
 assert.equal(result.lanes[0]!.workflowIds.length,3);assert.deepEqual(result.lanes[0]!.workers.map(w=>w.completedCaseIds.length),[24,24,12]);
});

test('cases without an isolation basis stay exclusive even with three phones',async()=>{
 const f=await fixture(60);const suite=await f.store.get<any>('suites','suite');
 for(const c of suite.cases){delete c.resourceKeys;delete c.resourceBasis;}
 await f.store.put('suites','suite',suite);
 const campaign=await f.campaigns.start([f.regression]);
 for(let i=0;i<100&&f.started.length<1;i++)await new Promise(resolve=>setTimeout(resolve,5));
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
