import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import os from 'node:os';import path from 'node:path';
import {HostSessions} from '../sessions.js';import {Store,id} from '../store.js';
import {ProjectSchema,CheckSchema,type Device,type Observation} from '../contracts.js';import type {Driver} from '../devices.js';
async function fixture(duplicate=false){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'mtest-batch-')));await store.init();
 const device:Device={id:'fake',name:'fake',platform:'android',kind:'physical',status:'device'};let taps=0;
 const observe=async():Promise<Observation>=>({id:id('obs'),deviceId:'fake',at:new Date().toISOString(),appId:'app.test',width:100,height:200,screenshot:Buffer.from('fixture').toString('base64'),tree:'',elements:Array.from({length:duplicate?2:1},(_,i)=>({id:String(i),text:taps?'arrived':'open',description:'',resourceId:'target',className:'Button',bounds:[0,0,100,40],clickable:true}))});
 const driver:Driver={device,launch:async()=>{},observe,act:async a=>{if(a.type==='tap')taps++;},startCapture:async()=>async()=>[]};
 const sessions=new HostSessions(store,undefined,()=>driver);
 const checks=[CheckSchema.parse({id:'initial',kind:'foreground',description:'initial',expected:'app.test',phase:'after_step',stepIndex:0}),CheckSchema.parse({id:'arrival',kind:'ui_text',description:'arrived',expected:'arrived',phase:'after_step',stepIndex:1}),CheckSchema.parse({id:'final',kind:'foreground',description:'final',expected:'app.test'})];
 const created=await sessions.create(ProjectSchema.parse({id:'p',name:'p',appId:'app.test'}),device,checks);
 return{store,sessions,driver,runId:created.run.id,taps:()=>taps};
}
test('known steps execute locally and finish with original frozen checks',async()=>{
 const f=await fixture();const result=await f.sessions.batch(f.runId,[{type:'check',checkId:'initial'},{type:'tap',selector:{resourceId:'target'}},{type:'check',checkId:'arrival'},{type:'wait_for',selector:{text:'arrived'}}],true);
 assert.equal(result.status,'completed');assert.equal(result.run?.verdict,'passed');assert.equal(f.taps(),1);assert.equal(result.run?.results[0]?.checks.length,3);
});
test('ambiguous target pauses without tapping and retains a live session for recovery',async()=>{
 const f=await fixture(true);const result=await f.sessions.batch(f.runId,[{type:'tap',selector:{resourceId:'target'}},{type:'wait_for',selector:{text:'arrived'}}],true);
 assert.equal(result.status,'paused');assert.match(result.reason!,/不唯一/);assert.equal(f.taps(),0);assert.equal(f.sessions.get(f.runId).run.status,'running');await f.sessions.cancel(f.runId);
});
test('blocked targets expose scoped evidence to the executor without dispatching a tap',async()=>{
 const f=await fixture(),read=f.driver.observe;
 f.driver.observe=async options=>{const obs=await read(options);return{...obs,elements:obs.elements.map(e=>({...e,enabled:false}))};};
 try{
 const result=await f.sessions.batch(f.runId,[{type:'tap',selector:{resourceId:'target'},timeoutMs:100}]);
 assert.equal(result.status,'paused');assert.equal(f.taps(),0);assert.equal(result.failure?.dispatched,false);
 assert.equal(result.failure?.diagnostic.reason,'disabled');assert.equal(result.failure?.diagnostic.observationId,result.observation?.id);
 assert.deepEqual(result.failure?.diagnostic.candidateIds,['0']);
 const event=(await f.store.events(f.runId)).find(e=>e.type==='batch_paused');
 assert.deepEqual((event?.data as {failure:unknown}).failure,result.failure);
 }finally{await f.sessions.cancel(f.runId);}
});
test('failed checkpoint cannot be hidden by later actions in the same batch',async()=>{
 const f=await fixture();const result=await f.sessions.batch(f.runId,[{type:'check',checkId:'arrival'},{type:'tap',selector:{resourceId:'target'}},{type:'wait_for',selector:{text:'arrived'}}],true);
 assert.equal(result.status,'paused');assert.equal(f.taps(),0);const run=await f.sessions.finish(f.runId);assert.equal(run.verdict,'failed');
});
test('all steps are validated before first action, including frozen checkpoint identity',async()=>{
 const f=await fixture();await assert.rejects(f.sessions.batch(f.runId,[{type:'tap',selector:{resourceId:'target'}},{type:'check',checkId:'invented'}]),/未冻结/);assert.equal(f.taps(),0);await f.sessions.cancel(f.runId);
});

test('another caller cannot interleave an action during a batch; cancellation still cleans up',async()=>{
 const f=await fixture();const original=f.driver.observe;let release!:()=>void,entered!:()=>void;
 const started=new Promise<void>(r=>{entered=r}),gate=new Promise<void>(r=>{release=r});let first=true;
 f.driver.observe=async options=>{if(first){first=false;entered();await gate;}return original(options)};
 const batch=f.sessions.batch(f.runId,[{type:'wait_for',selector:{text:'missing'},timeoutMs:1000}]);await started;
 await assert.rejects(f.sessions.act(f.runId,{type:'wait',milliseconds:0}),/受控步骤/);
 const cancelled=f.sessions.cancel(f.runId);release();await batch;const result=await cancelled;assert.equal(result.status,'cancelled');assert.equal(result.verdict,'blocked');assert.equal(f.taps(),0);
});

test('finishing immediately after a mutation is rejected before any tap',async()=>{
 const f=await fixture();await assert.rejects(f.sessions.batch(f.runId,[{type:'tap',selector:{resourceId:'target'}}],true),/页面就绪/);assert.equal(f.taps(),0);await f.sessions.cancel(f.runId);
});

test('final checkpoint misuse explains finish semantics and dispatches no preceding action',async()=>{
 const f=await fixture();try{
  await assert.rejects(f.sessions.batch(f.runId,[{type:'tap',selector:{resourceId:'target'}},{type:'check',checkId:'final'}]),/结束检查.*finish=true/);
  assert.equal(f.taps(),0);
 }finally{await f.sessions.cancel(f.runId);}
});
