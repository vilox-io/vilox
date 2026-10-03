import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {HostSessions} from '../sessions.js';import {Store,id} from '../store.js';
import {ProjectSchema,CheckSchema,type Observation,type Device} from '../contracts.js';import {AndroidDriver,ActionRejectedError,type Driver} from '../devices.js';
import {AppLogRequest,AppLogCancelledError,decodeAppLogs} from '../../packages/device/dist/app-logs.js';

test('a network assertion cannot pass from an uncaptured empty traffic set',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-no-empty-traffic-')));await store.init();
 const device:Device={id:'no-network',name:'test',platform:'android',kind:'simulator',status:'device'};
 const sessions=new HostSessions(store);
 await assert.rejects(sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[CheckSchema.parse({id:'absence',kind:'network_count',description:'no click',target:'https://api.test/click',direction:'request',operator:'equals',expected:0})]),/不能以空流量判定通过/);
 assert.deepEqual(await store.list('runs'),[]);
});

test('desktop session logs validate App attribution and cancellation waits for read cleanup',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-host-logs-')));await store.init();
 const device:Device={id:'host-logs-fixture',name:'Local fake driver',platform:'android',kind:'simulator',status:'device'};
 let mode:'foreign'|'valid'|'cancel'='foreign',entered!:()=>void,stopped=false,closed=false;
 const started=new Promise<void>(r=>{entered=r;});
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[]}),act:async()=>{throw Error('logs must not invoke UI actions');},startCapture:async()=>async()=>[],close:async()=>{closed=true;},logs:async(appId,options,signal)=>{
  if(mode==='cancel'){entered();await new Promise<void>(r=>signal!.addEventListener('abort',()=>r(),{once:true}));await new Promise(r=>setTimeout(r,20));stopped=true;throw new AppLogCancelledError('stopped');}
  const at=new Date().toISOString();return decodeAppLogs({raw:Buffer.from('101.0 20 21 I tag: valid\n'),startedAt:at,endedAt:at,endReason:'source-exit',truncated:false},mode==='foreign'?'foreign':appId,20,'android-logcat',100,options);
 }};
 const sessions=new HostSessions(store,undefined,()=>driver),created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[],undefined,undefined,false,true);
 try{
  await assert.rejects(sessions.logs(created.run.id,{}),/归属/);assert.equal(Boolean(sessions.get(created.run.id).recoveryRequired),false);assert.equal(sessions.get(created.run.id).actions,0);
  mode='valid';assert.equal((await sessions.logs(created.run.id,AppLogRequest.parse({}))).appId,'app.test');
  mode='cancel';const reading=sessions.logs(created.run.id,{});const failed=assert.rejects(reading,AppLogCancelledError);await started;await sessions.cancel(created.run.id);await failed;assert.equal(stopped,true);assert.equal(closed,true);
 }finally{await sessions.close();}
});

test('cancellation waits for in-flight action and evidence cleanup',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-cancel-')));await store.init();
 const device:Device={id:'fake',name:'test',platform:'android',kind:'simulator',status:'device'};
 let completeAction!:()=>void;let enteredAction!:()=>void;let captureStopped=false;
 const entered=new Promise<void>(r=>{enteredAction=r});const actionDone=new Promise<void>(r=>{completeAction=r});
 const observation=():Observation=>({id:id('obs'),deviceId:'fake',at:new Date().toISOString(),appId:'app.test',width:100,height:100,screenshot:Buffer.from('test').toString('base64'),tree:'',elements:[]});
 const driver:Driver={device,launch:async()=>{},observe:async()=>observation(),act:async()=>{enteredAction();await actionDone},startCapture:async()=>async()=>{captureStopped=true;return[]}};
 const sessions=new HostSessions(store,undefined,()=>driver);
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
 const action=sessions.act(created.run.id,{type:'wait',milliseconds:0});await entered;
 let ended=false;const cancelling=sessions.cancel(created.run.id).then(r=>{ended=true;return r});
 await Promise.resolve();assert.equal(ended,false);completeAction();await action;
 const result=await cancelling;assert.equal(result.status,'cancelled');assert.equal(result.verdict,'blocked');assert.equal(captureStopped,true);
 assert.equal((await store.get<any>('runs',result.id)).status,'cancelled');await sessions.close();
});

