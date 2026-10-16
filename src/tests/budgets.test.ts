import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm,writeFile,readFile} from 'node:fs/promises';
import path from 'node:path';import os from 'node:os';import {pathToFileURL} from 'node:url';
import {setTimeout as pause} from 'node:timers/promises';
import {ExplorationCoordinator,RunCoordinator,RunSpecSchema,ProjectSchema,TestPlanSchema,WrightCorePolicy,runConfig,type Observation,type TestPlan,type StepAction,type WrightModel} from '@vilox/wright';
import {DeviceBusyError,type Device,type Driver,type DeviceAllocator,type DeviceSession} from '@vilox/device/integration';
import {Store} from '../store.js';import {Service} from '../service.js';
import {RunInputSchema} from '../run-input.js';
const device:Device={id:'budget-device',name:'Budget fixture',platform:'android',kind:'simulator',status:'device'};
const project=ProjectSchema.parse({id:'budget',name:'Budget',appId:'dev.budget',platform:'android',updatedAt:new Date().toISOString()});
function deferred(){let resolve!:()=>void;return{promise:new Promise<void>(yes=>{resolve=yes;}),resolve:()=>resolve()};}
class BudgetDriver implements Driver{
 readonly device=device;sequence=0;launches=0;closes=0;actions=0;identities=0;observations=0;
 prepareGate?:Promise<void>;observeGate?:Promise<void>;closeGate?:Promise<void>;prepareDelay=0;closeDelay=0;
 async prepare(){if(this.prepareDelay)await pause(this.prepareDelay);await this.prepareGate;}
 async appIdentity(){this.identities++;return{appId:project.appId};}
 async launch(){this.launches++;}
 async observe():Promise<Observation>{this.observations++;await this.observeGate;return{id:'frame_'+ ++this.sequence,deviceId:device.id,appId:project.appId,at:new Date().toISOString(),width:100,height:100,tree:'{}',treeComplete:true,elements:[{id:'label',text:'Ready',description:'',resourceId:'ready',className:'Text',visible:true,enabled:true,clickable:false,bounds:[0,0,50,50]}]};}
 async act(){this.actions++;}
 async close(){this.closes++;await this.closeGate;if(this.closeDelay)await pause(this.closeDelay);}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
async function fixture(){const root=await mkdtemp(path.join(os.tmpdir(),'vilox-budgets-')),store=new Store(root);await store.init();const driver=new BudgetDriver();let held=false,releases=0;const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async()=>{if(held)throw new DeviceBusyError('held');held=true;return async()=>{held=false;releases++;};}};return{root,store,driver,allocator,held:()=>held,releases:()=>releases,close:async()=>{store.close();await rm(root,{recursive:true,force:true});}};}
function plan(actions:StepAction[]):TestPlan{return TestPlanSchema.parse({id:'plan',requestId:'request',projectId:project.id,project:{appId:project.appId,platform:'android'},title:'Budget cases',sourceHash:'b'.repeat(64),createdAt:new Date().toISOString(),cases:actions.map((action,i)=>({id:'case_'+i,title:'Case '+i,goal:'Ready',steps:[{id:'step',title:'Step',action}],checks:[{id:'ready',kind:'foreground',description:'App foreground',expected:project.appId}]}))});}
function spec(p:TestPlan,options:Record<string,unknown>={}){return RunSpecSchema.parse({id:'run_'+crypto.randomUUID(),projectId:project.id,planId:p.id,caseIds:p.cases.map(c=>c.id),deviceId:device.id,platform:'android',appId:project.appId,caseTimeoutMs:1000,caseMaxActions:1,createdAt:new Date().toISOString(),...options});}

