import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,readFile,writeFile,mkdir,realpath,symlink,rm} from 'node:fs/promises';
import os from 'node:os';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {toProjectInput,ProjectInputSchema,type Project,type TestPlan,type TestReport,type RunSpec,type Device,type Observation,type Action} from '@vilox/wright';
import {ActionRejectedError,FrameWaitTimeoutError,encodePng,type Driver,type DeviceAllocator} from '@vilox/device/integration';
import {Service} from '../service.js';
import {Store} from '../store.js';
import {startServer} from '../server.js';
import {connectWorkspace} from '../workspace-connection.js';
import {verifyReportExport} from '../report-export.js';
import {stripTypeScriptTypes} from 'node:module';

const projectInput={id:'journey',name:'Journey',platform:'android' as const,appId:'dev.vilox.demo'};
const explicitRequest=(projectId:string,appId='dev.vilox.demo')=>({projectId,title:'Foreground journey',goal:'Remain in the selected App',cases:[{id:'foreground',title:'Foreground',goal:'The selected App is visible',steps:[{id:'observe',title:'Observe',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'app',kind:'foreground',description:'Selected App',target:appId,expected:appId}]}]});

class JourneyDriver implements Driver{
  sequence=0;actions=0;closed=0;done=false;failClose=false;screenSources=0;screenCloses=0;launches:boolean[]=[];
  constructor(readonly device:Device){}
  async appIdentity(appId:string){return{appId,contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}};}
  async launch(_appId:string,restart=true){this.launches.push(restart);if(restart)this.done=false;}
  async observe():Promise<Observation>{return{id:`observation_${++this.sequence}`,deviceId:this.device.id,appId:'dev.vilox.demo',at:new Date().toISOString(),width:200,height:300,tree:'{}',treeComplete:true,elements:[{id:'button',resourceId:'submit',text:this.done?'Done':'Submit',description:'Submit',className:'Button',role:'button',clickable:true,enabled:true,visible:true,bounds:[10,10,100,60]}]};}
  async act(action:Action){this.actions++;if(action.type==='tap')this.done=true;}
  async close(){this.closed++;if(this.failClose)throw Error('Fixture bridge unavailable');}
  async openFrameSource(){const source=++this.screenSources;let sequence=0,closed=false;return{deviceId:this.device.id,source:'journey-live-'+source,mode:'continuous' as const,latest:()=>undefined,next:async()=>{if(closed)throw Error('closed');return{sequence:++sequence,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,bytes:encodePng(2,3,Buffer.alloc(24,source))};},close:async()=>{if(!closed){closed=true;this.screenCloses++;}}};}
  createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
async function fixture(){
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-product-journey-'));
  const devices:Device[]=[{id:'journey-android',name:'Android fixture',platform:'android',kind:'physical',status:'device'},{id:'journey-ios',name:'iOS fixture',platform:'ios',kind:'simulator',status:'device'}];
  const drivers=new Map(devices.map(device=>[device.id,new JourneyDriver(device)]));let releases=0;
  const selected:{model?:string;platform:string;schemaPath?:string}[]=[];
  const allocator:DeviceAllocator={list:async()=>devices,open:device=>drivers.get(device.id)!,acquire:async()=>async()=>{releases++;}};
  const store=new Store(root),service=new Service(store,{deviceAllocator:allocator,profilePlugins:[],modelFactory:project=>{selected.push({model:project.model?.model,platform:project.platform,schemaPath:project.schemaPath});return undefined;}});
  await service.init();
  return{root,store,service,devices,drivers,selected,releases:()=>releases,close:async()=>{for(const driver of drivers.values())driver.failClose=false;await service.close();store.close();await rm(root,{recursive:true,force:true});}};
}

await test('saved projects survive real HTTP reload and map to the shared input contract for save and planning',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-project-http-'));let owner:Awaited<ReturnType<typeof startServer>>|undefined;
  try{
    owner=await startServer(root);let client=await connectWorkspace(root);
    await client.call('project.save',projectInput);await client.close();client=await connectWorkspace(root);
    const workspace:any=await client.call('workspace.state'),loaded=workspace.projects[0] as Project;
    assert.ok(loaded.updatedAt);const input=toProjectInput(loaded);assert.equal('updatedAt'in input,false);ProjectInputSchema.parse(input);
    await client.call('project.save',{...input,name:'Reloaded project'});
    const plan=await client.call<TestPlan>('plan.create',{project:input,request:explicitRequest(input.id)});
    assert.equal(plan.projectSnapshot?.appId,input.appId);
    await assert.rejects(client.call('plan.create',{project:{...input,name:'Must not save'},request:explicitRequest('other')}),/identities differ/);
    assert.equal((await client.call<Project>('project.get',{id:input.id})).name,input.name);
    await client.close();
  }finally{await owner?.close();await rm(root,{recursive:true,force:true});}
});

await test('parallel target plans and execution keep exact models, platforms and schema snapshots after a project overwrite',async()=>{
  const f=await fixture();
  try{
    const schemaPaths=await Promise.all(f.devices.map(async(_device,index)=>{const file=path.join(f.root,`target_${index}.proto`);await writeFile(file,`syntax = "proto3"; package target_${index}; message Item { string value = 1; }`);return file;}));
    const projects=f.devices.map((device,index)=>({...projectInput,platform:device.platform,model:{provider:'openai',model:`model_${index}`,apiKeyEnv:'UNUSED_TEST_KEY'},schemaPath:schemaPaths[index]}));
    const plans=await Promise.all(projects.map(project=>f.service.call<TestPlan>('plan.create',{project,request:explicitRequest(project.id)})));
    for(const [index,file]of schemaPaths.entries())await writeFile(file,`syntax = "proto3"; package overwritten_${index}; message Changed { int64 account_id = 1; }`);
    await f.service.call('project.save',{...projectInput,model:{provider:'openai',model:'later_model'}});
    const reports=await Promise.all(plans.map((plan,index)=>f.service.call<TestReport>('run.execute',{planId:plan.id,deviceId:f.devices[index]!.id})));
    assert.deepEqual(f.selected.slice(-2).sort((a,b)=>a.platform.localeCompare(b.platform)),projects.map((project,index)=>({model:project.model.model,platform:project.platform,schemaPath:plans[index]!.projectSnapshot!.schemaPath})).sort((a,b)=>a.platform.localeCompare(b.platform)));
    for(const [index,report]of reports.entries()){
      assert.equal(report.verdict,'passed',JSON.stringify(report));
      const trace:any=await f.service.call('report.trace',{id:report.id});
      const spec=trace.spec as RunSpec;assert.equal(spec.platform,f.devices[index]!.platform);assert.equal(spec.projectSnapshot?.model?.model,`model_${index}`);assert.equal(spec.projectSnapshot?.schemaPath,plans[index]!.projectSnapshot!.schemaPath);assert.match(spec.projectSnapshot!.schemaSnapshot!.hash,/^[a-f0-9]{64}$/);assert.equal(spec.projectSnapshot!.schemaSnapshot!.reference,schemaPaths[index]);
      assert.equal(trace.plan.projectSnapshot.model.model,`model_${index}`);
    }
    assert.equal(f.releases(),2);
  }finally{await f.close();}
});

