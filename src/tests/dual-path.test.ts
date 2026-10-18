import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {collectObservation,observationOptions,hasActionableImage,hasAlignedImage,encodePng,type ObservationOptions,type Driver} from '@vilox/device/integration';
import type {Action,Observation,Device} from '@vilox/device/protocol';
import {ProjectSchema,RunSpecSchema,CaseSchema,WrightCorePolicy,modelObservation,type WrightModel} from '@vilox/wright';
import {CaseExecutor,EvidenceCollector,VerdictEngine} from '../../packages/wright/dist/runtime.js';
import {IosDriver} from '../../packages/device/dist/ios-wda.js';
import {HarmonyDriver} from '../../packages/device/dist/harmony.js';
import {harmonyWindowContext} from '../../packages/device/dist/harmony-cli-control.js';
import {Store} from '../store.js';

const device:Device={id:'dual-path-fixture',name:'Fixture',platform:'android',kind:'physical',status:'device'};
const project=ProjectSchema.parse({id:'dual-path',name:'Dual path',appId:'dev.vilox.demo',platform:'android',updatedAt:new Date().toISOString()});
const png=encodePng(32,64,Buffer.alloc(32*64*4,255));
const element={id:'go',nativeId:'native-go',resourceId:'go',text:'Go',description:'',className:'Button',role:'button',clickable:true,enabled:true,visible:true,bounds:[2,2,24,24] as [number,number,number,number]};
let sequence=0;
function frame():Observation{return{id:'dual_'+(++sequence),deviceId:device.id,appId:project.appId,at:new Date().toISOString(),width:32,height:64,tree:'{}',treeComplete:true,treeScope:'all-unfiltered-windows',elements:[element],screenshot:png.toString('base64'),screenshotWidth:32,screenshotHeight:64};}

class DualDriver implements Driver{
 readonly device=device;readonly validatesCurrentContext=true as const;
 actions:Action[]=[];nativeReads=0;screenReads=0;launches=0;
 constructor(readonly mode:'native'|'missing'|'unavailable'|'ambiguous'='native',readonly unknownInput=false){}
 async launch(){this.launches++;return{mode:'restarted' as const};}
 async observe(options:ObservationOptions={}){
  return collectObservation(options,async input=>{
   const value=frame();
   if(input.tree===false){value.tree='';value.elements=[];value.treeComplete=false;value.treeScope='not-requested';}
   else{this.nativeReads++;if(this.mode==='missing')value.elements=[];if(this.mode==='ambiguous')value.elements=[element,{...element,id:'other',nativeId:'other'}];if(this.mode==='unavailable'){value.tree='';value.elements=[];value.treeError='native collection timed out';value.treeErrorCode='READ_TIMEOUT';}}
   if(input.screenshot===false)value.screenshot=undefined;else this.screenReads++;
   return value;
  });
 }
 async act(action:Action){this.actions.push(action);if(this.unknownInput)throw Error('ACK was lost after dispatch');}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}