await test('budget ownership uses only the current case/suite/phase field names',async()=>{
 assert.equal(ProjectSchema.safeParse({...project,maxActions:1}).success,false);assert.equal(ProjectSchema.safeParse({...project,timeoutSeconds:1}).success,false);
 const p=plan([{type:'wait',milliseconds:1}]),current=spec(p);assert.equal(RunSpecSchema.safeParse({...current,timeoutMs:1000}).success,false);assert.equal(RunSpecSchema.safeParse({...current,maxActions:1}).success,false);
 assert.equal(RunInputSchema.safeParse({planId:p.id,deviceId:device.id,timeoutMs:1000}).success,false);assert.equal(RunInputSchema.safeParse({planId:p.id,deviceId:device.id,maxActions:1}).success,false);
 const {ViloxConfigSchema}=await import('../../packages/wright/dist/authoring/config.js');assert.equal(ViloxConfigSchema.safeParse({timeoutMs:1000,targets:[{name:'one',project:{id:'one',name:'One',platform:'android',appId:'dev.budget'}}]}).success,false);
});

await test('a timed-out case does not consume the next case budget, and setup/cleanup have their own clocks',async()=>{
 const f=await fixture();try{
  f.driver.prepareDelay=1100;f.driver.closeDelay=100;
  const p=plan([{type:'wait',milliseconds:1500},{type:'wait',milliseconds:200}]);
  const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:f.allocator}).run(spec(p,{setupTimeoutMs:3000,cleanupTimeoutMs:1000}),project,p);
  assert.deepEqual(report.caseResults.map(c=>c.verdict),['failed','passed']);assert.equal(f.driver.launches,2);assert.equal(f.driver.actions,0);assert.equal(f.releases(),1);
  const events=await f.store.events(report.attemptId);assert.ok(events.some(e=>e.type==='phase_completed'&&(e.data as any).phase==='setup'&&(e.data as any).durationMs>=1000));
 }finally{await f.close();}
});

await test('a setup timeout stops later initialization and retains ownership until the in-flight call settles',async()=>{
 const f=await fixture(),gate=deferred();let retained:DeviceSession|undefined;f.driver.prepareGate=gate.promise;
 try{const p=plan([{type:'wait',milliseconds:1}]);const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:f.allocator,onCleanupFailure:(_id,owner)=>{retained=owner;}}).run(spec(p,{setupTimeoutMs:100,cleanupTimeoutMs:100}),project,p);
  assert.notEqual(report.verdict,'passed');assert.equal(f.driver.launches,0);assert.equal(f.driver.identities,0);assert.equal(f.held(),true);assert.ok(retained);assert.equal(f.driver.closes,0);
  gate.resolve();await retained.close({timeoutMs:2000});assert.equal(f.releases(),1);assert.equal(f.driver.closes,1);assert.equal(f.driver.identities,0);
 }finally{gate.resolve();await retained?.close({timeoutMs:2000});await f.close();}
});

await test('Wright passes its native deadline and cancellation while retaining a timed-out composite action',async()=>{
 const f=await fixture(),gate=deferred(),started=deferred();let retained:DeviceSession|undefined,execution:import('@vilox/device/integration').ActionExecutionOptions|undefined,laterWrites=0;
 (f.driver as Driver).act=async(_action,_observation,options)=>{execution=options;f.driver.actions++;started.resolve();await gate.promise;options?.signal?.throwIfAborted();laterWrites++;};
 try{
  const p=plan([{type:'back'},{type:'back'}]),run=new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:f.allocator,onCleanupFailure:(_id,owner)=>{retained=owner;}}).run(spec(p,{caseTimeoutMs:1000,cleanupTimeoutMs:100}),project,p);
  await Promise.race([started.promise,run.then(()=>{throw Error('Run ended before native action admission');})]);const report=await run;
  assert.ok(execution);assert.ok(execution.signal?.aborted);assert.ok(execution.deadline<=Date.now());assert.equal(report.caseResults[0]!.outcome,'action_unknown');
  assert.equal(f.driver.actions,1);assert.equal(f.held(),true);assert.equal(f.driver.closes,0);assert.ok(retained);
  gate.resolve();await retained.close({timeoutMs:2000});assert.equal(laterWrites,0);assert.equal(f.releases(),1);assert.equal(f.driver.closes,1);
 }finally{gate.resolve();await retained?.close({timeoutMs:2000});await f.close();}
});