test('pixel drift rejects a tap before any input command is sent',async()=>{
 const device:Device={id:'fake',name:'test',platform:'android',kind:'simulator',status:'device'};
 const driver=new AndroidDriver(device);driver.screenState=async()=>({locked:false});let commands=0;
 driver.adb=async()=>Buffer.from('changed screenshot');driver.shell=async args=>{if(args[0]==='input')commands++;return Buffer.alloc(0)};
 const obs:Observation={id:'obs',deviceId:'fake',at:new Date().toISOString(),appId:'app.test',width:100,height:100,screenshot:Buffer.from('old screenshot').toString('base64'),tree:'',elements:[]};
 await assert.rejects(driver.act({type:'tap_point',observationId:'obs',x:.5,y:.5},obs),e=>e instanceof ActionRejectedError&&e.dispatched===false);
 assert.equal(commands,0);
});

test('semantic checkpoints omit images and visual checkpoints demand a fresh screenshot',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-observe-policy-')));await store.init();
 const device:Device={id:'policy',name:'test',platform:'android',kind:'simulator',status:'device'};const requests:boolean[]=[];
 const driver:Driver={device,launch:async()=>{},observe:async options=>{const shot=options?.screenshot!==false;requests.push(shot);return{id:id('obs'),deviceId:'policy',at:new Date().toISOString(),appId:'app.test',width:100,height:200,screenshot:shot?Buffer.from('test image').toString('base64'):undefined,tree:'',elements:[]}},act:async()=>{},startCapture:async()=>async()=>[]};
 const {CheckSchema}=await import('../contracts.js');
 const checks=[CheckSchema.parse({id:'fg',kind:'foreground',description:'foreground',expected:'app.test',phase:'after_step',stepIndex:0}),CheckSchema.parse({id:'v',kind:'visual',description:'visual',phase:'after_step',stepIndex:0})];
 const sessions=new HostSessions(store,async(_run,_project,check,obs)=>{assert.ok(obs.screenshot);return{checkId:check.id,description:check.description,verdict:'passed',reason:'test visual callback',evidenceIds:[obs.id]}},()=>driver);
 const run=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,checks);
 await sessions.act(run.run.id,{type:'wait',milliseconds:0});
 await sessions.checkpoint(run.run.id,'fg');await sessions.checkpoint(run.run.id,'v');await sessions.finish(run.run.id);
 assert.deepEqual(requests,[false,false,false,true,true]);
 const events=await store.events(run.run.id);const observations=events.filter(e=>e.type==='observation');assert.equal(observations.length,5);assert.equal(observations.filter(e=>(e.data as any).screenshot).length,2);
});

test('model observations omit empty wrappers and system nodes without renumbering evidence',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-model-view-')));const sessions=new HostSessions(store);
 const obs:Observation={id:'o',deviceId:'d',at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[
  {id:'0',packageName:'system.ui',text:'clock',description:'',resourceId:'clock',className:'Text',clickable:false,bounds:[0,0,10,10]},
  {id:'1',packageName:'app.test',text:'',description:'',resourceId:'wrapper',className:'View',clickable:false,bounds:[0,0,100,100]},
  {id:'2',packageName:'app.test',text:'Search',description:'',resourceId:'search',className:'Button',clickable:true,bounds:[0,0,10,10]},
 ]};
 const result=sessions.publicObservation(obs,'r');assert.equal(result.totalElements,3);assert.deepEqual(result.elements.map(e=>e.id),['2']);assert.equal(obs.elements.length,3);
});

