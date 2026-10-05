import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,readFile,writeFile,rm} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';
import path from 'node:path';
import os from 'node:os';
import {resolveFresh,type Driver,type DeviceAllocator} from '@vela/device/integration';
import {CheckSchema,EvidenceCollector,evaluate,runConfig,type WrightModel,type Action,type Device,type Observation} from '@vela/wright';
import {Service} from '../service.js';
import {Store} from '../store.js';

const device:Device={id:'foundation-mock',platform:'android',kind:'physical',name:'Fixture',status:'device'};
class MockDriver implements Driver {
  readonly device=device;
  screenshot?:string;
  sequence=0;active=0;peak=0;actions=0;backs=0;closed=0;done=false;
  failIdentity=false;failClose=false;failAction=false;
  pause?:Promise<void>;onAct?:()=>void;onObserve?:()=>void;
  async appIdentity(){if(this.failIdentity)throw new Error('App identity unavailable');return{appId:'dev.example'};}
  async launch(){this.done=false;}
  async observe():Promise<Observation>{this.onObserve?.();return{id:`obs_${++this.sequence}`,deviceId:device.id,at:new Date().toISOString(),appId:'dev.example',width:100,height:200,screenshot:this.screenshot,tree:'{}',treeComplete:true,elements:[{id:'next',resourceId:'next',text:this.done?'Done':'Before',description:'',className:'Button',role:'button',visible:true,enabled:true,clickable:true,bounds:[10,10,90,50]}]};}
  async act(action:Action){this.active++;this.peak=Math.max(this.peak,this.active);try{this.onAct?.();await this.pause;await new Promise(r=>setTimeout(r,10));this.actions++;if(this.failAction)throw new Error('Transport outcome unknown');if(action.type==='back')this.backs++;else this.done=true;}finally{this.active--;}}
  async close(){this.closed++;if(this.failClose)throw new Error('Native process still alive');}
  async startCapture(){return async()=>[];}
}
async function fixture(modelFactory?:()=>WrightModel){
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-foundation-')),driver=new MockDriver();let releases=0;
  const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{releases++;}};
  const store=new Store(root),service=new Service(store,{deviceAllocator:allocator,profilePlugins:[],modelFactory});await service.init();
  return{root,driver,store,service,releases:()=>releases,close:async()=>{driver.failClose=false;await service.close();await rm(root,{recursive:true,force:true});}};
}
async function codeConfig(root:string,source:string){
  const module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  await writeFile(path.join(root,'case.vela.mjs'),`import {test,expect,beforeEach,afterEach} from ${JSON.stringify(module)};\n${source}`);
  const config=path.join(root,'vela.config.mjs');await writeFile(config,`export default {testDir:'.',workers:1,retries:0,reporters:[],targets:[{name:'fixture',project:{id:'fixture',name:'Fixture',platform:'android',appId:'dev.example'}}]};`);return config;
}
await test('one Service session serializes mutations and refuses an observation consumed by another request',async()=>{
  const f=await fixture();try{
    const s=await f.service.call<any>('debug.start',{deviceId:device.id,appId:'dev.example'});
    const results=await Promise.allSettled([1,2].map(()=>f.service.call('debug.act',{sessionId:s.sessionId,action:{type:'back',observationId:s.observation.id}})));
    assert.equal(f.driver.peak,1);assert.equal(f.driver.actions,1);assert.equal(results.filter(r=>r.status==='rejected').length,1);
    f.driver.failClose=true;await assert.rejects(f.service.call('debug.close',{sessionId:s.sessionId}),/still alive/);assert.equal(f.releases(),0);
    f.driver.failClose=false;await f.service.call('debug.close',{sessionId:s.sessionId});assert.equal(f.releases(),1);
  }finally{await f.close();}
});
await test('unknown manual action cannot be retried by observing again',async()=>{
  const f=await fixture();try{
    const s=await f.service.call<any>('debug.start',{deviceId:device.id,appId:'dev.example'});f.driver.failAction=true;
    await assert.rejects(f.service.call('debug.act',{sessionId:s.sessionId,action:{type:'back',observationId:s.observation.id}}),/unknown/);
    const fresh=await f.service.call<any>('debug.observe',{sessionId:s.sessionId});
    await assert.rejects(f.service.call('debug.act',{sessionId:s.sessionId,action:{type:'back',observationId:fresh.observation.id}}),/unknown/);assert.equal(f.driver.actions,1);
  }finally{await f.close();}
});
await test('fresh target resolution preserves ancestor identity while observation-local IDs change',()=>{
  const parent={id:'row',text:'Account A',resourceId:'row',description:'',className:'Row',clickable:false,bounds:[0,0,100,80] as [number,number,number,number]};
  const target={...parent,id:'button',parentId:'row',text:'Delete',resourceId:'delete',className:'Button',clickable:true,visible:true,enabled:true,bounds:[10,10,90,50] as [number,number,number,number]};
  const old:Observation={id:'old',deviceId:device.id,at:new Date().toISOString(),appId:'dev.example',width:100,height:200,tree:'{}',elements:[parent,target]};
  const changed={...old,id:'new',elements:[{...parent,id:'row2',text:'Account B'},{...target,id:'button2',parentId:'row2'}]};
  assert.throws(()=>resolveFresh(target,old,changed),/Target/);
  const same={...changed,elements:[{...parent,id:'row2'},{...target,id:'button2',parentId:'row2'}]};assert.equal(resolveFresh(target,old,same).id,'button2');
});
await test('partial trees only establish a count lower bound, never exact cardinality',async()=>{
  const driver=new MockDriver(),observation={...await driver.observe(),treeComplete:false};
  const input={id:'count',kind:'ui_locator',description:'count',elementSelector:{resourceId:'next'},locatorProperty:'count',expected:1};
  assert.equal(evaluate(CheckSchema.parse(input),observation,undefined).verdict,'inconclusive');
  assert.equal(evaluate(CheckSchema.parse({...input,operator:'gte'}),observation,undefined).verdict,'passed');
  assert.equal(evaluate(CheckSchema.parse({...input,expected:0}),observation,undefined).verdict,'failed');
});
await test('code tests use the real executor, await source-order assertions and always run teardown',async()=>{
  const f=await fixture();try{
    const config=await codeConfig(f.root,`test('flow',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});await screen.getByTestId('next').tap();await expect(screen.getByText('Wrong')).toBeVisible({timeoutMs:0});});afterEach(async({device})=>{await device.back();});`);
    const result=await runConfig(f.service,config);assert.equal(result.report.status,'failed');assert.equal(f.driver.backs,1);assert.equal(result.report.tests[0]!.attempts[0]!.checks.length,2);assert.equal(f.releases(),1);
    const plans=await f.service.call<any[]>('plan.list');await assert.rejects(f.service.call('run.execute',{planId:plans[0].id,deviceId:device.id}),/source configuration/);assert.equal(f.releases(),1);
  }finally{await f.close();}
});
await test('setup and cleanup failures remain failed infrastructure results in the complete suite',async()=>{
  const f=await fixture();try{
    const config=await codeConfig(f.root,`test('flow',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
    f.driver.failIdentity=true;const setup=await runConfig(f.service,config);assert.equal(setup.report.status,'inconclusive');assert.equal(setup.report.exitCode,2);assert.equal(setup.report.summary.total,1);
    f.driver.failIdentity=false;f.driver.failClose=true;const cleanup=await runConfig(f.service,config);assert.equal(cleanup.report.status,'inconclusive');assert.equal(f.releases(),1);assert.equal(cleanup.report.tests[0]!.attempts[0]!.cleanup,'failed');
    const state=await f.service.call<any>('workspace.state');assert.equal(state.pendingCleanup.length,1);
    f.driver.failClose=false;await f.service.call('cleanup.retry',{id:state.pendingCleanup[0].id});assert.equal(f.releases(),2);
  }finally{await f.close();}
});

await test('cancellation waits for the in-flight action and prevents the next dispatch',async()=>{
  const f=await fixture();let finish!:()=>void,entered!:()=>void;
  const inFlight=new Promise<void>(resolve=>{entered=resolve;});f.driver.onAct=entered;f.driver.pause=new Promise<void>(resolve=>{finish=resolve;});
  try{
    const config=await codeConfig(f.root,`test('flow',async({device,screen})=>{await device.back();await device.back();await expect(screen.getByText('Before')).toBeVisible();});`);
    const run=runConfig(f.service,config);await inFlight;
    const state=await f.service.call<any>('workspace.state');assert.equal(state.activeOperations.filter((op:any)=>op.kind==='run').length,1);
    await f.service.call('operation.cancel',{id:state.activeOperations.find((op:any)=>op.kind==='run').id});assert.equal(f.releases(),0);finish();
    const result=await run;assert.notEqual(result.report.status,'passed');assert.equal(f.driver.actions,1);assert.equal(f.releases(),1);
  }finally{finish();await f.close();}
});

await test('a stuck code worker is terminated without blocking the Service or releasing an in-flight native owner',async()=>{
  const f=await fixture();let observed!:()=>void;
  const ready=new Promise<void>(resolve=>{observed=resolve;});f.driver.onObserve=()=>{if(f.driver.actions&&f.driver.sequence>=2)observed();};
  try{
    const config=await codeConfig(f.root,`test('stuck',async({device})=>{await device.back();await device.observe();while(true){}});`);
    const run=runConfig(f.service,config);await ready;await new Promise(resolve=>setTimeout(resolve,30));
    const state=await f.service.call<any>('workspace.state');await f.service.call('operation.cancel',{id:state.activeOperations.find((op:any)=>op.kind==='run').id});
    const result=await run;assert.equal(result.report.exitCode,2);assert.equal(f.driver.actions,1);assert.equal(f.releases(),1);
  }finally{await f.close();}
});

await test('registered secrets are removed from evidence and suppress all subsequent pixel artifacts',async()=>{
  const f=await fixture();try{
    const collector=new EvidenceCollector(f.store,'secret_evidence'),secret='secret-example-value';collector.secrets.protect(secret);
    const observation={...await f.driver.observe(),screenshot:Buffer.from(secret).toString('base64'),tree:JSON.stringify({text:secret})};
    await collector.observation(observation);await collector.action('failure',{error:secret});
    assert.equal(collector.artifacts.some(file=>file.endsWith('.png')),false);
    for(const file of collector.artifacts)assert.equal((await readFile(f.store.file(file),'utf8')).includes(secret),false);
    assert.equal(JSON.stringify(await f.store.events('secret_evidence')).includes(secret),false);
  }finally{await f.close();}
});

await test('worker collection isolates file hooks and fixture state across attempts',async()=>{
  const f=await fixture();try{
    const config=await codeConfig(f.root,`beforeEach(async({device})=>{await device.back();});
const extended=test.extend({label:{deps:['screen'],setup:async({screen},use)=>{await use(await screen.getByTestId('next').textContent());}}});
extended('first',async({screen,label})=>{if(label!=='Before')throw new Error('stale fixture');await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
    const module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
    await writeFile(path.join(f.root,'other.vela.mjs'),`import {test,expect} from ${JSON.stringify(module)};test('second',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
    const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(result.report.summary.total,2);assert.equal(f.driver.backs,1);
    assert.ok(result.report.tests.every(t=>t.attempts[0]!.codeCleanup==='complete'));
  }finally{await f.close();}
});
await test('a failed assertion with failed fixture teardown is inconclusive and never retried',async()=>{
  const f=await fixture();try{
    const config=await codeConfig(f.root,`const extended=test.extend({resource:{deps:[],setup:async({},use)=>{await use('resource');throw new Error('resource leaked');}}});extended('cleanup',async({screen})=>{await expect(screen.getByText('Wrong')).toBeVisible({timeoutMs:0});});test('later',async({device})=>{await device.back();});`);
    await writeFile(config,(await readFile(config,'utf8')).replace('retries:0','retries:2'));
    const result=await runConfig(f.service,config),attempts=result.report.tests[0]!.attempts;
    assert.equal(result.report.status,'inconclusive');assert.equal(attempts.length,1);assert.equal(attempts[0]!.codeCleanup,'failed');assert.equal(attempts[0]!.cleanup,'complete');assert.match(attempts[0]!.error!,/resource leaked/);assert.equal(f.releases(),1);
  }finally{await f.close();}
});

await test('suite cancellation blocks queued targets and retries while draining the active native action',async()=>{
  const f=await fixture();let finish!:()=>void,entered!:()=>void;
  const started=new Promise<void>(resolve=>{entered=resolve;});f.driver.onAct=entered;f.driver.pause=new Promise<void>(resolve=>{finish=resolve;});
  try{
    const config=await codeConfig(f.root,`test('cancel suite',async({device,screen})=>{await device.back();await expect(screen.getByText('Wrong')).toBeVisible({timeoutMs:0});});`);
    await writeFile(config,`export default {testDir:'.',workers:2,retries:2,reporters:[],targets:['first','second'].map(name=>({name,project:{id:name,name,platform:'android',appId:'dev.example'}}))};`);
    const run=runConfig(f.service,config);await started;
    const state=await f.service.call<any>('workspace.state');await f.service.call('operation.cancel',{id:state.activeOperations.find((op:any)=>op.kind==='suite').id});
    assert.equal(f.releases(),0);finish();
    const result=await run;assert.equal(result.report.summary.total,2);assert.equal(result.report.summary.passed,0);assert.equal(result.report.tests[0]!.attempts.length,2);assert.equal(f.driver.actions,1);assert.equal(f.releases(),1);
    assert.deepEqual((await f.service.call<any>('workspace.state')).activeOperations,[]);
  }finally{finish();await f.close();}
});
await test('exploration cancellation aborts model reasoning and releases its native owner',async()=>{
  let entered!:()=>void,aborted=false;const started=new Promise<void>(resolve=>{entered=resolve;});
  const f=await fixture(()=>({plan:async()=>[],decide:async(_input,signal)=>{entered();return new Promise((_resolve,reject)=>{signal!.addEventListener('abort',()=>{aborted=true;reject(signal!.reason);},{once:true});});}}));
  try{
    await f.service.call('project.save',{id:'explore',name:'Explore',platform:'android',appId:'dev.example'});
    const exploration=f.service.call<any>('exploration.execute',{projectId:'explore',deviceId:device.id,goal:'Open detail'});await started;
    const state=await f.service.call<any>('workspace.state'),operation=state.activeOperations.find((op:any)=>op.kind==='exploration');
    await f.service.call('operation.cancel',{id:operation.id});const trace=await exploration;
    assert.equal(trace.id,operation.id);assert.equal(trace.status,'blocked');assert.equal(trace.cleanup.status,'complete');assert.equal(aborted,true);assert.equal(f.driver.actions,0);assert.equal(f.releases(),1);
  }finally{await f.close();}
});

await test('live agent checks use fresh evidence and a separate reviewer context, never the actor done claim',async()=>{
  let reviews=0,wrongIdentity=false;
  const f=await fixture(()=>({plan:async()=>[],decide:async()=>({status:'done',summary:'actor claims success'}),review:async input=>{
    reviews++;assert.equal('history' in input,false);assert.equal('goal' in input,false);assert.equal(input.expectation,'A Before button is visible');assert.ok(input.observation.screenshot);
    return{observationId:wrongIdentity?'wrong':input.observation.id,verdict:'failed',reason:'Independent review contradicts the expectation',evidence:'Current screenshot shows another state'};
  }}));
  try{
    f.driver.screenshot='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aF9sAAAAASUVORK5CYII=';
    const config=await codeConfig(f.root,`test('visual check',async({agent})=>{await agent.act('finish',{cache:'off'});await agent.check('A Before button is visible');});`);
    const first=await runConfig(f.service,config);assert.equal(first.report.status,'failed');assert.equal(reviews,1);
    const attempt=first.report.tests[0]!.attempts[0]!,events=await f.store.events(attempt.attemptId!);
    assert.ok(events.some(event=>event.type==='model_call_completed'&&(event.data as any).role==='reviewer'));
    assert.equal(attempt.checks[0]!.evidenceIds.length,1);
    wrongIdentity=true;const invalid=await runConfig(f.service,config);assert.equal(invalid.report.status,'inconclusive');assert.match(invalid.report.tests[0]!.attempts[0]!.checks[0]!.reason,/different observation/);
    f.driver.screenshot=undefined;const missing=await runConfig(f.service,config);assert.equal(missing.report.status,'inconclusive');assert.equal(reviews,2);
  }finally{await f.close();}
});

await test('clean retries recreate fixtures and rerun cases blocked by the retried dependency',async()=>{
  const f=await fixture();try{
    const marker=JSON.stringify(path.join(f.root,'attempt-count'));
    const config=await codeConfig(f.root,`import {readFile,writeFile,appendFile} from 'node:fs/promises';
const extended=test.extend({attempt:{deps:[],setup:async({},use)=>{let n=0;try{n=Number(await readFile(${marker},'utf8'));}catch{}await writeFile(${marker},String(++n));try{await use(n);}finally{await appendFile(${marker}+'.closed',String(n));}}}});
extended('retry root',{id:'root'},async({screen,attempt})=>{await expect(screen.getByText(attempt===1?'Wrong':'Before')).toBeVisible({timeoutMs:0});});
test('dependent',{id:'child',dependsOn:['root']},async({screen})=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
    await writeFile(config,(await readFile(config,'utf8')).replace('retries:0','retries:1'));
    const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(result.report.summary.passed,2);
    assert.equal(await readFile(path.join(f.root,'attempt-count.closed'),'utf8'),'12');assert.ok(result.report.tests.every(t=>t.attempts.length===2));assert.equal(f.releases(),2);
  }finally{await f.close();}
});

await test('an inconclusive later case does not erase a completed earlier case when infrastructure cleanup succeeds',async()=>{
 const f=await fixture();try{
  const config=await codeConfig(f.root,`test('completed',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});test('blocked',async()=>{throw new Error('Missing prerequisite');});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'inconclusive');assert.equal(result.report.tests[0]!.attempts[0]!.verdict,'passed');assert.equal(result.report.tests[1]!.attempts[0]!.verdict,'inconclusive');
 }finally{await f.close();}
});