await test('Inspector recording survives closure and service restart, runs through the suite engine and exports verifiable evidence',async()=>{
  const f=await fixture();let reopened:Service|undefined;
  try{
    const started:any=await f.service.call('inspector.start',{deviceId:f.devices[0]!.id,appId:projectInput.appId,title:'Submit and verify'});
    await f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'tap',elementId:'button'}});
    await f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'expect_text',elementId:'button',text:'Done'}});
    const closed:any=await f.service.call('inspector.close',{sessionId:started.sessionId});
    assert.equal(closed.closed,true);assert.match(closed.recording.generatedCode,/toHaveText\("Done"\)/);
    assert.equal((await f.service.state()).debugSessions.length,0);
    await f.service.close();f.store.close();
    const store=new Store(f.root);reopened=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>f.devices,open:device=>f.drivers.get(device.id)!,acquire:async()=>async()=>{}}});await reopened.init();
    const recording:any=await reopened.call('recording.get',{id:started.sessionId});assert.equal(recording.generatedCode,closed.recording.generatedCode);
    const portable=path.join(f.root,'saved.vilox.ts');await reopened.call('recording.export',{id:recording.id,file:portable});assert.equal(await readFile(portable,'utf8'),recording.generatedCode);await assert.rejects(reopened.call('recording.export',{id:recording.id,file:portable}),{code:'EEXIST'});
    const output:any=await reopened.call('recording.run',{id:recording.id,deviceId:f.devices[0]!.id,project:projectInput});
    assert.equal(output.report.status,'passed',JSON.stringify(output));assert.equal(f.drivers.get(f.devices[0]!.id)!.actions,2,'One recorded tap and one regression tap');
    const saved:any=await reopened.call('suite.get',{id:output.id});assert.equal(saved.owner.pid,process.pid);assert.equal(saved.ownership,'finished');assert.equal(saved.related.runs.length,1);assert.deepEqual(saved.report,JSON.parse(JSON.stringify(output.report)));assert.equal((await reopened.state()).suites.length,1);
    const reportId=output.report.tests[0].attempts[0].reportId,exported:any=await reopened.call('report.export',{id:reportId,directory:path.join(f.root,'evidence-export')});
    assert.equal((await verifyReportExport(exported.directory)).verified,true);
    const trace=JSON.parse(await readFile(path.join(exported.directory,'trace.json'),'utf8'));assert.equal(trace.spec.projectSnapshot.appId,projectInput.appId);
    await reopened.close();store.close();reopened=undefined;
  }finally{if(reopened){await reopened.close();reopened.store.close();}await f.close();}
});

await test('recording replay preserves the explicit cold or current App launch policy through the native runner',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  await f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'tap',elementId:'button'}});
  await f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'expect_text',elementId:'button',text:'Done'}});
  await f.service.call('inspector.close',{sessionId:started.sessionId});
  for(const restartApp of [false,true]){
   const result:any=await f.service.call('recording.run',{id:started.sessionId,deviceId:driver.device.id,project:projectInput,restartApp});
   assert.equal(result.report.status,'passed',JSON.stringify(result));assert.equal(driver.launches.at(-1),restartApp);
   const report=await f.store.get<TestReport>('test-reports',result.report.tests[0].attempts[0].reportId);
   const attempt=await f.store.get<{specId:string}>('run-attempts',report.attemptId);
   assert.equal((await f.store.get<RunSpec>('run-specs',attempt.specId)).restartApp,restartApp);
  }
 }finally{await f.close();}
});

await test('Inspector live screen reuses the owned cross-platform frame source, emits action cursors and clears pixels on pause',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId,title:'Live screen'});
  const opened:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'start'});assert.equal(opened.mode,'continuous');assert.equal(opened.source,'journey-live-1');
  const first:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame',timeoutMs:1000});assert.equal(first.frame.sequence,1);assert.deepEqual(first.frame.viewport,{width:200,height:300});assert.ok(first.frame.screenshot);
  await f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'tap',elementId:'button'}});
  const second:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame',afterSequence:1,lastEventId:0,timeoutMs:1000});assert.equal(second.events[0].kind,'tap');assert.deepEqual(second.events[0].point,{x:55,y:35});
  const paused:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'pause'});assert.equal(paused.paused,true);assert.equal(driver.screenCloses,1);
  const unavailable:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame'});assert.equal(unavailable.frame,undefined);
  const resumed:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'resume'});assert.equal(resumed.source,'journey-live-2');
  await f.service.call('inspector.close',{sessionId:started.sessionId});assert.equal(driver.screenCloses,2);
 }finally{await f.close();}
});

