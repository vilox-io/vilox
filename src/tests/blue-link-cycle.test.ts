import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,readFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {BlueLinkCycleSchema,blueLinkCycle} from '../extensions/bilibili/blue-link-cycle.js';
import {HostSessions} from '../sessions.js';
import {Service} from '../service.js';
import {Store,id} from '../store.js';
import {CheckSchema,ProjectSchema,type Device,type Observation} from '../contracts.js';
import type {Driver} from '../devices.js';
import {sameTargetRegion} from '@vela/device/integration';
import {patchScreenshot} from './support/visual-patch.js';

const recipe=(observationId:string)=>({scene:'comment_blue_link_ad',link:{type:'tap_visual',target:{observationId,x:.25,y:.5}},close:{type:'back'},readiness:{opened:{type:'wait_for',selector:{text:'Panel ready'}},returned:{type:'wait_for_visual',target:{observationId,x:.7,y:.5},timeoutMs:1000},reopened:{type:'wait_for',selector:{text:'Panel ready'}}},checks:{opened:'opened',returned:'returned',reopened:'reopened'}});
async function fixture(){
 const store=new Store(await mkdtemp(path.join(os.tmpdir(),'vela-blue-link-cycle-')));await store.init();
 const device:Device={id:id('fixture'),name:'isolated animation fixture',platform:'android',kind:'simulator',status:'device'};
 let page:'comments'|'panel'|'closing'='comments',closingReads=0,closingShots=0,replyLost=false;
 const actions:string[]=[];
 const driver:Driver={device,validatesCurrentContext:true,launch:async()=>{},startCapture:async()=>async()=>[],
  observe:async options=>{
   if(page==='closing'){if(options?.screenshot)closingShots++;if(++closingReads>=3)page='comments';}
   return{id:id('obs'),deviceId:device.id,at:new Date().toISOString(),appId:'app.fixture',width:400,height:200,rotation:0,tree:'<hierarchy/>',elements:page==='panel'?[{id:'ready',text:'Panel ready',description:'',resourceId:'ready',className:'TextView',bounds:[0,0,100,30],clickable:false}]:[],screenshot:options?.screenshot?patchScreenshot(page==='comments'?[[100,100],[280,100]]:page==='closing'?[[100,100]]:[]).toString('base64'):undefined} satisfies Observation;
  },
  act:async(action,observation)=>{
   if(action.type==='tap_point'){const fresh=await driver.observe({screenshot:true});assert.ok(sameTargetRegion(Buffer.from(observation.screenshot!,'base64'),Buffer.from(fresh.screenshot!,'base64'),action.x,action.y));assert.equal(page,'comments');page='panel';}
   if(action.type==='back'){page='closing';closingReads=0;}
   actions.push(action.type);if(replyLost)throw Error('reply lost');
  },
 };
 const sessions=new HostSessions(store,undefined,()=>driver),project=ProjectSchema.parse({id:'p',name:'fixture',appId:'app.fixture',businessProfile:'bilibili'});
 const checks=['opened','returned','reopened'].map(key=>CheckSchema.parse({id:key,kind:'visual',description:key,expected:'fixture expectation',phase:'after_step'}));
 const created=await sessions.create(project,device,checks,undefined,undefined,false,false,{executionMode:'external'}),runId=created.run.id;
 const service=new Service(store);service.sessions.get=sessions.get.bind(sessions);service.sessions.batch=sessions.batch.bind(sessions);
 const reference=await sessions.observe(runId,true,undefined,false);
 return{store,sessions,service,runId,reference,actions,closingShots:()=>closingShots,loseReply:()=>{replyLost=true;},close:async()=>{if(sessions.has(runId))await sessions.cancel(runId);await service.close();}};
}

