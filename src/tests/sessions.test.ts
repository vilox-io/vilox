import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {HostSessions} from '../sessions.js';import {Store,id} from '../store.js';
import {ProjectSchema,type Observation,type Device} from '../contracts.js';import {AndroidDriver,ActionRejectedError,type Driver} from '../devices.js';

test('cancellation waits for in-flight action and evidence cleanup',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-cancel-')));await store.init();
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
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-observe-policy-')));await store.init();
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
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-model-view-')));const sessions=new HostSessions(store);
 const obs:Observation={id:'o',deviceId:'d',at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[
  {id:'0',packageName:'system.ui',text:'clock',description:'',resourceId:'clock',className:'Text',clickable:false,bounds:[0,0,10,10]},
  {id:'1',packageName:'app.test',text:'',description:'',resourceId:'wrapper',className:'View',clickable:false,bounds:[0,0,100,100]},
  {id:'2',packageName:'app.test',text:'Search',description:'',resourceId:'search',className:'Button',clickable:true,bounds:[0,0,10,10]},
 ]};
 const result=sessions.publicObservation(obs,'r');assert.equal(result.totalElements,3);assert.deepEqual(result.elements.map(e=>e.id),['2']);assert.equal(obs.elements.length,3);
});

test('cold launch postpones its tree but the first checkpoint always takes a new semantic observation',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-cold-tree-')));await store.init();
 const device:Device={id:'cold',name:'cold',platform:'android',kind:'physical',status:'device'};const trees:boolean[]=[];
 const driver:Driver={device,launch:async()=>{},observe:async options=>{const tree=options?.tree!==false;trees.push(tree);return{id:id('obs'),deviceId:'cold',at:new Date().toISOString(),appId:'app.test',width:100,height:200,tree:'',treeError:tree?undefined:'not collected',elements:tree?[{id:'e',text:'ready',description:'',resourceId:'',className:'Text',clickable:false,bounds:[0,0,100,50]}]:[]}},act:async()=>{},startCapture:async()=>async()=>[]};
 const {CheckSchema}=await import('../contracts.js');
 const sessions=new HostSessions(store,undefined,()=>driver);const check=CheckSchema.parse({id:'ready',kind:'ui_text',description:'ready',expected:'ready',phase:'after_step',stepIndex:0});
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,[check],undefined,undefined,true);
 assert.deepEqual(trees,[false]);assert.equal((await sessions.checkpoint(created.run.id,'ready')).verdict,'passed');assert.deepEqual(trees,[false,true]);await sessions.finish(created.run.id);
});

test('evidence write failure cannot prevent driver close and device release',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-cleanup-')));await store.init();
 const device:Device={id:'cleanup',name:'test',platform:'android',kind:'simulator',status:'device'};let closed=false;
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[]}),act:async()=>{},startCapture:async()=>async()=>[],close:async()=>{closed=true}};
 const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
 const original=store.event.bind(store);store.event=async()=>{throw Error('disk unavailable')};
 await assert.rejects(sessions.finish(created.run.id),/disk unavailable/);assert.equal(closed,true);assert.throws(()=>sessions.get(created.run.id),/会话不存在/);
 const {DeviceLock}=await import('../devices.js');const lock=new DeviceLock();await lock.acquire(store,device.id);await lock.release();store.event=original;
 assert.equal((await store.get<any>('runs',created.run.id)).verdict,'blocked');
});

test('reconnection verifies frozen App identity and never replays a failed action',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-recover-')));await store.init();const device:Device={id:'recover-device',name:'test',platform:'android',kind:'simulator',status:'device'};
 let version=1,reconnections=0,actions=0;
 const driver:Driver={device,appIdentity:async()=>({version}),reconnect:async()=>{reconnections++},launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:200,tree:'',elements:[]}),act:async()=>{actions++;throw Error('transport interrupted; outcome unknown')},startCapture:async()=>async()=>[]};
 const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
 await assert.rejects(sessions.act(created.run.id,{type:'wait',milliseconds:0}),/transport interrupted/);const recovered=await sessions.recover(created.run.id);assert.equal(recovered.needsPostconditionCheck,true);assert.equal(reconnections,1);assert.equal(actions,1);
 version=2;await assert.rejects(sessions.recover(created.run.id),/版本发生变化/);assert.equal(reconnections,1);await sessions.finish(created.run.id);
});