await test('Inspector batch resolves stable Locators after every step and stops before an unresolved target',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId,title:'Guarded batch'});
  const completed:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'tap',selector:{resourceId:'submit'}},{type:'expect_text',selector:{resourceId:'submit'},text:'Done'}]});
  assert.equal(completed.batch.complete,true);assert.equal(completed.recordedSteps,2);assert.equal(driver.actions,1);
  const stopped:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'tap',selector:{resourceId:'missing'}},{type:'back'}]});
  assert.equal(stopped.batch.complete,false);assert.equal(stopped.batch.stopReason,'target_missing');assert.equal(stopped.batch.completedSteps,0);assert.equal(driver.actions,1);
  await f.service.call('inspector.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('Inspector refreshes external UI changes, retains requested selector intent and refuses unknown target states',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  driver.done=true;
  const before=driver.sequence;
  await assert.rejects(f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'expect_text',elementId:'button',text:'Submit'}}),(error:any)=>error.code==='expectation_failed');
  assert.ok(driver.sequence>before,'An externally changing page must be observed before an assertion');
  assert.equal((await f.service.state()).recordings[0]?.recordedSteps,0);
  const nativeObserve=driver.observe.bind(driver);
  let state:'known'|'missing'|'partial'|'unavailable'|'unknown'='known';
  driver.observe=async()=>{const observation=await nativeObserve();if(state==='known')observation.elements[0]!.id='replacement';else if(state==='unknown'){observation.elements[0]!.visible=undefined;observation.elements[0]!.enabled=undefined;observation.elements[0]!.checked=undefined;observation.elements[0]!.textAvailable=false;}else{observation.elements=[];observation.treeComplete=state==='missing';if(state==='unavailable')observation.treeError='Native UI inaccessible';}return observation;};
  const recorded:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'expect_text',selector:{description:'Submit'},text:'Done'}]});
  assert.equal(recorded.batch.complete,true);assert.match(recorded.generatedCode,/getByLabel\("Submit"\)/);assert.doesNotMatch(recorded.generatedCode,/getByTestId/);
  state='missing';const absent:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'expect_visible',selector:{resourceId:'submit'},visible:false}]});assert.equal(absent.batch.complete,true);
  state='partial';const partial:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'expect_visible',selector:{resourceId:'submit'},visible:false}]});assert.equal(partial.batch.stopReason,'incomplete_tree');
  state='unavailable';const unavailable:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'expect_visible',selector:{resourceId:'submit'},visible:false}]});assert.equal(unavailable.batch.stopReason,'tree_unavailable');
  state='unknown';
  for(const command of [{type:'expect_visible',visible:false},{type:'expect_enabled',enabled:false},{type:'expect_checked',checked:false},{type:'expect_text',text:'Different',negated:true}]){
   const result:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{...command,selector:{resourceId:'submit'}}]});assert.equal(result.batch.stopReason,'unknown_state',JSON.stringify(result.batch));
  }
  assert.equal(driver.actions,0);await f.service.call('inspector.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('Inspector preserves an explicit structural Locator even when native elements have no synthesizable unique identity',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId}),observe=driver.observe.bind(driver);
  driver.observe=async()=>{const observation=await observe(),element=observation.elements[0]!;observation.elements=[{...element,id:'first',bounds:[10,10,100,60]},{...element,id:'second',bounds:[10,80,100,130]}];return observation;};
  driver.act=async(action:Action)=>{assert.equal('elementId'in action&&action.elementId,'second');driver.actions++;};
  const selector={kind:'nth',locator:{resourceId:'submit'},index:1},result:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'tap',selector}]});
  assert.equal(result.batch.complete,true,JSON.stringify(result.batch));assert.equal(driver.actions,1);assert.match(result.generatedCode,/"kind":"nth"/);await f.service.call('inspector.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('Inspector batch returns its dispatched prefix at the deadline and retains native ownership until settlement',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 let finish!:()=>void;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  const pending=new Promise<void>(resolve=>{finish=resolve;});
  driver.act=async()=>{driver.actions++;await pending;};
  const result:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,timeoutMs:1000,steps:[{type:'wait',milliseconds:1250}]});
  assert.equal(result.batch.complete,false);assert.equal(result.batch.stopReason,'time_budget');assert.equal(result.batch.completedSteps,0);assert.equal(result.batch.dispatchedSteps,1);assert.equal(result.batch.settledSteps,0);assert.equal(result.batch.recordedSteps,0);assert.deepEqual(result.batch.inFlight,{step:0,stage:'action'});
  assert.equal(f.releases(),0);assert.equal((await f.service.state()).debugSessions[0]?.pendingBatch?.dispatchedSteps,1);
  await assert.rejects(f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'back'}]}),(error:any)=>error.code==='batch_in_flight');
  await assert.rejects(f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'back'}}),(error:any)=>error.code==='batch_in_flight');
  let closed=false;const closing=f.service.call<any>('inspector.close',{sessionId:started.sessionId}).then(value=>{closed=true;return value;});
  await new Promise(resolve=>setTimeout(resolve,20));assert.equal(closed,false);assert.equal(f.releases(),0);
  finish();const recording=await closing;assert.equal(driver.actions,1,'Timeout must never dispatch the step twice');assert.equal(recording.recording.recordedSteps,1);assert.equal(f.releases(),1);
  const settled=(await f.store.events(started.sessionId)).find(event=>event.type==='inspector_batch_settled') as any;assert.equal(settled.data.complete,false);assert.equal(settled.data.stopReason,'time_budget');assert.equal(settled.data.settledSteps,1);assert.equal(settled.data.recordedSteps,1);
 }finally{finish?.();await f.close();}
});

await test('Inspector whole-batch deadline includes device queue wait and cannot dispatch after expiry',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 let releaseObservation!:()=>void;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  const observe=driver.observe.bind(driver),pending=new Promise<void>(resolve=>{releaseObservation=resolve;});driver.observe=async()=>{await pending;return observe();};
  const observing=f.service.call('inspector.observe',{sessionId:started.sessionId});
  const result:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,timeoutMs:1000,steps:[{type:'back'}]});
  assert.equal(result.batch.complete,false);assert.equal(result.batch.stopReason,'time_budget');assert.equal(result.batch.dispatchedSteps,0);assert.deepEqual(result.batch.inFlight,{step:0,stage:'queued'});
  releaseObservation();await observing;await f.service.call('inspector.observe',{sessionId:started.sessionId});
  assert.equal(driver.actions,0);await f.service.call('inspector.close',{sessionId:started.sessionId});
 }finally{releaseObservation?.();await f.close();}
});

await test('Inspector reports rejected and unknown dispatch separately and never replays an unknown native action',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  driver.act=async()=>{throw new ActionRejectedError('Rejected before dispatch');};
  const rejected:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'back'}]});assert.equal(rejected.batch.complete,false);assert.equal(rejected.batch.dispatchedSteps,0);assert.deepEqual(rejected.batch.rejectedStepIndices,[0]);assert.deepEqual(rejected.batch.unknownStepIndices,[]);
  driver.act=async()=>{driver.actions++;throw Error('Transport response lost');};
  const unknown:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'back'},{type:'back'}]});assert.equal(unknown.batch.complete,false);assert.equal(unknown.batch.dispatchedSteps,1);assert.deepEqual(unknown.batch.unknownStepIndices,[0]);assert.equal(unknown.outcomeUnknown,true);assert.equal(unknown.recordedSteps,0);
  const stopped:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,steps:[{type:'back'}]});assert.equal(stopped.batch.stopReason,'action_unknown');assert.equal(driver.actions,1);await f.service.call('inspector.close',{sessionId:started.sessionId});
 }finally{await f.close();}
});