test('standalone screenshots use a new observation without reusing stale semantic targets',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-image-only-')));await store.init();
 const device:Device={id:'image-only',name:'fixture',platform:'android',kind:'simulator',status:'device'};const requests:unknown[]=[];
 const driver:Driver={device,launch:async()=>{},startCapture:async()=>async()=>[],act:async()=>{},observe:async options=>{
  requests.push(options);const tree=options?.tree!==false;
  return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',treeError:tree?undefined:'Image only',elements:tree?[{id:'old-target',text:'Close',description:'',resourceId:'close',className:'Button',clickable:true,bounds:[0,0,20,20]}]:[],screenshot:!tree&&options?.screenshot?Buffer.from('fixture screenshot').toString('base64'):undefined};
 }};
 const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
 try{
  const image=await sessions.observe(created.run.id,true,undefined,false);
  assert.deepEqual(requests.at(-1),{screenshot:true,tree:false});assert.notEqual(image.id,created.observation.id);assert.deepEqual(image.elements,[]);assert.ok(image.screenshot);assert.equal(image.treeError,'Image only');
  assert.equal(sessions.get(created.run.id).observation?.id,image.id);assert.ok((await store.events(created.run.id)).some(e=>e.type==='observation'&&(e.data as any).id===image.id&&(e.data as any).screenshot));
  const count=requests.length;await assert.rejects(sessions.observe(created.run.id,false,undefined,false),/screenshot=true/);assert.equal(requests.length,count);
 }finally{await sessions.cancel(created.run.id);}
});

test('missing checkpoint images block visual acceptance in both executor modes',async()=>{
 for(const executionMode of ['external','managed'] as const){
  const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-missing-visual-')));await store.init();let reviewed=0;
  const device:Device={id:'missing-'+executionMode,name:'fixture',platform:'android',kind:'simulator',status:'device'};
  const driver:Driver={device,launch:async()=>{},startCapture:async()=>async()=>[],act:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[],warnings:['UI changed; screenshot discarded']})};
  const sessions=new HostSessions(store,async(_run,_project,check)=>{reviewed++;return{checkId:check.id,description:check.description,verdict:'passed',reason:'must not run without an image',evidenceIds:[]};},()=>driver);
  const checks=[CheckSchema.parse({id:'visual',kind:'visual',description:'Header matches reference',phase:'final',requiresMock:false})];
  const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,checks,undefined,undefined,false,false,{executionMode});
  try{
   const run=await sessions.finish(created.run.id);assert.equal(run.verdict,'blocked');assert.equal(reviewed,0);assert.match(run.results[0]!.checks[0]!.reason!,/Visual evidence missing/);
   assert.equal((await store.events(created.run.id)).filter(e=>e.type==='visual_review_required').length,0);
  }finally{await sessions.close();}
 }
});

test('foreground loss pauses a batch with read-only device evidence and no action replay',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-foreground-')));await store.init();
 const device:Device={id:'foreground-fixture',name:'fixture',platform:'android',kind:'simulator',status:'device'};
 let reads=0,actions=0,diagnostics=0;
 const driver:Driver={device,launch:async()=>{},startCapture:async()=>async()=>[],close:async()=>{},
  observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:++reads===1?'app.test':'launcher.app',width:100,height:100,tree:'',elements:[]}),
  act:async()=>{actions++},
  diagnoseForeground:async(expected,since)=>{diagnostics++;assert.equal(expected,'app.test');assert.ok(Number.isFinite(Date.parse(since)));return{actualAppId:'launcher.app',exitInfoStatus:'no_matching_record'};},
 };
 const sessions=new HostSessions(store,undefined,()=>driver);
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
 const result=await sessions.batch(created.run.id,[{type:'tap',selector:{text:'Search'},timeoutMs:1000}]);
 assert.equal(result.status,'paused');assert.equal(result.completedSteps,0);assert.equal(actions,0);assert.equal(diagnostics,1);
 assert.equal(result.failure?.diagnostic.reason,'foreground_changed');
 assert.equal(result.failure?.diagnostic.expectedAppId,'app.test');assert.equal(result.failure?.diagnostic.actualAppId,'launcher.app');
 assert.equal(result.failure?.diagnostic.deviceEvidence?.exitInfoStatus,'no_matching_record');
 const events=await store.events(created.run.id);assert.ok(events.some(event=>event.type==='batch_paused'&&(event.data as any).failure?.diagnostic?.actualAppId==='launcher.app'));
 await sessions.cancel(created.run.id);
});

