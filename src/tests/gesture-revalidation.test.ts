import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {ActionRejectedError,TargetChangedError,UnknownActionOutcomeError,type ActionExecutionOptions} from '@vilox/device/integration';
import type {Action,Device,Element,Observation} from '@vilox/device/protocol';
import {CaseExecutor,EvidenceCollector,RunSpecSchema,VerdictEngine,WrightCorePolicy,type StepAction} from '@vilox/wright';
import {IosDriver} from '../../packages/device/dist/ios-wda.js';
import {Store} from '../store.js';

type Gesture='drag'|'pinch';
type Mode='settles'|'moving'|'unknown'|'post_ack_failure'|'guard_failure';
const appId='dev.vilox.gesture',attemptId='gesture-attempt';
const device:Device={id:'gesture-fixture',platform:'ios',kind:'simulator',name:'Isolated gesture fixture',status:'device'};
function gesture(type:Gesture,timeoutMs=3000):StepAction{
  const source={selector:{resourceId:'source'},durationMs:700,timeoutMs};
  return type==='drag'?{type,...source,target:{resourceId:'destination'}}:{type,...source,scale:1.5};
}
async function setup(mode:Mode='settles'){
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-gesture-revalidation-')),store=new Store(root);await store.init();
  const controller=new AbortController(),nativeInputs:unknown[]=[],admissions:Array<{action:Action;observation:Observation;deadline:number|undefined}>=[];
  let reads=0;
  const transport={call:async(method:string,route:string,body?:unknown)=>{
    if(route==='/wda/locked')return{value:false};
    if(route==='/session')return{sessionId:'isolated'};
    if(route.endsWith('/appium/settings'))return{value:null};
    if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:appId}};
    if(method==='POST'&&route.endsWith('/actions')){
      nativeInputs.push(body);
      if(mode==='unknown')throw Error('Native gesture acknowledgement unavailable');
      return{value:null};
    }
    throw Error('Unexpected isolated WDA request: '+method+' '+route);
  },close:async()=>{}};
  const driver=new IosDriver(device,async()=>transport);
  // Exercise the real native identity/geometry guard with synthetic snapshots;
  // only the transport mutation boundary records an actual input.
  driver.observe=async():Promise<Observation>=>{
    reads++;
    if(mode==='post_ack_failure'&&nativeInputs.length)throw new TargetChangedError('Post-ACK target read failed');
    if(mode==='guard_failure'&&reads===2)throw new ActionRejectedError('Native guard cannot read the selected context');
    const offset=mode==='moving'?(reads%2===0?-47:0):mode==='settles'&&reads>1?-47:0;
    const element=(id:string,x:number):Element=>({id:id+'_'+reads,nativeId:'native-'+id,resourceId:id,text:id,description:id,className:'StaticText',clickable:false,visible:true,enabled:true,bounds:[x,300+offset,x+150,370+offset]});
    return{id:'gesture-observation-'+reads,deviceId:device.id,appId,at:new Date().toISOString(),width:400,height:800,tree:'{}',treeComplete:true,treeSource:'vilox-wda',elements:[element('source',20),element('destination',220)]};
  };
  const act=driver.act.bind(driver);
  driver.act=async(action:Action,observation:Observation,execution?:ActionExecutionOptions)=>{
    admissions.push({action,observation,deadline:execution?.deadline});
    return act(action,observation,execution);
  };
  await driver.attach(appId);
  const collector=new EvidenceCollector(store,attemptId),spec=RunSpecSchema.parse({id:'gesture-run',projectId:'gesture-project',planId:'gesture-plan',caseIds:['gesture'],deviceId:device.id,appId,platform:'ios',caseMaxActions:1,createdAt:new Date().toISOString()});
  const executor=new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),spec,undefined,undefined,undefined,undefined,undefined,undefined,controller.signal);
  return{store,controller,nativeInputs,admissions,executor,events:()=>store.events(attemptId),close:async()=>{try{await collector.drainObservations();}finally{await driver.close();store.close();await rm(root,{recursive:true,force:true});}}};
}
type Fixture=Awaited<ReturnType<typeof setup>>;
async function fixture(mode:Mode,work:(value:Fixture)=>Promise<void>){const value=await setup(mode);try{await work(value);}finally{await value.close();}}

