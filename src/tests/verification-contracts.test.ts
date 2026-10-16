import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,writeFile,readFile,rm} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';
import {createHash} from 'node:crypto';
import path from 'node:path';
import os from 'node:os';
import {encodePng,describeSystemOperations,deviceOperation,isReadOnlyDeviceOperation,sameImageRegion,sameTargetRegion,ObservationUnavailableError,TargetChangedError,UnknownActionOutcomeError,type Driver} from '@vilox/device/integration';
import {LocatorSchema,locate,serializeText,waitForLocatorState,CaseExecutor,EvidenceCollector,VerdictEngine,CaseSchema,CheckSchema,ProjectSchema,RunSpecSchema,WrightCorePolicy,compareScreenshots,collectFromConfig,type TestRuntime} from '@vilox/wright';
import {Store} from '../store.js';
import {createServer} from 'node:net';
import type {Device,Observation,Action} from '@vilox/device/protocol';

const device:Device={id:'contract-device',name:'Fixture',platform:'android',kind:'simulator',status:'device'},appId='dev.vilox.demo';
const hash=(bytes:Buffer)=>createHash('sha256').update(bytes).digest('hex');
const pixels=Buffer.alloc(128*128*4,255),baseline=encodePng(128,128,pixels);
const node={id:'button',text:'Submit 42',description:'Send form',resourceId:'submit',className:'Button',role:'button',clickable:true,enabled:true,visible:true,textAvailable:true,bounds:[10,10,80,50] as [number,number,number,number]};
let sequence=0;
const observation=(extra:Partial<Observation>={}):Observation=>({id:'obs_'+ ++sequence,at:new Date().toISOString(),deviceId:device.id,appId,width:128,height:128,tree:'{}',treeComplete:true,elements:[node],...extra});

await test('text patterns survive JSON/IPC, reject stateful patterns and never match protected empty text',()=>{
 const selector=LocatorSchema.parse(JSON.parse(JSON.stringify({text:serializeText(/^submit\s+\d+$/i)})));
 assert.deepEqual(locate([node],selector).map(n=>n.id),['button']);
 assert.throws(()=>serializeText(/Submit/g),/pattern|flags/);
 assert.equal(locate([{...node,text:'',textAvailable:false}],{text:serializeText(/^$/)}).length,0);
 assert.throws(()=>locate([{...node,textAvailable:false}],{kind:'filter',locator:{role:'button'},hasNotText:'Secret'}),/readable/);
 const state=observation({elements:[{...node,visible:true,bounds:[200,200,210,210]}]});
 const check=CheckSchema.parse({id:'visibility',kind:'ui_locator',description:'Offscreen is not visible',elementSelector:{resourceId:'submit'},locatorProperty:'visible',expected:false});
 assert.equal(new VerdictEngine(new WrightCorePolicy()).evaluate(check,state,undefined).verdict,'passed');
});

await test('wait states prove disappearance only with a complete scope and keep foreground ownership',async()=>{
 await waitForLocatorState(async()=>observation(),{text:serializeText(/Submit/)},{state:'attached',timeoutMs:1000,appId});
 await waitForLocatorState(async()=>observation({elements:[{...node,visible:false}]}),{resourceId:'submit'},{state:'hidden',timeoutMs:1000,appId});
 await waitForLocatorState(async()=>observation({elements:[]}),{resourceId:'submit'},{state:'detached',timeoutMs:1000,appId});
 await assert.rejects(waitForLocatorState(async()=>observation({elements:[],treeComplete:false}),{resourceId:'submit'},{state:'detached',timeoutMs:20,appId}),/Timed out/);
 await assert.rejects(waitForLocatorState(async()=>observation({appId:'another.app'}),{resourceId:'submit'},{state:'visible',timeoutMs:1000,appId}),/Foreground/);
});