await test('Inspector action timeout preserves acknowledged settlement while post-action observation is still pending',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
 let finish!:()=>void;
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  const observe=driver.observe.bind(driver),pending=new Promise<void>(resolve=>{finish=resolve;});driver.observe=async()=>{if(driver.actions)await pending;return observe();};
  const result:any=await f.service.call('inspector.batch',{sessionId:started.sessionId,timeoutMs:1000,steps:[{type:'tap',selector:{resourceId:'submit'}}]});
  assert.equal(result.batch.complete,false);assert.equal(result.batch.dispatchedSteps,1);assert.equal(result.batch.settledSteps,1);assert.equal(result.batch.recordedSteps,0);assert.equal(result.batch.inFlight.stage,'post_action_observation');
  let closed=false;const closing=f.service.close().then(()=>{closed=true;});await new Promise(resolve=>setTimeout(resolve,20));assert.equal(closed,false,'Service must retain pending post-dispatch native work and the Store');
  finish();await closing;assert.equal(driver.actions,1);assert.equal(f.releases(),1);assert.equal((await f.store.get<any>('inspector-recordings',started.sessionId)).recordedSteps,1);
 }finally{finish?.();await f.close();}
});

async function previewModule(){const source=stripTypeScriptTypes(await readFile(new URL('../../web/src/screen-preview.ts',import.meta.url),'utf8'));return import('data:text/javascript;base64,'+Buffer.from(source).toString('base64'));}

await test('Desktop preview starts once, then requests frames and follows source-specific sequence resets',async()=>{
 const {ScreenPreview}=await previewModule(),requests:any[]=[],pixels:any[]=[],scheduled:(()=>void)[]=[];
 let frames=0;
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input);return{sessionId:'inspector',streamId:input.action==='start'||frames===0?'source-1':'source-2',paused:false,stopped:false,...(input.action==='frame'?{frame:{sequence:++frames===1?40:1,mimeType:'image/png',screenshot:'pixels'}}:{})};},pixels:(value:any)=>pixels.push(value),error:()=>{},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('inspector',true);assert.deepEqual(requests.map(request=>request.action),['start']);
 scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(requests.map(request=>request.action),['start','frame']);assert.equal(pixels.at(-1).frame.sequence,40);
 scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));assert.equal(requests.at(-1).afterSequence,40);assert.equal(pixels.at(-1).frame.sequence,1);
 scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));assert.equal(requests.at(-1).streamId,'source-2');assert.equal(requests.at(-1).afterSequence,1);
 await preview.configure(undefined,false);
});

await test('Desktop pause clears Inspector fallback pixels immediately and rejects stale frames across resume',async()=>{
 const {ScreenPreview,withoutInspectorPixels}=await previewModule(),requests:any[]=[],pixels:any[]=[],scheduled:(()=>void)[]=[];
 let finishFrame!:(value:any)=>void,frameRequest=0;
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input);if(input.action==='frame'&&++frameRequest===1)return new Promise(resolve=>{finishFrame=resolve;});return{sessionId:'inspector',streamId:'source-'+requests.length,paused:input.action==='pause',stopped:input.action==='stop',...(input.action==='frame'?{frame:{sequence:1,mimeType:'image/png',screenshot:'new'}}:{})};},pixels:(value:any)=>pixels.push(value),error:()=>{},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('inspector',true);scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));
 const paused=preview.configure('inspector',false);assert.equal(pixels.at(-1),undefined,'Clear pixels before waiting for an in-flight native frame');
 const resumed=preview.configure('inspector',true);
 finishFrame({sessionId:'inspector',streamId:'old',paused:false,stopped:false,frame:{sequence:99,mimeType:'image/png',screenshot:'stale'}});await paused;await resumed;
 assert.equal(pixels.some(value=>value?.frame?.screenshot==='stale'),false);assert.deepEqual(requests.map(request=>request.action),['start','frame','pause','start']);
 scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));assert.equal(pixels.at(-1).frame.screenshot,'new');
 const semantics=withoutInspectorPixels({observation:{id:'snapshot',screenshot:'cached'},candidates:[]});assert.equal(semantics.observation.screenshot,undefined);assert.equal(semantics.observation.id,'snapshot');
 const [page,hook]=await Promise.all([readFile(new URL('../../web/src/studio/pages/inspector.tsx',import.meta.url),'utf8'),readFile(new URL('../../web/src/studio/use-inspection.ts',import.meta.url),'utf8')]);assert.match(page,/frame\.frame\.screenshot/,'The live frame source is the preview consumer');assert.match(hook,/setInspector\(withoutInspectorPixels\(value\)\)/,'Semantic state drops cached pixels at its real ingestion boundary');for(const source of [page,hook])assert.doesNotMatch(source,/inspector\.observation\.screenshot/,'Inspector snapshots must never be a preview fallback');
 await preview.configure(undefined,false);
});

await test('Desktop unified close drains an in-flight frame and slow source stop before backend retirement, ignoring stale React effects',async()=>{
 const {ScreenPreview}=await previewModule(),requests:string[]=[],pixels:any[]=[],errors:string[]=[],scheduled:(()=>void)[]=[];
 let finishFrame!:(value:any)=>void,finishStop!:()=>void,finishBackend!:()=>void;
 const frame=new Promise(resolve=>{finishFrame=resolve;}),stop=new Promise<void>(resolve=>{finishStop=resolve;}),backend=new Promise<void>(resolve=>{finishBackend=resolve;});
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input.action);if(input.action==='frame')return frame;if(input.action==='stop')await stop;return{sessionId:'inspector',streamId:'source',paused:false,stopped:input.action==='stop'};},pixels:(value:any)=>pixels.push(value),error:(message:string)=>{if(message)errors.push(message);},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 try{
  await preview.configure('inspector',true);scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));
  const closing=preview.closeSession('inspector',async()=>{requests.push('backend-close');await backend;return{closed:true};});
  assert.equal(pixels.at(-1),undefined,'Closing clears pixels synchronously, before native work settles');
  const same=preview.closeSession('inspector',async()=>{throw Error('Duplicate backend dispatch');});assert.equal(same,closing);
  void preview.configure('inspector',true);void preview.configure('inspector',false);void preview.configure(undefined,false);
  assert.deepEqual(requests,['start','frame']);
  finishFrame({sessionId:'inspector',streamId:'source',paused:false,stopped:false,frame:{sequence:7,screenshot:'stale',mimeType:'image/png'}});await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(requests,['start','frame','stop']);assert.equal(pixels.some(value=>value?.frame?.screenshot==='stale'),false);
  void preview.configure('inspector',true);finishStop();await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(requests,['start','frame','stop','backend-close']);
  void preview.configure('inspector',false);finishBackend();assert.deepEqual(await closing,{closed:true});
  await preview.configure('inspector',true);await preview.configure(undefined,false);assert.deepEqual(requests,['start','frame','stop','backend-close']);assert.deepEqual(errors,[]);
  await assert.rejects(preview.closeSession('inspector',async()=>{}),/already closed/);
  const hook=await readFile(new URL('../../web/src/studio/use-inspection.ts',import.meta.url),'utf8');assert.match(hook,/closeSession\(sessionId,\s*\(\)\s*=>\s*call<InspectorClose>\('inspector.close'/,'React closes the backend through the same production preview owner');
 }finally{finishFrame?.({sessionId:'inspector',streamId:'source',paused:false,stopped:true});finishStop?.();finishBackend?.();}
});