test('fixed blue-link cycle waits for an independent return region through animation and keeps every frozen verdict',async()=>{
 const f=await fixture();try{
  const result=await f.service.call('session.batch',{runId:f.runId,blueLinkCycle:recipe(f.reference.id),finish:true,continueOnVisualReview:true,detail:'changes',baseObservationId:f.reference.id});
  assert.equal(result.status,'completed');assert.equal(result.completedSteps,11);assert.deepEqual(f.actions,['tap_point','back','tap_point','back']);assert.ok(f.closingShots()>=4);
  assert.deepEqual(result.pendingReviewCheckIds,['opened','returned','reopened']);assert.equal(result.recipe.id,'comment_blue_link_ad');assert.equal(result.recipe.version,1);
  assert.equal(result.preparedVisualTargets.length,2);assert.equal(result.run.verdict,'inconclusive');assert.equal(result.run.cleanup.status,'complete');
  const checks=result.results.filter((step:any)=>step.check).map((step:any)=>step.check);assert.equal(checks.length,3);
  for(const check of checks){assert.equal(check.verdict,'inconclusive');assert.equal(check.evidenceIds.length,1);}
  const returned=await readFile(f.store.file('runs',f.runId,checks[1].evidenceIds[0]+'.png'));
  assert.ok(sameTargetRegion(patchScreenshot([[100,100],[280,100]]),returned,.7,.5));
  assert.ok((await f.store.events(f.runId)).some(event=>event.type==='blue_link_cycle_result'));
 }finally{await f.close();}
});

test('fixed recipe cannot omit readiness, alias all checks or use the blue link itself as return readiness',()=>{
 const good=recipe('obs');assert.equal(blueLinkCycle(good).steps.length,11);
 assert.throws(()=>blueLinkCycle({...good,checks:{...good.checks,returned:'opened'}}),/distinct/);
 assert.throws(()=>blueLinkCycle({...good,readiness:{...good.readiness,reopened:undefined}}));
 for(const returned of [{type:'wait_for_visual',target:{...good.link.target,searchRadiusPx:32}},{type:'wait_for_visual',anchorId:'blue_link'}])assert.throws(()=>blueLinkCycle({...good,readiness:{...good.readiness,returned}}),/restored page/);
 assert.throws(()=>BlueLinkCycleSchema.parse({...good,steps:[{type:'back'}]}));
});

test('an explicit close control never turns into Back and generic blue-link naming retains the same fixed checks',()=>{
 const good=recipe('obs'),result=blueLinkCycle({...good,scene:'blue_link_ad',close:{type:'tap',selector:{description:'Close panel'}}});
 assert.equal(result.recipe.id,'blue_link_ad');assert.ok(!result.steps.some(step=>step.type==='back'));
 assert.equal(result.steps.filter(step=>step.type==='tap').length,2);assert.deepEqual(result.steps.filter(step=>step.type==='check').map(step=>step.checkId),['opened','returned','reopened']);
});

test('conflicting free steps, foreign profiles/platforms and non-frozen checks stop before preparation or dispatch',async()=>{
 const f=await fixture();try{
  const input={runId:f.runId,blueLinkCycle:recipe(f.reference.id)};
  await assert.rejects(f.service.call('session.batch',{...input,steps:[{type:'back'}]}),/自由步骤/);
  await assert.rejects(f.service.call('session.batch',{...input,visualTargets:[]}),/视觉目标/);
  const owner=f.sessions.get(f.runId);owner.project.businessProfile='generic';await assert.rejects(f.service.call('session.batch',input),/Bilibili/);owner.project.businessProfile='bilibili';
  owner.driver.device.platform='ios';await assert.rejects(f.service.call('session.batch',input),/Android/);owner.driver.device.platform='android';
  await assert.rejects(f.service.call('session.batch',{...input,blueLinkCycle:{...input.blueLinkCycle,checks:{...input.blueLinkCycle.checks,reopened:'invented'}}}),/未冻结/);
  assert.equal(f.actions.length,0);assert.equal((await f.store.events(f.runId)).some(event=>event.type==='visual_anchor_saved'),false);
 }finally{await f.close();}
});

test('a lost dispatch reply in the fixed cycle stops without closing or replaying',async()=>{
 const f=await fixture();try{
  f.loseReply();const result=await f.service.call('session.batch',{runId:f.runId,blueLinkCycle:recipe(f.reference.id),continueOnVisualReview:true});
  assert.equal(result.status,'paused');assert.deepEqual(f.actions,['tap_point']);assert.equal(f.sessions.get(f.runId).recoveryRequired,true);assert.equal(result.observation,undefined);
 }finally{await f.close();}
});
