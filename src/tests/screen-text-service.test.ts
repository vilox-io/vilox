import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm,readFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {collectObservation,encodePng,type Driver,type ObservationOptions,type ScreenTextProvider,type ScreenTextResult} from '@vilox/device/integration';
import {bytesHash,screenTextConfigHash,type Observation,type Device,type Action} from '@vilox/wright';
import {Service} from '../service.js';
import {Store} from '../store.js';

const device:Device={id:'screen-text-service-fixture',platform:'android',name:'Fixture',kind:'simulator',status:'device'};
const config={provider:'apple-vision' as const,languages:['en-US'],recognitionLevel:'accurate' as const,revision:3,languageCorrection:false,minimumTextHeight:0};
const png=encodePng(32,64,Buffer.alloc(32*64*4,255));
class FixtureDriver implements Driver{
  readonly device=device;reads=0;inputs=0;currentAppId='dev.vilox.demo';partial=false;unknown=false;delay=0;
  async launch(){}
  async attach(){}
  async observe(options:ObservationOptions={}){this.reads++;if(this.delay)await new Promise(resolve=>setTimeout(resolve,this.delay));return collectObservation(options,async input=>{
    const now=new Date().toISOString();return{id:'frame_'+this.reads,deviceId:device.id,appId:this.currentAppId,at:now,captureStartedAt:now,captureEndedAt:now,width:32,height:64,rotation:0,tree:input.tree===false?'':'{}',treeComplete:!this.partial,treeScope:'all-unfiltered-windows',elements:[],screenshot:input.screenshot===false?undefined:png.toString('base64')} as Observation;
  });}
  async act(_action:Action){this.inputs++;if(this.unknown)throw new Error('Transport outcome unknown');}
  async close(){}
  createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
async function fixture(work:(f:{service:Service;store:Store;driver:FixtureDriver;provider:ScreenTextProvider;calls:()=>number;mutate:(fn:(result:ScreenTextResult)=>void)=>void})=>Promise<void>){
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-screen-text-service-')),store=new Store(root),driver=new FixtureDriver();let calls=0,mutation:(result:ScreenTextResult)=>void=()=>{};
  const provider:ScreenTextProvider={recognize:async input=>{
    calls++;const result:ScreenTextResult={protocolVersion:1,resultId:'text_'+calls,scope:'screen_text',source:'apple-vision',status:'completed',imageHash:bytesHash(input.png),configHash:screenTextConfigHash(input.config),config:input.config,capture:input.capture,pixelWidth:32,pixelHeight:64,helperSha256:'a'.repeat(64),assetsDigest:'b'.repeat(64),host:{platform:'darwin',arch:'arm64',release:'24.0.0'},engine:{revision:3,hostVersion:'15.0.0'},lines:[{id:'line_'+calls,text:'Demo',confidence:.99,geometry:'full',readonlyOnly:false,rawBounds:{x:2,y:4,width:16,height:8},bounds:{x:2,y:4,width:16,height:8}}],truncated:false,timings:{totalMs:1,validationMs:0,assetsMs:0,recognitionMs:1,cleanupMs:0},limitations:['Separate visual evidence']};mutation(result);return result;
  }};
  const service=new Service(store,{profilePlugins:[],deviceAllocator:{list:async()=>[device],open:()=>driver,acquire:async()=>async()=>{}},screenTextProviderFactory:ownership=>{assert.equal(ownership.deviceId,device.id);assert.equal(typeof ownership.retainProcess,'function');return provider;}});
  await service.init();try{await work({service,store,driver,provider,calls:()=>calls,mutate:fn=>mutation=fn});}finally{await service.close();store.close();await rm(root,{recursive:true,force:true});}
}
test('Debug multi-query conditions reuse one capture and preserve native session/coverage',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});
 const before=f.driver.reads,value:any=await f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000,queries:[{text:'Demo',match:'exact',minConfidence:.8},{text:'Dem',match:'contains',minConfidence:.8}]});
 assert.equal(value.conditions.status,'matched');assert.equal(value.conditions.attempts,1);assert.equal(f.calls(),1);assert.equal(f.driver.reads-before,1);assert.equal(value.nativeSessionId,started.nativeSessionId);assert.equal(value.conditions.result.capture.observationId,value.observation.id);assert.equal(f.driver.inputs,0);assert.equal(value.readonly,true);
}));

