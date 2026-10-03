import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {deflateSync} from 'node:zlib';
import {HostSessions} from '../sessions.js';
import {Store,id} from '../store.js';
import {CheckSchema,ProjectSchema,type Observation,type Device} from '../contracts.js';
import type {Driver} from '../devices.js';
import {waitForTarget,TargetWaitError} from '@vela/device/selectors';
import {sameTargetRegion} from '@vela/device/integration';
import {patchScreenshot} from './support/visual-patch.js';

function image(panel:boolean,changed=false){
 const width=100,height=200,header=Buffer.alloc(13);header.writeUInt32BE(width);header.writeUInt32BE(height,4);header[8]=8;header[9]=2;
 const rows=Buffer.alloc((width*3+1)*height);
 for(let y=0;y<height;y++)for(let x=0;x<width;x++){
  const offset=y*(width*3+1)+1+x*3;
  rows[offset]=(x+(panel?80:0)+(changed?1:0))%256;rows[offset+1]=y;rows[offset+2]=x%7;
 }
 const chunk=(type:string,data:Buffer)=>{const b=Buffer.alloc(data.length+12);b.writeUInt32BE(data.length);b.write(type,4);data.copy(b,8);return b;};
 return Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',deflateSync(rows)),chunk('IEND',Buffer.alloc(0))]);
}
async function fixture(checks:unknown[]=[],external=true){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-fast-collection-')));await store.init();
 const device:Device={id:id('fixture'),name:'isolated visual fixture',platform:'android',kind:'simulator',status:'device'};
 let panel=false,changed=false,appId='app.fixture',reads=0,shots=0,customImage:Buffer|undefined;
 const actions:string[]=[];
 const visualPoints:Array<{x:number;y:number;observationId:string}>=[];
 const driver:Driver={device,validatesCurrentContext:true,launch:async()=>{},startCapture:async()=>async()=>[],
  observe:async options=>{
   reads++;if(options?.screenshot)shots++;
   return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId,width:customImage?.readUInt32BE(16)??100,height:customImage?.readUInt32BE(20)??200,rotation:0,tree:'<hierarchy/>',elements:[],screenshot:options?.screenshot?(customImage??image(panel,changed)).toString('base64'):undefined,
    ...(options?.tree===false?{treeError:'Screenshot only',treeErrorCode:'SCREENSHOT_ONLY'}:{})};
  },
  act:async(action,observed)=>{
   // Independent adapter guard must remain even when the host batches actions.
   const fresh=await driver.observe({screenshot:false});assert.equal(fresh.appId,observed.appId);
   if(action.type==='tap_point'){assert.ok(sameTargetRegion(Buffer.from(observed.screenshot!,'base64'),customImage??image(panel,changed),action.x,action.y));visualPoints.push({x:action.x,y:action.y,observationId:action.observationId});}
   actions.push(action.type);if(action.type==='tap_point')panel=!panel;if(action.type==='back')panel=false;
  },
 };
 const project=ProjectSchema.parse({id:'p',name:'fixture',appId:'app.fixture'});
 const sessions=new HostSessions(store,undefined,()=>driver);
 const created=await sessions.create(project,device,checks.map(c=>CheckSchema.parse(c)),undefined,undefined,false,false,{executionMode:external?'external':'managed'});
 return{store,driver,sessions,created,actions,visualPoints,reads:()=>reads,shots:()=>shots,setChanged:()=>{changed=true;},setApp:()=>{appId='other.app';},setImage:(image:Buffer)=>{customImage=image;},panel:()=>panel};
}
const visual=(key:string)=>({id:key,kind:'visual',description:key,expected:'correct panel',requiresMock:false,phase:'after_step'});
test('one batch refreshes an aged reviewed reference, prepares its alias and completes the frozen visual cycle',async()=>{
 const f=await fixture([visual('opened'),visual('returned'),visual('reopened')]),runId=f.created.run.id;
 try{
  const reference=await f.sessions.observe(runId,true,undefined,false);
  f.sessions.get(runId).observation!.at=new Date(Date.now()-90000).toISOString();
  const result=await f.sessions.batch(runId,[
   {type:'tap_visual',anchorId:'link'},{type:'check',checkId:'opened'},{type:'back'},
   {type:'wait_for_visual',anchorId:'link',timeoutMs:1000},{type:'check',checkId:'returned'},
   {type:'tap_visual',anchorId:'link'},{type:'check',checkId:'reopened'},{type:'back'},
   {type:'wait_for_visual',anchorId:'link',timeoutMs:1000},
  ],true,{continueOnVisualReview:true,visualTargets:[{name:'link',observationId:reference.id,x:.5,y:.25}]});
  assert.equal(result.status,'completed');assert.equal(result.completedSteps,9);
  assert.deepEqual(f.actions,['tap_point','back','tap_point','back']);
  assert.deepEqual(result.pendingReviewCheckIds,['opened','returned','reopened']);
  assert.equal(result.preparedVisualTargets?.length,1);assert.equal(result.preparedVisualTargets?.[0]!.observationId,reference.id);
  assert.notEqual(result.preparedVisualTargets?.[0]!.validatedObservationId,reference.id);
  assert.ok(result.targetPreparationMs!>=0);
  assert.ok(f.visualPoints.every(point=>point.observationId!==reference.id));
  assert.equal(result.run?.verdict,'inconclusive');assert.equal(result.run?.cleanup?.status,'complete');
  assert.ok((await f.store.events(runId)).some(event=>event.type==='batch_visual_targets_prepared'));
 }finally{if(f.sessions.has(runId))await f.sessions.cancel(runId);}
});