async function run(driver:DualDriver,action:unknown,options:{ambiguous?:boolean;delayMs?:number;nativeCheck?:boolean;fieldText?:string;persistDelayMs?:number}={}){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-dual-path-')),store=new Store(root);await store.init();
 if(options.persistDelayMs){const blob=store.blob.bind(store);store.blob=async(attemptId,name,bytes)=>{await new Promise(resolve=>setTimeout(resolve,options.persistDelayMs));return blob(attemptId,name,bytes);};}
 let calls=0;const model:WrightModel={plan:async()=>[],decide:async()=>({status:'blocked',reason:'No agent needed'}),locate:async(input,signal)=>{
  calls++;assert.equal(input.stage,'precise');assert.equal(input.observation.treeComplete,false);assert.ok(input.observation.screenshot);assert.equal(input.observation.elements.length,0);
  if(options.delayMs)await new Promise<void>((resolve,reject)=>{const timer=setTimeout(resolve,options.delayMs);signal?.addEventListener('abort',()=>{clearTimeout(timer);reject(signal.reason);},{once:true});});
  return options.ambiguous?{status:'ambiguous',reason:'Two targets'}:{status:'found',bounds:{x:.25,y:.125,width:.25,height:.125},reason:'Unique visible target'};
 }};
 const testCase=CaseSchema.parse({id:'dual_case',title:'Dual case',goal:'Act once',steps:[{id:'dual_step',title:'Locate and act',action}],checks:[options.fieldText!==undefined?{id:'field',kind:'ui_locator',description:'Exact filled text',elementSelector:{resourceId:'search-field'},locatorProperty:'text',expected:options.fieldText,timeoutMs:0}:options.nativeCheck?{id:'count',kind:'ui_locator',description:'Exact native count',elementSelector:{resourceId:'go'},locatorProperty:'count',expected:0,timeoutMs:0}:{id:'foreground',kind:'foreground',description:'Foreground',expected:project.appId}]});
 const spec=RunSpecSchema.parse({id:'dual_run',projectId:project.id,planId:'dual_plan',caseIds:[testCase.id],deviceId:device.id,appId:project.appId,platform:device.platform,caseTimeoutMs:2000,caseMaxActions:5,createdAt:new Date().toISOString()});
 try{
  const collector=new EvidenceCollector(store,'dual_attempt'),executor=new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),spec,undefined,undefined,project,new WrightCorePolicy(),model);
  const result=await executor.execute(testCase,undefined,Date.now()+2000);await collector.drainObservations();
  return{result,calls,events:await store.events('dual_attempt')};
 }finally{store.close();await rm(root,{recursive:true,force:true});}
}
const dualTap={type:'tap',selector:{resourceId:'go'},timeoutMs:800,visualFallback:{instruction:'The Go button',nativeTimeoutMs:20}};

test('screen and reference evidence retain separate authority when native trees are absent',async()=>{
 const driver=new DualDriver('unavailable'),screen=await driver.observe({request:{image:'screen'}}),reference=await driver.observe({request:{image:'context'}});
 assert.equal(driver.nativeReads,0);assert.equal(hasActionableImage(screen),true);assert.equal(hasAlignedImage(screen),false);assert.equal(screen.treeComplete,false);
 assert.ok(modelObservation(screen).screenshot);assert.equal(modelObservation(screen).treeComplete,false);
 assert.equal(hasActionableImage(reference),false);assert.equal(modelObservation(reference).screenshot,undefined);
});

test('native-first success makes no model call and does not collect pixels',async()=>{
 const driver=new DualDriver(),value=await run(driver,dualTap);
 assert.equal(value.result.verdict,'passed');assert.equal(value.calls,0);assert.equal(driver.actions.length,1);assert.equal(driver.actions[0]!.type,'tap');assert.equal(driver.screenReads,0);
 assert.ok(value.events.some(event=>event.type==='target_route_completed'&&(event.data as any).route==='native'));
});

for(const mode of ['missing','unavailable'] as const)test('one bounded native miss uses independent visual targeting: '+mode,async()=>{
 const driver=new DualDriver(mode),value=await run(driver,dualTap);
 assert.equal(value.result.verdict,'passed');assert.equal(value.calls,1);assert.equal(driver.actions.length,1);assert.equal(driver.actions[0]!.type,'tap_point');
 assert.ok(value.events.some(event=>event.type==='target_route_fallback'&&(event.data as any).dispatched===false));
});

test('a timed-out native locating read settles before any independent screenshot or input',async()=>{
 let reading=false;
 class SlowTree extends DualDriver{
  override async observe(options:ObservationOptions={}){
   if(observationOptions(options).tree){reading=true;await new Promise(resolve=>setTimeout(resolve,60));reading=false;}
   else assert.equal(reading,false,'Screen capture cannot overtake a retained native read');
   return super.observe(options);
  }
 }
 const driver=new SlowTree('unavailable'),value=await run(driver,dualTap);
 assert.equal(value.result.verdict,'passed');assert.equal(value.calls,1);assert.equal(driver.actions.length,1);
 assert.ok(value.events.some(event=>event.type==='native_locating_read_settled'));
});

