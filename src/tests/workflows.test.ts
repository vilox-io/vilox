import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {Store,id} from '../store.js';import {Workflows,type Workflow} from '../workflows.js';
import {ProjectSchema,SuiteSchema,RuleSchema,type Device} from '../contracts.js';import {parseMockJson} from '../mock-intake.js';
const device:Device={id:'fake',name:'test',platform:'android',kind:'physical',status:'device'};
async function fixture(outcome='passed',unresolved:string[]=[]){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-workflow-')));await store.init();const phases:string[]=[];
 const suite=SuiteSchema.parse({id:'suite',title:'case',projectId:'p',sourceHash:'h',sourceName:'case',createdAt:'now',coverage:[],cases:[{id:'c',title:'c',goal:'show',steps:['show'],unresolved,checks:[{id:'v',kind:'ui_text',description:'show',expected:'wanted'}]}]});await store.put('suites','suite',suite);
 const wf=new Workflows(store,{
  async prepare(input){const t={...input,id:id('task'),status:'pending'};await store.put('tasks',t.id,t);return t;},
  async start(key){const t=await store.get<any>('tasks',key);phases.push(t.kind);await store.put('tasks',key,{...t,status:'completed',suiteIds:t.kind==='plan'?['suite']:[],scenarioIds:t.scenarioIds??[],runIds:t.kind==='run'?['run']:[],verdict:outcome,summary:'checked'});},
  async wait(){},cancel(){},
 });
 const input={project:ProjectSchema.parse({id:'p',name:'test',appId:'app.test'}),device,sourceId:'s',request:'show',rules:[RuleSchema.parse({id:'r',host:'api.test',path:'/x',body:{title:'wanted'}})],generateVariants:false,captureNetwork:false,coldStart:false};
 return{store,wf,input,phases};
}
test('one request prepares immutable mock and executes after planning',async()=>{
 const {store,wf,input,phases}=await fixture();const w=await wf.start(input);await wf.wait(w.id);
 const result=await store.get<Workflow>('workflows',w.id);assert.equal(result.verdict,'passed');assert.deepEqual(phases,['plan','run']);
 const scene=await store.get<any>('scenarios',result.scenarioIds[0]!);assert.deepEqual(scene.caseIds,['c']);assert.deepEqual(scene.rules[0].body,{title:'wanted'});assert.equal(result.captureNetwork,true);assert.equal(result.coldStart,false);
});
test('completed execution with a failed assertion remains failed',async()=>{
 const {store,wf,input}=await fixture('failed');const w=await wf.start(input);await wf.wait(w.id);const r=await store.get<Workflow>('workflows',w.id);assert.equal(r.status,'completed');assert.equal(r.verdict,'failed');
});
test('Harmony one-click execution accepts UI-only cases and rejects network input before creating a workflow',async()=>{
 const {store,wf,input,phases}=await fixture();
 const project=ProjectSchema.parse({...input.project,platform:'harmony',appId:'yylx.danmaku.bili'});
 const selected:Device={...device,platform:'harmony',kind:'simulator'};
 await assert.rejects(wf.start({...input,project,device:selected}),/无网络采集/);
 assert.deepEqual(await store.list('workflows'),[]);
 const w=await wf.start({...input,project,device:selected,rules:[],generateVariants:false,captureNetwork:false});
 await wf.wait(w.id);
 assert.equal((await store.get<Workflow>('workflows',w.id)).verdict,'passed');
 assert.deepEqual(phases,['plan','run']);
});
test('unresolved requirements stop before scenes or devices',async()=>{
 const {store,wf,input,phases}=await fixture('passed',['unknown expected']);const w=await wf.start(input);await wf.wait(w.id);const r=await store.get<Workflow>('workflows',w.id);assert.equal(r.status,'blocked');assert.match(r.summary!,/unknown expected/);assert.deepEqual(phases,['plan']);assert.deepEqual(await store.list('scenarios'),[]);
});
test('raw JSON never guesses endpoint and structured imports reject silently discarded semantics',()=>{
 assert.deepEqual(parseMockJson('{"data":{"title":"x"}}'),{kind:'body',body:{data:{title:'x'}}});
 assert.deepEqual(parseMockJson('{"rules":{"enabled":true}}'),{kind:'body',body:{rules:{enabled:true}}});
 assert.equal(parseMockJson('{"host":"api.test","path":"/x","body":{}}').kind,'rules');
 assert.throws(()=>parseMockJson('{"host":"api.test","path":"/x","body":{},"query":"secret=1"}'));
 assert.throws(()=>parseMockJson('{broken'));
});

test('simultaneous starts on one device cannot create two workflows',async()=>{
 const {wf,input}=await fixture();const results=await Promise.allSettled([wf.start(input),wf.start(input)]);
 assert.equal(results.filter(r=>r.status==='fulfilled').length,1);await wf.close();
});

test('cancellation during planning prevents downstream execution',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-workflow-stop-')));await store.init();
 let unblock!:()=>void;let entered!:()=>void;let calls=0;
 const barrier=new Promise<void>(r=>{unblock=r});const ready=new Promise<void>(r=>{entered=r});
 const wf=new Workflows(store,{async prepare(input){const t={...input,id:'task',status:'pending'};await store.put('tasks','task',t);return t;},async start(){calls++;entered();},async wait(){await barrier},cancel(){unblock();}});
 const project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test'});
 const w=await wf.start({project,sourceId:'s',request:'show',device,rules:[],generateVariants:false,captureNetwork:false,coldStart:false});await ready;
 const result=await wf.cancel(w.id);assert.equal(result.status,'cancelled');assert.equal(result.verdict,'blocked');assert.equal(calls,1);assert.deepEqual(result.runIds,[]);
});

test('a frozen suite can execute without asking a model to rewrite it',async()=>{
 const {store,wf,input,phases}=await fixture();const original=await store.get('suites','suite');
 const w=await wf.start({...input,suiteId:'suite'});await wf.wait(w.id);
 assert.deepEqual(phases,['run']);assert.deepEqual(await store.get('suites','suite'),original);
});