test('invalid recipes and reference bindings fail before target preparation or dispatch',async()=>{
 const f=await fixture([visual('opened')]),runId=f.created.run.id;
 try{
  const reference=await f.sessions.observe(runId,true,undefined,false),reads=f.reads();
  const target={name:'link',observationId:reference.id,x:.5,y:.25};
  const cases=[
   {steps:Array.from({length:14},()=>({type:'back'})),targets:[target]},
   {steps:[{type:'tap_visual',anchorId:'link'},{type:'check',checkId:'not-frozen'}],targets:[target]},
   {steps:[{type:'tap_visual',anchorId:'link'},{type:'tap_visual',anchorId:'missing'}],targets:[target]},
   {steps:[{type:'tap_visual',anchorId:'link'}],targets:[target,{...target}]},
   {steps:[{type:'back'}],targets:[target]},
   {steps:[{type:'tap_visual',anchorId:'link'}],targets:[{...target,observationId:'foreign-run-reference'}]},
   {steps:[{type:'tap_visual',anchorId:'link'}],targets:[{...target,name:'invalid name'}]},
   {steps:[{type:'tap_visual',anchorId:'link'}],targets:[]},
  ];
  for(const item of cases)await assert.rejects(f.sessions.batch(runId,item.steps,false,{visualTargets:item.targets}));
  await assert.rejects(f.sessions.batch(runId,[{type:'tap_visual',anchorId:'link'}],true,{visualTargets:[target]}),/页面就绪/);
  assert.equal(f.reads(),reads);assert.equal(f.actions.length,0);
  assert.equal((await f.store.events(runId)).some(event=>event.type==='visual_anchor_saved'),false);
 }finally{await f.sessions.cancel(runId);}
});