test('cold launch postpones its tree but the first checkpoint always takes a new semantic observation',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-cold-tree-')));await store.init();
 const device:Device={id:'cold',name:'cold',platform:'android',kind:'physical',status:'device'};const trees:boolean[]=[];
 const driver:Driver={device,launch:async()=>{},observe:async options=>{const tree=options?.tree!==false;trees.push(tree);return{id:id('obs'),deviceId:'cold',at:new Date().toISOString(),appId:'app.test',width:100,height:200,tree:'',treeError:tree?undefined:'not collected',elements:tree?[{id:'e',text:'ready',description:'',resourceId:'',className:'Text',clickable:false,bounds:[0,0,100,50]}]:[]}},act:async()=>{},startCapture:async()=>async()=>[]};
 const {CheckSchema}=await import('../contracts.js');
 const sessions=new HostSessions(store,undefined,()=>driver);const check=CheckSchema.parse({id:'ready',kind:'ui_text',description:'ready',expected:'ready',phase:'after_step',stepIndex:0});
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[check],undefined,undefined,true);
 assert.deepEqual(trees,[false]);assert.equal((await sessions.checkpoint(created.run.id,'ready')).verdict,'passed');assert.deepEqual(trees,[false,true]);await sessions.finish(created.run.id);
});

test('evidence write failure cannot prevent driver close and device release',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-cleanup-')));await store.init();
 const device:Device={id:'cleanup',name:'test',platform:'android',kind:'simulator',status:'device'};let closed=false;
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[]}),act:async()=>{},startCapture:async()=>async()=>[],close:async()=>{closed=true}};
 const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
 const original=store.event.bind(store);store.event=async()=>{throw Error('disk unavailable')};
 await assert.rejects(sessions.finish(created.run.id),/disk unavailable/);assert.equal(closed,true);assert.throws(()=>sessions.get(created.run.id),/会话不存在/);
 const {DeviceLock}=await import('../devices.js');const lock=new DeviceLock();await lock.acquire(store,device.id);await lock.release();store.event=original;
 assert.equal((await store.get<any>('runs',created.run.id)).verdict,'blocked');
});

test('reconnection verifies frozen App identity and never replays a failed action',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-recover-')));await store.init();const device:Device={id:'recover-device',name:'test',platform:'android',kind:'simulator',status:'device'};
 let version=1,reconnections=0,actions=0;
 const driver:Driver={device,appIdentity:async()=>({version}),reconnect:async()=>{reconnections++},launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:200,tree:'',elements:[]}),act:async()=>{actions++;throw Error('transport interrupted; outcome unknown')},startCapture:async()=>async()=>[]};
 const project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test'});await store.put('projects','p',project);
 const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(project,device);
 await assert.rejects(sessions.act(created.run.id,{type:'wait',milliseconds:0}),/transport interrupted/);const recovered=await sessions.recover(created.run.id);assert.equal(recovered.needsPostconditionCheck,true);assert.equal(reconnections,1);assert.equal(actions,1);
 version=2;await assert.rejects(sessions.recover(created.run.id),/身份发生变化/);assert.equal(reconnections,1);await sessions.finish(created.run.id);
});

test('Android tap relocates once only when the driver proves that no input was dispatched',async()=>{
 const {TargetChangedError}=await import('@vela/device/integration');
 for(const uncertain of [false,true]){
  const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-relocate-')));await store.init();
  const device:Device={id:'relocate-'+uncertain,name:'fixture',platform:'android',kind:'simulator',status:'device'};let attempts=0,inputs=0,moved=false;const observed:string[]=[];
  const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[{id:'target',text:'广告',description:'',resourceId:'',className:'Text',clickable:true,enabled:true,visible:true,bounds:[moved?30:10,10,80,40]}]}),act:async(_action,observation)=>{attempts++;observed.push(observation.id);if(attempts===1){moved=true;if(uncertain){inputs++;throw Error('transport outcome unknown');}throw new TargetChangedError('Target moved or is ambiguous, disabled or hidden');}inputs++;},startCapture:async()=>async()=>[]};
  const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
  try{const result=await sessions.batch(created.run.id,[{type:'tap',selector:{text:'广告'},timeoutMs:2000}]);assert.equal(result.status,uncertain?'paused':'completed');assert.equal(attempts,uncertain?1:2);assert.equal(inputs,1);if(!uncertain)assert.notEqual(observed[0],observed[1]);}finally{await sessions.cancel(created.run.id);}
 }
});