await test('intelligent exploration uses separate setup and cleanup budgets without invoking the model after setup expires',async()=>{
 const f=await fixture(),gate=deferred();let retained:DeviceSession|undefined,calls=0;f.driver.prepareGate=gate.promise;
 const model:WrightModel={plan:async()=>[],decide:async()=>{calls++;return{status:'done',summary:'must not run'};}};
 try{const trace=await new ExplorationCoordinator(f.store,new WrightCorePolicy(),model,{deviceAllocator:f.allocator,onCleanupFailure:(_id,owner)=>{retained=owner;}}).explore({projectId:project.id,deviceId:device.id,goal:'Budgeted exploration',timeoutMs:10000,setupTimeoutMs:100,cleanupTimeoutMs:100},project);
  assert.equal(trace.status,'unknown');assert.equal(trace.cleanup.status,'failed');assert.equal(calls,0);assert.equal(f.driver.launches,0);assert.equal(f.held(),true);assert.ok(retained);
  gate.resolve();await retained.close({timeoutMs:2000});assert.equal(f.releases(),1);
 }finally{gate.resolve();await retained?.close({timeoutMs:2000});await f.close();}
});

await test('a hung native read cannot overlap the next case or be released by a cleanup deadline',async()=>{
 const f=await fixture(),gate=deferred();let retained:DeviceSession|undefined;f.driver.observeGate=gate.promise;
 try{const p=plan([{type:'wait',milliseconds:1},{type:'wait',milliseconds:1}]);const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:f.allocator,onCleanupFailure:(_id,owner)=>{retained=owner;}}).run(spec(p,{cleanupTimeoutMs:100}),project,p);
  assert.equal(f.driver.launches,1);assert.equal(f.driver.observations,1);assert.equal(f.held(),true);assert.match(report.caseResults[1]!.error!,/native work has not settled/);assert.ok(retained);
  gate.resolve();await retained.close({timeoutMs:2000});assert.equal(f.held(),false);assert.equal(f.releases(),1);
 }finally{gate.resolve();await retained?.close({timeoutMs:2000});await f.close();}
});

await test('a cleanup deadline reports incomplete cleanup without invoking the closer twice or releasing early',async()=>{
 const f=await fixture(),gate=deferred();let retained:DeviceSession|undefined;f.driver.closeGate=gate.promise;
 try{const p=plan([{type:'wait',milliseconds:1}]);const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:f.allocator,onCleanupFailure:(_id,owner)=>{retained=owner;}}).run(spec(p,{cleanupTimeoutMs:100}),project,p);
  const attempt:any=await f.store.get('run-attempts',report.attemptId);assert.equal(attempt.cleanup.status,'failed');assert.equal(report.verdict,'inconclusive');assert.equal(f.driver.closes,1);assert.equal(f.releases(),0);
  await assert.rejects(retained!.close({timeoutMs:100}),/cleanup exceeded/);assert.equal(f.driver.closes,1);gate.resolve();await retained!.close({timeoutMs:2000});assert.equal(f.releases(),1);
 }finally{gate.resolve();await retained?.close({timeoutMs:2000});await f.close();}
});

await test('an explicit suite deadline stops remaining cases while successful cases retain their own budgets',async()=>{
 const f=await fixture();try{const p=plan(Array.from({length:4},()=>({type:'wait' as const,milliseconds:700})));
  const report=await new RunCoordinator(f.store,new WrightCorePolicy(),{deviceAllocator:f.allocator}).run(spec(p,{suiteTimeoutMs:1800,caseTimeoutMs:1200}),project,p);
  assert.ok(report.caseResults.filter(result=>result.verdict==='passed').length>=2);assert.ok(report.caseResults.some(result=>result.verdict!=='passed'));assert.equal(f.releases(),1);
 }finally{await f.close();}
});