test('preparation keeps reference context and exact pixels and records no targets on a mismatch',async()=>{
 for(const change of ['pixels','app','rotation','geometry','fresh-age','future-reference','missing-rotation','recovery']){
  const f=await fixture(),runId=f.created.run.id;
  try{
   const reference=await f.sessions.observe(runId,true,undefined,false),original=f.driver.observe;
   if(change==='pixels')f.setChanged();
   if(change==='app')f.setApp();
   if(change==='missing-rotation')f.sessions.get(runId).observation!.rotation=undefined;
   if(change==='future-reference')f.sessions.get(runId).observation!.at=new Date(Date.now()+60000).toISOString();
   if(change==='recovery')f.sessions.get(runId).recoveryRequired=true;
   if(['rotation','geometry','fresh-age'].includes(change))f.driver.observe=async options=>({...await original(options),...(change==='rotation'?{rotation:1}:change==='geometry'?{width:200}:{at:new Date(Date.now()-31000).toISOString()})});
   try{const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:'link'}],false,{visualTargets:[{name:'link',observationId:reference.id,x:.5,y:.25}]});assert.equal(result.status,'paused');assert.equal(result.preparedVisualTargets?.length,0);}
   catch(error){assert.ok(['missing-rotation','future-reference','recovery'].includes(change),String(error));}
   assert.equal(f.actions.length,0);assert.equal((await f.store.events(runId)).some(event=>event.type==='visual_anchor_saved'),false);
  }finally{await f.sessions.cancel(runId);}
 }
});

test('inline targets retain bounded exact relocation and reject ambiguity before recording',async()=>{
 for(const ambiguous of [false,true]){
  const f=await fixture(),runId=f.created.run.id;
  try{
   f.setImage(patchScreenshot([[100,100]]));
   const reference=await f.sessions.observe(runId,true,undefined,false);
   f.setImage(patchScreenshot(ambiguous?[[132,116],[280,100]]:[[132,116]]));
   const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:'link'}],false,{visualTargets:[{name:'link',observationId:reference.id,x:.25,y:.5,searchRadiusPx:ambiguous?256:32}]});
   assert.equal(result.status,ambiguous?'paused':'completed');assert.equal(f.actions.length,ambiguous?0:1);
   if(!ambiguous){assert.equal(f.visualPoints[0]!.x,132/400);assert.equal(f.visualPoints[0]!.y,116/200);}
   else assert.equal((await f.store.events(runId)).some(event=>event.type==='visual_anchor_saved'),false);
  }finally{await f.sessions.cancel(runId);}
 }
});

test('a bad second target cannot leave a valid first target registered or dispatched',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  f.setImage(patchScreenshot([[100,100],[280,100]]));
  const reference=await f.sessions.observe(runId,true,undefined,false);
  f.setImage(patchScreenshot([[100,100]]));
  const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:'left'},{type:'tap_visual',anchorId:'right'}],false,{visualTargets:[{name:'left',observationId:reference.id,x:.25,y:.5},{name:'right',observationId:reference.id,x:.7,y:.5}]});
  assert.equal(result.status,'paused');assert.equal(f.actions.length,0);assert.equal(result.preparedVisualTargets?.length,0);
  assert.equal((await f.store.events(runId)).some(event=>event.type==='visual_anchor_saved'),false);
 }finally{await f.sessions.cancel(runId);}
});

test('preparation holds the batch owner and cancellation prevents any target or action',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  const reference=await f.sessions.observe(runId,true,undefined,false),observe=f.driver.observe;
  let release!:()=>void,entered!:()=>void;
  const blocked=new Promise<void>(resolve=>release=resolve),started=new Promise<void>(resolve=>entered=resolve);
  f.driver.observe=async options=>{entered();await blocked;return observe(options);};
  const pending=f.sessions.batch(runId,[{type:'tap_visual',anchorId:'link'}],false,{visualTargets:[{name:'link',observationId:reference.id,x:.5,y:.25}]});
  await started;
  await assert.rejects(f.sessions.observe(runId),/受控步骤/);
  const cancelled=f.sessions.cancel(runId);release();
  const result=await pending,run=await cancelled;
  assert.equal(result.status,'paused');assert.equal(f.actions.length,0);assert.equal(result.preparedVisualTargets?.length,0);assert.equal(run.cleanup?.status,'complete');
 }finally{if(f.sessions.has(runId))await f.sessions.cancel(runId);}
});