test('debug rule switching is isolated from fixed runs and retains the active version on failure',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-debug-')));await store.init();
 const device:Device={id:'debug-fixture',name:'test',platform:'android',kind:'simulator',status:'device'};
 let launches=0,captures=0;
 const driver:Driver={device,launch:async()=>{launches++},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[]}),act:async()=>{},startCapture:async()=>{captures++;return async()=>[]}};
 const sessions=new HostSessions(store,undefined,()=>driver),project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test'});
 const {createScenario}=await import('../scenarios.js');
 const old=createScenario('p','old',[]),next=createScenario('p','next',[]);
 const fixed=await sessions.create(project,device);await assert.rejects(sessions.applyDebug(fixed.run.id,next),/固定测试/);await sessions.finish(fixed.run.id);
 launches=0;captures=0;
 const debug=await sessions.create(project,device,[],undefined,undefined,false,true),session=sessions.get(debug.run.id);assert.equal(launches,0);assert.equal(captures,0);
 session.scenario=old;let reject=true,actualScenario=old.id;
 session.proxy={verify:async()=>{},restore:async()=>{}} as any;
 session.network={activate:async(scene:any)=>{if(reject)throw Error('requests still active');actualScenario=scene.id;},flows:async()=>({scenarioId:actualScenario,flows:[]}),snapshot:async()=>({scenarioId:actualScenario,flows:[]}),stop:()=>{}} as any;
 await assert.rejects(sessions.applyDebug(debug.run.id,next),/保留当前 Mock/);assert.equal(session.scenario.id,old.id);
 await assert.rejects(sessions.applyDebug(debug.run.id,createScenario('other','x',[])),/当前项目/);
 reject=false;await sessions.applyDebug(debug.run.id,next);assert.equal(session.scenario.id,next.id);assert.equal(sessions.debugSessions('p').length,1);
 const result=await sessions.finish(debug.run.id);assert.notEqual(result.verdict,'passed');assert.equal(sessions.debugSessions('p').length,0);
});

test('debug preview teardown keeps the device leased until capture settles without launching or recording',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-debug-preview-')));await store.init();
 const device:Device={id:'debug-preview-lifecycle',name:'fixture',platform:'android',kind:'simulator',status:'device'};
 let stop!:()=>void,entered!:()=>void,starts=0,closed=false;
 const settled=new Promise<void>(r=>{stop=r}),stopping=new Promise<void>(r=>{entered=r});
 const driver:Driver={device,launch:async()=>{throw Error('debug must not launch')},startCapture:async()=>{throw Error('debug must not record')},startPreview:async()=>{starts++;return async()=>{entered();await settled}},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[]}),act:async()=>{},close:async()=>{closed=true}};
 const sessions=new HostSessions(store,undefined,()=>driver),project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test'});
 const created=await sessions.create(project,device,[],undefined,undefined,false,true);assert.equal(starts,1);
 const finish=sessions.finish(created.run.id);await stopping;
 const {DeviceLock}=await import('../devices.js');const contender=new DeviceLock();
 try{await assert.rejects(contender.acquire(store,device.id),/owned/);assert.equal(closed,false);}finally{stop();await finish;}
 assert.equal(closed,true);await contender.acquire(store,device.id);await contender.release();
});

