import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtemp } from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { Engine } from '../engine.js';
import { ModelGateway } from '../model.js';
import { ProjectSchema, CaseSchema, type Device, type Observation, type RunRecord, type Suite } from '../contracts.js';
import { Store, id } from '../store.js';
import type { Driver } from '../devices.js';

test('run preserves an earlier assertion failure even after a later passing check',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-engine-')));await store.init();
 const device:Device={id:'fake-device',name:'Protocol test double',platform:'android',kind:'simulator',status:'device'};
 let changed=false,calls=0;
 const observation=():Observation=>({id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.test',width:100,height:100,screenshot:Buffer.from('test-image-only').toString('base64'),tree:'',elements:[{id:'0',text:changed?'correct':'wrong',description:'',className:'Text',resourceId:'title',clickable:false,bounds:[0,0,50,50]}]});
 const driver:Driver={device,launch:async()=>{},observe:async()=>observation(),act:async()=>{changed=true;},startCapture:async()=>async()=>[]};
 const gateway=new ModelGateway();gateway.decide=async()=>{
  calls++;return{type:(calls===2?'wait':'complete') as 'wait'|'complete',targetId:null,x:null,y:null,toX:null,toY:null,text:null,durationMs:null,message:'Test decision',action:calls===2?{type:'wait' as const,milliseconds:0}:undefined};
 };
 const c=CaseSchema.parse({id:'case',title:'Regression',goal:'Check two states',steps:['before','after'],checks:[{id:'before',kind:'ui_text',description:'expected initially',target:'correct',expected:'correct',phase:'after_step',stepIndex:0},{id:'after',kind:'ui_text',description:'expected finally',target:'correct',expected:'correct'}]});
 const suite:Suite={id:'suite',title:'contract',projectId:'p',cases:[c],sourceHash:'hash',sourceName:'synthetic-test',createdAt:new Date().toISOString(),coverage:[]};
 const engine=new Engine(store,gateway,()=>driver);
 const done=new Promise<RunRecord>(resolve=>engine.on('event',v=>{if(v.event.type==='run_finished')resolve(v.event.data)}));
 await engine.start(ProjectSchema.parse({id:'p',name:'test',appId:'app.test'}),suite,device);
 const run=await done;assert.equal(run.status,'completed');assert.equal(run.verdict,'failed');
 assert.deepEqual(run.results[0]!.checks.map(c=>c.verdict),['failed','passed']);
 assert.ok((await store.events(run.id)).some(e=>e.type==='observation'));
 await engine.close();
});
test('invalid checkpoint cannot vanish from a passing run',()=>{
 assert.throws(()=>CaseSchema.parse({id:'c',title:'x',goal:'x',steps:['one'],checks:[{id:'c',kind:'ui_text',description:'x',phase:'after_step',stepIndex:3}]}),/existing step/);
});

test('unverified device proxy cannot start a mocked run even with a caller flag',async()=>{
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-unattached-')));await store.init();
 let driverCreated=false;
 const engine=new Engine(store,new ModelGateway(),()=>{driverCreated=true;throw new Error('must not touch device');});
 const project=ProjectSchema.parse({id:'p',name:'test',appId:'app.test'});
 const suite:Suite={id:'suite',title:'contract',projectId:'p',cases:[],sourceHash:'hash',sourceName:'test',createdAt:new Date().toISOString(),coverage:[]};
 const device:Device={id:'fake',name:'fake',platform:'android',kind:'simulator',status:'device'};
 const { createScenario }=await import('../scenarios.js');
 const scenario=createScenario('p','unattached',[],[]);
 await assert.rejects(()=>Reflect.apply(engine.start,engine,[project,suite,device,[scenario],{networkAttached:true}]),/networkAttached/);
 assert.equal(driverCreated,false);assert.deepEqual(await store.list('runs'),[]);
 await engine.close();
});