for(const type of ['drag','pinch'] as const){
  test(type+' waits through native movement and dispatches one gesture from a fresh shared snapshot',async()=>fixture('settles',async f=>{
    const result=await f.executor.performAction('gesture','Gesture',gesture(type),undefined,Date.now()+5000);
    assert.equal(result.appId,appId);assert.equal(f.nativeInputs.length,1);assert.equal(f.executor.actionCount,1);
    assert.equal(f.admissions.length,2);assert.equal(new Set(f.admissions.map(entry=>entry.deadline)).size,1);
    assert.notEqual(f.admissions[0]!.observation.id,f.admissions[1]!.observation.id);
    for(const {action,observation} of f.admissions){
      assert.ok(action.type==='drag'||action.type==='pinch');assert.equal(action.observationId,observation.id);
      assert.equal(action.elementId,observation.elements.find(element=>element.resourceId==='source')!.id);
      if(action.type==='drag')assert.equal(action.targetId,observation.elements.find(element=>element.resourceId==='destination')!.id);
    }
    const events=await f.events(),rejections=events.filter(event=>event.type==='target_revalidation_rejected');
    assert.equal(rejections.length,1);assert.equal((rejections[0]!.data as {dispatched:boolean}).dispatched,false);
    assert.equal(events.filter(event=>event.type==='action_completed').length,1);
    assert.deepEqual(events.filter(event=>event.type==='action_failed').map(event=>(event.data as {dispatched:boolean}).dispatched),[false]);
  }));

  test(type+' retains its original action deadline while movement never settles',{timeout:10000},async()=>fixture('moving',async f=>{
    await assert.rejects(f.executor.performAction('gesture','Gesture',gesture(type,1000),undefined,Date.now()+5000),/timed? ?out|budget|deadline/i);
    assert.equal(f.nativeInputs.length,0);assert.equal(f.executor.actionCount,0);assert.ok(f.admissions.length>1);
    assert.equal(new Set(f.admissions.map(entry=>entry.deadline)).size,1,'Revalidation cannot renew the original action deadline');
    const events=await f.events();assert.equal(events.some(event=>event.type==='action_completed'),false);
    assert.ok(events.some(event=>event.type==='target_revalidation_rejected'));
    assert.ok(events.filter(event=>event.type==='action_failed').every(event=>(event.data as {dispatched:boolean}).dispatched===false));
  }));

  test(type+' never repeats an input whose native acknowledgement is unknown',async()=>fixture('unknown',async f=>{
    await assert.rejects(f.executor.performAction('gesture','Gesture',gesture(type),undefined,Date.now()+5000),UnknownActionOutcomeError);
    assert.equal(f.nativeInputs.length,1);assert.equal(f.admissions.length,1);
    const events=await f.events();assert.equal(events.some(event=>event.type==='target_revalidation_rejected'),false);
    assert.deepEqual(events.filter(event=>event.type==='action_failed').map(event=>(event.data as {dispatched:string}).dispatched),['unknown']);
  }));

  test(type+' never repeats an acknowledged gesture when its completion observation fails',async()=>fixture('post_ack_failure',async f=>{
    await assert.rejects(f.executor.performAction('gesture','Gesture',gesture(type),undefined,Date.now()+5000),/Post-ACK target read failed/);
    assert.equal(f.nativeInputs.length,1);assert.equal(f.admissions.length,1);assert.equal(f.executor.actionCount,1);
    const events=await f.events();assert.equal(events.filter(event=>event.type==='action_completed').length,1);
    assert.equal(events.some(event=>event.type==='target_revalidation_rejected'),false);
  }));

  test(type+' cancellation after a rejected revalidation admits no later native input',async()=>fixture('settles',async f=>{
    const event=f.store.event.bind(f.store);
    f.store.event=async(owner,eventType,data)=>{const saved=await event(owner,eventType,data);if(eventType==='target_revalidation_rejected')f.controller.abort(Error('Cancel pending gesture'));return saved;};
    await assert.rejects(f.executor.performAction('gesture','Gesture',gesture(type),undefined,Date.now()+5000),/abort|cancel/i);
    assert.equal(f.controller.signal.aborted,true);assert.equal(f.nativeInputs.length,0);assert.equal(f.admissions.length,1);
    assert.equal((await f.events()).some(entry=>entry.type==='action_completed'),false);
  }));

  test(type+' does not reinterpret other native guard failures as moving targets',async()=>fixture('guard_failure',async f=>{
    await assert.rejects(f.executor.performAction('gesture','Gesture',gesture(type),undefined,Date.now()+5000),/Native guard cannot read the selected context/);
    assert.equal(f.nativeInputs.length,0);assert.equal(f.admissions.length,1);
    assert.equal((await f.events()).some(event=>event.type==='target_revalidation_rejected'),false);
  }));
}

test('drag rejects a source used as its own destination before native admission',async()=>fixture('settles',async f=>{
  const action=gesture('drag');assert.ok(action.type==='drag');
  await assert.rejects(f.executor.performAction('gesture','Gesture',{...action,target:{resourceId:'source'}},undefined,Date.now()+5000),/distinct destination/);
  assert.equal(f.admissions.length,0);assert.equal(f.nativeInputs.length,0);
}));
