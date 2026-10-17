import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,readFile,writeFile,rm} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';
import path from 'node:path';
import os from 'node:os';
import {ActionRejectedError,ObservationUnavailableError,collectObservation,encodePng,resolveFresh,type Driver,type AndroidTransport,type DeviceAllocator} from '@vilox/device/integration';
import {CheckSchema,EvidenceCollector,evaluate,runConfig,type WrightModel,type Action,type Device,type Observation} from '@vilox/wright';
import {Service} from '../service.js';
import {Store} from '../store.js';

const device:Device={id:'foundation-mock',platform:'android',kind:'physical',name:'Fixture',status:'device'};
class MockDriver implements Driver {
  readonly device=device;
  platformTransport?:AndroidTransport;
  screenshot?:string;
  sequence=0;active=0;peak=0;actions=0;backs=0;closed=0;done=false;
  launches=0;attachments=0;currentAppId='dev.example';
  failIdentity=false;failClose=false;failAction=false;
  pause?:Promise<void>;onAct?:()=>void;onObserve?:(options?:Parameters<Driver['observe']>[0])=>void;
  async appIdentity(){if(this.failIdentity)throw new Error('App identity unavailable');return{appId:'dev.example',contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}};}
  async launch(_appId?:string,restart=true){this.launches++;if(restart)this.done=false;}
  async attach(appId:string){this.attachments++;if(appId!==this.currentAppId)throw new ActionRejectedError('Current window identity differs');}
  async observe(options?:Parameters<Driver['observe']>[0]):Promise<Observation>{this.onObserve?.(options);return{id:`obs_${++this.sequence}`,deviceId:device.id,at:new Date().toISOString(),appId:this.currentAppId,width:100,height:200,screenshot:this.screenshot,tree:'{}',treeComplete:true,elements:[{id:'next',resourceId:'next',text:this.done?'Done':'Before',description:'',className:'Button',role:'button',visible:true,enabled:true,clickable:true,bounds:[10,10,90,50]}]};}
  async act(action:Action){this.active++;this.peak=Math.max(this.peak,this.active);try{this.onAct?.();await this.pause;await new Promise(r=>setTimeout(r,10));this.actions++;if(this.failAction)throw new Error('Transport outcome unknown');if(action.type==='back')this.backs++;else this.done=true;}finally{this.active--;}}
  async openFrameSource(){let sequence=0,current:any,closed=false;const pixels=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZxkAAAAASUVORK5CYII=','base64');return{deviceId:this.device.id,source:'fixture-snapshot',mode:'snapshot' as const,latest:()=>closed?undefined:current,next:async(request:any={})=>{if(closed)throw Error('closed');if(current&&current.sequence>(request.afterSequence??0))return current;current={sequence:++sequence,receivedAt:new Date(Date.now()+sequence).toISOString(),mimeType:'image/png' as const,bytes:pixels};return current;},close:async()=>{closed=true;current=undefined;}};}
  async close(){this.closed++;if(this.failClose)throw new Error('Native process still alive');}
  createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
async function fixture(modelFactory?:()=>WrightModel){
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-foundation-')),driver=new MockDriver();let releases=0;
  const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{releases++;}};
  const store=new Store(root),service=new Service(store,{deviceAllocator:allocator,profilePlugins:[],modelFactory});await service.init();
  return{root,driver,store,service,releases:()=>releases,close:async()=>{driver.failClose=false;await service.close();store.close();await rm(root,{recursive:true,force:true});}};
}

function structuredDebugReads(driver:MockDriver,state:()=> 'complete'|'partial'|'unavailable'){
 const read=driver.observe.bind(driver);
 driver.observe=options=>collectObservation(options??{},async()=>{
  const observation=await read(options),status=state();
  return{...observation,width:1,height:1,screenshot:encodePng(1,1,Buffer.alloc(4,255)).toString('base64'),treeScope:'all-unfiltered-windows',
   ...(status==='partial'?{treeComplete:false}:status==='unavailable'?{tree:'',elements:[],treeComplete:false,treeError:'Vilox Helper: NO_ACTIVE_WINDOW; phase=fresh-root',treeErrorCode:'NO_ACTIVE_WINDOW'}:{})};
 });
}

await test('structured unavailable or partial post-action coverage retains completion and blocks dependent input',async()=>{
 for(const failure of ['partial','unavailable'] as const){
  const f=await fixture();let state:'complete'|'partial'|'unavailable'='complete';structuredDebugReads(f.driver,()=>state);
  const request={tree:{scope:'app' as const,completeness:'complete' as const},image:'none' as const};
  try{
   const started=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:'dev.example',request});
   f.driver.onAct=()=>{state=failure;};
   const receipt=await f.service.call<any>('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},request});
   assert.equal(receipt.requiresObservation,true);assert.equal(receipt.observation.coverage.satisfied,false);assert.equal(receipt.observation.coverage.tree.state,failure);assert.equal(f.driver.actions,1);
   if(failure==='unavailable')assert.match(receipt.observationError,/NO_ACTIVE_WINDOW/);else assert.ok(receipt.observation.elements.length,'Partial positive evidence remains readable');
   await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:receipt.observation.id},request}),/fresh observation/);
   const still=await f.service.call<any>('debug.observe',{sessionId:started.sessionId,request,sinceObservationId:receipt.observation.id});assert.equal(still.requiresObservation,true);assert.ok(still.delta);assert.equal(still.health.status,failure==='unavailable'?'unavailable':'degraded');assert.ok(still.health.nextActions.length>0);
   await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:receipt.observation.id},request}),/fresh observation/);assert.equal(f.driver.actions,1);
   const events=await f.store.events(started.sessionId);assert.equal(events.filter(e=>e.type==='debug_action_completed').length,1);assert.equal(events.filter(e=>e.type==='debug_post_action_observation_failed').length,1);assert.equal(events.filter(e=>e.type==='debug_action_failed').length,0);
   state='complete';f.driver.onAct=undefined;
   const fresh=await f.service.call<any>('debug.observe',{sessionId:started.sessionId,request});assert.equal(fresh.requiresObservation,undefined);
   await f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:fresh.observation.id},request});assert.equal(f.driver.actions,2,'Only the new explicitly requested input follows the fresh read');
   await f.service.call('debug.close',{sessionId:started.sessionId});assert.equal(f.releases(),1);
  }finally{await f.close();}
 }
});

await test('start and attach preserve unmet requested coverage instead of admitting input',async()=>{
 for(const method of ['debug.start','debug.attach']){
  const f=await fixture();structuredDebugReads(f.driver,()=> 'unavailable');const request={tree:{scope:'app' as const,completeness:'complete' as const},image:'none' as const};
  try{
   const started=await f.service.call<any>(method,{deviceId:device.id,appId:'dev.example',request});assert.equal(started.requiresObservation,true);assert.match(started.observationError,/NO_ACTIVE_WINDOW/);
   await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},request}),/fresh observation/);assert.equal(f.driver.actions,0);
   await f.service.call('debug.close',{sessionId:started.sessionId});assert.equal(f.releases(),1);
  }finally{await f.close();}
 }
});

await test('satisfied screen-only evidence remains independent from native tree availability',async()=>{
 const f=await fixture();structuredDebugReads(f.driver,()=> 'unavailable');
 try{
  const started=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:'dev.example',request:{tree:{scope:'app',completeness:'complete'},image:'none'}});assert.equal(started.requiresObservation,true);
  const screen=await f.service.call<any>('debug.observe',{sessionId:started.sessionId,request:{image:'screen'}});assert.equal(screen.observation.coverage.satisfied,true);assert.equal(screen.observation.coverage.tree.state,'not_requested');assert.equal(screen.requiresObservation,undefined);
  const receipt=await f.service.call<any>('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:screen.observation.id},request:{image:'screen'}});assert.equal(receipt.requiresObservation,false);assert.equal(f.driver.actions,1);
  await f.service.call('debug.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('readable requested coverage cannot recover an unknown manual input',async()=>{
 const f=await fixture();structuredDebugReads(f.driver,()=> 'complete');const request={tree:{scope:'app' as const,completeness:'complete' as const},image:'none' as const};
 try{
  const started=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:'dev.example',request});f.driver.failAction=true;
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},request}),/Transport outcome unknown/);
  f.driver.failAction=false;const fresh=await f.service.call<any>('debug.observe',{sessionId:started.sessionId,request});assert.equal(fresh.observation.coverage.satisfied,true);
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:fresh.observation.id},request}),/outcome is unknown/);assert.equal(f.driver.actions,1);
  await f.service.call('debug.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('Inspector batch stops after one completed input whose requested post-observation is unavailable',async()=>{
 const f=await fixture();let state:'complete'|'partial'|'unavailable'='complete';structuredDebugReads(f.driver,()=>state);
 try{
  const started=await f.service.call<any>('inspector.start',{deviceId:device.id,appId:'dev.example'});f.driver.onAct=()=>{state='unavailable';};
  const result=await f.service.call<any>('inspector.batch',{sessionId:started.sessionId,steps:[{type:'back'},{type:'back'}]});
  assert.equal(result.requiresObservation,true);assert.equal(result.outcomeUnknown,false);assert.equal(result.batch.complete,false);assert.equal(result.batch.stopReason,'observation_unavailable');assert.equal(result.batch.stoppedAt,0);
  assert.match(result.observationError,/aligned image has no current native tree/);assert.equal(result.batch.error,result.observationError,'Thrown post-read diagnosis survives the recorded ACK prefix');
  assert.equal(result.batch.completedSteps,1);assert.equal(result.batch.dispatchedSteps,1);assert.equal(result.batch.settledSteps,1);assert.equal(result.recordedSteps,1);assert.equal(f.driver.actions,1);
  const events=await f.store.events(started.sessionId);assert.equal(events.filter(e=>e.type==='debug_action_completed').length,1);assert.equal(events.filter(e=>e.type==='debug_action_intent').length,1);
  await f.service.call('inspector.close',{sessionId:started.sessionId});assert.equal(f.releases(),1);
 }finally{await f.close();}
});