test('a lost reply after prepared target dispatch is not replayed',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  const reference=await f.sessions.observe(runId,true,undefined,false),act=f.driver.act;
  f.driver.act=async(action,observation)=>{await act(action,observation);throw Error('reply lost');};
  const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:'link'},{type:'tap_visual',anchorId:'link'}],false,{visualTargets:[{name:'link',observationId:reference.id,x:.5,y:.25}]});
  assert.equal(result.status,'paused');assert.equal(f.actions.length,1);assert.equal(f.sessions.get(runId).recoveryRequired,true);assert.equal(result.observation,undefined);
 }finally{await f.sessions.cancel(runId);}
});

async function anchor(f:Awaited<ReturnType<typeof fixture>>,x=.5,y=.25){
 const obs=await f.sessions.observe(f.created.run.id,true,undefined,false);
 return f.sessions.rememberVisualTarget(f.created.run.id,{observationId:obs.id,x,y});
}

test('explicit bounded visual relocation taps the fresh unique match and retains the native guard',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  f.setImage(patchScreenshot([[100,100]]));
  const observation=await f.sessions.observe(runId,true,undefined,false);
  const target=await f.sessions.rememberVisualTarget(runId,{observationId:observation.id,x:.25,y:.5,searchRadiusPx:32});
  assert.equal(target.scope,'same-run-bounded-search');
  f.setImage(patchScreenshot([[132,116]]));
  const result=await f.sessions.batch(runId,[{type:'wait_for_visual',anchorId:target.anchorId,timeoutMs:1000},{type:'tap_visual',anchorId:target.anchorId}]);
  assert.equal(result.status,'completed');assert.equal(f.actions.length,1);
  assert.equal(f.visualPoints[0]!.x,132/400);assert.equal(f.visualPoints[0]!.y,116/200);
  assert.notEqual(f.visualPoints[0]!.observationId,observation.id);
  const event=(await f.store.events(runId)).find(event=>event.type==='visual_target_relocated');assert.ok(event);
  assert.equal((event.data as any).observationId,f.visualPoints[0]!.observationId);
 }finally{await f.sessions.cancel(runId);}
});

test('fixed anchors and ambiguous, changed, out-of-budget or foreign relocated targets never dispatch',async()=>{
 for(const scenario of ['fixed','ambiguous','changed','outside','app','rotation','geometry']){
  const f=await fixture(),runId=f.created.run.id;
  try{
   f.setImage(patchScreenshot([[100,100]]));
   const observation=await f.sessions.observe(runId,true,undefined,false);
   const target=await f.sessions.rememberVisualTarget(runId,{observationId:observation.id,x:.25,y:.5,...(scenario==='fixed'?{}:{searchRadiusPx:scenario==='ambiguous'?256:32})});
   f.setImage(patchScreenshot(scenario==='ambiguous'?[[132,116],[280,100]]:scenario==='outside'?[[140,116]]:[[132,116]],scenario==='changed'));
   if(scenario==='app')f.setApp();
   if(scenario==='rotation'||scenario==='geometry'){
    const observe=f.driver.observe;f.driver.observe=async options=>{const current=await observe(options);return{...current,...(scenario==='rotation'?{rotation:1}:{width:800})};};
   }
   const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:target.anchorId}]);
   assert.equal(result.status,'paused');assert.equal(f.actions.length,0);assert.equal(f.sessions.get(runId).recoveryRequired,undefined);
  }finally{await f.sessions.cancel(runId);}
 }
});

test('relocation anchors reject ambiguous or edge-clipped references before recording',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  f.setImage(patchScreenshot([[100,100],[280,100]]));
  const observation=await f.sessions.observe(runId,true,undefined,false);
  for(const x of [.25,0])await assert.rejects(f.sessions.rememberVisualTarget(runId,{observationId:observation.id,x,y:.5,searchRadiusPx:256}),/不唯一或靠近截图边缘/);
  assert.equal((await f.store.events(runId)).some(event=>event.type==='visual_anchor_saved'),false);
 }finally{await f.sessions.cancel(runId);}
});

