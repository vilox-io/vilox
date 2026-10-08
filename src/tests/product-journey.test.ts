import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,readFile,writeFile,mkdir,realpath,symlink,rm} from 'node:fs/promises';
import os from 'node:os';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {toProjectInput,ProjectInputSchema,type Project,type TestPlan,type TestReport,type RunSpec,type Device,type Observation,type Action} from '@vela/wright';
import {encodePng,type Driver,type DeviceAllocator} from '@vela/device/integration';
import {Service} from '../service.js';
import {Store} from '../store.js';
import {startServer} from '../server.js';
import {connectWorkspace} from '../workspace-connection.js';
import {verifyReportExport} from '../report-export.js';

const projectInput={id:'journey',name:'Journey',platform:'android' as const,appId:'dev.vela.demo'};
const explicitRequest=(projectId:string,appId='dev.vela.demo')=>({projectId,title:'Foreground journey',goal:'Remain in the selected App',cases:[{id:'foreground',title:'Foreground',goal:'The selected App is visible',steps:[{id:'observe',title:'Observe',action:{type:'observe',screenshot:false,tree:true}}],checks:[{id:'app',kind:'foreground',description:'Selected App',target:appId,expected:appId}]}]});

class JourneyDriver implements Driver{
  sequence=0;actions=0;closed=0;done=false;failClose=false;screenSources=0;screenCloses=0;
  constructor(readonly device:Device){}
  async appIdentity(appId:string){return{appId,contentIdentity:{algorithm:'sha256',scope:'installed-bundle',digest:'a'.repeat(64),files:1}};}
  async launch(_appId:string,restart=true){if(restart)this.done=false;}
  async observe():Promise<Observation>{return{id:`observation_${++this.sequence}`,deviceId:this.device.id,appId:'dev.vela.demo',at:new Date().toISOString(),width:200,height:300,tree:'{}',treeComplete:true,elements:[{id:'button',resourceId:'submit',text:this.done?'Done':'Submit',description:'Submit',className:'Button',role:'button',clickable:true,enabled:true,visible:true,bounds:[10,10,100,60]}]};}
  async act(action:Action){this.actions++;if(action.type==='tap')this.done=true;}
  async close(){this.closed++;if(this.failClose)throw Error('Fixture bridge unavailable');}
  async openFrameSource(){const source=++this.screenSources;let sequence=0,closed=false;return{deviceId:this.device.id,source:'journey-live-'+source,mode:'continuous' as const,latest:()=>undefined,next:async()=>{if(closed)throw Error('closed');return{sequence:++sequence,receivedAt:new Date().toISOString(),mimeType:'image/png' as const,bytes:encodePng(2,3,Buffer.alloc(24,source))};},close:async()=>{if(!closed){closed=true;this.screenCloses++;}}};}
  createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
async function fixture(){
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-product-journey-'));
  const devices:Device[]=[{id:'journey-android',name:'Android fixture',platform:'android',kind:'physical',status:'device'},{id:'journey-ios',name:'iOS fixture',platform:'ios',kind:'simulator',status:'device'}];
  const drivers=new Map(devices.map(device=>[device.id,new JourneyDriver(device)]));let releases=0;
  const selected:{model?:string;platform:string;schemaPath?:string}[]=[];
  const allocator:DeviceAllocator={list:async()=>devices,open:device=>drivers.get(device.id)!,acquire:async()=>async()=>{releases++;}};
  const store=new Store(root),service=new Service(store,{deviceAllocator:allocator,profilePlugins:[],modelFactory:project=>{selected.push({model:project.model?.model,platform:project.platform,schemaPath:project.schemaPath});return undefined;}});
  await service.init();
  return{root,store,service,devices,drivers,selected,releases:()=>releases,close:async()=>{for(const driver of drivers.values())driver.failClose=false;await service.close();store.close();await rm(root,{recursive:true,force:true});}};
}

await test('saved projects survive real HTTP reload and map to the shared input contract for save and planning',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-project-http-'));let owner:Awaited<ReturnType<typeof startServer>>|undefined;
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
    const projects=f.devices.map((device,index)=>({...projectInput,platform:device.platform,model:{provider:'openai',model:`model_${index}`,apiKeyEnv:'UNUSED_TEST_KEY'},schemaPath:`/schemas/target_${index}`}));
    const plans=await Promise.all(projects.map(project=>f.service.call<TestPlan>('plan.create',{project,request:explicitRequest(project.id)})));
    await f.service.call('project.save',{...projectInput,model:{provider:'openai',model:'later_model'}});
    const reports=await Promise.all(plans.map((plan,index)=>f.service.call<TestReport>('run.execute',{planId:plan.id,deviceId:f.devices[index]!.id})));
    assert.deepEqual(f.selected.slice(-2).sort((a,b)=>a.platform.localeCompare(b.platform)),projects.map(project=>({model:project.model.model,platform:project.platform,schemaPath:project.schemaPath})).sort((a,b)=>a.platform.localeCompare(b.platform)));
    for(const [index,report]of reports.entries()){
      assert.equal(report.verdict,'passed',JSON.stringify(report));
      const trace:any=await f.service.call('report.trace',{id:report.id});
      const spec=trace.spec as RunSpec;assert.equal(spec.platform,f.devices[index]!.platform);assert.equal(spec.projectSnapshot?.model?.model,`model_${index}`);assert.equal(spec.projectSnapshot?.schemaPath,`/schemas/target_${index}`);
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
    const portable=path.join(f.root,'saved.vela.ts');await reopened.call('recording.export',{id:recording.id,file:portable});assert.equal(await readFile(portable,'utf8'),recording.generatedCode);await assert.rejects(reopened.call('recording.export',{id:recording.id,file:portable}),{code:'EEXIST'});
    const output:any=await reopened.call('recording.run',{id:recording.id,deviceId:f.devices[0]!.id,project:projectInput});
    assert.equal(output.report.status,'passed',JSON.stringify(output));assert.equal(f.drivers.get(f.devices[0]!.id)!.actions,2,'One recorded tap and one regression tap');
    const saved:any=await reopened.call('suite.get',{id:output.id});assert.equal(saved.owner.pid,process.pid);assert.equal(saved.ownership,'finished');assert.equal(saved.related.runs.length,1);assert.deepEqual(saved.report,JSON.parse(JSON.stringify(output.report)));assert.equal((await reopened.state()).suites.length,1);
    const reportId=output.report.tests[0].attempts[0].reportId,exported:any=await reopened.call('report.export',{id:reportId,directory:path.join(f.root,'evidence-export')});
    assert.equal((await verifyReportExport(exported.directory)).verified,true);
    const trace=JSON.parse(await readFile(path.join(exported.directory,'trace.json'),'utf8'));assert.equal(trace.spec.projectSnapshot.appId,projectInput.appId);
    await reopened.close();store.close();reopened=undefined;
  }finally{if(reopened){await reopened.close();reopened.store.close();}await f.close();}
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

await test('failed Inspector close retains its recording and exposes a real cleanup retry',async()=>{
  const f=await fixture(),driver=f.drivers.get(f.devices[0]!.id)!;
  try{
    const started:any=await f.service.call('inspector.start',{deviceId:driver.device.id,appId:projectInput.appId,title:'Retained result'});
    await f.service.call('inspector.act',{sessionId:started.sessionId,command:{type:'expect_visible',elementId:'button'}});
    driver.failClose=true;await assert.rejects(f.service.call('inspector.close',{sessionId:started.sessionId}),/cleanup|bridge/i);
    const pending=await f.service.state();assert.equal(pending.pendingCleanup[0]?.id,started.sessionId);assert.equal(pending.recordings[0]?.recordedSteps,1);assert.equal(f.releases(),0);
    driver.failClose=false;await f.service.call('cleanup.retry',{id:started.sessionId});const recovered=await f.service.state();assert.equal(recovered.pendingCleanup.length,0);assert.equal(recovered.debugSessions.length,0);assert.equal(recovered.recordings[0]?.closed,true);assert.equal(f.releases(),1);assert.equal(driver.actions,0);
  }finally{await f.close();}
});

await test('Service keeps its store alive until an acquisition that outlives exploration cleanup has settled',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-product-late-acquire-')),store=new Store(root);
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
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-profile-declarations-')),bundle=path.join(root,'product'),dist=path.join(bundle,'dist'),disabled=process.env.VELA_DISABLE_PROFILES;delete process.env.VELA_DISABLE_PROFILES;
  try{
    await mkdir(dist,{recursive:true});
    const source=(await readFile(new URL('../profiles.js',import.meta.url),'utf8')).replace("'@vela/wright'",JSON.stringify(import.meta.resolve('@vela/wright'))).replace("'zod'",JSON.stringify(import.meta.resolve('zod')));
    await writeFile(path.join(dist,'profiles.mjs'),source);
    const loader=await import(pathToFileURL(path.join(dist,'profiles.mjs')).href);
    const store=new Store(path.join(root,'workspace')),factory=()=>{throw Error('No worker expected during discovery');};
    const manifest=(value:unknown)=>writeFile(path.join(bundle,'package.json'),JSON.stringify({type:'module',...value as object}));
    await manifest({});assert.deepEqual(await loader.loadInstalledProfilePlugins(store,factory),[]);
    await writeFile(path.join(dist,'fixture.js'),"export function create(){return{profile:{id:'fixture',name:'Fixture'}};}");
    await manifest({velaProfiles:{fixture:{module:'./dist/fixture.js',export:'create'}}});assert.equal((await loader.loadInstalledProfilePlugins(store,factory))[0].profile.id,'fixture');
    await writeFile(path.join(dist,'optional.js'),"import '@vela/missing-direct-profile'; export function create(){}");
    await manifest({optionalDependencies:{'@vela/missing-direct-profile':'1.0.0'},velaProfiles:{fixture:{module:'./dist/optional.js',export:'create'}}});assert.deepEqual(await loader.loadInstalledProfilePlugins(store,factory),[]);
    await manifest({velaProfiles:{fixture:{module:'./dist/optional.js',export:'create'}}});await assert.rejects(loader.loadInstalledProfilePlugins(store,factory),/missing-direct-profile/);
    await writeFile(path.join(root,'outside.js'),"export function create(){throw Error('Escaped module executed');}");await symlink(path.join(root,'outside.js'),path.join(dist,'escape.js'));
    await manifest({velaProfiles:{fixture:{module:'./dist/escape.js',export:'create'}}});await assert.rejects(loader.loadInstalledProfilePlugins(store,factory),/outside the product package/);
  }finally{if(disabled===undefined)delete process.env.VELA_DISABLE_PROFILES;else process.env.VELA_DISABLE_PROFILES=disabled;await rm(root,{recursive:true,force:true});}
});


await test('suite restart marks only a proven exited local owner interrupted and preserves linked results and recovery identities',async()=>{
  const f=await fixture();let restarted:Service|undefined;
  try{
    const child=spawn(process.execPath,['-e','process.exit(0)'],{stdio:'ignore'});await once(child,'exit');assert.ok(child.pid);
    const plan=await f.service.call<TestPlan>('plan.create',{project:projectInput,request:explicitRequest(projectInput.id)});
    const report=await f.service.call<TestReport>('run.execute',{planId:plan.id,deviceId:f.devices[0]!.id}),attempt:any=await f.service.call('run.get',{id:report.attemptId});
    const startedAt=new Date().toISOString(),owner={serviceId:'service_interrupted_fixture',pid:child.pid,host:os.hostname(),workspace:await realpath(f.root),startedAt,runtime:'a'.repeat(64)};
    const interrupted={id:'suite_interrupted',config:'/fixture/vela.config.ts',startedAt,status:'running',owner};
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