test('a missed Mock preserves bad outgoing request evidence and blocks dependent UI acceptance',async()=>{
 const {CheckSchema,RuleSchema}=await import('../contracts.js');const {createScenario}=await import('../scenarios.js');
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-input-gate-')));await store.init();const device:Device={id:'input-gate',name:'test',platform:'android',kind:'simulator',status:'device'};
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[],screenshot:Buffer.from('frame').toString('base64')}),act:async()=>{},startCapture:async()=>async()=>[]};
 const scene=createScenario('p','fixture',[RuleSchema.parse({id:'expected-rule',host:'api.test',path:'/view',body:{title:'fixture'}})]);
 const network={info:{proxy:{host:'127.0.0.1',port:1}},activate:async()=>{},snapshot:async()=>({scenarioId:scene.id,flows:[{id:'unmatched',scenarioId:scene.id,method:'POST',url:'https://api.test/view',startedAt:'now',status:200,requestJson:{aid:43},requestComplete:true,responseJson:{},complete:true}],inflight:0,droppedFlows:0,observedRequestsComplete:true}),stop:async()=>{}};
 const proxy={attach:async()=>{},verify:async()=>{},restore:async()=>{}};
 let visualCalls=0;const sessions=new HostSessions(store,async()=>{visualCalls++;throw Error('UI must not be judged against missing input')},()=>driver,()=>network as any,()=>proxy as any);
 const checks=[CheckSchema.parse({id:'request',kind:'network_field',description:'requested aid',direction:'request',target:'https://api.test/view',field:'/aid',expected:42,phase:'after_step',stepIndex:0,requiresMock:false}),CheckSchema.parse({id:'render',kind:'visual',description:'render the mock',requiresMock:true,phase:'after_step',stepIndex:1})];
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,checks,undefined,{scenario:scene,configureDeviceProxy:true});
 assert.equal((await sessions.checkpoint(created.run.id,'request')).verdict,'failed');assert.equal((await sessions.checkpoint(created.run.id,'render')).verdict,'blocked');assert.equal(visualCalls,0);const result=await sessions.finish(created.run.id);assert.equal(result.verdict,'failed');
});

test('final semantic checks use their own fresh tree and never a later screenshot context',async()=>{
 const {CheckSchema}=await import('../contracts.js');
 for(const validTree of [true,false]){
  const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-final-tree-')));await store.init();
  const device:Device={id:'final-tree-'+validTree,name:'fixture',platform:'android',kind:'simulator',status:'device'};
  const reads:{screenshot?:boolean;tree?:boolean}[]=[];
  const driver:Driver={device,launch:async()=>{},act:async()=>{},startCapture:async()=>async()=>[],observe:async options=>{
   reads.push(options??{});
   const shot=options?.screenshot===true,tree=options?.tree!==false;
   return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,
    screenshot:shot?Buffer.from('context image').toString('base64'):undefined,tree:'',
    treeError:tree&&validTree&&!shot?undefined:'READ_TIMEOUT fixture',
    elements:tree&&validTree&&!shot?[{id:'ready',text:'Ready',description:'',resourceId:'ready',className:'Text',clickable:false,bounds:[0,0,80,40]}]:[]};
  }};
  const sessions=new HostSessions(store,undefined,()=>driver);
  const run=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[CheckSchema.parse({id:'ready',kind:'ui_text',description:'Ready is visible',expected:'Ready'})]);
  const result=await sessions.finish(run.run.id);
  assert.equal(result.verdict,validTree?'passed':'inconclusive');
  assert.deepEqual(reads,[{screenshot:false,tree:true},{screenshot:false,tree:true},{screenshot:true,tree:false}]);
  const events=await store.events(run.run.id),observations=events.filter(e=>e.type==='observation');
  const check=result.results[0]!.checks[0]!;
  assert.deepEqual(check.evidenceIds,[(observations[1]!.data as Observation).id]);
  const context=events.find(e=>e.type==='final_context')!.data as any;
  assert.equal(context.checkObservationId,check.evidenceIds[0]);assert.notEqual(context.observationId,check.evidenceIds[0]);
 }
});