test('Debug observation sessions collect native/image once and persist multiple same-frame configurations',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false}),before=f.driver.reads;
 const value:any=await f.service.call('debug.snapshot',{sessionId:started.sessionId,timeoutMs:3000,observation:{request:{tree:{scope:'app',completeness:'complete'},image:'screen'},screenText:[config,{...config,recognitionLevel:'fast'},config]}});
 assert.equal(f.driver.reads-before,1);assert.equal(f.calls(),2);assert.equal(f.driver.inputs,0);assert.equal(value.snapshot.recognitions,2);assert.equal(value.snapshot.reusedConfigs,1);assert.equal(value.nativeSessionId,started.nativeSessionId);assert.equal(value.snapshot.status,'captured');
 assert.equal(value.snapshot.screenText[0].result.capture.observationId,value.snapshot.screenText[1].result.capture.observationId);
 const persisted=JSON.parse(await readFile(path.join(f.store.root,value.artifact),'utf8'));assert.equal(persisted.observationId,value.snapshot.observationId);assert.equal(persisted.screenText.length,2);
 const events=await f.store.events(started.sessionId);assert.equal(events.filter(e=>e.type==='observation_session').length,1);assert.equal(events.filter(e=>e.type==='debug_screen_text').length,2);
}));
test('native-only snapshots do not require OCR and independent calls never reuse a prior page',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false}),input={sessionId:started.sessionId,timeoutMs:3000,observation:{request:{tree:{scope:'app',completeness:'complete'},image:'none'}}};
 const first:any=await f.service.call('debug.snapshot',input),second:any=await f.service.call('debug.snapshot',input);assert.notEqual(first.snapshot.observationId,second.snapshot.observationId);assert.equal(f.calls(),0);assert.equal(f.driver.inputs,0);
}));
test('snapshot reads retain partial and unknown input barriers',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.driver.unknown=true;
 await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id}}));
 f.driver.partial=true;const value:any=await f.service.call('debug.snapshot',{sessionId:started.sessionId,timeoutMs:3000,observation:{request:{tree:{scope:'app',completeness:'complete'},image:'screen'},screenText:[config]}});
 assert.equal(value.outcomeUnknown,true);assert.equal(value.requiresObservation,true);assert.equal(value.snapshot.status,'partial');assert.equal(f.driver.inputs,1);
}));
test('snapshot validation, foreground drift and native failure do not dispatch extra reads',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false}),input={sessionId:started.sessionId,timeoutMs:3000,observation:{request:{image:'screen'},screenText:[config]}};
 await assert.rejects(f.service.call('debug.snapshot',{...input,observation:{request:{image:'context'},screenText:[config]}}));assert.equal(f.calls(),0);
 f.driver.currentAppId='foreign.app';await assert.rejects(f.service.call('debug.snapshot',input),/foreground/);assert.equal(f.calls(),0);
 f.driver.currentAppId='dev.vilox.demo';let reads=0;const failure=Error('native source failed');f.driver.observe=async()=>{reads++;throw failure;};await assert.rejects(f.service.call('debug.snapshot',input),e=>e===failure);assert.equal(reads,1);assert.equal(f.calls(),0);
}));
test('final snapshot persistence is included in its original operation budget',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false}),event=f.store.event.bind(f.store);
 f.store.event=async(owner,type,data)=>{if(type==='observation_session')await new Promise(resolve=>setTimeout(resolve,150));return event(owner,type,data);};
 await assert.rejects(f.service.call('debug.snapshot',{sessionId:started.sessionId,timeoutMs:100,observation:{request:{image:'screen'},screenText:[config]}}),/budget/);assert.equal(f.calls(),1);assert.equal(f.driver.inputs,0);assert.equal((await f.service.call<any>('workspace.state')).activeOperations.length,0);
}));
test('snapshot typed OCR cleanup failure blocks its suffix and subsequent recognition',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.mutate(result=>{result.status='failed';result.lines=[];result.issue={code:'CLEANUP_UNKNOWN',stage:'cleanup',nextAction:'Close the owned process'};});
 const input={sessionId:started.sessionId,timeoutMs:3000,observation:{request:{image:'screen'},screenText:[config,{...config,recognitionLevel:'fast'}]}},value:any=await f.service.call('debug.snapshot',input);
 assert.equal(value.snapshot.status,'partial');assert.equal(value.snapshot.recognitions,1);assert.equal(f.calls(),1);await assert.rejects(f.service.call('debug.snapshot',input),/cleanup is unconfirmed/);assert.equal(f.calls(),1);assert.equal(f.driver.inputs,0);
}));
test('Debug waits only after a miss and records each sample without native input',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.mutate(result=>{if(f.calls()===1)result.lines=[];});
 const value:any=await f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000,queries:[{text:'Demo',match:'exact',minConfidence:.8}],pollIntervalMs:100});
 assert.equal(value.conditions.status,'matched');assert.equal(value.conditions.attempts,2);assert.equal(f.calls(),2);assert.equal(f.driver.inputs,0);assert.equal((await f.store.events(started.sessionId)).filter(event=>event.type==='debug_screen_text').length,2);
}));
test('public OCR binds fresh original frame and same owner, leaving native observation unchanged',async()=>fixture(async f=>{
  const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',request:{image:'screen'}});
  const value:any=await f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000});
  assert.equal(value.nativeSessionId,started.nativeSessionId);assert.equal(value.result.capture.observationId,value.observation.id);assert.notEqual(value.observation.id,started.observation.id);assert.equal(value.readonly,true);assert.equal(value.result.lines[0].text,'Demo');assert.equal(value.observation.elements.length,0);assert.equal(value.observation.coverage.tree.state,'not_requested');
  assert.equal(bytesHash(await readFile(f.store.file(value.imageArtifact))),value.result.imageHash);assert.equal(JSON.parse(await readFile(f.store.file(value.textArtifact),'utf8')).resultId,value.result.resultId);
  assert.equal((await f.store.events(started.sessionId)).filter(e=>e.type==='debug_screen_text').length,1);assert.equal(f.driver.inputs,0);
  await f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false});assert.equal(f.driver.inputs,1);
}));
test('derived OCR cannot clear a partial native coverage checkpoint',async()=>fixture(async f=>{
  f.driver.partial=true;const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',request:{tree:{scope:'app',completeness:'complete'},image:'none'}});assert.equal(started.requiresObservation,true);
  const text:any=await f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000});assert.equal(text.requiresObservation,true);
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id}}),/fresh observation/);assert.equal(f.driver.inputs,0);
}));
test('derived OCR cannot clear unknown native input or replay its acknowledged prefix',async()=>fixture(async f=>{
  const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.driver.unknown=true;
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false}),/unknown/);
  const text:any=await f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000});assert.equal(text.outcomeUnknown,true);
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false}),/outcome is unknown/);assert.equal(f.driver.inputs,1);
}));
test('paused preview and missing explicit OCR config refuse before a native read or provider',async()=>fixture(async f=>{
  const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});await f.service.call('debug.screen',{sessionId:started.sessionId,action:'pause'});const reads=f.driver.reads;
  await assert.rejects(f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000}),/paused/);
  await assert.rejects(f.service.call('debug.snapshot',{sessionId:started.sessionId,timeoutMs:3000,observation:{request:{image:'screen'},screenText:[config]}}),/paused/);
  await assert.rejects(f.service.call('debug.snapshot',{sessionId:started.sessionId,timeoutMs:3000,observation:{request:{tree:{scope:'app',completeness:'complete'},image:'none'}}}),/paused/);
  await assert.rejects(f.service.call('debug.screen-text',{sessionId:started.sessionId,timeoutMs:3000}));assert.equal(f.driver.reads,reads);assert.equal(f.calls(),0);
}));
test('foreign foreground and mismatched provider image never publish text evidence',async()=>fixture(async f=>{
  const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.driver.currentAppId='foreign.app';
  await assert.rejects(f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000}),/foreground/);assert.equal(f.calls(),0);
  f.driver.currentAppId='dev.vilox.demo';f.mutate(result=>{result.imageHash='c'.repeat(64);});
  await assert.rejects(f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000}),/differs/);assert.equal((await f.store.events(started.sessionId)).some(e=>e.type==='debug_screen_text'),false);assert.equal(f.driver.inputs,0);
}));
test('native read settling after OCR deadline stays owned and cannot start recognition',async()=>fixture(async f=>{
  const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});f.driver.delay=150;
  await assert.rejects(f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:100}),/budget/);assert.equal(f.calls(),0);assert.equal(f.driver.inputs,0);assert.equal((await f.service.call<any>('workspace.state')).activeOperations.length,0);
}));
test('completion persistence past the original deadline cannot return a successful OCR read',async()=>fixture(async f=>{
  const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});
  const event=f.store.event.bind(f.store);f.store.event=async(owner,type,data)=>{if(type==='debug_screen_text')await new Promise(resolve=>setTimeout(resolve,150));return event(owner,type,data);};
  await assert.rejects(f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:100}),/budget/);
  assert.equal(f.calls(),1);assert.equal(f.driver.inputs,0);assert.equal((await f.store.events(started.sessionId)).some(e=>e.type==='debug_screen_text_failed'),true);
}));
test('unconfirmed OCR cleanup blocks later recognition and native input without clearing native state',async()=>fixture(async f=>{
  const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});
  f.mutate(result=>{result.status='failed';result.lines=[];result.issue={code:'CLEANUP_UNCONFIRMED',stage:'cleanup',nextAction:'Close the owned session'};});
  const read:any=await f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000});assert.equal(read.result.status,'failed');assert.equal(read.outcomeUnknown,false);
  await assert.rejects(f.service.call('debug.screen-text',{sessionId:started.sessionId,config,timeoutMs:3000}),/cleanup is unconfirmed/);
  await assert.rejects(f.service.call('debug.act',{sessionId:started.sessionId,action:{type:'back',observationId:started.observation.id},screenshot:false}),/cleanup is unconfirmed/);
  assert.equal(f.calls(),1);assert.equal(f.driver.inputs,0);
}));

test('late snapshot acquisition settles before releasing ownership and cannot start OCR',async()=>fixture(async f=>{
 const started:any=await f.service.call('debug.attach',{deviceId:device.id,appId:'dev.vilox.demo',screenshot:false});
 const read=f.driver.observe.bind(f.driver);let release!:()=>void,began!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve;}),admitted=new Promise<void>(resolve=>{began=resolve;});
 f.driver.observe=async options=>{began();await gate;return read(options);};
 const pending=f.service.call('debug.snapshot',{sessionId:started.sessionId,timeoutMs:100,observation:{request:{image:'screen'},screenText:[config]}});let settled=false;void pending.then(()=>{settled=true;},()=>{settled=true;});
 await admitted;await new Promise(resolve=>setTimeout(resolve,120));assert.equal(settled,false);assert.equal((await f.service.call<any>('workspace.state')).activeOperations.length,1);assert.equal(f.calls(),0);
 release();await assert.rejects(pending,/budget/);assert.equal(f.calls(),0);assert.equal((await f.service.call<any>('workspace.state')).activeOperations.length,0);
}));