await test('native full scopes preserve zero-area nodes and refuse limits, malformed or missing completeness receipts',async()=>{
 const {normalizeTree}=await import('../../packages/device/dist/android-tree.js'),{harmonyTree}=await import('../../packages/device/dist/harmony.js'),{wdaElements,wdaSnapshotComplete}=await import('../../packages/device/dist/ios-wda.js');
 assert.equal(normalizeTree({bounds:[0,0,0,0],text:'hidden',children:[]},true).length,1);
 assert.throws(()=>normalizeTree({bounds:[0,0,10,-1]},true),/incomplete/);
 const app={attributes:{bounds:'[0,0][128,128]',focused:'true',bundleName:appId,hashcode:'88:0',displayId:'0',type:'root'},children:[{attributes:{bounds:'[0,0][0,0]',visible:'false',text:'Hidden',hashcode:'88:1',id:'hidden',type:'Text'}}]},merged={attributes:{bounds:'[0,0][128,128]'},children:[app]};
 assert.equal(harmonyTree(merged).treeComplete,false);
 const full=harmonyTree(merged,[app]);assert.equal(full.treeComplete,true);assert.ok(full.elements.some(element=>element.resourceId==='hidden'&&element.bounds[2]===0));
 assert.throws(()=>harmonyTree(merged,[{...app,attributes:{...app.attributes,hashcode:'other'}}]),/identity changed/);
 assert.equal(harmonyTree(merged,[{...app,children:[{attributes:{bounds:'bad'}}]}]).treeComplete,false);
 const native={type:'Application',rect:{x:0,y:0,width:128,height:128},children:[{type:'StaticText',label:'Hidden',rect:{x:0,y:0,width:0,height:0}}],viloxSnapshot:{scope:'app-accessibility-snapshot',complete:true,nodeCount:2,depthLimit:50,childLimit:100}};
 assert.equal(wdaSnapshotComplete(native),true);assert.equal(wdaElements(native).length,2);
 assert.equal(wdaSnapshotComplete({...native,viloxSnapshot:{...native.viloxSnapshot,depthLimit:1}}),false);
 assert.equal(wdaSnapshotComplete({...native,viloxSnapshot:undefined}),false);
 assert.equal(wdaSnapshotComplete({...native,children:[{type:'StaticText'}]}),false);
});

await test('a helper reconnect cannot release an earlier pending native operation or its forward',async()=>{
 const {AndroidTreeReader,SUPPORTED_COLLECTOR_REVISION}=await import('@vilox/device/integration');
 let instance='original',busy=false;const removed:string[][]=[];
 const server=createServer(socket=>{let input=Buffer.alloc(0);socket.on('data',chunk=>{input=Buffer.concat([input,Buffer.from(chunk)]);if(input.length<4||input.length<input.readUInt32BE(0)+4)return;const request=JSON.parse(input.toString('utf8',4));if(request.command==='clipboard')busy=true;const body=Buffer.from(JSON.stringify({protocol:1,requestId:request.requestId,recoveryProtocol:1,...(request.settleRequestId?{settlement:{requestId:request.settleRequestId,status:busy?'pending':'settled'}}:{}),collectorRevision:SUPPORTED_COLLECTOR_REVISION,instance,busy,ok:request.command!=='clipboard',connected:true,screenshotBackend:'accessibility',error:'CLIPBOARD_OUTCOME_UNKNOWN'})),header=Buffer.alloc(4);header.writeUInt32BE(body.length);socket.end(Buffer.concat([header,body]));});});
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const address=server.address();assert.ok(address&&typeof address!=='string');
 const reader=new AndroidTreeReader({adb:async args=>{if(args[1]==='--remove')removed.push(args);return Buffer.from(String(address.port));},shell:async args=>Buffer.from(args[0]==='pm'?'package:dev.vilox.helper':'dev.vilox.helper/.TreeService')},'fixture');
 try{await assert.rejects(reader.clipboard('clipboard.read'),/outcome/);instance='reconnected';await assert.rejects(reader.close(),/instance changed/);assert.equal(removed.length,0);instance='original';busy=false;await reader.close();assert.equal(removed.length,1);}
 finally{await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}
});