test('a final visual check still requires an aligned image observation',async()=>{
 const {CheckSchema}=await import('../contracts.js');
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-final-visual-')));await store.init();
 const device:Device={id:'final-visual',name:'fixture',platform:'android',kind:'simulator',status:'device'};
 const reads:any[]=[];let visualCalls=0;
 const driver:Driver={device,launch:async()=>{},act:async()=>{},startCapture:async()=>async()=>[],observe:async options=>{reads.push(options);return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[],screenshot:options?.screenshot?Buffer.from('aligned').toString('base64'):undefined}}};
 const sessions=new HostSessions(store,async(_run,_p,check,obs)=>{visualCalls++;assert.ok(obs.screenshot);return{checkId:check.id,description:check.description,verdict:'passed',reason:'fixture visual',evidenceIds:[obs.id]}},()=>driver);
 const run=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[CheckSchema.parse({id:'visual',kind:'visual',description:'visual'})]);
 assert.equal((await sessions.finish(run.run.id)).verdict,'passed');assert.equal(visualCalls,1);
 assert.deepEqual(reads,[{screenshot:false,tree:true},{screenshot:true,tree:true}]);
 assert.ok(!(await store.events(run.run.id)).some(e=>e.type==='final_context'));
});

test('all bound session entrypoints reject unresolved prerequisites before acquiring devices or publishing runs',async()=>{
 const {CaseSchema}=await import('../contracts.js');
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-prerequisites-')));await store.init();
 const device:Device={id:'fake',name:'test',platform:'android',kind:'simulator',status:'device'};
 let drivers=0;const sessions=new HostSessions(store,undefined,()=>{drivers++;throw Error('device must not be constructed')});
 const project=ProjectSchema.parse({id:'p',name:'p',appId:'tv.danmaku.bili'});
 try{
  for(const field of ['preconditions','unresolved'] as const){
   const testCase=CaseSchema.parse({id:'c',title:'c',goal:'c',steps:['verify'],checks:[{id:'check',kind:'ui_text',description:'visible',expected:'title'}],[field]:['missing test prerequisite']});
   await assert.rejects(sessions.create(project,device,testCase.checks,{suiteId:'s',testCase}),/存在未验证的前提/);
  }
  assert.equal(drivers,0);assert.deepEqual(await store.list('runs'),[]);
 }finally{await sessions.close()}
});

test('cancellation aborts an independent visual check and retains ownership until the reviewer settles',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-visual-session-cancel-')));await store.init();
 const device:Device={id:id('visual_device'),name:'fixture',platform:'android',kind:'simulator',status:'device'};
 let enter!:()=>void,finishReview!:()=>void,stopped=false,driverClosed=false;
 const entered=new Promise<void>(resolve=>enter=resolve),reviewClosed=new Promise<void>(resolve=>finishReview=resolve);
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:10,height:10,tree:'',elements:[],screenshot:Buffer.from('fixture').toString('base64')}),act:async()=>{},startCapture:async()=>async()=>[],close:async()=>{driverClosed=true}};
 const check=CheckSchema.parse({id:'v',kind:'visual',description:'visible',expected:'visible',phase:'after_step',stepIndex:0});
 const sessions=new HostSessions(store,async(_run,_project,check,obs,signal)=>{
  assert.ok(signal);enter();signal.addEventListener('abort',()=>{stopped=true},{once:true});await reviewClosed;
  return{checkId:check.id,description:check.description,verdict:'inconclusive',reason:'cancelled',evidenceIds:[obs.id]};
 },()=>driver);
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[check]);
 const reviewing=sessions.checkpoint(created.run.id,check.id);await entered;
 let done=false;const cancelling=sessions.cancel(created.run.id).then(run=>{done=true;return run});
 const {DeviceLock}=await import('../devices.js');const contender=new DeviceLock();
 try{
  assert.equal(stopped,true);assert.equal(done,false);assert.equal(driverClosed,false);
  await assert.rejects(contender.acquire(store,device.id));
  finishReview();await reviewing;const result=await cancelling;
  assert.equal(result.status,'cancelled');assert.equal(result.cleanup?.status,'complete');assert.equal(driverClosed,true);
  await contender.acquire(store,device.id);await contender.release();
 }finally{finishReview();await reviewing;await cancelling;await sessions.close();await contender.release();}
});