test('a matching visual frame returned after the wait deadline does not enable the next tap',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  const target=await anchor(f),observe=f.driver.observe;
  f.driver.observe=async options=>{await new Promise(resolve=>setTimeout(resolve,20));return observe(options);};
  const result=await f.sessions.batch(runId,[{type:'wait_for_visual',anchorId:target.anchorId,timeoutMs:1},{type:'tap_visual',anchorId:target.anchorId}]);
  assert.equal(result.status,'paused');assert.equal(result.completedSteps,0);assert.equal(f.actions.length,0);assert.match(result.reason!,/超过预算/);
 }finally{await f.sessions.cancel(runId);}
});

test('open, capture, close and reopen execute in one batch while both visual verdicts remain pending',async()=>{
 const f=await fixture([visual('opened'),visual('reopened')]),runId=f.created.run.id;
 try{
  const link=await anchor(f);
  await f.sessions.act(runId,{type:'tap_point',observationId:f.sessions.get(runId).observation!.id,x:.5,y:.25});
  const close=await anchor(f,.8,.1);
  await f.sessions.act(runId,{type:'back',observationId:f.sessions.get(runId).observation!.id});
  const before=f.actions.length;
  const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:link.anchorId},{type:'check',checkId:'opened'},{type:'tap_visual',anchorId:close.anchorId},{type:'tap_visual',anchorId:link.anchorId},{type:'check',checkId:'reopened'},{type:'tap_visual',anchorId:close.anchorId}],false,{continueOnVisualReview:true});
  assert.equal(result.status,'completed');assert.equal(result.completedSteps,6);assert.equal(f.actions.length-before,4);assert.equal(f.panel(),false);
  assert.deepEqual(result.pendingReviewCheckIds,['opened','reopened']);
  const checks=result.results.flatMap(r=>r.check?[r.check]:[]);
  assert.ok(checks.every(c=>c.verdict==='inconclusive'&&c.reviewRequired&&c.evidenceIds.length===1));
  assert.notEqual(checks[0]!.evidenceIds[0],checks[1]!.evidenceIds[0]);
  const run=await f.sessions.finish(runId);assert.equal(run.verdict,'inconclusive');assert.equal(run.cleanup?.status,'complete');
 }finally{if(f.sessions.has(runId))await f.sessions.cancel(runId);}
});

test('a visual checkpoint reuses the exact just-captured image without another observation',async()=>{
 const f=await fixture([visual('opened')]),runId=f.created.run.id;
 try{
  const before=f.reads(),shots=f.shots();
  const result=await f.sessions.batch(runId,[{type:'observe',screenshot:true,tree:false},{type:'check',checkId:'opened'}],false,{continueOnVisualReview:true});
  assert.equal(result.status,'completed');assert.equal(f.reads()-before,1);assert.equal(f.shots()-shots,1);
  assert.deepEqual(result.results[1]!.check!.evidenceIds,[result.observation!.id]);
 }finally{await f.sessions.cancel(runId);}
});

test('pending visual review pauses by default and a failed nonvisual check never becomes collect-only',async()=>{
 for(const continueOnVisualReview of [false,true]){
  const f=await fixture(continueOnVisualReview?[{id:'failed',description:'foreground must match',kind:'foreground',expected:'different.app',phase:'after_step'}]:[visual('opened')]),runId=f.created.run.id;
  try{
   const result=await f.sessions.batch(runId,[{type:'check',checkId:continueOnVisualReview?'failed':'opened'},{type:'back'}],false,{continueOnVisualReview});
   assert.equal(result.status,'paused');assert.equal(f.actions.length,0);
  }finally{await f.sessions.cancel(runId);}
 }
 const f=await fixture([],false);
 try{await assert.rejects(f.sessions.batch(f.created.run.id,[{type:'back'}],false,{continueOnVisualReview:true}),/外部视觉/);assert.equal(f.actions.length,0);}
 finally{await f.sessions.cancel(f.created.run.id);}
});