test('native locating expiry during evidence persistence settles one immutable observation write',async t=>{
 // Keep fixture setup and route-journal I/O from consuming the locating window.
 // Real abort timers still expire the 20 ms native read during the 40 ms write.
 const wall=Date.now(),monotonic=performance.now(),wallClock=t.mock.method(Date,'now',()=>wall),elapsed=t.mock.method(performance,'now',()=>monotonic);
 try{
  const driver=new DualDriver('missing'),value=await run(driver,dualTap,{persistDelayMs:40});
  assert.equal(value.result.verdict,'passed',JSON.stringify(value.result));assert.equal(value.calls,1);assert.equal(driver.actions.length,1);assert.ok(driver.nativeReads>0);
  const observations=value.events.filter(event=>event.type==='observation').map(event=>(event.data as any).id);
  assert.equal(new Set(observations).size,observations.length);assert.ok(value.events.some(event=>event.type==='native_locating_read_settled'));
 }finally{wallClock.mock.restore();elapsed.mock.restore();}
});

test('native ambiguity is not converted into a visual selection',async()=>{
 const driver=new DualDriver('ambiguous'),value=await run(driver,dualTap);
 assert.notEqual(value.result.verdict,'passed');assert.equal(value.calls,0);assert.equal(driver.actions.length,0);
});

test('visual ambiguity stops before input',async()=>{
 const driver=new DualDriver('missing'),value=await run(driver,dualTap,{ambiguous:true});
 assert.notEqual(value.result.verdict,'passed');assert.equal(value.calls,1);assert.equal(driver.actions.length,0);
});

test('visual model time is charged to the original action deadline',async()=>{
 const driver=new DualDriver('missing'),began=performance.now(),value=await run(driver,{...dualTap,timeoutMs:80},{delayMs:500});
 assert.notEqual(value.result.verdict,'passed');assert.equal(driver.actions.length,0);assert.equal(value.calls,1);assert.ok(performance.now()-began<450);
});

test('unknown input is never replayed through another locating path',async()=>{
 const driver=new DualDriver('missing',true),value=await run(driver,dualTap);
 assert.notEqual(value.result.verdict,'passed');assert.equal(driver.actions.length,1);assert.equal(value.calls,1);
 assert.ok(value.events.some(event=>event.type==='action_failed'&&(event.data as any).dispatched==='unknown'));
});

test('a successful visual tap cannot establish absence from an unavailable native tree',async()=>{
 const driver=new DualDriver('unavailable'),value=await run(driver,dualTap,{nativeCheck:true});
 assert.notEqual(value.result.verdict,'passed');assert.equal(driver.actions.length,1);
 assert.equal(value.result.checks.find(check=>check.checkId==='count')?.verdict,'inconclusive');
});

for(const state of ['valid','missing','ambiguous','password','unreadable','changed'] as const)test('visual fill binds current native field and refuses unsafe input: '+state,async()=>{
 class InputDriver extends DualDriver{
  value='';
  override async observe(options:ObservationOptions={}){
   const observation=await super.observe(options);
   if(observationOptions(options).tree&&this.screenReads>0){
    const field={...element,id:'field',nativeId:'native-field',resourceId:'search-field',text:this.value,className:'EditText',role:'textbox',editable:true,password:state==='password',textAvailable:state!=='unreadable',bounds:[8,8,16,16] as [number,number,number,number]};
    observation.elements=state==='missing'?[]:state==='ambiguous'?[field,{...field,id:'second',nativeId:'native-second'}]:[field];
   }
   if(state==='changed'&&this.screenReads>1&&observation.screenshot)observation.screenshot=encodePng(32,64,Buffer.alloc(32*64*4,0)).toString('base64');
   return observation;
  }
  override async act(action:Action){await super.act(action);if(action.type==='fill')this.value=action.text;}
 }
 const driver=new InputDriver('missing'),value=await run(driver,{type:'fill',selector:{resourceId:'old-field'},text:'测试文本',timeoutMs:800,visualFallback:{instruction:'The current Search input field',nativeTimeoutMs:20}},state==='valid'?{fieldText:'测试文本'}:{});
 assert.equal(value.calls,1);
 if(state==='valid'){assert.equal(value.result.verdict,'passed');assert.equal(driver.actions.length,1);assert.equal(driver.actions[0]!.type,'fill');assert.equal(driver.value,'测试文本');assert.ok(value.events.some(event=>event.type==='target_route_completed'&&(event.data as any).route==='visual-native-input'));}
 else{assert.notEqual(value.result.verdict,'passed');assert.equal(driver.actions.length,0);assert.equal(driver.value,'');}
});