test('Android tap relocates once only when the driver proves that no input was dispatched',async()=>{
 const {TargetChangedError}=await import('../../packages/device/dist/errors.js');
 for(const uncertain of [false,true]){
  const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-relocate-')));await store.init();
  const device:Device={id:'relocate-'+uncertain,name:'fixture',platform:'android',kind:'simulator',status:'device'};let attempts=0,inputs=0,moved=false;const observed:string[]=[];
  const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[{id:'target',text:'广告',description:'',resourceId:'',className:'Text',clickable:true,enabled:true,visible:true,bounds:[moved?30:10,10,80,40]}]}),act:async(_action,observation)=>{attempts++;observed.push(observation.id);if(attempts===1){moved=true;if(uncertain){inputs++;throw Error('transport outcome unknown');}throw new TargetChangedError('Target moved or is ambiguous, disabled or hidden');}inputs++;},startCapture:async()=>async()=>[]};
  const sessions=new HostSessions(store,undefined,()=>driver);const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device);
  try{const result=await sessions.batch(created.run.id,[{type:'tap',selector:{text:'广告'},timeoutMs:2000}]);assert.equal(result.status,uncertain?'paused':'completed');assert.equal(attempts,uncertain?1:2);assert.equal(inputs,1);if(!uncertain)assert.notEqual(observed[0],observed[1]);}finally{await sessions.cancel(created.run.id);}
 }
});

test('debug rule switching is isolated from fixed runs and retains the active version on failure',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-debug-')));await store.init();
 const device:Device={id:'debug-fixture',name:'test',platform:'android',kind:'simulator',status:'device'};
 let launches=0,captures=0;
 const driver:Driver={device,launch:async()=>{launches++},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[]}),act:async()=>{},startCapture:async()=>{captures++;return async()=>[]}};
 const sessions=new HostSessions(store,undefined,()=>driver),project=ProjectSchema.parse({id:'p',name:'p',appId:'app.test'});
 const {createScenario}=await import('../scenarios.js');
 const old=createScenario('p','old',[]),next=createScenario('p','next',[]);
 const fixed=await sessions.create(project,device);await assert.rejects(sessions.applyDebug(fixed.run.id,next),/固定测试/);await sessions.finish(fixed.run.id);
 launches=0;captures=0;
 const debug=await sessions.create(project,device,[],undefined,undefined,false,true),session=sessions.get(debug.run.id);assert.equal(launches,0);assert.equal(captures,0);
 session.scenario=old;let reject=true;
 session.proxy={verify:async()=>{},restore:async()=>{}} as any;
 session.network={activate:async()=>{if(reject)throw Error('requests still active')},snapshot:async()=>({scenarioId:session.scenario!.id,flows:[]}),stop:()=>{}} as any;
 await assert.rejects(sessions.applyDebug(debug.run.id,next),/保留当前 Mock/);assert.equal(session.scenario.id,old.id);
 await assert.rejects(sessions.applyDebug(debug.run.id,createScenario('other','x',[])),/当前项目/);
 reject=false;await sessions.applyDebug(debug.run.id,next);assert.equal(session.scenario.id,next.id);assert.equal(sessions.debugSessions('p').length,1);
 const result=await sessions.finish(debug.run.id);assert.notEqual(result.verdict,'passed');assert.equal(sessions.debugSessions('p').length,0);
});

test('a missed Mock preserves bad outgoing request evidence and blocks dependent UI acceptance',async()=>{
 const {CheckSchema,RuleSchema}=await import('../contracts.js');const {createScenario}=await import('../scenarios.js');
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-input-gate-')));await store.init();const device:Device={id:'input-gate',name:'test',platform:'android',kind:'simulator',status:'device'};
 const driver:Driver={device,launch:async()=>{},observe:async()=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,tree:'',elements:[],screenshot:Buffer.from('frame').toString('base64')}),act:async()=>{},startCapture:async()=>async()=>[]};
 let visualCalls=0;const sessions=new HostSessions(store,async()=>{visualCalls++;throw Error('UI must not be judged against missing input')},()=>driver);
 const checks=[CheckSchema.parse({id:'request',kind:'network_field',description:'requested aid',direction:'request',target:'https://api.test/view',field:'/aid',expected:42,phase:'after_step',stepIndex:0,requiresMock:false}),CheckSchema.parse({id:'render',kind:'visual',description:'render the mock',requiresMock:true,phase:'after_step',stepIndex:1})];
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,checks);const s=sessions.get(created.run.id);
 const scene=createScenario('p','fixture',[RuleSchema.parse({id:'expected-rule',host:'api.test',path:'/view',body:{title:'fixture'}})]);s.scenario=scene;
 s.network={snapshot:async()=>({scenarioId:scene.id,flows:[{id:'unmatched',scenarioId:scene.id,method:'POST',url:'https://api.test/view',startedAt:'now',status:200,requestJson:{aid:43},requestComplete:true,responseJson:{},complete:true}],inflight:0,droppedFlows:0,observedRequestsComplete:true}),stop:()=>{}} as any;s.proxy={verify:async()=>{},restore:async()=>{}} as any;
 assert.equal((await sessions.checkpoint(created.run.id,'request')).verdict,'failed');assert.equal((await sessions.checkpoint(created.run.id,'render')).verdict,'blocked');assert.equal(visualCalls,0);const result=await sessions.finish(created.run.id);assert.equal(result.verdict,'failed');
});