await test('Desktop source stop failure keeps preview paused, exposes cleanup and permits only an explicit close retry',async()=>{
 const {ScreenPreview}=await previewModule(),requests:string[]=[],errors:string[]=[],pixels:any[]=[],scheduled:(()=>void)[]=[];
 let fail=true,backends=0;
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input.action);if(input.action==='stop'&&fail)throw Error('Frame cleanup failed');return{sessionId:'inspector',streamId:'source',paused:false,stopped:input.action==='stop'};},pixels:(value:any)=>pixels.push(value),error:(message:string)=>{if(message)errors.push(message);},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('inspector',true);const closing=()=>preview.closeSession('inspector',async()=>{backends++;return{closed:true};});
 await assert.rejects(closing(),/Frame cleanup failed/);assert.equal(backends,0);assert.equal(pixels.at(-1),undefined);assert.deepEqual(errors,['Frame cleanup failed']);
 await preview.configure('inspector',true);await preview.configure('inspector',false);for(const callback of scheduled.splice(0))callback();await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(requests,['start','stop'],'Failed close never schedules preview recovery');
 fail=false;assert.deepEqual(await closing(),{closed:true});assert.equal(backends,1);assert.deepEqual(requests,['start','stop','stop']);await preview.configure(undefined,false);assert.deepEqual(requests,['start','stop','stop']);
});

await test('Desktop backend close failure remains paused across React reconfiguration and explicit retry retires the owner',async()=>{
 const {ScreenPreview}=await previewModule(),requests:string[]=[],errors:string[]=[],scheduled:(()=>void)[]=[];
 let fail=true,backends=0;
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input.action);return{sessionId:'inspector',streamId:'source',paused:false,stopped:input.action==='stop'};},pixels:()=>{},error:(message:string)=>{if(message)errors.push(message);},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('inspector',true);const closing=()=>preview.closeSession('inspector',async()=>{backends++;if(fail)throw Error('Driver cleanup failed; lease retained');return{closed:true};});
 await assert.rejects(closing(),/Driver cleanup failed/);await preview.configure('inspector',true);await preview.configure(undefined,false);for(const callback of scheduled.splice(0))callback();await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(requests,['start','stop']);assert.equal(backends,1);assert.deepEqual(errors,['Driver cleanup failed; lease retained']);
 fail=false;assert.deepEqual(await closing(),{closed:true});await preview.configure('inspector',true);await preview.configure(undefined,false);assert.equal(backends,2);assert.deepEqual(requests,['start','stop','stop']);
});

await test('Desktop retirement acknowledgement never stops an already removed owner or resurrects its stale effect',async()=>{
 const {ScreenPreview}=await previewModule(),requests:any[]=[],scheduled:(()=>void)[]=[];
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input);return{sessionId:input.sessionId,streamId:input.sessionId,paused:false,stopped:false};},pixels:()=>{},error:()=>{},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('old',true);preview.retireSession('old');await preview.configure(undefined,false);await preview.configure('old',true);for(const callback of scheduled.splice(0))callback();await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(requests.map(request=>[request.sessionId,request.action]),[['old','start']]);
 await preview.configure('new',true);preview.retireSession('old');await preview.configure('old',true);assert.deepEqual(requests.map(request=>[request.sessionId,request.action]),[['old','start'],['new','start']]);await preview.configure(undefined,false);
});

await test('Desktop queued pause/stop yields cleanup ownership to retirement or the unified close operation',async()=>{
 const {ScreenPreview}=await previewModule();
 for(const transition of ['pause','stop']){
  const requests:string[]=[],scheduled:(()=>void)[]=[];let finishFrame!:(value:any)=>void;
  const pending=new Promise(resolve=>{finishFrame=resolve;}),preview=new ScreenPreview({request:async(input:any)=>{requests.push(input.action);if(input.action==='frame')return pending;return{sessionId:'old',streamId:'source',paused:false,stopped:false};},pixels:()=>{},error:()=>{},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
  await preview.configure('old',true);scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));
  const queued=preview.configure(transition==='pause'?'old':undefined,false);preview.retireSession('old');finishFrame({sessionId:'old',streamId:'source',paused:false,stopped:true});await queued;assert.deepEqual(requests,['start','frame'],transition+' must not address a retired backend owner');
 }
 const requests:string[]=[],scheduled:(()=>void)[]=[];let finishFrame!:(value:any)=>void;
 const pending=new Promise(resolve=>{finishFrame=resolve;}),preview=new ScreenPreview({request:async(input:any)=>{requests.push(input.action);if(input.action==='frame')return pending;return{sessionId:'old',streamId:'source',paused:false,stopped:input.action==='stop'};},pixels:()=>{},error:()=>{},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('old',true);scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));void preview.configure(undefined,false);
 const closing=preview.closeSession('old',async()=>{requests.push('backend-close');return{closed:true};});finishFrame({sessionId:'old',streamId:'source',paused:false,stopped:true});await closing;assert.deepEqual(requests,['start','frame','stop','backend-close'],'Unified close is the only owner of the native stop');
});