await test('a failed explicit read blocks old evidence and a fresh satisfied read clears its diagnostic',async()=>{
 const f=await fixture();
 try{
  const started=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:'dev.example',screenshot:false});f.driver.currentAppId='other.app';
  await assert.rejects(f.service.call('debug.observe',{sessionId:started.sessionId,screenshot:false}),/Foreground App is other.app/);
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false}),/fresh observation/);assert.equal(f.driver.actions,0);
  f.driver.currentAppId='dev.example';const fresh=await f.service.call<any>('debug.observe',{sessionId:started.sessionId,screenshot:false});assert.equal(fresh.observationError,undefined);
  await f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:fresh.observation.id},screenshot:false});assert.equal(f.driver.actions,1);
  await f.service.call('debug.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('post-action evidence persistence failure keeps input blocked despite a complete acquired tree',async()=>{
 const f=await fixture();structuredDebugReads(f.driver,()=> 'complete');const request={tree:{scope:'app' as const,completeness:'complete' as const},image:'none' as const};
 const event=f.store.event.bind(f.store);let failOnce=true,failExplicitOnce=true;
 f.store.event=async(...args:Parameters<Store['event']>)=>{if(args[1]==='debug_post_action_observation'&&failOnce){failOnce=false;throw Error('Post-read evidence persistence failed');}if(args[1]==='debug_observation'&&failExplicitOnce){failExplicitOnce=false;throw Error('Explicit-read evidence persistence failed');}return event(...args);};
 try{
  const started=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:'dev.example',request});
  const receipt=await f.service.call<any>('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},request});
  assert.equal(receipt.observation.coverage.satisfied,true);assert.equal(receipt.requiresObservation,true);assert.equal(receipt.observationError,'Post-read evidence persistence failed');assert.equal(f.driver.actions,1);
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:receipt.observation.id},request}),/fresh observation/);assert.equal(f.driver.actions,1);
  await assert.rejects(f.service.call('debug.observe',{sessionId:started.sessionId,request}),/Explicit-read evidence persistence failed/);
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:'obs_'+f.driver.sequence},request}),/fresh observation/);assert.equal(f.driver.actions,1,'Even the acquired current ID cannot bypass a failed evidence write');
  const fresh=await f.service.call<any>('debug.observe',{sessionId:started.sessionId,request});assert.equal(fresh.requiresObservation,undefined);assert.equal(fresh.observationError,undefined);
  await f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:fresh.observation.id},request});assert.equal(f.driver.actions,2);
  await f.service.call('debug.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('test workers preserve rejection codes and diagnostics while unknown actions still prohibit later mutations',async()=>{
 const f=await fixture();
 try{
  const config=await codeConfig(f.root,`test('read rejection',async({screen})=>{let rejected=false;try{await screen.getByTestId('missing').tap({timeoutMs:30});}catch(error){if(error.code!=='TARGET_NOT_READY'||error.dispatched!==false||error.diagnostic?.reason!=='not_found')throw error;rejected=true;}if(!rejected)throw Error('Expected a guarded rejection');await screen.getByTestId('next').tap();});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'inconclusive','Catching an operation error does not erase it from the final verdict');assert.equal(f.driver.actions,1,'The worker inspected the structured rejection before issuing this action');
  f.driver.failAction=true;
  const unknown=await codeConfig(f.root,`test('unknown',async({screen})=>{try{await screen.getByTestId('next').tap();}catch(error){if(error.code!=='ACTION_OUTCOME_UNKNOWN')throw error;}await screen.getByTestId('next').tap();});`);
  let diagnosticReads=0;f.driver.platformTransport={platform:'android',adb:async()=>{throw Error('Unexpected adb');},shell:async()=>{diagnosticReads++;throw Error('No native query may follow an unknown action');}};
  await writeFile(unknown,(await readFile(unknown,'utf8')).replace("name:'fixture',project", "name:'fixture',diagnostics:{performance:true,crashes:true},project"));
  const failed=await runConfig(f.service,unknown);assert.notEqual(failed.report.status,'passed');assert.equal(f.driver.actions,2,'Only the first action in the second run may reach the native driver');
  assert.equal(diagnosticReads,0);const diagnosticEvents=(await f.store.events(failed.report.tests[0]!.attempts[0]!.attemptId!)).filter(e=>e.type==='native_diagnostic_unavailable');assert.equal(diagnosticEvents.length,2);assert.ok(diagnosticEvents.every(e=>String((e.data as any).error).includes('no diagnostic dispatched')));
 }finally{await f.close();}
});
async function codeConfig(root:string,source:string){
  const module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  await writeFile(path.join(root,'case.vilox.mjs'),`import {test,describe,defineAction,z as actionSchema,expect,beforeEach,afterEach} from ${JSON.stringify(module)};\n${source}`);
  const config=path.join(root,'vilox.config.mjs');await writeFile(config,`export default {testDir:'.',workers:1,retries:0,reporters:[],targets:[{name:'fixture',project:{id:'fixture',name:'Fixture',platform:'android',appId:'dev.example'}}]};`);return config;
}

await test('authored targets reuse the App by default and forward explicit cold-start choices into launch receipts',async()=>{
 const f=await fixture(),launches:boolean[]=[];
 f.driver.launch=async(_appId,restart=false)=>{launches.push(restart);};
 try{
  for(const restart of [undefined,true,false]){
   const config=await codeConfig(f.root,`test('launch policy',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible();});`);
   if(restart!==undefined)await writeFile(config,(await readFile(config,'utf8')).replace("name:'fixture',project",`name:'fixture',restartApp:${restart},project`));
   const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');
   const attempt=result.report.tests[0]!.attempts[0]!,events=await f.store.events(attempt.attemptId!),launch=events.find(event=>event.type==='app_launched')!;
   assert.equal((launch.data as any).restartApp,restart===true);
  }
  assert.deepEqual(launches,[false,true,false]);
 }finally{await f.close();}
});

await test('Agent tools cross the isolated worker, use owned native ports and return typed results to the next decision',async()=>{
 const f=await fixture(()=>({plan:async()=>[],decide:async input=>{
  assert.equal(input.tools?.[0]?.name,'advance');assert.equal(input.tools?.[0]?.description,'Tap one observed test control');
  if(!input.history.length)return{status:'tool',name:'advance',input:{id:'next'},rationale:'Use the declared action'};
  assert.deepEqual(input.history[0],{action:{type:'tool',name:'advance',input:{id:'next'}},outcome:'completed',result:{done:true}});
  assert.equal(input.observation.elements[0]?.text,'Done');return{status:'done',summary:'Done is now visible'};
 }}));
 try{
  const config=await codeConfig(f.root,`const advance=defineAction({name:'advance',description:'Tap one observed test control',effect:'device',parameters:actionSchema.object({id:actionSchema.string()}),result:actionSchema.object({done:actionSchema.boolean()}),call:async({id},{screen})=>{await screen.getByTestId(id).tap();return{done:true};}});test('tool task',async({agent,screen})=>{await agent.act('Reach Done',{tools:[advance],cache:'off'});await expect(screen.getByText('Done')).toBeVisible({timeoutMs:0});});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed',JSON.stringify(result.report));assert.equal(f.driver.actions,1);assert.equal(f.driver.peak,1);
  const events=await f.store.events(result.report.tests[0]!.attempts[0]!.attemptId!);assert.ok(events.some(e=>e.type==='agent_tool_completed'&&(e.data as any).nativeActions===1));assert.ok(events.some(e=>e.type==='registered_action_completed'&&(e.data as any).dispatch==='completed'));assert.equal(f.releases(),1);
 }finally{await f.close();}
});