await test('two deterministic shards are disjoint, complete and retain dependency closure',async()=>{
 const f=await fixture(),service=new Service(f.store,{deviceAllocator:f.allocator,profilePlugins:[]});await service.init();
 try{const module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  await writeFile(path.join(f.root,'shards.vilox.mjs'),`import {test,expect} from ${JSON.stringify(module)};for(let index=0;index<40;index++)test('case '+index,{id:'case_'+index,...(index%10===1?{dependsOn:['case_'+(index-1)]}:{})},async({screen})=>{await expect(screen.getByText('Ready')).toBeVisible();});`);
  const config=path.join(f.root,'shards.config.mjs');await writeFile(config,`export default {testDir:'.',testMatch:['shards.vilox.mjs'],reporters:[],targets:[{name:'fixture',project:{id:'shards',name:'Shards',platform:'android',appId:'dev.budget'}}]};`);
  const first=await runConfig(service,config,{shard:{index:1,total:2}}),second=await runConfig(service,config,{shard:{index:2,total:2}}),all=[...first.report.tests.map(item=>item.id),...second.report.tests.map(item=>item.id)];
  assert.equal(new Set(all).size,40);assert.ok(all.length>=40,'dependency closure may intentionally repeat a prerequisite across shards');
  for(const report of [first.report,second.report])for(const item of report.tests){const index=Number(/^case_(\d+)$/.exec(item.id)?.[1]);if(index%10===1)assert.ok(report.tests.some(candidate=>candidate.id===`case_${index-1}`));}
 }finally{await service.close();await f.close();}
});

await test('a code-case timeout retries with a fresh deadline and reruns its blocked dependency consumer',async()=>{
 const f=await fixture(),service=new Service(f.store,{deviceAllocator:f.allocator,profilePlugins:[]});await service.init();
 try{const counter=path.join(f.root,'counter'),module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  await writeFile(path.join(f.root,'retry.vilox.mjs'),`import {test as base,expect} from ${JSON.stringify(module)};import {readFile,writeFile} from 'node:fs/promises';const test=base.extend({attempt:{deps:[],setup:async({},use)=>{let n=0;try{n=Number(await readFile(${JSON.stringify(counter)},'utf8'));}catch{}await writeFile(${JSON.stringify(counter)},String(++n));await use(n);}}});test('root',{id:'root'},async({attempt,screen,signal})=>{if(attempt===1)await new Promise((resolve,reject)=>{if(signal.aborted)reject(signal.reason);else signal.addEventListener('abort',()=>reject(signal.reason),{once:true});});await expect(screen.getByText('Ready')).toBeVisible();});test('child',{id:'child',dependsOn:['root']},async({screen})=>{await expect(screen.getByText('Ready')).toBeVisible();});`);
  // Exercise a real case deadline after Worker admission, independent of the
 // host's import/fixture startup speed. The first body cooperates with abort.
 const config=path.join(f.root,'vilox.config.mjs');await writeFile(config,`export default {testDir:'.',caseTimeoutMs:5000,retries:1,reporters:[],targets:[{name:'fixture',project:{id:'retry',name:'Retry',platform:'android',appId:'dev.budget'}}]};`);
  const result=await runConfig(service,config);assert.equal(result.report.status,'passed',JSON.stringify(result.report.tests));assert.deepEqual(result.report.tests.find(t=>t.id==='root')!.attempts.map(a=>a.verdict),['failed','passed']);assert.equal(result.report.tests.find(t=>t.id==='child')!.attempts.at(-1)!.verdict,'passed');assert.ok(Number(await readFile(counter,'utf8'))>=2);
 }finally{await service.close();await f.close();}
});