await test('Desktop external retirement suppresses a queued close and an old close failure never halts a new owner',async()=>{
 const {ScreenPreview}=await previewModule(),requests:any[]=[],errors:string[]=[],scheduled:(()=>void)[]=[];let finishFrame!:(value:any)=>void,halted=0;
 const pending=new Promise(resolve=>{finishFrame=resolve;}),preview=new ScreenPreview({request:async(input:any)=>{requests.push([input.sessionId,input.action]);if(input.action==='frame')return pending;return{sessionId:input.sessionId,streamId:'source',paused:false,stopped:input.action==='stop'};},pixels:()=>{},error:(message:string)=>{if(message)errors.push(message);},halted:()=>{halted++;},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('old',true);scheduled.shift()!();await new Promise(resolve=>setImmediate(resolve));
 const closing=preview.closeSession('old',async()=>{throw Error('A removed backend must never be addressed');});void closing.catch(()=>{});preview.retireSession('old');finishFrame({sessionId:'old',streamId:'source',paused:false,stopped:true});await assert.rejects(closing,/already closed/);assert.deepEqual(requests,[['old','start'],['old','frame']]);assert.equal(halted,0);
 let rejectOld!:(error:unknown)=>void;const oldBackend=new Promise((_,reject)=>{rejectOld=reject;});
 const other=new ScreenPreview({request:async(input:any)=>{requests.push([input.sessionId,input.action]);return{sessionId:input.sessionId,streamId:'source',paused:false,stopped:input.action==='stop'};},pixels:()=>{},error:(message:string)=>{if(message)errors.push(message);},halted:()=>{halted++;},schedule:()=>1,cancel:()=>{}});
 await other.configure('previous',true);const previousClose=other.closeSession('previous',()=>oldBackend);void previousClose.catch(()=>{});await new Promise(resolve=>setImmediate(resolve));const newOwner=other.configure('new',true);rejectOld(Error('Previous cleanup failed'));await assert.rejects(previousClose,/Previous cleanup failed/);await newOwner;assert.equal(halted,0);assert.deepEqual(errors,[]);assert.deepEqual(requests.at(-1),['new','start']);
 const retry=other.closeSession('previous',async()=>{throw Error('Previous retry failed');});await assert.rejects(retry,/Previous retry failed/);assert.equal(halted,0);assert.deepEqual(errors,[]);await other.configure(undefined,false);
});

await test('failed Inspector close retains its recording and exposes a real cleanup retry',async()=>{
  const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
  try{
    const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId,title:'Retained result'});
    const origin=(await f.store.events(started.sessionId)).find(event=>event.type==='debug_started')!.data as {nativeSessionId:string;serviceOwner:{serviceId:string}};
    await f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'expect_visible',elementId:'button'}});
    driver.failClose=true;await assert.rejects(f.service.call('inspector.close',{sessionId:started.sessionId}),/cleanup|bridge/i);
    const pending=await f.service.state();assert.equal(pending.pendingCleanup[0]?.id,started.sessionId);assert.equal(pending.recordings[0]?.recordedSteps,1);assert.equal(f.releases(),0);
    driver.failClose=false;await f.service.call('cleanup.retry',{id:started.sessionId});const recovered=await f.service.state();assert.equal(recovered.pendingCleanup.length,0);assert.equal(recovered.debugSessions.length,0);assert.equal(recovered.recordings[0]?.closed,true);assert.equal(f.releases(),1);assert.equal(driver.actions,0);
    const receipt:any=await f.service.call('debug.close',{sessionId:started.sessionId});assert.equal(receipt.sessionId,started.sessionId);assert.equal(receipt.nativeSessionId,origin.nativeSessionId);assert.deepEqual(receipt.cleanup,{status:'clean',proof:'device_session_close_completed'});assert.deepEqual(await f.store.get('debug-closures',started.sessionId),receipt);
    const event=(await f.store.events(started.sessionId)).find(e=>e.type==='debug_closed');assert.ok(event);assert.equal((event.data as any).nativeSessionId,origin.nativeSessionId);assert.equal((event.data as any).serviceOwner.serviceId,origin.serviceOwner.serviceId);const closes=driver.closed;assert.deepEqual(await f.service.call('debug.close',{sessionId:started.sessionId}),receipt);assert.equal(driver.closed,closes);assert.equal(f.releases(),1);
  }finally{await f.close();}
});


await test('a failed Debug closure receipt keeps the original retry entry after native cleanup completes',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!,put=f.store.put.bind(f.store);let rejectReceipt=true;
 try{
  const opened:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId,title:'Durable closure'});
  const origin=(await f.store.events(opened.sessionId)).find(event=>event.type==='debug_started')!.data as {nativeSessionId:string};
  f.store.put=async(kind,key,value,immutable)=>{if(kind==='debug-closures'&&rejectReceipt)throw Error('Closure persistence unavailable');return put(kind,key,value,immutable);};
  await assert.rejects(f.service.call('inspector.close',{sessionId:opened.sessionId}),/Closure persistence unavailable/);
  const pending=await f.service.state();assert.equal(pending.pendingCleanup[0]?.id,opened.sessionId);assert.equal(pending.debugSessions[0]?.id,opened.sessionId);assert.equal(f.releases(),1);assert.equal(driver.closed,1);
  await assert.rejects(f.service.call('debug.act',{sessionId:opened.sessionId,action:{type:'tap',observationId:opened.observation.id,elementId:'button'},screenshot:false}),/closed/);assert.equal(driver.actions,0);
  await assert.rejects(f.service.call('cleanup.retry',{id:opened.sessionId}),/Closure persistence unavailable/);assert.equal((await f.service.state()).pendingCleanup[0]?.id,opened.sessionId);assert.equal(driver.closed,1);
  rejectReceipt=false;await f.service.call('cleanup.retry',{id:opened.sessionId});const receipt:any=await f.service.call('debug.close',{sessionId:opened.sessionId});assert.equal(receipt.nativeSessionId,origin.nativeSessionId);assert.equal(receipt.closed,true);assert.equal(driver.closed,1);assert.equal(f.releases(),1);assert.equal((await f.service.state()).pendingCleanup.length,0);assert.equal((await f.service.state()).debugSessions.length,0);
  await assert.rejects(put('debug-closures',opened.sessionId,{...receipt,closed:false},true),/Immutable/);
 }finally{f.store.put=put;await f.close();}
});

await test('Service keeps its store alive until an acquisition that outlives exploration cleanup has settled',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-product-late-acquire-')),store=new Store(root);
  const device:Device={id:'product-late-acquire',name:'Late fixture',platform:'android',kind:'physical',status:'device'};
  let finishAcquire!:()=>void,released=0,opened=0,closed=false;
  const deferred=new Promise<void>(resolve=>{finishAcquire=resolve;});
  const service=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>[device],open:()=>{opened++;return new JourneyDriver(device);},acquire:async()=>{await deferred;return async()=>{released++;};}},modelFactory:()=>({plan:async()=>[],decide:async()=>({status:'done',summary:'No action'})})});
  try{
    await service.init();await service.call('project.save',projectInput);
    const trace:any=await service.call('exploration.execute',{projectId:projectInput.id,deviceId:device.id,goal:'Wait for allocation',allocationTimeoutMs:100,cleanupTimeoutMs:100});
    assert.notEqual(trace.cleanup.status,'complete');assert.equal((await service.state()).pendingCleanup[0]?.phase,'waiting_for_acquisition');
    const closing=service.close().then(()=>{closed=true;});await new Promise(resolve=>setTimeout(resolve,20));assert.equal(closed,false,'Closing must retain the store while native ownership may still arrive');
    finishAcquire();await closing;assert.equal(released,1);assert.equal(opened,0);assert.ok((await store.events(trace.id)).length>0);
  }finally{finishAcquire();await service.close();store.close();await rm(root,{recursive:true,force:true});}
});