await test('Agent tools reject unregistered names and invalid inputs before dispatch; an unknown native result is never retried',async()=>{
 for(const mode of ['unregistered','invalid','unknown'] as const){
  let calls=0;const f=await fixture(()=>({plan:async()=>[],decide:async()=>{calls++;return{status:'tool',name:mode==='unregistered'?'undeclared':'advance',input:{id:mode==='invalid'?7:'next'},rationale:'Fixture invocation'};}}));
  try{
   f.driver.failAction=mode==='unknown';
   const config=await codeConfig(f.root,`const advance=defineAction({name:'advance',description:'Tap an observed control',effect:'device',parameters:actionSchema.object({id:actionSchema.string()}),result:actionSchema.object({done:actionSchema.boolean()}),call:async({id},{screen})=>{await screen.getByTestId(id).tap();return{done:true};}});test('tool rejection',async({agent})=>{await agent.act('Try tool',{tools:[advance],cache:'off'});});`);
   if(mode==='unknown')await writeFile(config,(await readFile(config,'utf8')).replace('retries:0','retries:2'));
   const result=await runConfig(f.service,config);assert.notEqual(result.report.status,'passed');assert.equal(f.driver.actions,mode==='unknown'?1:0);assert.equal(calls,1);assert.equal(f.releases(),1);
   if(mode==='unknown'){assert.equal(result.report.tests[0]!.attempts.length,1);assert.equal(result.report.tests[0]!.attempts[0]!.outcome,'action_unknown');const events=await f.store.events(result.report.tests[0]!.attempts[0]!.attemptId!);assert.ok(events.some(e=>e.type==='agent_tool_failed'&&(e.data as any).dispatch==='unknown'));}
  }finally{await f.close();}
 }
});

await test('Agent tool cancellation drains the worker audit and nested Agent execution cannot enter the device queue',async()=>{
 for(const nested of [false,true]){
  const f=await fixture(()=>({plan:async()=>[],decide:async()=>({status:'tool',name:'guarded',input:{},rationale:'Fixture callback'})}));
  try{
   let entered!:()=>void;const ready=new Promise<void>(resolve=>{entered=resolve;}),event=f.store.event.bind(f.store);
   f.store.event=async(owner,type,data)=>{const saved=await event(owner,type,data);if(type==='registered_action_started')entered();return saved;};
   const body=nested?"await agent.act('nested',{cache:'off'});":"await device.wait(30000);";
   const config=await codeConfig(f.root,`const guarded=defineAction({name:'guarded',description:'Exercise bounded callback ownership',effect:'device',parameters:actionSchema.object({}),result:actionSchema.object({done:actionSchema.boolean()}),call:async(_,{agent,device})=>{${body}return{done:true};}});test('bounded tool',async({agent})=>{await agent.act('Try tool',{tools:[guarded],cache:'off'});});`);
   const running=runConfig(f.service,config);
   if(!nested){
    await Promise.race([ready,running.then(()=>{throw Error('Run ended before the registered callback entered');})]);
    const state=await f.service.call<any>('workspace.state'),operation=state.activeOperations.find((candidate:any)=>candidate.kind==='run');assert.ok(operation,'The callback must retain its run owner before cancellation');await f.service.call('operation.cancel',{id:operation.id});
   }
   const result=await running;assert.notEqual(result.report.status,'passed');assert.equal(f.driver.actions,0);assert.equal(f.releases(),1);
   const attempt=result.report.tests[0]!.attempts[0]!,events=await f.store.events(attempt.attemptId!);assert.equal(attempt.codeCleanup,'complete');assert.equal(events.filter(e=>e.type==='registered_action_started').length,1);assert.equal(events.filter(e=>e.type==='registered_action_failed').length,1);
   if(nested)assert.ok(events.some(e=>e.type==='test_operation_failed'&&String((e.data as any).message).includes('nested Agent')));
  }finally{await f.close();}
 }
});

await test('read-only tools cannot mutate and an unconfirmed external callback disables whole-test retries',async()=>{
 for(const effect of ['read','external'] as const){
  const f=await fixture(()=>({plan:async()=>[],decide:async()=>({status:'tool',name:'guarded',input:{},rationale:'Exercise declared effect'})}));
  try{
   const body=effect==='read'?"await screen.getByTestId('next').tap();":"throw Error('External callback failed after admission');";
   const config=await codeConfig(f.root,`const guarded=defineAction({name:'guarded',description:'Exercise effect ownership',effect:${JSON.stringify(effect)},parameters:actionSchema.object({}),result:actionSchema.object({done:actionSchema.boolean()}),call:async(_,{screen})=>{${body}return{done:true};}});test('tool effect',async({agent})=>{await agent.act('Try tool',{tools:[guarded],cache:'off'});});`);
   await writeFile(config,(await readFile(config,'utf8')).replace('retries:0','retries:2'));
   const result=await runConfig(f.service,config);assert.notEqual(result.report.status,'passed');assert.equal(f.driver.actions,0);
   if(effect==='external'){assert.equal(result.report.tests[0]!.attempts.length,1);assert.equal(result.report.tests[0]!.attempts[0]!.outcome,'action_unknown');}
  }finally{await f.close();}
 }
});

await test('serial groups reset and retry together, retain App state, clean suite resources and share final reporter results',async()=>{
 const f=await fixture();let restarts=0;
 try{
  const launch=f.driver.launch.bind(f.driver),observe=f.driver.observe.bind(f.driver);f.driver.launch=async(app,restart=true)=>{if(restart)restarts++;await launch(app,restart);};f.driver.observe=async()=>{const value=await observe();if(f.driver.done&&restarts===1)value.elements[0]!.text='First attempt incorrect';return value;};
  const log=path.join(f.root,'lifecycle.log'),custom=path.join(f.root,'custom.json'),reporter=path.join(f.root,'reporter.mjs');
  const config=await codeConfig(f.root,`import {appendFile} from 'node:fs/promises';
const t=test.extend({resource:{scope:'suite',auto:false,deps:[],setup:async({},use)=>{await appendFile(${JSON.stringify(log)},'acquire\\n');try{await use('shared');}finally{await appendFile(${JSON.stringify(log)},'release\\n');}}},consumer:{deps:['resource'],setup:async({resource},use)=>{await use(resource);}}});
describe('stateful',{mode:'serial',retries:1,timeoutMs:2000},()=>{
 t.beforeAll(async({resource})=>{if(resource!=='shared')throw Error('Missing suite fixture');await appendFile(${JSON.stringify(log)},'beforeAll\\n');});
 t.afterAll(async({resource})=>{if(resource!=='shared')throw Error('Missing suite fixture');await appendFile(${JSON.stringify(log)},'afterAll\\n');});
 t('first',async({screen})=>{await expect(screen.getByTestId('next')).toHaveText('Before');await screen.getByTestId('next').tap();});
 t('second',async({screen})=>{await expect(screen.getByTestId('next')).toHaveText('Done',{timeoutMs:0});});
 t('third',async({screen})=>{await expect(screen.getByTestId('next')).toHaveText('Done');});
});`);
  await writeFile(reporter,`import {writeFile} from 'node:fs/promises';export default ()=>({onEnd:async(report)=>{await writeFile(${JSON.stringify(custom)},JSON.stringify(report));}});`);
  await writeFile(config,(await readFile(config,'utf8')).replace('reporters:[]',`reporters:['junit',{type:'custom',module:'reporter.mjs'}]`).replace("name:'fixture',project","name:'fixture',restartApp:true,project"));
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed',JSON.stringify(result.report.tests.map(t=>({title:t.title,attempts:t.attempts.map(a=>({verdict:a.verdict,error:a.error,cleanup:a.codeCleanup}))}))));assert.equal(restarts,2);assert.equal(f.driver.actions,2);
  assert.deepEqual(result.report.tests.map(t=>t.attempts.map(a=>a.verdict)),[['passed','passed'],['failed','passed'],['blocked','passed']]);
  assert.deepEqual((await readFile(log,'utf8')).trim().split('\n'),['acquire','beforeAll','afterAll','release','acquire','beforeAll','afterAll','release']);
  assert.deepEqual(JSON.parse(await readFile(custom,'utf8')),JSON.parse(JSON.stringify(result.report)));assert.match(await readFile(result.written.find(file=>file.endsWith('junit.xml'))!,'utf8'),/failures="0"/);
  const second=result.report.tests[1]!.attempts.at(-1)!,events=await f.store.events(second.attemptId!);assert.ok(events.some(e=>e.type==='test_step'&&(e.data as any)?.title==='afterAll stateful'&&(e.data as any).phase==='completed'));
 }finally{await f.close();}
});