await test('pixel comparison preserves dimensions, tolerance, unmasked denominator and corrupt-image failures',()=>{
 const changed=Buffer.from(pixels);changed[0]=0;const image=encodePng(128,128,changed);
 assert.equal(compareScreenshots(baseline,baseline).passed,true);
 const difference=compareScreenshots(baseline,image);assert.equal(difference.changedPixels,1);assert.equal(difference.passed,false);assert.ok(difference.diff);
 assert.equal(compareScreenshots(baseline,image,{maxDiffPixels:1}).passed,true);
 const masked=compareScreenshots(baseline,image,{masks:[{x:0,y:0,width:.5,height:1}]});assert.equal(masked.passed,true);assert.equal(masked.comparedPixels,128*64);
 assert.throws(()=>compareScreenshots(baseline,image,{masks:[{x:0,y:0,width:1,height:1}]}),/every pixel/);
 assert.equal(compareScreenshots(baseline,encodePng(1,1,Buffer.alloc(4,255))).dimensionsMatched,false);
 const corrupt=Buffer.from(baseline);corrupt[40]=corrupt[40]!^1;assert.throws(()=>compareScreenshots(baseline,corrupt),/checksum/);
 const rgb=encodePng(128,128,Buffer.alloc(128*128*3,255),3);assert.equal(compareScreenshots(baseline,rgb).passed,true);
 assert.equal(sameTargetRegion(baseline,image,.5,.5),true);assert.equal(sameImageRegion(baseline,image,{x:0,y:0,width:1,height:1}),false);
});

await test('permission writes require declared runtime scope and native readback; foreground clipboard is a mutation',async()=>{
 assert.equal(describeSystemOperations(device).find(operation=>operation.operation==='clipboard.read')!.readOnly,false);
 let granted=false,ignoreWrite=false;const commands:string[][]=[];
 const driver={device,system:async()=>({uid:10001,runtime:true,declared:true,granted}),platformTransport:{platform:'android',adb:async()=>Buffer.alloc(0),shell:async(args:string[])=>{commands.push(args);if(args[0]==='am')return Buffer.from('0');if(!ignoreWrite)granted=args[1]==='grant';return Buffer.alloc(0);}}} as unknown as Driver;
 const request={operation:'permissions.set',deviceId:device.id,appId,permission:'android.permission.CAMERA',state:'grant'};
 assert.equal((await deviceOperation(device,driver,request) as any).verified,true);
 ignoreWrite=true;await assert.rejects(deviceOperation(device,driver,{...request,state:'revoke'}),(error:any)=>error.name==='UnknownActionOutcomeError');
 assert.equal(isReadOnlyDeviceOperation({operation:'clipboard.read'}),true);assert.equal(isReadOnlyDeviceOperation({operation:'clipboard.read',foreground:true}),false);
 const count=commands.length;await assert.rejects(deviceOperation(device,driver,{operation:'clipboard.read',deviceId:device.id}),/foreground:true/);assert.equal(commands.length,count);
});

