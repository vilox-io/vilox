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
 const driver=new AndroidDriver(device);let commands=0;
 driver.adb=async()=>Buffer.from('changed screenshot');driver.shell=async()=>{commands++;return Buffer.alloc(0)};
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
 assert.deepEqual(requests,[true,false,false,true,true]);
 const events=await store.events(run.run.id);const observations=events.filter(e=>e.type==='observation');assert.equal(observations.length,5);assert.equal(observations.filter(e=>(e.data as any).screenshot).length,3);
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