test('iOS screen attach and point dispatch never call the full tree endpoint',async()=>{
 const routes:string[]=[];let taps=0;
 const driver=new IosDriver({...device,id:'dual-ios',platform:'ios'},async()=>({call:async(method,route)=>{
  routes.push(route);if(route.includes('/source'))throw Error('Full tree is deliberately broken');
  if(route==='/session')return{value:{sessionId:'native'}};if(route.endsWith('/wda/locked'))return{value:false};
  if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:project.appId}};if(route.endsWith('/window/size'))return{value:{width:32,height:64}};
  if(route.endsWith('/orientation'))return{value:'PORTRAIT'};if(route.endsWith('/screenshot'))return{value:png.toString('base64')};if(route.endsWith('/wda/tap')){taps++;return{value:null};}
  return{value:null};
 },close:async()=>{}}));
 try{const observed=await driver.attach(project.appId,{request:{image:'screen'}});await driver.act({type:'tap_point',observationId:observed.id,x:.5,y:.5},observed);assert.equal(taps,1);assert.equal(routes.some(route=>route.includes('/source')),false);}finally{await driver.close();}
});

test('Harmony independent context and screenshot work while UI traversal is broken',async()=>{
 const selectedSource=process.env.VILOX_HARMONY_SCREEN_RUNNER;delete process.env.VILOX_HARMONY_SCREEN_RUNNER;
 let trees=0,clicks=0;const selected={...device,id:'dual-harmony',platform:'harmony' as const};
 const driver=new HarmonyDriver(selected,()=>({source:'harmony-uitest-cli',ready:async()=>{},context:async()=>({appId:project.appId,windowId:7,displayId:0,pid:100,width:32,height:64,orientation:0}),tree:async()=>{trees++;throw Error('Broken native tree');},screenshot:async()=>png,click:async()=>{clicks++;},doubleClick:async()=>{},longClick:async()=>{},swipe:async()=>{},back:async()=>{},inputText:async()=>{},close:async()=>{}}));
 try{const observed=await driver.attach(project.appId,{request:{image:'screen'}});await driver.act({type:'tap_point',observationId:observed.id,x:.5,y:.5},observed);assert.equal(trees,0);assert.equal(clicks,1);assert.equal(observed.treeComplete,false);}finally{await driver.close();if(selectedSource===undefined)delete process.env.VILOX_HARMONY_SCREEN_RUNNER;else process.env.VILOX_HARMONY_SCREEN_RUNNER=selectedSource;}
});

test('Harmony metadata parser rejects unsupported, ambiguous and foreign-display formats',()=>{
 const row='WindowName DisplayId Pid WinId Type Mode Flag ZOrd Orientation [ x y w h ]\nDemo 0 100 7 1 1 0 2 0 [ 0 0 32 64 ]\nFocus window: 7\n';
 assert.deepEqual(harmonyWindowContext(row),{displayId:0,pid:100,windowId:7,orientation:0,width:32,height:64});
 for(const bad of ['unsupported',row+'Focus window: 8\n',row.replace('Focus window: 7','Focus window: 8'),row.replace('32 64','0 64'),row.replace('Demo 0','Demo 1')])assert.throws(()=>harmonyWindowContext(bad));
});