await test('baseline inputs and regular expressions cross the real code worker without filesystem drift',async()=>{
 const {CodeWorker}=await import(process.cwd()+'/packages/wright/dist/authoring/worker-client.js');
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-screenshot-worker-'));
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,config=path.join(root,'vilox.config.mjs');
  await writeFile(path.join(root,'baseline.png'),baseline);
  await writeFile(config,'export default '+JSON.stringify({testDir:'.',inputs:['baseline.png'],reporters:[],targets:[{name:'local',project:{id:'local',name:'Local',platform:'android',appId}}]}));
  await writeFile(path.join(root,'sample.vilox.mjs'),`import {test,expect} from ${JSON.stringify(api)};test('Baseline',async({screen})=>{await expect(screen.getByText(/^submit\\s+\\d+$/i)).toBeVisible();await expect(screen.getByTestId('empty-input')).toHaveValue('');await expect(screen.getByTestId('empty-label')).toHaveText('');await expect(screen).toHaveScreenshot('baseline.png');});`);
  const collected=await collectFromConfig(config),selected=collected.cases[0]!,checks:unknown[]=[],requests:unknown[]=[];
  const runtime:TestRuntime={signal:new AbortController().signal,deadline:Date.now()+15000,action:async()=>{},check:async(check)=>{checks.push(check);},observe:async()=>observation(),screenshot:async request=>{requests.push(request);assert.equal(request.sha256,hash(baseline));assert.equal(request.baseline,baseline.toString('base64'));}};
  let worker=new CodeWorker({bundle:collected.bundle,config,selection:{}});
  try{await worker.execute(selected.id,selected.codeHash!,runtime,true);}finally{await worker.close();}
  assert.equal(checks.length,3);assert.equal((checks[1] as any).expected,'');assert.equal((checks[2] as any).expected,'');assert.deepEqual((checks[0] as any).elementSelector,{text:{pattern:'^submit\\s+\\d+$',flags:'i'}});assert.equal(requests.length,1);
  await writeFile(path.join(root,'baseline.png'),'changed');worker=new CodeWorker({bundle:collected.bundle,config,selection:{}});
  try{await assert.rejects(worker.execute(selected.id,selected.codeHash!,runtime,true),/bundle input changed/);}finally{await worker.close();}
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('grounding performs one insight call, refuses ambiguity and changed pixels, and never supplies a verdict',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-grounding-'));
 try{
  const store=new Store(root);await store.init();const profile=new WrightCorePolicy(),project=ProjectSchema.parse({id:'fixture',name:'Fixture',platform:'android',appId,updatedAt:new Date().toISOString()}),actions:Action[]=[],queries:unknown[]=[];
  let image=baseline,status:'found'|'ambiguous'='found';
  const driver={device,launch:async()=>{},observe:async()=>observation({screenshot:image.toString('base64')}),act:async(action:Action)=>{actions.push(action);}} as unknown as Driver;
  const model={decide:async()=>{throw Error('Actor must not be invoked');},query:async(input:unknown)=>{queries.push(input);return status==='found'?{status,bounds:{x:.2,y:.2,width:.2,height:.2},reason:'unique target'}:{status,reason:'two targets'};}};
  const run=async(name:string,code:(runtime:TestRuntime)=>Promise<void>)=>{
   const spec=RunSpecSchema.parse({id:name,projectId:project.id,planId:'plan',deviceId:device.id,caseIds:['case'],appId,platform:'android',createdAt:new Date().toISOString(),captureNetwork:false,captureVideo:false});
   const executor=new CaseExecutor(driver,new EvidenceCollector(store,name),new VerdictEngine(profile),spec,undefined,undefined,project,profile,model,async(_case,runtime)=>code(runtime));
   return executor.execute(CaseSchema.parse({id:'case',title:name,goal:name,mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}));
  };
  const target=async(runtime:TestRuntime)=>{const result=await runtime.locate!({instruction:'Submit button',deep:false});await runtime.action('tap',{type:'tap_image',reference:result.reference,imageHash:result.imageHash,x:.3,y:.3,searchRadiusPx:0});};
  const noAssertion=await run('ground_no_assertion',target);assert.notEqual(noAssertion.verdict,'passed');assert.equal(actions.length,1);assert.equal(queries.length,1);assert.equal('history'in (queries[0] as any),false);
  status='ambiguous';const ambiguous=await run('ground_ambiguous',target);assert.notEqual(ambiguous.verdict,'passed');assert.equal(actions.length,1);
  status='found';await run('ground_stale',async runtime=>{const result=await runtime.locate!({instruction:'Submit button',deep:false});image=encodePng(128,128,Buffer.alloc(128*128*4,0));await runtime.action('tap',{type:'tap_image',reference:result.reference,imageHash:result.imageHash,x:.3,y:.3,searchRadiusPx:0});});assert.equal(actions.length,1);
  image=baseline;status='found';const comparison=await run('ground_compare',async runtime=>{await runtime.screenshot!({name:'baseline',baseline:baseline.toString('base64'),sha256:hash(baseline),options:{pixelThreshold:0,masks:[],timeoutMs:5000},soft:false});});assert.equal(comparison.verdict,'passed');
  status='ambiguous';const caught=await run('ground_caught',async runtime=>{try{await runtime.locate!({instruction:'ambiguous',deep:false});}catch{}await runtime.assertValue!({description:'Expected refusal',verdict:'passed',actual:'rejected',expected:'rejected',reason:'Verified refusal',soft:false});});assert.equal(caught.codeCleanup,'complete');assert.equal(caught.verdict,'blocked');
  let transitions=0;const nativeObserve=driver.observe.bind(driver);
  driver.observe=async options=>{if(++transitions===2)throw new ObservationUnavailableError('Tree changed during native screenshot capture');return nativeObserve(options);};
  status='found';const settled=await run('ground_transition',async runtime=>{await target(runtime);await runtime.assertValue!({description:'One guarded action',verdict:'passed',actual:'completed',expected:'completed',reason:'Fresh native pixels after a completed transition read',soft:false});});
  assert.equal(settled.verdict,'passed');assert.equal(queries.length,5);assert.equal(actions.length,2);assert.ok((await store.events('ground_transition')).some(event=>event.type==='observation_unavailable'));
  let sampled:Observation|undefined,agedId='';
  driver.observe=async()=>sampled=observation({screenshot:baseline.toString('base64')});
  model.query=async(input:unknown)=>{queries.push(input);agedId=sampled!.id;sampled!.at=new Date(Date.now()-31000).toISOString();return{status:'found',bounds:{x:.2,y:.2,width:.2,height:.2},reason:'unique target'};};
  driver.act=async(action:Action)=>{if(action.type!=='tap_point')throw Error('Expected visual tap');assert.equal(action.observationId,sampled!.id);assert.notEqual(action.observationId,agedId);assert.ok(Date.now()-Date.parse(sampled!.at)<30000);actions.push(action);};
  await run('ground_slow_model',target);assert.equal(actions.length,3,'Slow reasoning uses newly verified pixels without repeating a native action');
  await run('visual_slow_model',async runtime=>{const original=await runtime.observe({screenshot:true});agedId=original.id;sampled!.at=new Date(Date.now()-31000).toISOString();await runtime.action('visual',{type:'tap_visual',observationId:original.id,imageHash:hash(baseline),x:.3,y:.3});});assert.equal(actions.length,4);
  let foreign=false;driver.observe=async()=>observation({appId:foreign?'other.app':appId,screenshot:baseline.toString('base64')});
  model.query=async()=>{foreign=true;return{status:'found',bounds:{x:.2,y:.2,width:.2,height:.2},reason:'unique target'};};
  const changedApp=await run('ground_foreign_app',target);assert.equal(changedApp.verdict,'inconclusive');assert.match(changedApp.error??'',/another foreground App/);assert.equal(actions.length,4,'Identical pixels in another App cannot authorize a tap');
  const events=await store.events('ground_compare');assert.ok(events.some(event=>event.type==='screenshot_comparison'&&(event.data as any).baselineHash===hash(baseline)));
  const file=events.find(event=>event.type==='screenshot_comparison')!.data as any;assert.equal(hash(Buffer.from(await store.readArtifact(file.baseline))),hash(baseline));
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('visual adapters map declared axes, pixel scales, resizing and padding without accepting extra actions',async()=>{
 const {prepareVisionImage,decodeVisionTarget}=await import('../vision-adapter.js'),{VisionAdapterSchema}=await import('@vilox/wright');
 const png=encodePng(4,2,Buffer.alloc(4*2*4,255)),frame:any={id:'image',appId,width:4,height:2,at:new Date().toISOString(),elements:[],omittedElements:0,truncatedFields:0,treeComplete:true,screenshot:png.toString('base64')};
 const qwen=prepareVisionImage(frame,VisionAdapterSchema.parse({family:'qwen-vl',coordinates:'normalized-1000',order:'yx',output:'coordinates-json',image:{maxEdge:64,padToMultiple:4}}));
 const full=decodeVisionTarget(JSON.stringify({status:'found',coordinates:[0,0,500,1000],reason:'content'}),qwen);assert.equal(full.status,'found');if(full.status==='found')assert.deepEqual(full.bounds,{x:0,y:0,width:1,height:1});
 assert.throws(()=>decodeVisionTarget(JSON.stringify({status:'found',coordinates:[500,0,1000,1000],reason:'padding'}),qwen),/outside image content/);
 const tars=prepareVisionImage(frame,VisionAdapterSchema.parse({family:'ui-tars',coordinates:'pixels',output:'ui-tars-text'}));const point=decodeVisionTarget("click(start_box='(2,1)')",tars);assert.equal(point.status,'found');if(point.status==='found')assert.deepEqual(point.bounds,{x:.375,y:.25,width:.25,height:.5});
 assert.throws(()=>decodeVisionTarget("click(start_box='(2,1)'); click(start_box='(3,1)')",tars),/exactly one/);
 const retina=prepareVisionImage({...frame,screenshot:encodePng(8,4,Buffer.alloc(8*4*4,255)).toString('base64')},tars.adapter),nativePoint=decodeVisionTarget("click(start_box='(4,2)')",retina);assert.equal(nativePoint.status,'found');if(nativePoint.status==='found'){assert.equal(nativePoint.bounds.width*frame.width,1);assert.equal(nativePoint.bounds.height*frame.height,1);}
});

await test('deep grounding searches before precision, maps cropped geometry back, and freezes the original image identity',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-deep-grounding-'));
 try{
  const store=new Store(root);await store.init();const profile=new WrightCorePolicy(),project=ProjectSchema.parse({id:'deep',name:'Deep',platform:'android',appId,updatedAt:new Date().toISOString()}),calls:any[]=[];
  const driver={device,launch:async()=>{},observe:async()=>observation({screenshot:baseline.toString('base64')}),act:async()=>{throw Error('Locate must not dispatch');}} as unknown as Driver;
  const model={decide:async()=>{throw Error('Actor must not run');},locate:async(input:any)=>{calls.push(input);return input.stage==='search'?{status:'search_area',bounds:{x:.25,y:.25,width:.5,height:.5},reason:'bounded area'}:{status:'found',bounds:{x:.25,y:.25,width:.5,height:.5},reason:'precise target'};}};
  const spec=RunSpecSchema.parse({id:'deep_run',projectId:project.id,planId:'plan',deviceId:device.id,caseIds:['case'],appId,platform:'android',createdAt:new Date().toISOString()});let target:any;
  const executor=new CaseExecutor(driver,new EvidenceCollector(store,'deep_run'),new VerdictEngine(profile),spec,undefined,undefined,project,profile,model,async(_case,runtime)=>{target=await runtime.locate!({instruction:'one target',maxModelCalls:2});await runtime.assertValue!({description:'Independent code expectation',verdict:'passed',actual:'bound',expected:'bound',reason:'Checked precise crop transform',soft:false});});
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'deep',goal:'deep',mode:'code',source:{file:'deep.mjs',line:1,column:1},steps:[],checks:[]}));assert.equal(result.verdict,'passed');assert.equal(calls.length,2);assert.equal(calls[1].observation.screenshotWidth,64);assert.equal(calls[1].observation.visualFrame.depth,1);assert.deepEqual(target.bounds,{x:.375,y:.375,width:.25,height:.25});assert.equal(target.imageHash,hash(baseline));assert.equal(calls[1].observation.treeComplete,false);
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('screenshot auto-wait retains differing samples without relaxing the frozen baseline',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-screenshot-wait-'));
 try{
  const store=new Store(root);await store.init();const profile=new WrightCorePolicy(),project=ProjectSchema.parse({id:'fixture',name:'Fixture',platform:'android',appId,updatedAt:new Date().toISOString()}),spec=RunSpecSchema.parse({id:'wait',projectId:project.id,planId:'plan',deviceId:device.id,caseIds:['case'],appId,platform:'android',createdAt:new Date().toISOString(),captureNetwork:false,captureVideo:false});
  let reads=0;const driver={device,launch:async()=>{},observe:async()=>observation({screenshot:(++reads>=3?baseline:encodePng(128,128,Buffer.alloc(pixels.length,0))).toString('base64')}),act:async()=>{}} as unknown as Driver;
  const executor=new CaseExecutor(driver,new EvidenceCollector(store,'wait'),new VerdictEngine(profile),spec,undefined,undefined,project,profile,undefined,async(_case,runtime)=>{await runtime.screenshot!({name:'baseline',baseline:baseline.toString('base64'),sha256:hash(baseline),options:{pixelThreshold:0,masks:[],timeoutMs:1000},soft:false});});
  const result=await executor.execute(CaseSchema.parse({id:'case',title:'Wait for native pixels',goal:'Wait for native pixels',mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}));assert.equal(result.verdict,'passed');
  const data=(await store.events('wait')).find(event=>event.type==='screenshot_comparison')!.data as any;assert.equal(data.samples.length,2);assert.equal(data.samples[0].passed,false);assert.equal(data.samples[1].passed,true);
  reads=0;let sampleStarted!:()=>void,settleSample!:()=>void,sampleSettled=false;
  const started=new Promise<void>(resolve=>{sampleStarted=resolve;}),native=new Promise<void>(resolve=>{settleSample=resolve;});
  const slow={...driver,observe:async()=>{if(++reads>=2){sampleStarted();await native;sampleSettled=true;}return observation({screenshot:baseline.toString('base64')});}} as Driver;
  const late=new CaseExecutor(slow,new EvidenceCollector(store,'late'),new VerdictEngine(profile),spec,undefined,undefined,project,profile,undefined,async(_case,runtime)=>{await runtime.screenshot!({name:'baseline',baseline:baseline.toString('base64'),sha256:hash(baseline),options:{pixelThreshold:0,masks:[],timeoutMs:100},soft:false});});
  const lateExecution=late.execute(CaseSchema.parse({id:'late',title:'Late pixels',goal:'Reject late matching capture',mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}));
  await Promise.race([started,lateExecution.then(result=>{throw new Error('No screenshot acquisition: '+JSON.stringify(result));})]);
  try{
   const lateResult=await lateExecution;
   assert.equal(lateResult.verdict,'inconclusive');const lateData=(await store.events('late')).find(event=>event.type==='screenshot_comparison')!.data as any;
   assert.equal(sampleSettled,false);assert.equal(lateData.samples.length,1);assert.equal(lateData.samples[0].observationId,undefined);assert.equal(lateData.samples[0].matched,undefined);assert.equal(lateData.samples[0].withinBudget,false);assert.equal(lateData.samples[0].code,'TIMEOUT');assert.equal(lateData.passed,false);assert.match(lateResult.checks[0]!.reason,/deadline/);
  }finally{settleSample();await new Promise(resolve=>setImmediate(resolve));}
  assert.equal(sampleSettled,true);
  reads=0;
  const single=new CaseExecutor(slow,new EvidenceCollector(store,'single'),new VerdictEngine(profile),spec,undefined,undefined,project,profile,undefined,async(_case,runtime)=>{await runtime.screenshot!({name:'baseline',baseline:baseline.toString('base64'),sha256:hash(baseline),options:{pixelThreshold:0,masks:[],timeoutMs:0},soft:false});});
  assert.equal((await single.execute(CaseSchema.parse({id:'single',title:'Single capture',goal:'One fresh capture without polling',mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}))).verdict,'passed');assert.equal(reads,2);
  reads=0;
  const settling={...driver,observe:async()=>observation(++reads>=2&&reads<=11?{screenshot:undefined,warnings:['UI changed during screenshot capture; image discarded']}:{screenshot:baseline.toString('base64')})} as Driver;
  const settled=new CaseExecutor(settling,new EvidenceCollector(store,'settling'),new VerdictEngine(profile),spec,undefined,undefined,project,profile,undefined,async(_case,runtime)=>{await runtime.screenshot!({name:'baseline',baseline:baseline.toString('base64'),sha256:hash(baseline),options:{pixelThreshold:0,masks:[],timeoutMs:2000},soft:false});});
  assert.equal((await settled.execute(CaseSchema.parse({id:'settling',title:'Wait for stable pixels',goal:'Keep discarded capture evidence',mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}))).verdict,'passed');
  const settlingData=(await store.events('settling')).find(event=>event.type==='screenshot_comparison')!.data as any;assert.equal(settlingData.samples.length,11);assert.ok(settlingData.samples.slice(0,-1).every((sample:any)=>sample.reason==='pixels_unavailable'&&!sample.passed));assert.equal(settlingData.samples.at(-1).passed,true);
  const unavailable={...driver,observe:async()=>observation({screenshot:undefined})} as Driver;
  const expired=new CaseExecutor(unavailable,new EvidenceCollector(store,'unavailable'),new VerdictEngine(profile),spec,undefined,undefined,project,profile,undefined,async(_case,runtime)=>{await runtime.screenshot!({name:'baseline',baseline:baseline.toString('base64'),sha256:hash(baseline),options:{pixelThreshold:0,masks:[],timeoutMs:250},soft:false});});
  assert.equal((await expired.execute(CaseSchema.parse({id:'unavailable',title:'Unavailable pixels',goal:'End at assertion budget',mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}))).verdict,'inconclusive');
  const expiredData=(await store.events('unavailable')).find(event=>event.type==='screenshot_comparison')!.data as any;assert.ok(expiredData.elapsedMs>=240);assert.equal(expiredData.passed,false);store.close();
 }finally{await rm(root,{recursive:true,force:true});}
});

await test('Locator auto-wait re-resolves only a known pre-dispatch rejection and never replays unknown native input',async(context)=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-target-revalidation-'));
 try{
  const store=new Store(root);await store.init();const profile=new WrightCorePolicy(),project=ProjectSchema.parse({id:'fixture',name:'Fixture',platform:'android',appId,updatedAt:new Date().toISOString()}),spec=RunSpecSchema.parse({id:'revalidation',projectId:project.id,planId:'plan',deviceId:device.id,caseIds:['case'],appId,platform:'android',createdAt:new Date().toISOString(),captureNetwork:false,captureVideo:false});
  let requests=0,accepted=0,mode:'changed'|'unknown'|'blocked'='changed';
  const driver={device,launch:async()=>{},observe:async()=>observation(),act:async()=>{requests++;if(mode==='blocked'||mode==='changed'&&requests===1)throw new TargetChangedError('Target changed before dispatch');accepted++;if(mode==='unknown')throw new UnknownActionOutcomeError('Native acknowledgement lost');}} as unknown as Driver;
  const run=async(name:string,timeoutMs:number)=>new CaseExecutor(driver,new EvidenceCollector(store,name),new VerdictEngine(profile),spec,undefined,undefined,project,profile,undefined,async(_case,runtime)=>{await runtime.action('Tap submit',{type:'tap',selector:{resourceId:'submit'},timeoutMs});await runtime.assertValue!({description:'Native input completed once',verdict:'passed',actual:'1',expected:'1',reason:'Confirmed receipt',soft:false});}).execute(CaseSchema.parse({id:name,title:name,goal:'Wait within the original Locator budget',mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}));
  assert.equal((await run('changed',1000)).verdict,'passed');assert.equal(requests,2);assert.equal(accepted,1);assert.equal((await store.events('changed')).filter(event=>event.type==='target_revalidation_rejected').length,1);
  requests=0;accepted=0;mode='unknown';assert.equal((await run('unknown',1000)).verdict,'inconclusive');assert.equal(requests,1);assert.equal(accepted,1);
  requests=0;accepted=0;mode='blocked';assert.notEqual((await run('blocked',250)).verdict,'passed');assert.equal(accepted,0);assert.ok(requests<=2);
  let checked=false,taps=0,slow=false,virtualNow=0;
  const checkboxDriver={device,launch:async()=>{},observe:async()=>observation({elements:[{...node,checkable:true,checked}]}),act:async()=>{taps++;checked=true;if(slow)virtualNow+=2000;}} as unknown as Driver;
  const setChecked=async(name:string,timeoutMs:number)=>new CaseExecutor(checkboxDriver,new EvidenceCollector(store,name),new VerdictEngine(profile),spec,undefined,undefined,project,profile,undefined,async(_case,runtime)=>{await runtime.action('Set checked',{type:'set_checked',selector:{resourceId:'submit'},checked:true,timeoutMs});await runtime.action('Set checked again',{type:'set_checked',selector:{resourceId:'submit'},checked:true,timeoutMs});await runtime.assertValue!({description:'Current native state',verdict:checked?'passed':'failed',actual:String(checked),expected:'true',reason:'Fixture state after the single native input',soft:false});}).execute(CaseSchema.parse({id:name,title:name,goal:'Confirm only a post-action state inside the original budget',mode:'code',source:{file:'test.mjs',line:1,column:1},codeHash:'a'.repeat(64),steps:[],checks:[]}));
  assert.equal((await setChecked('checkbox',1000)).verdict,'passed');assert.equal(taps,1);
  checked=false;taps=0;slow=true;virtualNow=Date.now();const clock=context.mock.method(Date,'now',()=>virtualNow);
  try{const late=await setChecked('late-checkbox',1000);assert.equal(late.verdict,'inconclusive');assert.equal(taps,1);assert.equal(late.checks[0]?.actual,undefined);assert.deepEqual(late.checks[0]?.evidenceIds,[]);}finally{clock.mock.restore();}
  checked=false;taps=0;virtualNow=Date.now();let readsAfterTap=0,lastTimelyId='';
  checkboxDriver.act=async()=>{taps++;};
  checkboxDriver.observe=async()=>{const sample=observation({elements:[{...node,checkable:true,checked}]});if(taps){readsAfterTap++;if(readsAfterTap===1)lastTimelyId=sample.id;else{virtualNow+=2000;sample.elements[0]!.checked=true;}}return sample;};
  const slowReadClock=context.mock.method(Date,'now',()=>virtualNow);
  // This direct executor fixture has no worker teardown receipt; assert the
  // checked-state verdict, without upgrading unknown code cleanup to success.
  try{const failed=await setChecked('late-checkbox-observation',1000);assert.equal(failed.checks[0]?.verdict,'failed');assert.equal(taps,1);assert.equal(failed.checks[0]?.actual,false);assert.deepEqual(failed.checks[0]?.evidenceIds,[lastTimelyId]);}finally{slowReadClock.mock.restore();}
 }finally{await rm(root,{recursive:true,force:true});}
});