test('changed pixels, foreign App and later missing anchors all stop before dispatch',async()=>{
 for(const change of ['pixels','app','missing']){
  const f=await fixture(),runId=f.created.run.id;
  try{
   const target=await anchor(f);
   if(change==='missing')await assert.rejects(f.sessions.batch(runId,[{type:'back'},{type:'tap_visual',anchorId:'foreign-anchor'}]),/不属于当前运行/);
   else{
    if(change==='pixels')f.setChanged();else f.setApp();
    const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:target.anchorId}]);assert.equal(result.status,'paused');assert.match(result.reason!,/变化/);
   }
   assert.equal(f.actions.length,0);
  }finally{await f.sessions.cancel(runId);}
 }
});

test('expired observations and malformed identical PNGs cannot seed reusable targets',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  await anchor(f);const obs=f.sessions.get(runId).observation!;
  obs.at=new Date(Date.now()-31000).toISOString();
  await assert.rejects(f.sessions.rememberVisualTarget(runId,{observationId:obs.id,x:.5,y:.5}),/30秒/);
  obs.at=new Date().toISOString();obs.rotation=undefined;
  await assert.rejects(f.sessions.rememberVisualTarget(runId,{observationId:obs.id,x:.5,y:.5}),/旋转/);
  obs.rotation=0;obs.screenshot=Buffer.from('not an image').toString('base64');
  await assert.rejects(f.sessions.rememberVisualTarget(runId,{observationId:obs.id,x:.5,y:.5}),/编码/);
  assert.equal(sameTargetRegion(Buffer.from('bad'),Buffer.from('bad'),.5,.5),false);
  for(const x of [NaN,-1,2])assert.equal(sameTargetRegion(image(false),image(false),x,.5),false);
 }finally{await f.sessions.cancel(runId);}
});

test('a lost visual dispatch reply stops without repeating the click or returning pre-action state',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  const target=await anchor(f),act=f.driver.act;f.driver.act=async(a,o)=>{await act(a,o);throw Error('reply lost');};
  const result=await f.sessions.batch(runId,[{type:'tap_visual',anchorId:target.anchorId},{type:'tap_visual',anchorId:target.anchorId}]);
  assert.equal(result.status,'paused');assert.equal(f.actions.length,1);assert.equal(result.observation,undefined);assert.equal(f.sessions.get(runId).recoveryRequired,true);
 }finally{await f.sessions.cancel(runId);}
});

test('broken semantic transport fails the selector wait immediately rather than repeatedly collecting the same failure',async()=>{
 let reads=0;
 await assert.rejects(waitForTarget(async()=>{reads++;return{id:'o',deviceId:'d',at:new Date().toISOString(),appId:'app.fixture',width:100,height:200,tree:'',elements:[],treeError:'closed',treeErrorCode:'HELPER_CONNECTION_CLOSED'} satisfies Observation;},{text:'open'},{timeoutMs:3000}),e=>e instanceof TargetWaitError&&e.diagnostic.reason==='tree_unavailable');
 assert.equal(reads,1);
});


test('explicit recovery discards same-run references and cancellation removes the run',async()=>{
 const f=await fixture(),runId=f.created.run.id;
 try{
  await f.store.put('projects','p',ProjectSchema.parse({id:'p',name:'fixture',appId:'app.fixture'}));
  f.driver.reconnect=async()=>{};
  const target=await anchor(f);await f.sessions.recover(runId);
  await assert.rejects(f.sessions.batch(runId,[{type:'tap_visual',anchorId:target.anchorId}]),/不属于当前运行/);
  assert.equal(f.actions.length,0);await f.sessions.cancel(runId);assert.equal(f.sessions.has(runId),false);
 }finally{if(f.sessions.has(runId))await f.sessions.cancel(runId);}
});