await test('profile discovery follows the owning package manifest, excludes Core profiles and rejects module escape or undeclared missing dependencies',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-profile-declarations-')),bundle=path.join(root,'product'),dist=path.join(bundle,'dist'),disabled=process.env.VILOX_DISABLE_PROFILES;delete process.env.VILOX_DISABLE_PROFILES;
  try{
    await mkdir(dist,{recursive:true});
    const source=(await readFile(new URL('../profiles.js',import.meta.url),'utf8')).replace("'@vilox/wright'",JSON.stringify(import.meta.resolve('@vilox/wright'))).replace("'zod'",JSON.stringify(import.meta.resolve('zod')));
    await writeFile(path.join(dist,'profiles.mjs'),source);
    const loader=await import(pathToFileURL(path.join(dist,'profiles.mjs')).href);
    const store=new Store(path.join(root,'workspace')),factory=()=>{throw Error('No worker expected during discovery');};
    const manifest=(value:unknown)=>writeFile(path.join(bundle,'package.json'),JSON.stringify({type:'module',...value as object}));
    await manifest({});assert.deepEqual(await loader.loadInstalledProfilePlugins(store,factory),[]);
    await writeFile(path.join(dist,'fixture.js'),"export function create(){return{profile:{id:'fixture',name:'Fixture'}};}");
    await manifest({viloxProfiles:{fixture:{module:'./dist/fixture.js',export:'create'}}});assert.equal((await loader.loadInstalledProfilePlugins(store,factory))[0].profile.id,'fixture');
    await writeFile(path.join(dist,'optional.js'),"import '@vilox/missing-direct-profile'; export function create(){}");
    await manifest({optionalDependencies:{'@vilox/missing-direct-profile':'1.0.0'},viloxProfiles:{fixture:{module:'./dist/optional.js',export:'create'}}});assert.deepEqual(await loader.loadInstalledProfilePlugins(store,factory),[]);
    await manifest({viloxProfiles:{fixture:{module:'./dist/optional.js',export:'create'}}});await assert.rejects(loader.loadInstalledProfilePlugins(store,factory),/missing-direct-profile/);
    await writeFile(path.join(root,'outside.js'),"export function create(){throw Error('Escaped module executed');}");await symlink(path.join(root,'outside.js'),path.join(dist,'escape.js'));
    await manifest({viloxProfiles:{fixture:{module:'./dist/escape.js',export:'create'}}});await assert.rejects(loader.loadInstalledProfilePlugins(store,factory),/outside the product package/);
  }finally{if(disabled===undefined)delete process.env.VILOX_DISABLE_PROFILES;else process.env.VILOX_DISABLE_PROFILES=disabled;await rm(root,{recursive:true,force:true});}
});


await test('suite restart marks only a proven exited local owner interrupted and preserves linked results and recovery identities',async()=>{
  const f=await fixture();let restarted:Service|undefined;
  try{
    const child=spawn(process.execPath,['-e','process.exit(0)'],{stdio:'ignore'});await once(child,'exit');assert.ok(child.pid);
    const plan=await f.service.call<TestPlan>('plan.create',{project:projectInput,request:explicitRequest(projectInput.id)});
    const report=await f.service.call<TestReport>('run.execute',{planId:plan.id,deviceId:f.devices[0]!.id}),attempt:any=await f.service.call('run.get',{id:report.attemptId});
    const startedAt=new Date().toISOString(),owner={serviceId:'service_interrupted_fixture',pid:child.pid,host:os.hostname(),workspace:await realpath(f.root),startedAt,runtime:'a'.repeat(64)};
    const interrupted={id:'suite_interrupted',config:'/fixture/vilox.config.ts',startedAt,status:'running',owner};
    const live={...interrupted,id:'suite_live',owner:{...owner,pid:process.pid}},remote={...interrupted,id:'suite_remote',owner:{...owner,host:os.hostname()+'-other'}},finished={...interrupted,id:'suite_finished',status:'passed',report:{retained:'original'}},unknown={id:'suite_unverified',config:'/fixture/unknown',startedAt,status:'running'};
    for(const record of [interrupted,live,remote,finished,unknown])await f.store.put('suite-results',record.id,record);
    await f.store.put('suite-runs',attempt.specId,{suiteId:interrupted.id,specId:attempt.specId,planId:plan.id,deviceId:f.devices[0]!.id,sessionId:'session_owned_fixture',startedAt},true);
    await f.store.put('traffic-cleanup',attempt.id,{id:attempt.id,workerId:'network_owned_fixture'});
    await f.store.put('network-workers','network_owned_fixture',{id:'network_owned_fixture',ownerPid:child.pid,ownerHost:os.hostname(),state:'running',deviceId:f.devices[0]!.id});
    await f.service.close();f.store.close();
    const store=new Store(f.root);restarted=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>[],open:()=>{throw Error('Recovery inspection must not open a device');},acquire:async()=>{throw Error('Recovery inspection must not acquire a device');}}});await restarted.init();
    const recovered:any=await restarted.call('suite.get',{id:interrupted.id});assert.equal(recovered.status,'interrupted');assert.equal(recovered.ownership,'interrupted');assert.equal(recovered.interruption.proof,'owner_process_exited');assert.deepEqual(recovered.owner,owner);
    assert.deepEqual(recovered.related.reports,[{id:report.id,attemptId:attempt.id,verdict:report.verdict}]);assert.deepEqual(recovered.related.pendingRecoveryIds,['network_owned_fixture']);
    assert.deepEqual(await store.get('test-reports',report.id),JSON.parse(JSON.stringify(report)),'Do not relabel or replace a completed test report');
    for(const record of [live,remote,finished,unknown])assert.deepEqual(await store.get('suite-results',record.id),record,'Unproven ownership and completed results must remain unchanged');
    const state=await restarted.state();assert.equal(state.activeOperations.length,0);assert.equal(state.suites.find(record=>record.id===live.id)?.ownership,'live_or_unconfirmed');assert.equal(state.suites.find(record=>record.id===unknown.id)?.ownership,'unverified');
    await assert.rejects(restarted.call('operation.cancel',{id:interrupted.id}),/not active/);
    await restarted.close();store.close();restarted=undefined;
  }finally{if(restarted){await restarted.close();restarted.store.close();}await f.close();}
});