await test('suite teardown sees a lazy resource first acquired by a later test and releases it once',async()=>{
 const f=await fixture();
 try{
  const log=path.join(f.root,'late-suite.log'),config=await codeConfig(f.root,`import {appendFile} from 'node:fs/promises';
const t=test.extend({resource:{scope:'suite',auto:false,deps:[],setup:async({},use)=>{await appendFile(${JSON.stringify(log)},'acquire\\n');try{await use('late');}finally{await appendFile(${JSON.stringify(log)},'release\\n');}}}});
describe('lazy suite',{mode:'serial'},()=>{t.afterAll(async({resource})=>{await appendFile(${JSON.stringify(log)},'afterAll:'+resource+'\\n');});t('first',async()=>{await expect(true).toBe(true);});t('second',{fixtures:['resource']},async({resource})=>{await expect(resource).toBe('late');});});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.deepEqual((await readFile(log,'utf8')).trim().split('\n'),['acquire','afterAll:late','release']);assert.equal(f.releases(),1);
 }finally{await f.close();}
});

await test('run-owned environment restores exact native values after success and partial setup failure',async()=>{
 const f=await fixture();let font='1.0';
 try{
  f.driver.platformTransport={platform:'android',adb:async()=>{throw Error('Unexpected adb');},shell:async(args:string[])=>{assert.equal(args[0],'settings');assert.equal(args[2],'system');assert.equal(args[3],'font_scale');if(args[1]==='get')return Buffer.from(font);assert.equal(args[1],'put');font=args[4]!;return Buffer.alloc(0);}};
  const config=await codeConfig(f.root,`test('prepared environment',async({device})=>{const value=await device.execute({operation:'environment.read',setting:'fontScale'});await expect(value.values).toEqual(['1.1']);});`);
  await writeFile(config,(await readFile(config,'utf8')).replace("name:'fixture',project", "name:'fixture',environment:{fontScale:1.1},project"));
  for(const fail of [false,true]){f.driver.failIdentity=fail;const result=await runConfig(f.service,config);assert.equal(result.report.status,fail?'inconclusive':'passed');assert.equal(font,'1.0');const events=await f.store.events(result.report.tests[0]!.attempts[0]!.attemptId!);assert.ok(events.some(e=>e.type==='environment_prepared'));assert.ok(events.some(e=>e.type==='environment_restored'));assert.equal(events.some(e=>e.type==='environment_restore_failed'),false);}
  assert.equal(f.releases(),2);
 }finally{f.driver.failIdentity=false;await f.close();}
});

await test('serial external dependencies finish before the atomic group without closing its worker early',async()=>{
 const f=await fixture();
 try{
  const log=path.join(f.root,'atomic-order.log'),config=await codeConfig(f.root,`import {appendFile} from 'node:fs/promises';
const t=test.extend({resource:{scope:'worker',deps:[],setup:async({},use)=>{const order=[];try{await use(order);}finally{await appendFile(${JSON.stringify(log)},JSON.stringify(order)+'\\n');}}}});
describe('atomic state',{mode:'serial'},()=>{
 t('first',{id:'first'},async({resource,screen})=>{await expect(resource).toEqual(['prepare']);await expect(screen.getByTestId('next')).toHaveText('Before');await screen.getByTestId('next').tap();resource.push('first');});
 t('second',{id:'second',dependsOn:['prepare']},async({resource,screen})=>{await expect(resource).toEqual(['prepare','first']);await expect(screen.getByTestId('next')).toHaveText('Done');resource.push('second');});
});
t('prepare',{id:'prepare'},async({resource,screen})=>{await expect(screen.getByTestId('next')).toHaveText('Before');resource.push('prepare');});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(f.driver.actions,1);assert.equal(f.releases(),1);assert.equal((await readFile(log,'utf8')).trim(),'["prepare","first","second"]');
  const {collectFromConfig,orderTestCases}=await import('@vilox/wright'),collected=await collectFromConfig(config),ordered=orderTestCases(collected.cases);assert.deepEqual(ordered.map(c=>c.id),['prepare','first','second']);assert.throws(()=>orderTestCases(ordered.filter(c=>c.id!=='first'),ordered),/complete unit/);assert.throws(()=>orderTestCases(ordered.map(c=>c.id==='first'?{...c,dependsOn:['second']}:c)),/declaration order/);assert.throws(()=>orderTestCases(ordered.map(c=>c.id==='prepare'?{...c,dependsOn:['first']}:c)),/atomic units/);
 }finally{await f.close();}
});

await test('maxFailures stops new jobs, preserves queued results, and fully drains an already admitted native operation',async()=>{
 const f=await fixture();let started!:()=>void,finish!:()=>void;const ready=new Promise<void>(r=>{started=r;});
 try{
  f.driver.onAct=started;f.driver.pause=new Promise<void>(r=>{finish=r;});
  const config=await codeConfig(f.root,`test('first',async({screen})=>{await screen.getByTestId('next').tap();await expect(1).toBe(2);});test('second',async()=>{await expect(true).toBe(true);});test('third',async()=>{await expect(true).toBe(true);});`);
  await writeFile(config,(await readFile(config,'utf8')).replace('workers:1','workers:1,fullyParallel:true,maxFailures:1'));
  const run=runConfig(f.service,config);await ready;assert.equal(f.releases(),0);finish();const result=await run;
  assert.equal(result.report.summary.failed,1);assert.equal(result.report.summary.inconclusive,2);assert.equal(f.releases(),1);assert.equal(f.driver.active,0);assert.equal(result.report.tests[1]!.attempts[0]!.cleanup,'not_required');assert.match(result.report.tests[1]!.attempts[0]!.error!,/maxFailures/);
 }finally{finish?.();await f.close();}
});

await test('custom reporters load changed transitive sources freshly and cannot mutate final test results',async()=>{
 const f=await fixture();
 try{
  const destination=path.join(f.root,'versions.log'),helper=path.join(f.root,'reporter-helper.mjs');
  await writeFile(helper,`export const version='first';`);
  await writeFile(path.join(f.root,'reporter.mjs'),`import {version} from './reporter-helper.mjs';import {appendFile} from 'node:fs/promises';export default {onEnd:async(report)=>{let guarded=false;try{report.status='failed';}catch{guarded=true;}if(!guarded)throw Error('Final report was mutable');await appendFile(${JSON.stringify(destination)},version+'\\n');}};`);
  const config=await codeConfig(f.root,`test('final result',async()=>{await expect(1).toBe(1);});`);await writeFile(config,(await readFile(config,'utf8')).replace('reporters:[]',`reporters:[{type:'custom',module:'reporter.mjs'}]`));
  const first=await runConfig(f.service,config);assert.equal(first.report.status,'passed');
  await writeFile(helper,`export const version='second';`);const second=await runConfig(f.service,config);assert.equal(second.report.status,'passed');assert.notEqual(first.report.sourceHash,second.report.sourceHash);assert.deepEqual((await readFile(destination,'utf8')).trim().split('\n'),['first','second']);
 }finally{await f.close();}
});

await test('test timeout overrides and retry inheritance reach the device executor, while unknown custom actions never replay',async()=>{
 const f=await fixture();
 try{
  const config=await codeConfig(f.root,`describe('budget',{timeoutMs:3000,retries:1},()=>{test('short',{timeoutMs:1000,retries:0},async({device})=>{await device.wait(1500);});});`);
  const result=await runConfig(f.service,config);assert.notEqual(result.report.status,'passed');assert.equal(result.report.tests[0]!.attempts.length,1);assert.ok(result.report.tests[0]!.attempts[0]!.durationMs!<2000);assert.equal(f.releases(),1);
  f.driver.failAction=true;
  const registered=await codeConfig(f.root,`const move=defineAction({name:'move',parameters:actionSchema.object({id:actionSchema.string()}),result:actionSchema.object({done:actionSchema.boolean()}),call:async(params,{screen})=>{await screen.getByTestId(params.id).tap();return{done:true};}});test('registered',async()=>{await move({id:'next'});await expect(true).toBe(true);});`);
  await writeFile(registered,(await readFile(registered,'utf8')).replace('retries:0','retries:2'));
  const unknown=await runConfig(f.service,registered),attempt=unknown.report.tests[0]!.attempts[0]!;assert.equal(unknown.report.tests[0]!.attempts.length,1);assert.equal(attempt.outcome,'action_unknown');assert.equal(f.driver.actions,1);const events=await f.store.events(attempt.attemptId!);assert.ok(events.some(e=>e.type==='registered_action_failed'&&(e.data as any).dispatch==='unknown'));
 }finally{await f.close();}
});

await test('registered action cancellation retains its final audit and a wait is never a native dispatch',async()=>{
 const f=await fixture();
 try{
  const registered=await codeConfig(f.root,`const wait=defineAction({name:'delay',parameters:actionSchema.object({ms:actionSchema.number()}),result:actionSchema.object({done:actionSchema.boolean()}),call:async({ms},{device})=>{await device.wait(ms);return{done:true};}});test('short wait',async()=>{await expect((await wait({ms:10})).done).toBe(true);});test('cancelled wait',{timeoutMs:1000},async()=>{await wait({ms:2000});});`);
  const result=await runConfig(f.service,registered);assert.equal(result.report.tests[0]!.attempts[0]!.verdict,'passed');const attempt=result.report.tests[1]!.attempts[0]!;assert.equal(attempt.verdict,'failed');assert.equal(attempt.codeCleanup,'complete');assert.equal(f.driver.actions,0);
  const events=await f.store.events(attempt.attemptId!);assert.ok(events.some(e=>e.type==='registered_action_completed'&&(e.data as any).dispatch==='not_dispatched'));assert.ok(events.some(e=>e.type==='registered_action_failed'&&(e.data as any).dispatch==='not_dispatched'));
 }finally{await f.close();}
});

await test('native and DOM author assertions share one result; document changes and unsupported backends refuse dispatch',async()=>{
 const f=await fixture();const requests:any[]=[];let epoch='document-1',text='';
 try{
  const bounds={x:0,y:0,width:80,height:30,top:0,right:80,bottom:30,left:0};
  (f.driver as any).webview=async(_app:string,a:any)=>{requests.push(a);if(a.type==='list')return{targets:[{id:'app-owned',title:'Hybrid',url:'https://vilox.invalid/hybrid'}]};if(a.expectedDocumentId&&a.expectedDocumentId!==epoch)throw new (await import('@vilox/device/integration')).ActionRejectedError('WebView document changed; no mutation dispatched');if(a.type==='fill'){text=a.text;return{dispatched:true,value:text};}if(a.type==='click'){epoch='document-2';return{dispatched:true};}return{documentId:epoch,contextId:epoch,scope:'main-document',rootPath:[],url:a.expectedUrl,contextUrl:a.expectedUrl,title:'Hybrid',elementQuery:a.selector??'input,button,a,[role],textarea,select,h1,h2,h3,p,iframe',totalElements:1,complete:true,elements:[{tag:'INPUT',id:'input',role:null,text:'Hybrid value',textComplete:true,value:text,valueAvailable:true,receivesEvents:true,enabled:true,editable:true,focused:true,visible:true,bounds}]};};
  const config=await codeConfig(f.root,`test('hybrid',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible();const page=await screen.webview({url:'https://vilox.invalid/hybrid'});let invalidWait=false;try{await page.locator('#input').waitFor({state:'invalid'});}catch(error){if(error.message!=='Invalid DOM wait state')throw error;invalidWait=true;}await expect(invalidWait).toBe(true);await page.locator('#input').fill('Vilox');await expect(page.locator('#input')).toHaveValue('Vilox');await expect(page.locator('#input')).toHaveText('Hybrid value');});`);
  const passed=await runConfig(f.service,config);assert.equal(passed.report.status,'passed');assert.equal(passed.report.tests[0]!.attempts[0]!.checks.length,4);assert.ok(requests.find(a=>a.type==='fill'&&a.expectedDocumentId==='document-1'));
  const stale=await codeConfig(f.root,`test('navigation',async({screen})=>{const page=await screen.webview({url:'https://vilox.invalid/hybrid'});await page.locator('#navigate').click();await page.locator('#input').fill('must not dispatch');});`);
  const blocked=await runConfig(f.service,stale);assert.notEqual(blocked.report.status,'passed');assert.equal(requests.filter(a=>a.type==='fill'&&a.text==='must not dispatch').length,1);assert.equal(text,'Vilox');assert.match(blocked.report.tests[0]!.attempts[0]!.error!,/document changed/);
  let discovery=0;const webview=(f.driver as any).webview;(f.driver as any).webview=async(app:string,a:any)=>{if(a.type==='list'&&++discovery===2)await new Promise(resolve=>setTimeout(resolve,200));return webview(app,a);};
  const late=await codeConfig(f.root,`test('expired DOM lookup',async({screen})=>{const page=await screen.webview({url:'https://vilox.invalid/hybrid'});await page.locator('#input').fill('late input',{timeoutMs:50});});`);
  const timedOut=await runConfig(f.service,late);assert.notEqual(timedOut.report.status,'passed');assert.equal(requests.filter(a=>a.type==='fill'&&a.text==='late input').length,0,'A catalog response past the action deadline cannot dispatch input');const lateEvents=await f.store.events(timedOut.report.tests[0]!.attempts[0]!.attemptId!);assert.ok(lateEvents.some(e=>e.type==='webview_failed'&&(e.data as any).dispatched===false));assert.equal(lateEvents.some(e=>e.type==='action_unknown'),false);assert.equal(f.releases(),3);
  delete(f.driver as any).webview;const unavailable=await runConfig(f.service,stale);assert.notEqual(unavailable.report.status,'passed');assert.match(unavailable.report.tests[0]!.attempts[0]!.error!,/DOM backend/);
 }finally{await f.close();}
});

await test('authored value, soft and polling assertions share the final report and cannot poll mutations',async()=>{
 const f=await fixture();
 try{
  const config=await codeConfig(f.root,`test('values',async({screen})=>{await expect({n:2,list:['a']}).toMatchObject({n:2});await expect(NaN).toBe(NaN);await expect([1,2]).toContain(2);let reads=0;await expect.poll(()=>++reads,{timeoutMs:500,intervalMs:10}).toBeGreaterThan(2);await expect.soft(1).toBe(2);await screen.getByTestId('next').tap();await expect(screen.getByText('Done')).toBeVisible();});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'failed');assert.equal(f.driver.actions,1);assert.ok(result.report.tests[0]!.attempts[0]!.checks.some(check=>check.description==='Value toBe'&&check.verdict==='failed'));
  const readonly=await codeConfig(f.root,`test('read only',async({screen})=>{await expect.poll(()=>screen.getByTestId('next').tap(),{timeoutMs:100,intervalMs:10}).toBeUndefined();});`);
  const blocked=await runConfig(f.service,readonly);assert.equal(blocked.report.status,'inconclusive');assert.equal(f.driver.actions,1);
  const matching=await codeConfig(f.root,`import {z} from ${JSON.stringify(import.meta.resolve('zod'))};test('comparison edge cases',async()=>{const actual={n:1};actual.self=actual;const expected={n:1};expected.self=expected;await expect(actual).toMatchObject(expected);await expect({when:new Date(0)}).not.toMatchObject({when:new Date(1)});await expect([1,2]).not.toMatchObject([1]);await expect({items:[{optional:undefined}]}).toHaveProperty(['items',0,'optional'],undefined);const parsed=await expect({n:'4'}).toMatchSchema(z.object({n:z.coerce.number()}));await expect(parsed).toEqual({n:4});await expect(Infinity).toBeCloseTo(Infinity);expect.poll(async()=>{await new Promise(r=>setTimeout(r,20));return 7;},{timeoutMs:300,intervalMs:10}).toBe(7);});`);
  const matched=await runConfig(f.service,matching);assert.equal(matched.report.summary.passed,1);assert.equal(matched.report.tests[0]!.attempts[0]!.checks.length,8);
 }finally{await f.close();}
});

await test('unsupported recording is rejected without creating an orphan cleanup resource',async()=>{
 const f=await fixture();let captures=0;
 try{
  Object.defineProperty(f.driver,'recordingSupported',{value:false});f.driver.createRecording=()=>{captures++;throw Error('must not start');};
  const config=await codeConfig(f.root,`test('requires video',async({screen})=>{await screen.getByTestId('next').tap();});`);
  await writeFile(config,(await readFile(config,'utf8')).replace("name:'fixture',project:","name:'fixture',captureVideo:true,project:"));
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'inconclusive');assert.equal(captures,0);assert.equal(f.driver.actions,0);assert.equal(f.releases(),1);assert.equal(result.report.tests[0]!.attempts[0]!.cleanup,'complete');
  assert.equal((await f.service.call<any>('workspace.state')).pendingCleanup.length,0);
 }finally{await f.close();}
});

await test('skip and focus are collection decisions, never device successes',async()=>{
 const f=await fixture();
 try{
  const skipped=await codeConfig(f.root,`test.skip('not ready','Waiting for an explicit fixture',()=>{throw Error('must not execute');});`);
  const result=await runConfig(f.service,skipped);assert.equal(result.report.status,'skipped');assert.equal(result.report.summary.skipped,1);assert.equal(result.report.summary.passed,0);assert.equal(f.releases(),0);
  const dependent=await codeConfig(f.root,`test('base',{id:'base',skip:'Missing explicit fixture'},()=>{throw Error('must not execute');});test('dependent',{dependsOn:['base']},()=>{throw Error('must not execute');});`);
  const blocked=await runConfig(f.service,dependent);assert.equal(blocked.report.summary.skipped,1);assert.equal(blocked.report.summary.inconclusive,1);assert.equal(f.releases(),0);
  const only=await codeConfig(f.root,`test('ignored',()=>{throw Error('must not execute');});test.only('selected',async()=>{await expect(2+2).toBe(4);});`);
  const focused=await runConfig(f.service,only);assert.equal(focused.report.summary.passed,1);assert.equal(focused.report.tests.length,1);
  const text=await readFile(only,'utf8');await writeFile(only,text.replace("testDir:'.'","testDir:'.',forbidOnly:true"));await assert.rejects(runConfig(f.service,only),/Focused tests are forbidden/);
 }finally{await f.close();}
});
await test('one Service session serializes mutations and refuses an observation consumed by another request',async()=>{
  const f=await fixture();try{
    const s=await f.service.call<any>('debug.start',{deviceId:device.id,appId:'dev.example'});
    const results=await Promise.allSettled([1,2].map(()=>f.service.call('debug.act',{sessionId:s.sessionId,action:{type:'back',observationId:s.observation.id}})));
    assert.equal(f.driver.peak,1);assert.equal(f.driver.actions,1);assert.equal(results.filter(r=>r.status==='rejected').length,1);
    f.driver.failClose=true;await assert.rejects(f.service.call('debug.close',{sessionId:s.sessionId}),/still alive/);assert.equal(f.releases(),0);
    f.driver.failClose=false;await f.service.call('debug.close',{sessionId:s.sessionId});assert.equal(f.releases(),1);
  }finally{await f.close();}
});
await test('current-window attachment uses owned guarded sessions without launching and retains a dialog-closing receipt',async()=>{
 const f=await fixture();
 try{
  f.driver.currentAppId='com.vivo.frameworkui';f.driver.done=true;
  const attached=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:f.driver.currentAppId,screenshot:false});
  assert.equal(attached.connection,'attach');assert.equal(f.driver.attachments,1);assert.equal(f.driver.launches,0);assert.equal(attached.observation.elements[0].text,'Done');
  const started=(await f.store.events(attached.sessionId)).find(event=>event.type==='debug_started')!;
  assert.equal((started.data as any).connection,'attach');assert.equal((started.data as any).launch,undefined);
  const state=await f.service.call<any>('workspace.state');assert.equal(state.debugSessions[0].connection,'attach');
  f.driver.onAct=()=>{f.driver.currentAppId='dev.example';};
  const receipt=await f.service.call<any>('debug.act',{sessionId:attached.sessionId,action:{type:'tap',elementId:'next',observationId:attached.observation.id},screenshot:false});
  assert.equal(receipt.requiresObservation,true);assert.equal(f.driver.actions,1);
  await assert.rejects(f.service.call('debug.act',{sessionId:attached.sessionId,action:{type:'tap',elementId:'next',observationId:attached.observation.id}}),/fresh observation/);
  await f.service.call('debug.close',{sessionId:attached.sessionId});assert.equal(f.releases(),1);
  const app=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:'dev.example',screenshot:false});assert.equal(app.observation.appId,'dev.example');assert.equal(f.driver.launches,0);
  await f.service.call('debug.close',{sessionId:app.sessionId});assert.equal(f.releases(),2);
 }finally{await f.close();}
});
await test('attachment rejects a different or changing native window and unsupported drivers while releasing ownership',async()=>{
 for(const mode of ['different','changing','unsupported'] as const){
  const f=await fixture();
  try{
   if(mode==='different')f.driver.currentAppId='other.app';
   if(mode==='changing')f.driver.onObserve=()=>{f.driver.currentAppId='other.app';};
   if(mode==='unsupported')(f.driver as Driver).attach=undefined;
   await assert.rejects(f.service.call('debug.attach',{deviceId:device.id,appId:'dev.example',screenshot:false}),mode==='unsupported'?/attachment is unavailable/:/identity differs|Foreground App/);
   assert.equal(f.driver.launches,0);assert.equal(f.driver.actions,0);assert.equal(f.releases(),1);assert.equal(f.driver.closed,1);
   assert.equal((await f.service.call<any>('workspace.state')).debugSessions.length,0);
  }finally{await f.close();}
 }
});
await test('attachment refuses restart options before acquiring a device',async()=>{
 const f=await fixture();
 try{for(const restartApp of [false,true])await assert.rejects(f.service.call('debug.attach',{deviceId:device.id,appId:'dev.example',restartApp}),/does not accept restartApp/);assert.equal(f.driver.attachments,0);assert.equal(f.driver.launches,0);assert.equal(f.driver.closed,0);assert.equal(f.releases(),0);}finally{await f.close();}
});
await test('manual semantic sessions can request tree-only observations through launch and action readback',async()=>{
  const f=await fixture();try{
    f.driver.onObserve=options=>{if(options?.screenshot!==false)throw Error('Dynamic App has no aligned screenshot');};
    const started=await f.service.call<any>('debug.start',{deviceId:device.id,appId:'dev.example',screenshot:false});
    const action=await f.service.call<any>('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false});
    assert.equal(action.requiresObservation,false);assert.equal(f.driver.actions,1);
    await f.service.call('debug.close',{sessionId:started.sessionId});assert.equal(f.releases(),1);
  }finally{await f.close();}
});
await test('explicit observation requests reach launch, attachment, reads and post-action evidence',async()=>{
 const f=await fixture(),request={tree:{scope:'app' as const,completeness:'complete' as const},image:'context' as const};
 try{
  f.driver.onObserve=options=>assert.deepEqual(options?.request,request);
  const started=await f.service.call<any>('debug.start',{deviceId:device.id,appId:'dev.example',request});
  const fresh=await f.service.call<any>('debug.observe',{sessionId:started.sessionId,request});
  const action=await f.service.call<any>('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:fresh.observation.id},request});assert.equal(action.requiresObservation,false);assert.equal(f.driver.actions,1);
  await f.service.call('debug.close',{sessionId:started.sessionId});
  const attached=await f.service.call<any>('debug.attach',{deviceId:device.id,appId:'dev.example',request});await f.service.call('debug.close',{sessionId:attached.sessionId});assert.equal(f.releases(),2);
 }finally{await f.close();}
});
await test('unknown manual action cannot be retried by observing again',async()=>{
  const f=await fixture();try{
    const s=await f.service.call<any>('debug.start',{deviceId:device.id,appId:'dev.example'});f.driver.failAction=true;
    await assert.rejects(f.service.call('debug.act',{sessionId:s.sessionId,action:{type:'back',observationId:s.observation.id}}),/unknown/);
    let transitions=0;f.driver.onObserve=()=>{if(++transitions<=2)throw new ObservationUnavailableError('Completed native read during window transition');};
    const fresh=await f.service.call<any>('debug.observe',{sessionId:s.sessionId});
    assert.equal(transitions,3);assert.equal((await f.store.events(s.sessionId)).filter(event=>event.type==='debug_observation_unavailable').length,2);
    await assert.rejects(f.service.call('debug.act',{sessionId:s.sessionId,action:{type:'back',observationId:fresh.observation.id}}),/unknown/);assert.equal(f.driver.actions,1);
    let failedReads=0;f.driver.onObserve=()=>{failedReads++;throw Error('Read transport closed');};
    await assert.rejects(f.service.call('debug.observe',{sessionId:s.sessionId}),/transport closed/);assert.equal(failedReads,1);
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
    await writeFile(path.join(f.root,'other.vilox.mjs'),`import {test,expect} from ${JSON.stringify(module)};test('second',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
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

await test('observation deltas reconstruct current IDs, parent links and order without inventing removals',async()=>{
 const {diffObservation,applyObservationDelta}=await import('@vilox/device/integration');
 const driver=new MockDriver(),initial=await driver.observe();
 const root={...initial.elements[0]!,id:'old-root',nativeId:'root',text:'',parentId:undefined};
 const child={...initial.elements[0]!,id:'old-child',nativeId:'child',parentId:root.id,text:'Before'};
 const before={...initial,elements:[root,child]},after={...initial,id:'after',elements:[{...root,id:'new-root'},{...child,id:'new-child',parentId:'new-root',text:'After'},{...child,id:'added',nativeId:'added',parentId:'new-root',text:'New'}]};
 const delta=diffObservation(before,after);assert.equal(delta.kind,'delta');assert.equal(delta.changed.length,1);assert.equal(delta.added.length,1);assert.deepEqual(applyObservationDelta(before,delta).elements,after.elements);
 assert.throws(()=>applyObservationDelta({...before,id:'other'},delta),/baseline/);
 const incomplete=diffObservation(before,{...after,treeComplete:false,elements:[after.elements[0]!]});assert.equal(incomplete.kind,'delta');assert.deepEqual(incomplete.removed,['old-child']);const restored=applyObservationDelta(before,incomplete);assert.equal(restored.treeComplete,false);assert.deepEqual(restored.elements,[after.elements[0]!]);
 const anonymous={...root,nativeId:undefined},mixedBefore={...before,elements:[anonymous,child,{...child,id:'duplicate-a',nativeId:'duplicate'},{...child,id:'duplicate-b',nativeId:'duplicate'}]},mixedAfter={...after,elements:[{...anonymous,id:'new-root'},{...child,id:'new-child',parentId:'new-root'},{...child,id:'duplicate-new-a',nativeId:'duplicate',parentId:'new-root'},{...child,id:'duplicate-new-b',nativeId:'duplicate',parentId:'new-root'}]};
 const mixed=diffObservation(mixedBefore,mixedAfter);assert.equal(mixed.kind,'delta');assert.equal(mixed.changed.length,1);assert.equal(mixed.added.length,3);assert.deepEqual(applyObservationDelta(mixedBefore,mixed).elements,mixedAfter.elements);
});

await test('test steps, attachments and worker console output share redacted attempt evidence',async()=>{
 const f=await fixture(),previous=process.env.VILOX_TEST_SECRET;process.env.VILOX_TEST_SECRET='registered-test-secret';
 try{
  const config=await codeConfig(f.root,`test('diagnostics',async({screen,testInfo})=>{await test.step('outer',async()=>{await test.step('inner',async()=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});});await testInfo.attach('context',{contentType:'text/plain',body:'secret='+process.env.VILOX_TEST_SECRET});console.log('console='+process.env.VILOX_TEST_SECRET);});`);
  await writeFile(config,(await readFile(config,'utf8')).replace("appId:'dev.example'","appId:'dev.example',secretEnv:{password:'VILOX_TEST_SECRET'}"));
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');
  const attempt=result.report.tests[0]!.attempts[0]!,events=await f.store.events(attempt.attemptId!),steps=events.filter(e=>e.type==='test_step').map(e=>e.data as any),attachments=events.filter(e=>e.type==='test_attachment').map(e=>e.data as any);
  assert.equal(steps.length,4);assert.equal(steps[1].parentId,steps[0].id);assert.equal(steps[3].phase,'completed');assert.deepEqual(attachments.map(a=>a.name).sort(),['context','stdout']);
  for(const attachment of attachments){const text=await readFile(f.store.file(attachment.path),'utf8');assert.equal(text.includes('registered-test-secret'),false);assert.match(text,/REDACTED/);}
 }finally{if(previous===undefined)delete process.env.VILOX_TEST_SECRET;else process.env.VILOX_TEST_SECRET=previous;await f.close();}
});

await test('code-suite action budgets apply to each test rather than being consumed by the preceding case',async()=>{
 const f=await fixture();try{
  const config=await codeConfig(f.root,`for(const name of ['first','second'])test(name,async({device,screen})=>{await device.back();await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
  await writeFile(config,(await readFile(config,'utf8')).replace("appId:'dev.example'","appId:'dev.example',caseMaxActions:1"));
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(result.report.summary.passed,2);assert.equal(f.driver.backs,2);
 }finally{await f.close();}
});

await test('fully parallel independent cases reserve different matching devices from one target',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-parallel-')),store=new Store(root),held=new Set<string>();let peak=0;
 const devices=[{...device,id:'parallel-one'},{...device,id:'parallel-two'}];
 const service=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>devices,open:selected=>{const observed=new MockDriver();return{device:selected,appIdentity:async()=>({appId:'dev.example'}),launch:async()=>{await new Promise(resolve=>setTimeout(resolve,100));},observe:async()=>({...await observed.observe(),deviceId:selected.id}),act:async()=>{},close:async()=>{},createRecording:()=>({start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})})};},acquire:async(_store,id)=>{held.add(id);peak=Math.max(peak,held.size);return async()=>{held.delete(id);};}}});await service.init();
 try{
  const config=await codeConfig(root,`for(const name of ['first','second'])test(name,async({screen})=>{await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
  await writeFile(config,(await readFile(config,'utf8')).replace('workers:1','workers:2,fullyParallel:true'));
  const result=await runConfig(service,config);assert.equal(result.report.status,'passed',JSON.stringify(result.report.tests));assert.equal(peak,2);assert.equal(new Set(result.report.tests.map(t=>t.attempts[0]!.deviceId)).size,2);assert.equal(held.size,0);
 }finally{await service.close();store.close();await rm(root,{recursive:true,force:true});}
});

await test('secret redaction preserves protocol identity and verdicts while protecting content',async()=>{
 const f=await fixture();try{
  const collector=new EvidenceCollector(f.store,'redaction_protocol');collector.secrets.register('a');
  const frame=await f.driver.observe();frame.screenshot=Buffer.from('image bytes').toString('base64');
  const clean=collector.secrets.modelInput({project:{appId:'dev.example'},observation:{...frame,imageHash:'a'.repeat(64)}});
  assert.equal(clean.observation.id,frame.id);assert.equal(clean.observation.screenshot,frame.screenshot);assert.equal(clean.observation.imageHash,'a'.repeat(64));
  const check=collector.secrets.check({checkId:'case_a',verdict:'passed',evidenceIds:['frame_a'],expected:'a',actual:'a'});assert.equal(check.verdict,'passed');assert.equal(check.checkId,'case_a');assert.equal(check.actual,'[REDACTED]');
  await collector.action('test_attachment',{caseId:'case_a',path:'artifacts/attempt_a/file.txt',name:'a'});
  const event=(await f.store.events('redaction_protocol'))[0]!.data as any;assert.equal(event.caseId,'case_a');assert.equal(event.path,'artifacts/attempt_a/file.txt');assert.equal(event.name,'[REDACTED]');
  assert.equal(collector.secrets.canPersist({type:'fill',text:'a'}),false);
  collector.secrets.register('D');collector.secrets.register('a+b');assert.equal(collector.secrets.text('a+b D'),'[REDACTED] [REDACTED]');
 }finally{await f.close();}
});

await test('report timeline links actions and assertions only to owned observation evidence',async()=>{
 const {assembleTrace}=await import('../report-trace.js');const f=await fixture();try{
  f.driver.screenshot=Buffer.from('image').toString('base64');const config=await codeConfig(f.root,`test('flow',async({screen})=>{await screen.getByTestId('next').tap();await expect(screen.getByText('Done')).toBeVisible();});`);
  const suite=await runConfig(f.service,config),reportId=suite.report.tests[0]!.attempts[0]!.reportId!;
  const trace:any=await f.service.call('report.trace',{id:reportId});assert.ok(trace.rows.some((row:any)=>row.type==='action_intent'&&row.screenshot));assert.ok(trace.checks.some((check:any)=>check.evidence.some((e:any)=>e.eventId)));
  const events=await f.store.events(trace.attempt.id);assert.throws(()=>assembleTrace(trace.report,{...trace.attempt,id:'foreign'},trace.evidence,events),/ownership/);
  const changed=structuredClone(events);const frame=changed.find(event=>event.type==='observation')!;(frame.data as any).artifacts.screenshot='artifacts/foreign/image.png';const sanitized=assembleTrace(trace.report,trace.attempt,trace.evidence,changed);assert.equal(sanitized.rows.find(row=>row.id===frame.id)!.screenshot,undefined);
 }finally{await f.close();}
});

await test('worker fixtures are reused inside one target attempt and finish before the final result',async()=>{
 const f=await fixture();try{
  const lifecycle=path.join(f.root,'worker-lifecycle.txt'),module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  await writeFile(path.join(f.root,'worker.vilox.mjs'),`import {test as base,expect} from ${JSON.stringify(module)};import {appendFile} from 'node:fs/promises';
  const test=base.extend({shared:{scope:'worker',deps:['workerInfo'],setup:async({workerInfo},use)=>{await appendFile(${JSON.stringify(lifecycle)},'open:'+workerInfo.workerId+'\\n');try{await use({id:workerInfo.workerId,count:0});}finally{await appendFile(${JSON.stringify(lifecycle)},'closed\\n');}}}});
  test('first shared',async({shared,screen})=>{if(++shared.count!==1)throw Error('first count');await expect(screen.getByText('Before')).toBeVisible();});
  test('second shared',async({shared,screen})=>{if(++shared.count!==2)throw Error('not shared');await expect(screen.getByText('Before')).toBeVisible();});`);
  const config=path.join(f.root,'workers.config.mjs');await writeFile(config,`export default {testDir:'.',testMatch:['worker.vilox.mjs'],reporters:[],targets:[{name:'worker-target',project:{id:'workers',name:'Workers',platform:'android',appId:'dev.example'}}]};`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(result.report.summary.passed,2);assert.match(await readFile(lifecycle,'utf8'),/^open:[^\n]+\nclosed\n$/);
 }finally{await f.close();}
});

await test('foreign-only trees and negative filters in partial trees cannot establish an App assertion',async()=>{
 const f=await fixture();try{
  const base=await f.driver.observe(),foreign={...base,elements:base.elements.map(element=>({...element,packageName:'another.app'}))};
  assert.notEqual(evaluate(CheckSchema.parse({id:'foreign',kind:'ui_text',description:'App text',expected:'Before'}),foreign,undefined).verdict,'passed');
  const inherited={...base,elements:[{...base.elements[0]!,id:'foreign-root',packageName:'another.app',text:'Root'}, {...base.elements[0]!,parentId:'foreign-root'}]};
  assert.notEqual(evaluate(CheckSchema.parse({id:'inherited',kind:'ui_text',description:'App text',expected:'Before'}),inherited,undefined).verdict,'passed');
  const selector={kind:'filter',locator:{resourceId:'next'},hasNotText:'Hidden danger'};
  assert.equal(evaluate(CheckSchema.parse({id:'negative',kind:'ui_locator',description:'safe target',elementSelector:selector,locatorProperty:'present',expected:true}),{...base,treeComplete:false},undefined).verdict,'inconclusive');
 }finally{await f.close();}
});

await test('a killed code process cannot kill the device owner, retry unknown cleanup, or dispatch the next case',async()=>{
 const f=await fixture();try{
  const config=await codeConfig(f.root,`test('terminated process',async()=>{console.error('diagnostic before native process death');await new Promise(resolve=>setTimeout(resolve,20));process.kill(process.pid,'SIGKILL');});test('must not dispatch',async({screen})=>{await screen.getByTestId('next').tap();});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'inconclusive');assert.equal(f.driver.actions,0);assert.equal(result.report.tests[0]!.attempts[0]!.codeCleanup,'unknown');
  const evidence:any=await f.service.call('evidence.get',{id:(await f.service.call<any>('report.get',{id:result.report.tests[0]!.attempts[0]!.reportId!})).evidenceBundleId});
  const logs=await Promise.all(evidence.artifacts.filter((file:string)=>file.endsWith('.txt')).map((file:string)=>readFile(f.store.file(file),'utf8')));assert.ok(logs.some(log=>log.includes('diagnostic before native process death')));
  const processes=await f.store.list<any>('native-processes');assert.ok(processes.some(p=>p.role.startsWith('code_worker_')&&p.signal==='SIGKILL'));assert.ok(processes.every(p=>p.state==='closed'));
  const state:any=await f.service.call('workspace.state');assert.deepEqual(state.activeOperations,[]);assert.deepEqual(state.pendingCleanup,[]);
  assert.equal((await f.service.call<any[]>('devices')).length,1);
 }finally{await f.close();}
});

await test('portable evidence exports verify copied bytes and reject tampering or overwriting',async()=>{
 const {verifyReportExport}=await import('../report-export.js');const f=await fixture();try{
  const config=await codeConfig(f.root,`test('portable',async({screen})=>{await expect(screen.getByText('Before')).toBeVisible();});`),suite=await runConfig(f.service,config),id=suite.report.tests[0]!.attempts[0]!.reportId!,directory=path.join(f.root,'export');
  const exported:any=await f.service.call('report.export',{id,directory});assert.equal(exported.index,path.join(directory,'index.html'));assert.equal((await verifyReportExport(directory)).verified,true);
  await assert.rejects(f.service.call('report.export',{id,directory}),/exist/);
  await writeFile(path.join(directory,'trace.json'),'changed');await assert.rejects(verifyReportExport(directory),/hash mismatch/);
 }finally{await f.close();}
});

await test('a running Service refuses execution when its runtime identity differs from disk',async()=>{
 const f=await fixture();try{const config=await codeConfig(f.root,`test('must not run',async()=>{throw Error('unexpected');});`);(f.service as any).buildId='stale';await assert.rejects(runConfig(f.service,config),(error:any)=>error.code==='RUNTIME_CHANGED');assert.equal(f.driver.actions,0);assert.equal(f.releases(),0);}
 finally{await f.close();}
});

await test('authored native operations reuse the current lease and expose their receipts as evidence',async()=>{
 const f=await fixture();try{
  const config=await codeConfig(f.root,`test('native port',async({device,screen})=>{const identity=await device.execute({operation:'apps.info',appId:'dev.example'});if(identity.appId!=='dev.example')throw Error('wrong App');await expect(screen.getByText('Before')).toBeVisible();});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(f.releases(),1);const events=await f.store.events(result.report.tests[0]!.attempts[0]!.attemptId!);assert.ok(events.some(event=>event.type==='device_operation_completed'));
 }finally{await f.close();}
});

await test('authored observation queries use the insight port and are revalidated inside the code worker',async()=>{
 let valid=true;const requests:any[]=[];const model:WrightModel={plan:async()=>[],decide:async()=>({status:'done',summary:'unused'}),query:async input=>{requests.push(input);return valid?{label:'Before',count:1}:{label:'Other',count:'invalid'};}};
 const f=await fixture(()=>model);try{const module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href;
  const config=await codeConfig(f.root,`test('placeholder',async()=>{});`);
  await writeFile(path.join(f.root,'case.vilox.mjs'),`import {test,expect,z} from ${JSON.stringify(module)};test('structured insight',async({agent,screen})=>{const value=await agent.query('Read the visible status label and count',z.object({label:z.literal('Before'),count:z.number().int().positive()}));if(value.count!==1)throw Error('wrong count');await expect(screen.getByText(value.label)).toBeVisible();});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(requests.length,1);assert.equal(requests[0].instruction,'Read the visible status label and count');assert.equal('history' in requests[0],false);
  const events=await f.store.events(result.report.tests[0]!.attempts[0]!.attemptId!);assert.ok(events.some(event=>event.type==='model_call_completed'&&(event.data as any).role==='insight'));
  valid=false;const rejected=await runConfig(f.service,config);assert.notEqual(rejected.report.status,'passed');assert.match(rejected.report.tests[0]!.attempts[0]!.error!,/Invalid input/);
 }finally{await f.close();}
});

await test('authored temporal insight stores bounded frame evidence and revalidates the result',async()=>{
 let valid=true;const requests:any[]=[];const model:WrightModel={plan:async()=>[],decide:async()=>({status:'done',summary:'unused'}),queryTimeline:async input=>{requests.push(input);return valid?{changed:false,frames:input.timeline.frames.length}:{changed:'invalid',frames:0};}};
 const f=await fixture(()=>model);try{const module=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=await codeConfig(f.root,`test('placeholder',async()=>{});`);
  await writeFile(path.join(f.root,'case.vilox.mjs'),`import {test,expect,z} from ${JSON.stringify(module)};test('temporal insight',async({agent,screen})=>{const value=await agent.watch('Determine whether the visible screen changes during this window',z.object({changed:z.boolean(),frames:z.number().int().min(2)}),{durationMs:500,intervalMs:100,maxFrames:3});if(value.changed)throw Error('unexpected change');await expect(screen.getByText('Before')).toBeVisible();});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(requests.length,1);assert.equal(requests[0].timeline.frames.length,3);assert.equal(requests[0].timeline.source,'fixture-snapshot');assert.equal(requests[0].timeline.mode,'snapshot');assert.equal(requests[0].observation.screenshot,undefined);assert.equal(new Set(requests[0].timeline.frames.map((frame:any)=>frame.imageHash)).size,1);
  const attempt=result.report.tests[0]!.attempts[0]!,events=await f.store.events(attempt.attemptId!);const temporal=events.find(event=>event.type==='temporal_observation')!;assert.equal((temporal.data as any).frameCount,3);assert.equal((temporal.data as any).uniqueImages,1);assert.equal(JSON.stringify(temporal.data).includes('iVBOR'),false);
  valid=false;const rejected=await runConfig(f.service,config);assert.notEqual(rejected.report.status,'passed');assert.match(rejected.report.tests[0]!.attempts[0]!.error!,/Invalid input/);
 }finally{await f.close();}
});

await test('agent waitFor reviews fresh observations until independent evidence passes',async()=>{
 let calls=0;const observations:string[]=[];const model:WrightModel={plan:async()=>[],decide:async()=>({status:'done',summary:'unused'}),review:async input=>{calls++;observations.push(input.observation.id);return{observationId:input.observation.id,verdict:calls===1?'inconclusive':'passed',reason:calls===1?'Waiting for visible evidence':'Visible now',evidence:calls===1?'Not established':'Fixture evidence'};}};
 const f=await fixture(()=>model);f.driver.screenshot=Buffer.from('fixture pixels').toString('base64');try{const config=await codeConfig(f.root,`test('wait for reviewed state',async({agent,screen})=>{await agent.waitFor('The Ready state is visibly established',{timeoutMs:2000,intervalMs:100});await expect(screen.getByText('Before')).toBeVisible();});`);
  const result=await runConfig(f.service,config);assert.equal(result.report.status,'passed');assert.equal(calls,2);assert.equal(new Set(observations).size,2);
  const events=await f.store.events(result.report.tests[0]!.attempts[0]!.attemptId!);assert.equal(events.filter(event=>event.type==='model_call_completed'&&(event.data as any).role==='reviewer').length,2);
 }finally{await f.close();}
});

await test('120 dependency-ordered cases each receive a fresh action budget without a default suite deadline',async()=>{
 const {ViloxConfigSchema}=await import('../../packages/wright/dist/authoring/config.js');const configShape=ViloxConfigSchema.parse({targets:[{name:'one',project:{id:'one',name:'One',platform:'android',appId:'dev.example'}}]});assert.equal(configShape.caseTimeoutMs,600000);assert.equal(configShape.suiteTimeoutMs,undefined);
 const f=await fixture();try{
  const config=await codeConfig(f.root,`for(let index=0;index<120;index++)test('case '+index,{id:'case_'+index,dependsOn:index?['case_'+(index-1)]:[]},async({device,screen})=>{await device.back();await expect(screen.getByText('Before')).toBeVisible({timeoutMs:0});});`);
  const source=await readFile(config,'utf8');await writeFile(config,source.replace("appId:'dev.example'","appId:'dev.example',caseMaxActions:1"));const result=await runConfig(f.service,config);assert.equal(result.report.summary.passed,120);assert.equal(f.driver.backs,120);assert.equal(f.releases(),1);
 }finally{await f.close();}
});

await test('DOM deadlines settle the admitted native input and preserve a confirmed rejection instead of a timer-based unknown outcome',async()=>{
 const f=await fixture();let filled=0;
 try{
  const bounds={x:0,y:0,width:80,height:30,top:0,right:80,bottom:30,left:0};
  (f.driver as any).webview=async(_app:string,a:any)=>{
   if(a.type==='list')return{targets:[{id:'owned',title:'Hybrid',url:'https://vilox.invalid/hybrid'}]};
   if(a.type==='fill'){filled++;await new Promise(resolve=>setTimeout(resolve,80));throw new (await import('@vilox/device/integration')).ActionRejectedError('Target not actionable; no mutation dispatched');}
   return{documentId:'doc',contextId:'doc',scope:'main-document',rootPath:[],url:a.expectedUrl,contextUrl:a.expectedUrl,title:'Hybrid',elementQuery:a.selector??'input,button,a,[role],textarea,select,h1,h2,h3,p,iframe',totalElements:1,complete:true,elements:[{tag:'INPUT',id:'input',role:null,text:'',textComplete:true,value:'',valueAvailable:true,receivesEvents:true,enabled:false,editable:false,focused:false,visible:true,bounds}]};
  };
  const config=await codeConfig(f.root,`test('settled DOM input',async({screen})=>{const page=await screen.webview({url:'https://vilox.invalid/hybrid'});await page.locator('#input').fill('forbidden',{timeoutMs:30});});`);
  const result=await runConfig(f.service,config),attempt=result.report.tests[0]!.attempts[0]!;assert.notEqual(attempt.verdict,'passed');assert.equal(attempt.cleanup,'complete');assert.equal(filled,1);
  const events=await f.store.events(attempt.attemptId!);assert.ok(events.some(e=>e.type==='webview_failed'&&(e.data as any).dispatched===false));assert.equal(events.some(e=>e.type==='action_unknown'),false);
 }finally{await f.close();}
});