await test('live preview waiting preserves its source and generation without returning cached pixels',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;let sequence=0,wait=false;
 driver.openFrameSource=async()=>{const number=++driver.screenSources;return{deviceId:driver.device.id,source:'waiting-'+number,mode:'continuous',latest:()=>undefined,next:async(request?:any)=>{if(wait)throw new FrameWaitTimeoutError(driver.device.id,'waiting-'+number,sequence,request.timeoutMs);return{sequence:++sequence,receivedAt:new Date().toISOString(),mimeType:'image/png',bytes:encodePng(2,3,Buffer.alloc(24,number))};},close:async()=>{driver.screenCloses++;}};};
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  const first:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame'});wait=true;
  for(let i=0;i<2;i++){
   const result:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame',streamId:first.streamId,afterSequence:1,timeoutMs:100});
   assert.equal(result.streamId,first.streamId);assert.equal(result.frame,undefined);assert.deepEqual(result.waiting,{code:'FRAME_WAIT_TIMEOUT',afterSequence:1,timeoutMs:100});
  }
  assert.equal(driver.screenSources,1);assert.equal(driver.screenCloses,0);wait=false;
  const resumed:any=await f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame',streamId:first.streamId,afterSequence:1});
  assert.equal(resumed.frame.sequence,2);assert.equal(resumed.streamId,first.streamId);assert.equal(resumed.waiting,undefined);
  await f.service.call('inspector.close',{sessionId:started.sessionId});assert.equal(driver.screenCloses,1);
 }finally{await f.close();}
});

await test('an active frame read owns its source past the idle lease; waiting renews only the idle expiry',async t=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;let resolve!:(value:any)=>void;
 driver.openFrameSource=async()=>{driver.screenSources++;return{deviceId:driver.device.id,source:'lease-read',mode:'continuous',latest:()=>undefined,next:()=>new Promise(yes=>{resolve=yes;}),close:async()=>{driver.screenCloses++;}};};
 t.mock.timers.enable({apis:['setTimeout']});
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  await f.service.call('debug.screen',{sessionId:started.sessionId,action:'start'});
  const reading=f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame',timeoutMs:10000});await new Promise(yes=>setImmediate(yes));
  t.mock.timers.tick(6000);await new Promise(yes=>setImmediate(yes));assert.equal(driver.screenCloses,0);
  resolve({sequence:1,receivedAt:new Date().toISOString(),mimeType:'image/png',bytes:encodePng(2,3,Buffer.alloc(24))});await reading;
  t.mock.timers.tick(4999);await new Promise(yes=>setImmediate(yes));assert.equal(driver.screenCloses,0);
  t.mock.timers.tick(1);await new Promise(yes=>setImmediate(yes));assert.equal(driver.screenCloses,1);
  await f.service.call('inspector.close',{sessionId:started.sessionId});
 }finally{t.mock.timers.reset();await f.close();}
});

await test('real preview failure provides explicit recovery and failed cleanup blocks resume until proven',async()=>{
 const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;let failCleanup=true;
 driver.openFrameSource=async()=>{driver.screenSources++;return{deviceId:driver.device.id,source:'failed',mode:'continuous',latest:()=>undefined,next:async()=>{throw Error('decoder ended');},close:async()=>{driver.screenCloses++;if(failCleanup)throw Error('stop ACK missing');}};};
 try{
  const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId});
  await assert.rejects(f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame'}),(e:any)=>e.code==='RECOVERY_REQUIRED'&&e.diagnostic.nextAction==='close_session'&&!e.diagnostic.cleanupConfirmed);
  await assert.rejects(f.service.call('debug.screen',{sessionId:started.sessionId,action:'resume'}),(e:any)=>e.code==='RECOVERY_REQUIRED');assert.equal(driver.screenSources,1);
  failCleanup=false;await f.service.call('debug.screen',{sessionId:started.sessionId,action:'stop'});
  await f.service.call('debug.screen',{sessionId:started.sessionId,action:'resume'});
  await assert.rejects(f.service.call('debug.screen',{sessionId:started.sessionId,action:'frame'}),(e:any)=>e.code==='FRAME_SOURCE_FAILED'&&e.diagnostic.nextAction==='resume_preview'&&e.diagnostic.cleanupConfirmed&&e.diagnostic.cause==='decoder ended');
  await f.service.call('inspector.close',{sessionId:started.sessionId});
 }finally{failCleanup=false;await f.close();}
});

await test('Desktop waiting retains context pixels and requests only the next frame; source changes clear old pixels',async()=>{
 const {ScreenPreview}=await previewModule(),requests:any[]=[],pixels:any[]=[],waiting:boolean[]=[],scheduled:(()=>void)[]=[];
 let reads=0;
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input);reads+=input.action==='frame'?1:0;return{sessionId:'inspector',streamId:reads>2?'new-source':'source',paused:false,stopped:input.action==='stop',...(input.action==='frame'?(reads===1?{frame:{sequence:1,mimeType:'image/png',screenshot:'last'}}:reads===2?{waiting:{code:'FRAME_WAIT_TIMEOUT',afterSequence:1,timeoutMs:2500}}:{waiting:{code:'FRAME_WAIT_TIMEOUT',afterSequence:0,timeoutMs:2500}}):{})};},pixels:(value:any)=>pixels.push(value),waiting:(value:boolean)=>waiting.push(value),error:()=>{},schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('inspector',true);scheduled.shift()!();await new Promise(yes=>setImmediate(yes));const updates=pixels.length;
 scheduled.shift()!();await new Promise(yes=>setImmediate(yes));assert.equal(pixels.length,updates,'Waiting creates no image receipt');assert.equal(pixels.at(-1).frame.screenshot,'last');assert.equal(waiting.at(-1),true);
 assert.deepEqual(requests.map(r=>r.action),['start','frame','frame']);assert.equal(requests.at(-1).afterSequence,1);
 scheduled.shift()!();await new Promise(yes=>setImmediate(yes));assert.equal(pixels.at(-1),undefined,'A new source cannot retain old context pixels');
 await preview.configure(undefined,false);
});

await test('Desktop genuine failure halts automatic restart and recovery is an explicit transition',async()=>{
 const {ScreenPreview}=await previewModule(),requests:string[]=[],pixels:any[]=[],errors:string[]=[],scheduled:(()=>void)[]=[];let fail=true,halted=0;
 const preview=new ScreenPreview({request:async(input:any)=>{requests.push(input.action);if(input.action==='frame'&&fail)throw Object.assign(Error('decoder ended'),{details:{nextAction:'resume_preview'}});return{sessionId:'inspector',streamId:'source',paused:false,stopped:input.action==='stop'};},pixels:(value:any)=>pixels.push(value),error:(value:string)=>errors.push(value),halted:()=>halted++,schedule:(callback:()=>void)=>{scheduled.push(callback);return scheduled.length;},cancel:()=>{}});
 await preview.configure('inspector',true);scheduled.shift()!();await new Promise(yes=>setImmediate(yes));assert.equal(scheduled.length,0);assert.equal(halted,1);assert.equal(pixels.at(-1),undefined);assert.match(errors.at(-1)!,/恢复/);
 await preview.configure('inspector',false);assert.deepEqual(requests,['start','frame']);fail=false;await preview.configure('inspector',true);assert.deepEqual(requests,['start','frame','start']);await preview.configure(undefined,false);
});
