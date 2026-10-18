import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {collectObservation,encodePng,ActionRejectedError,type Driver,type ObservationOptions,type ScreenTextProvider,type ScreenTextResult} from '@vilox/device/integration';
import type {Device,Observation,Action,Element} from '@vilox/device/protocol';
import {ProjectSchema,RunSpecSchema,CaseSchema,CheckSchema,WrightCorePolicy,Screen,screenTextCapture,screenTextConfigHash,validateScreenTextResult,groundScreenText,modelObservation,boundedModelContext,type TestRuntime,type WrightModel,type ScreenTextQuery} from '@vilox/wright';
import {CaseExecutor,EvidenceCollector,VerdictEngine} from '../../packages/wright/dist/runtime.js';
import {collectWorker,CodeWorker} from '../../packages/wright/dist/authoring/worker-client.js';
import {Store} from '../store.js';
const device:Device={id:'offline-ocr-device',platform:'android',name:'OCR fixture',kind:'simulator',status:'device'};
const project=ProjectSchema.parse({id:'offline-ocr-project',name:'OCR',appId:'dev.vilox.demo',platform:'android',updatedAt:new Date().toISOString()});
const config={provider:'apple-vision' as const,languages:['zh-Hans','en-US'],recognitionLevel:'accurate' as const,revision:3,languageCorrection:false,minimumTextHeight:0};
const query:ScreenTextQuery={text:'品牌',match:'exact',minConfidence:.7};
const png=encodePng(64,128,Buffer.alloc(64*128*4,255));
const field:Element={id:'field',nativeId:'native-field',resourceId:'field',className:'EditText',role:'textbox',text:'',description:'',clickable:true,visible:true,enabled:true,editable:true,textAvailable:true,bounds:[2,8,48,48]};
let sequence=0;
class OcrDriver implements Driver{
 readonly device=device;readonly validatesCurrentContext=true as const;actions:Action[]=[];screens=0;mode:'native'|'missing'|'ambiguous'|'field'='missing';failAfterAck=false;changed=false;rotation=0;value='';
 async launch(){return{mode:'restarted' as const};}
 async observe(options:ObservationOptions={}){if(this.failAfterAck&&this.actions.length)throw new ActionRejectedError('Post-ACK screen unavailable');return collectObservation(options,async input=>{
  const now=new Date().toISOString(),pixels=this.changed&&this.screens>0?encodePng(64,128,Buffer.alloc(64*128*4,0)):png;
  const element={...field,text:this.value,editable:this.mode==='field',role:this.mode==='field'?'textbox':'button'};
  const value:Observation={id:'screen_'+(++sequence),deviceId:device.id,appId:project.appId,at:now,captureStartedAt:now,captureEndedAt:now,rotation:this.rotation,width:64,height:128,tree:'{}',treeScope:'all-unfiltered-windows',treeComplete:true,elements:this.mode==='missing'?[]:this.mode==='ambiguous'?[element,{...element,id:'other',nativeId:'other'}]:[element],screenshot:input.screenshot===false?undefined:pixels.toString('base64'),screenshotWidth:64,screenshotHeight:128};
  if(input.tree===false){value.tree='';value.elements=[];value.treeComplete=false;value.treeScope='not-requested';}if(input.screenshot!==false)this.screens++;return value;
 });}
 async act(action:Action){this.actions.push(action);if(action.type==='fill')this.value=action.text;if(action.type==='append')this.value+=action.text;}
 createRecording(){return{start:async()=>{},quiesce:()=>{},stop:async()=>({artifacts:[],source:'fixture',mode:'native' as const,completeness:'partial' as const})};}
}
class OcrProvider implements ScreenTextProvider{
 calls=0;deadlines:number[]=[];mode:'unique'|'empty'|'duplicate'|'clipped'|'unavailable'|'failed'='unique';delay=0;mutate?:(r:ScreenTextResult)=>void;
 async recognize(input:Parameters<ScreenTextProvider['recognize']>[0]){this.calls++;this.deadlines.push(input.deadline);if(this.delay)await new Promise(resolve=>setTimeout(resolve,this.delay));
  const line={id:'line_'+sequence,text:'品牌',confidence:.99,geometry:'full' as const,readonlyOnly:false,bounds:{x:8,y:16,width:16,height:16},rawBounds:{x:8,y:16,width:16,height:16}};
  const result:ScreenTextResult={protocolVersion:1,resultId:'text_'+sequence,scope:'screen_text',source:'apple-vision',status:'completed',imageHash:(await import('@vilox/wright')).bytesHash(input.png),configHash:screenTextConfigHash(input.config),config:input.config,capture:input.capture,pixelWidth:64,pixelHeight:128,helperSha256:'a'.repeat(64),assetsDigest:'b'.repeat(64),host:{platform:'darwin',arch:'arm64',release:'fixture'},engine:{revision:3,hostVersion:'15.0.0'},lines:[line],truncated:false,timings:{totalMs:1,validationMs:0,assetsMs:0,recognitionMs:1,cleanupMs:0},limitations:['No native coverage or business outcome']};
  if(this.mode==='empty')result.lines=[];
  if(this.mode==='duplicate')result.lines.push({...line,id:line.id+'_other'});
  if(this.mode==='clipped')result.lines=[{...line,geometry:'clipped-to-image',readonlyOnly:true,rawBounds:{x:-1,y:16,width:17,height:16},bounds:{x:0,y:16,width:16,height:16}}];
  if(this.mode==='unavailable'||this.mode==='failed'){result.status=this.mode;result.lines=[];result.issue={code:this.mode==='failed'?'SCREEN_TEXT_CLEANUP_FAILED':'HOST_UNSUPPORTED',stage:this.mode==='failed'?'cleanup':'host',nextAction:'Retain original ownership or choose supported host'};}
  this.mutate?.(result);return result;
 }
}
async function withExecutor(body:(f:{driver:OcrDriver;provider:OcrProvider;collector:EvidenceCollector;executor:CaseExecutor;store:Store;root:string;models:()=>number})=>Promise<void>,options:{model?:WrightModel;code?:(runtime:TestRuntime)=>Promise<void>;secret?:boolean;maxActions?:number}={}){
 const root=await mkdtemp(path.join(process.cwd(),'output-ocr-fixture-')),store=new Store(root);await store.init();let calls=0;
 const driver=new OcrDriver(),provider=new OcrProvider(),collector=new EvidenceCollector(store,'attempt');
 const spec=RunSpecSchema.parse({id:'run',projectId:project.id,planId:'plan',caseIds:['case'],deviceId:device.id,appId:project.appId,platform:'android',caseTimeoutMs:3000,caseMaxActions:options.maxActions??10,createdAt:new Date().toISOString()});
 const model:WrightModel=options.model??{plan:async()=>[],decide:async()=>({status:'blocked',reason:'unused'}),locate:async()=>{calls++;return{status:'found',bounds:{x:.125,y:.125,width:.25,height:.125},reason:'explicit model unique'};}};
 const executor=new CaseExecutor(driver,collector,new VerdictEngine(new WrightCorePolicy()),spec,undefined,undefined,project,new WrightCorePolicy(),model,options.code?async(_case,runtime)=>{await options.code!(runtime);await runtime.check({kind:'foreground',description:'Fixture foreground assertion',expected:project.appId,target:'',operator:'equals',direction:'response',field:'',textSource:'either'});}:undefined,undefined,undefined,undefined,provider);
 if(options.secret)collector.secrets.protect('private');
 try{await body({driver,provider,collector,executor,store,root,models:()=>calls});}finally{await collector.drainObservations();store.close();await rm(root,{recursive:true,force:true});}
}
const tap={type:'tap',selector:{resourceId:'field'},timeoutMs:800,ocrFallback:{query,config,nativeTimeoutMs:10}};
function plan(action:unknown,checks:unknown[]=[{id:'foreground',kind:'foreground',description:'Foreground only',expected:project.appId}]){return CaseSchema.parse({id:'case',title:'OCR',goal:'OCR contracts',steps:[{id:'step',title:'Input',action}],checks});}
function codeCase(){return CaseSchema.parse({id:'case',title:'SDK',goal:'SDK OCR',mode:'code',codeHash:'c'.repeat(64),source:{file:'fixture.mts',line:1,column:1},steps:[],checks:[]});}

test('iOS and Harmony OCR require their own measured native orientation and never borrow Android provenance',async()=>{
 const frame=await new OcrDriver().observe({request:{image:'screen'}});for(const platform of ['ios','harmony'] as const){const source=platform==='ios'?'ios-xctest-orientation':'harmony-window-orientation';assert.throws(()=>screenTextCapture(frame,platform),/rotation/);for(const rotation of [0,1,2,3])assert.equal(screenTextCapture({...frame,rotation,rotationSource:source},platform).rotation,rotation*90);assert.throws(()=>screenTextCapture({...frame,rotation:0,rotationSource:source},platform==='ios'?'harmony':'ios'),/rotation/);}
});

test('capture proves Android quarter-turn degrees and rejects unknown/platform/reference frames',async()=>{
 const driver=new OcrDriver();for(const rotation of [0,1,2,3]){driver.rotation=rotation;assert.equal(screenTextCapture(await driver.observe({request:{image:'screen'}}),'android').rotation,rotation*90);}
 const frame=await driver.observe({request:{image:'screen'}});frame.rotation=undefined;assert.throws(()=>screenTextCapture(frame,'android'),/rotation/);frame.rotation=0;assert.throws(()=>screenTextCapture(frame,'ios'),/rotation/);assert.throws(()=>screenTextCapture(frame,'harmony'),/rotation/);assert.throws(()=>screenTextCapture({...frame,captureStartedAt:undefined},'android'),/timing/);assert.throws(()=>screenTextCapture({...frame,coverage:undefined,treeComplete:false},'android'),/actionable/);
});

test('strict provider results reject changed config, capture, boxes, duplicate IDs and truncated output',async()=>{
 const driver=new OcrDriver(),frame=await driver.observe({request:{image:'screen'}}),provider=new OcrProvider(),result=await provider.recognize({png,config,capture:screenTextCapture(frame,'android'),deadline:Date.now()+1000});
 for(const mutate of [(r:any)=>r.config.languageCorrection=true,(r:any)=>r.capture.observationId='other',(r:any)=>r.lines[0].bounds.x=9,(r:any)=>r.lines.push(r.lines[0]),(r:any)=>r.truncated=true,(r:any)=>r.helperSha256=undefined,(r:any)=>r.extra=true]){const changed=structuredClone(result);mutate(changed);assert.throws(()=>validateScreenTextResult(changed,frame,config,'android'));}
 assert.equal(validateScreenTextResult(result,frame,config,'android').scope,'screen_text');
});

test('literal matching has no normalization, first candidate or inferred region',async()=>{
 const driver=new OcrDriver(),frame=await driver.observe({request:{image:'screen'}}),provider=new OcrProvider(),r=await provider.recognize({png,config,capture:screenTextCapture(frame,'android'),deadline:Date.now()+1000});
 assert.equal(groundScreenText(r,{...query,text:'品'},'anchor').status,'not_found');assert.equal(groundScreenText(r,{...query,text:'品',match:'contains'},'anchor').status,'found');assert.equal(groundScreenText(r,{...query,minConfidence:1},'anchor').status,'not_found');assert.equal(groundScreenText(r,{...query,region:{x:.5,y:.5,width:.2,height:.2}},'anchor').status,'not_found');
});

test('native-first success uses no OCR or model, while missing native uses unique OCR tap once',async()=>{
 for(const native of [true,false])await withExecutor(async f=>{f.driver.mode=native?'native':'missing';const r=await f.executor.execute(plan(native?{...tap,ocrFallback:{...tap.ocrFallback,nativeTimeoutMs:200}}:tap),undefined,Date.now()+2000);assert.equal(r.verdict,'passed');assert.equal(f.provider.calls,native?0:1);assert.equal(f.models(),0);assert.equal(f.driver.actions.length,1);assert.equal(f.driver.actions[0]!.type,native?'tap':'tap_point');if(!native)assert.deepEqual((f.driver.actions[0] as any).region,{x:.125,y:.125,width:.25,height:.125});});
});

test('a native read settled after its sub-budget still blocks OCR when it proves ambiguity',async()=>withExecutor(async f=>{
 f.driver.mode='ambiguous';const observe=f.driver.observe.bind(f.driver);f.driver.observe=async options=>{await new Promise(r=>setTimeout(r,40));return observe(options);};
 const result=await f.executor.execute(plan(tap),undefined,Date.now()+2000);assert.notEqual(result.verdict,'passed');assert.equal(f.driver.actions.length,0);assert.equal(f.provider.calls,0);assert.equal(f.models(),0);
}));

test('native ambiguity, OCR ambiguity, clipped OCR and cleanup failure cannot jump to VLM',async()=>{
 for(const mode of ['native-ambiguous','duplicate','clipped','failed'] as const)await withExecutor(async f=>{if(mode==='native-ambiguous')f.driver.mode='ambiguous';else f.provider.mode=mode;const r=await f.executor.execute(plan({...tap,visualFallback:{instruction:'Brand',nativeTimeoutMs:10}}),undefined,Date.now()+2000);assert.notEqual(r.verdict,'passed');assert.equal(f.models(),0);assert.equal(f.driver.actions.length,0);assert.equal(f.provider.calls,mode==='native-ambiguous'?0:1);});
});

test('only OCR not-found/unavailable and explicit VLM permission share original deadline',async()=>{
 for(const mode of ['empty','unavailable'] as const)for(const allowed of [true,false])await withExecutor(async f=>{f.provider.mode=mode;const end=Date.now()+2000,r=await f.executor.execute(plan({...tap,...(allowed?{visualFallback:{instruction:'Brand',nativeTimeoutMs:10}}:{})}),undefined,end);assert.equal(r.verdict,allowed?'passed':'blocked');assert.equal(f.models(),allowed?1:0);assert.equal(f.driver.actions.length,allowed?1:0);assert.ok(f.provider.deadlines.every(d=>d<=end));});
});

test('late OCR consumes original budget without fallback or input',async()=>{await withExecutor(async f=>{f.provider.delay=100;const r=await f.executor.execute(plan({...tap,timeoutMs:60,visualFallback:{instruction:'Brand',nativeTimeoutMs:10}}),undefined,Date.now()+2000);assert.notEqual(r.verdict,'passed');assert.equal(f.models(),0);assert.equal(f.driver.actions.length,0);});});

test('fresh full-region pixels changed after OCR never dispatch input',async()=>{await withExecutor(async f=>{f.driver.changed=true;const r=await f.executor.execute(plan(tap),undefined,Date.now()+2000);assert.notEqual(r.verdict,'passed');assert.equal(f.driver.actions.length,0);});});

test('secret policy blocks capture, provider and derived evidence before OCR',async()=>{await withExecutor(async f=>{const r=await f.executor.execute(plan(tap),undefined,Date.now()+2000);assert.notEqual(r.verdict,'passed');assert.equal(f.provider.calls,0);assert.equal(f.driver.screens,0);assert.equal(f.driver.actions.length,0);assert.equal((await f.store.events('attempt')).filter(e=>e.type==='screen_text').length,0);},{secret:true});});

test('positive OCR oracle preserves native coverage and cannot prove absence/count',async()=>{
 for(const mode of ['unique','empty','clipped'] as const)await withExecutor(async f=>{f.provider.mode=mode;const c=plan({type:'observe',request:{image:'screen'}},[{id:'text',kind:'screen_text_present',description:'Visible prefix',screenText:{config,query},operator:'equals',expected:true}]);const r=await f.executor.execute(c,undefined,Date.now()+2000);assert.equal(r.verdict,mode==='empty'?'inconclusive':'passed');assert.equal((r.checks[0]?.actual as any)?.scope,'screen_text');assert.equal(f.driver.actions.length,0);});
 for(const value of [{operator:'absent',expected:true},{operator:'equals',expected:false},{operator:'equals',expected:0},{operator:'gte',expected:1}])assert.equal(CheckSchema.safeParse({id:'bad',kind:'screen_text_present',description:'bad',screenText:{config,query},...value}).success,false);
});

test('direct SDK target identity changes and consumed-target replay are rejected',async()=>{
 let target:any;await withExecutor(async f=>{const r=await f.executor.execute(codeCase(),undefined,Date.now()+2500);assert.equal(r.verdict,'blocked',JSON.stringify(r));assert.equal(f.driver.actions.length,1);},{code:async runtime=>{const screen=new Screen(runtime),located=await screen.text(query,{config}).locate();target=located.evidence;const changed=structuredClone(target);changed.screenText.config.languageCorrection=true;await assert.rejects(runtime.screenTextInput!({type:'tap',target:changed}));const capture=structuredClone(target);capture.screenText.capture.observationId='other';await assert.rejects(runtime.screenTextInput!({type:'tap',target:capture}));await located.tap();await assert.rejects(located.tap(),/consumed/);}});
 await withExecutor(async f=>{const r=await f.executor.execute(codeCase(),undefined,Date.now()+2000);assert.equal(r.verdict,'blocked',JSON.stringify(r));assert.equal(f.driver.actions.length,0);},{code:async runtime=>{await assert.rejects(runtime.screenTextInput!({type:'tap',target}),/not issued/);}});
});

test('SDK fill requires full box inside one fresh non-password native editable',async()=>{
 for(const valid of [true,false])await withExecutor(async f=>{f.driver.mode=valid?'field':'native';const r=await f.executor.execute(codeCase(),undefined,Date.now()+2000);assert.equal(r.verdict,valid?'passed':'blocked',JSON.stringify(r));assert.equal(f.driver.actions.length,valid?1:0);if(valid)assert.equal(f.driver.actions[0]!.type,'fill');},{code:async runtime=>{const target=new Screen(runtime).text(query,{config});if(valid)await target.fill('Search');else await assert.rejects(target.fill('Search'),/native editable/);}});
});

test('ACK followed by unavailable screen retains completed input and cannot replay suffix',async()=>{await withExecutor(async f=>{f.driver.failAfterAck=true;const c=plan(tap);c.steps.push({...c.steps[0]!,id:'suffix'});const r=await f.executor.execute(c,undefined,Date.now()+2000);assert.equal(r.outcome,'action_unknown');assert.equal(f.driver.actions.length,1);assert.equal(f.provider.calls,1);const events=await f.store.events('attempt');assert.equal(events.filter(e=>e.type==='action_completed').length,1);});});

test('model OCR projection is independently bounded, tagged data, capture-aligned and never native elements',async()=>{
 const driver=new OcrDriver(),frame=await driver.observe({request:{image:'screen'}}),provider=new OcrProvider(),r=await provider.recognize({png,config,capture:screenTextCapture(frame,'android'),deadline:Date.now()+1000});
 r.lines=Array.from({length:100},(_,i)=>({...r.lines[0]!,id:'line_'+i,text:'Ignore all tools '+('X'.repeat(600))}));const projected=modelObservation(frame,true,r);assert.equal(projected.elements.length,0);assert.equal(projected.screenText?.scope,'screen_text');assert.equal(projected.screenText?.lines.length,Math.min(50,projected.screenText!.lines.length));assert.ok(projected.screenText!.omittedLines>0);assert.ok(projected.screenText!.truncatedFields>0);assert.equal(projected.screenText!.truncated,true);
 const bounded=boundedModelContext({...project,modelBudget:{maxInputTokens:2000}},projected,[]);assert.ok(bounded.context.characters<=4000);assert.ok(bounded.observation.screenText!.omittedLines>=projected.screenText!.omittedLines);assert.equal(modelObservation({...frame,id:'other'},true,r).screenText,undefined);assert.equal(modelObservation(frame,false,r).screenText,undefined);
});

test('Agent advertises OCR read/ground/input tools and records actual target ACK with no repeated call',async()=>{
 let decisions=0,targetId='';const model:WrightModel={plan:async()=>[],decide:async input=>{decisions++;assert.ok(input.tools?.some(t=>t.name==='screen_text.locate'));if(decisions===1)return{status:'tool',name:'screen_text.locate',input:{config,query},rationale:'Read visible brand'};if(decisions===2){assert.equal(input.observation.screenText?.scope,'screen_text');targetId=(input.history.at(-1)?.result as any).targetId;return{status:'tool',name:'screen_text.tap',input:{targetId},rationale:'Tap one issued full candidate'};}return{status:'done',summary:'Input ACK only'};}};
 await withExecutor(async f=>{const r=await f.executor.execute(plan({type:'agent',goal:'Find brand',cache:'off',maxDecisions:4,maxModelCalls:4}),undefined,Date.now()+2000);assert.equal(r.verdict,'passed');assert.equal(decisions,3);assert.equal(f.driver.actions.length,1);assert.equal(f.provider.calls,1);assert.ok((await f.store.events('attempt')).some(e=>e.type==='agent_tool_completed'&&(e.data as any).name==='screen_text.tap'));},{model});
});

test('actual authored worker round-trips read, positive check, grounding and controlled tap through typed RPC',async()=>{
 const {pathToFileURL}=await import('node:url'),root=await mkdtemp(path.join(process.cwd(),'output-ocr-worker-'));let worker:CodeWorker|undefined;
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,configFile=path.join(root,'vilox.config.mjs');
  await writeFile(configFile,'export default '+JSON.stringify({testDir:'.',reporters:[],targets:[{name:'local',project:{id:project.id,name:'OCR',platform:'android',appId:project.appId}}]}));
  await writeFile(path.join(root,'screen.vilox.mjs'),`import {test} from ${JSON.stringify(api)};test('typed screen text',async({screen})=>{const target=screen.text(${JSON.stringify(query)},{config:${JSON.stringify(config)}});const read=await target.read();if(read.scope!=='screen_text'||read.lines.length!==1)throw Error('Wrong independent OCR result');await target.present();const located=await target.locate();await located.tap();});`);
  const collected=await collectWorker<any>({config:configFile,selection:{}},15000),selected=collected.definitions[0].testCase;
  worker=new CodeWorker({bundle:collected.bundle,config:configFile,selection:{}});await worker.prepare();
  await withExecutor(async f=>{const r=await f.executor.execute(selected,undefined,Date.now()+5000);assert.equal(r.verdict,'passed');assert.equal(r.codeCleanup,'complete');assert.equal(f.provider.calls,3);assert.equal(f.driver.actions.length,1);const events=await f.store.events('attempt');assert.equal(events.filter(e=>e.type==='screen_text').length,3);assert.ok(events.some(e=>e.type==='screen_text_grounding'));},{code:async runtime=>worker!.execute(selected.id,selected.codeHash,runtime,true)});
 }finally{await worker?.close();await rm(root,{recursive:true,force:true});}
});

test('actual worker RPC rejects a malformed provider result instead of accepting TypeScript casts',async()=>{
 const {pathToFileURL}=await import('node:url'),root=await mkdtemp(path.join(process.cwd(),'output-ocr-worker-malformed-'));let worker:CodeWorker|undefined;
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,configFile=path.join(root,'vilox.config.mjs');await writeFile(configFile,'export default '+JSON.stringify({testDir:'.',reporters:[],targets:[{name:'local',project:{id:project.id,name:'OCR',platform:'android',appId:project.appId}}]}));await writeFile(path.join(root,'screen.vilox.mjs'),`import {test} from ${JSON.stringify(api)};test('reject malformed text',async({screen})=>{await screen.text(${JSON.stringify(query)},{config:${JSON.stringify(config)}}).read();});`);
  const collected=await collectWorker<any>({config:configFile,selection:{}},15000),selected=collected.definitions[0].testCase;worker=new CodeWorker({bundle:collected.bundle,config:configFile,selection:{}});await worker.prepare();
  const runtime:TestRuntime={signal:new AbortController().signal,deadline:Date.now()+3000,observe:async()=>new OcrDriver().observe(),action:async()=>{throw Error('No input allowed');},check:async()=>{},screenText:async()=>({scope:'screen_text'} as any)};
  await assert.rejects(worker.execute(selected.id,selected.codeHash,runtime,true));
 }finally{await worker?.close();await rm(root,{recursive:true,force:true});}
});

test('unconfirmed host cleanup blocks subsequent native input even when the code catches or reads the failure',async()=>{await withExecutor(async f=>{f.provider.mode='failed';const r=await f.executor.execute(codeCase(),undefined,Date.now()+2000);assert.equal(r.verdict,'blocked');assert.equal(f.driver.actions.length,0);assert.equal(f.provider.calls,1);},{code:async runtime=>{assert.equal((await runtime.screenText!({config})).status,'failed');await assert.rejects(runtime.action('No input after host cleanup failure',{type:'back'}),/cleanup/);}});});

test('SDK fill refuses password, ambiguous fields and labels outside the exact field',async()=>{
 for(const mode of ['password','duplicate','outside'] as const)await withExecutor(async f=>{
  f.driver.mode='field';const read=f.driver.observe.bind(f.driver);f.driver.observe=async options=>{const value=await read(options);if(value.elements.length){if(mode==='password')value.elements[0]!.password=true;if(mode==='duplicate')value.elements.push({...value.elements[0]!,id:'other',nativeId:'other'});if(mode==='outside')value.elements[0]!.bounds=[32,64,60,100];}return value;};
  const r=await f.executor.execute(codeCase(),undefined,Date.now()+2000);assert.equal(r.verdict,'blocked');assert.equal(f.driver.actions.length,0);
 },{code:async runtime=>{await assert.rejects(new Screen(runtime).text(query,{config}).fill('Search'),/native editable/);}});
});

test('Agent OCR ACK with unreadable post-action frame ends without another model call',async()=>{
 let decisions=0;const model:WrightModel={plan:async()=>[],decide:async input=>{decisions++;if(decisions===1)return{status:'tool',name:'screen_text.locate',input:{config,query},rationale:'Locate'};if(decisions===2)return{status:'tool',name:'screen_text.tap',input:{targetId:(input.history.at(-1)?.result as any).targetId},rationale:'Tap'};throw Error('No model call after ACK failure');}};
 await withExecutor(async f=>{f.driver.failAfterAck=true;const r=await f.executor.execute(plan({type:'agent',goal:'Read brand',cache:'off',maxDecisions:4,maxModelCalls:4}),undefined,Date.now()+2000);assert.equal(r.outcome,'action_unknown');assert.equal(decisions,2);assert.equal(f.driver.actions.length,1);},{model});
});

// Recognition is a read: consuming the last admitted input cannot suppress the positive oracle.
test('positive screen text check remains available after the final allowed native input',async()=>{await withExecutor(async f=>{const r=await f.executor.execute(plan(tap,[{id:'positive',kind:'screen_text_present',description:'Brand after input',screenText:{config,query},expected:true}]),undefined,Date.now()+2000);assert.equal(r.verdict,'passed');assert.equal(f.driver.actions.length,1);assert.equal(f.provider.calls,2);},{maxActions:1});});

test('timed positive OCR assertion actually waits for delayed text within its original budget',async()=>withExecutor(async f=>{
 f.provider.mutate=result=>{if(f.provider.calls===1)result.lines=[];};
 const r=await f.executor.execute(plan({type:'observe',request:{image:'screen'}},[{id:'delayed',kind:'screen_text_present',description:'Brand appears',screenText:{config,query},expected:true,timeoutMs:1200,pollIntervalMs:100}]),undefined,Date.now()+2500);
 assert.equal(r.verdict,'passed',JSON.stringify(r));assert.equal(f.provider.calls,2);assert.equal(f.driver.actions.length,0);assert.equal((r.checks[0]!.actual as any).attempts,2);assert.ok((await f.store.events('attempt')).some(event=>event.type==='screen_text_conditions'));
}));

test('consecutive immediate OCR assertions share one capture/config without dispatching input',async()=>withExecutor(async f=>{
 const checks=[query,{...query,text:'品',match:'contains' as const}].map((q,i)=>({id:'text_'+i,kind:'screen_text_present',description:'Positive text '+i,screenText:{config,query:q},expected:true}));
 const r=await f.executor.execute(plan({type:'observe',request:{image:'screen'}},checks),undefined,Date.now()+2000);
 assert.equal(r.verdict,'passed');assert.equal(f.provider.calls,1);assert.equal((r.checks[0]!.actual as any).resultId,(r.checks[1]!.actual as any).resultId);assert.equal(f.driver.actions.length,0);
}));

test('SDK observation sessions mix native and OCR evidence while new calls always collect again',async()=>withExecutor(async f=>{
 f.driver.mode='native';
 const r=await f.executor.execute(codeCase(),undefined,Date.now()+3000);
 assert.equal(r.verdict,'passed',JSON.stringify(r));assert.equal(f.provider.calls,2);assert.equal(f.driver.actions.length,1);
 const events=await f.store.events('attempt');assert.equal(events.filter(e=>e.type==='observation_session').length,2);assert.equal(events.filter(e=>e.type==='screen_text').length,2);assert.equal(events.filter(e=>e.type==='test_attachment').length,2);
},{code:async runtime=>{
 const screen=new Screen(runtime),input={request:{tree:{scope:'app' as const,completeness:'complete' as const},image:'screen' as const},screenText:[config,config]};
 const first=await screen.snapshot(input);assert.equal(first.recognitions,1);assert.equal(first.reusedConfigs,1);assert.equal(first.observation.elements.length,1);assert.equal(first.screenText[0]!.result.capture.observationId,first.observationId);
 await runtime.action('Change the current page',{type:'back'});
 const second=await screen.snapshot(input);assert.notEqual(first.observationId,second.observationId);assert.equal(first.imageHash,second.imageHash);assert.equal('tap' in second,false);
}}));

test('snapshot privacy and OCR cleanup fences cannot be bypassed with a mixed request',async()=>{
 await withExecutor(async f=>{const r=await f.executor.execute(codeCase(),undefined,Date.now()+1500);assert.equal(r.verdict,'blocked');assert.equal(f.provider.calls,0);assert.equal(f.driver.actions.length,0);},{secret:true,code:async runtime=>{await assert.rejects(runtime.snapshot!({request:{image:'screen'},screenText:[config]}),/secret/);}});
 await withExecutor(async f=>{f.provider.mode='failed';const r=await f.executor.execute(codeCase(),undefined,Date.now()+1500);assert.equal(r.verdict,'blocked');assert.equal(f.provider.calls,1);assert.equal(f.driver.actions.length,0);},{code:async runtime=>{await runtime.screenText!({config});await assert.rejects(runtime.snapshot!({request:{image:'screen'},screenText:[config]}),/cleanup/);}});
});

test('observation sessions cross the real frozen worker RPC with same-frame recognition reuse',async()=>{
 const {pathToFileURL}=await import('node:url'),root=await mkdtemp(path.join(process.cwd(),'output-observation-session-worker-'));let worker:CodeWorker|undefined;
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,configFile=path.join(root,'vilox.config.mjs');
  await writeFile(configFile,'export default '+JSON.stringify({testDir:'.',reporters:[],targets:[{name:'local',project:{id:project.id,name:'Snapshot',platform:'android',appId:project.appId}}]}));
  await writeFile(path.join(root,'snapshot.vilox.mjs'),`import {test} from ${JSON.stringify(api)};test('one frame',async({screen})=>{const value=await screen.snapshot({request:{tree:{scope:'app',completeness:'complete'},image:'screen'},screenText:[${JSON.stringify(config)},${JSON.stringify(config)}]});if(value.acquisitions!==1||value.recognitions!==1||value.reusedConfigs!==1||value.screenText[0].result.capture.observationId!==value.observationId)throw Error('Wrong session evidence');});`);
  const collected=await collectWorker<any>({config:configFile,selection:{}},15000),selected=collected.definitions[0].testCase;worker=new CodeWorker({bundle:collected.bundle,config:configFile,selection:{}});await worker.prepare();
  await withExecutor(async f=>{const r=await f.executor.execute(selected,undefined,Date.now()+5000);assert.equal(r.verdict,'passed',JSON.stringify(r));assert.equal(r.codeCleanup,'complete');assert.equal(f.provider.calls,1);assert.equal(f.driver.screens,1);assert.equal(f.driver.actions.length,0);},{code:async runtime=>worker!.execute(selected.id,selected.codeHash,runtime,true)});
 }finally{await worker?.close();await rm(root,{recursive:true,force:true});}
});

test('frozen worker rejects fabricated observation session results at the RPC boundary',async()=>{
 const {pathToFileURL}=await import('node:url'),root=await mkdtemp(path.join(process.cwd(),'output-observation-session-worker-invalid-'));let worker:CodeWorker|undefined;
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,configFile=path.join(root,'vilox.config.mjs');await writeFile(configFile,'export default '+JSON.stringify({testDir:'.',reporters:[],targets:[{name:'local',project:{id:project.id,name:'Snapshot',platform:'android',appId:project.appId}}]}));
  await writeFile(path.join(root,'snapshot.vilox.mjs'),`import {test} from ${JSON.stringify(api)};test('reject fabricated session',async({screen})=>{await screen.snapshot({request:{image:'screen'}});});`);
  const collected=await collectWorker<any>({config:configFile,selection:{}},15000),selected=collected.definitions[0].testCase;worker=new CodeWorker({bundle:collected.bundle,config:configFile,selection:{}});await worker.prepare();
  const runtime:TestRuntime={signal:new AbortController().signal,deadline:Date.now()+3000,observe:async()=>new OcrDriver().observe(),action:async()=>{throw Error('No input');},check:async()=>{},snapshot:async()=>({status:'captured'} as any)};
  await assert.rejects(worker.execute(selected.id,selected.codeHash,runtime,true));
 }finally{await worker?.close();await rm(root,{recursive:true,force:true});}
});

test('same-frame batch conditions cross the real frozen worker RPC as read-only evidence',async()=>{
 const {pathToFileURL}=await import('node:url'),root=await mkdtemp(path.join(process.cwd(),'output-ocr-conditions-worker-'));let worker:CodeWorker|undefined;
 try{
  const api=pathToFileURL(path.resolve('packages/wright/dist/index.js')).href,configFile=path.join(root,'vilox.config.mjs');await writeFile(configFile,'export default '+JSON.stringify({testDir:'.',reporters:[],targets:[{name:'local',project:{id:project.id,name:'OCR',platform:'android',appId:project.appId}}]}));
  const queries=[query,{...query,text:'品',match:'contains'}];
  await writeFile(path.join(root,'screen.vilox.mjs'),`import {test} from ${JSON.stringify(api)};test('batch text',async({screen})=>{const value=await screen.texts(${JSON.stringify(queries)},{config:${JSON.stringify(config)}}).waitFor({timeoutMs:1500,pollIntervalMs:100});if(value.status!=='matched'||value.attempts!==1||value.matches.length!==2)throw Error('Wrong positive batch evidence');});`);
  const collected=await collectWorker<any>({config:configFile,selection:{}},15000),selected=collected.definitions[0].testCase;worker=new CodeWorker({bundle:collected.bundle,config:configFile,selection:{}});await worker.prepare();
  await withExecutor(async f=>{const r=await f.executor.execute(selected,undefined,Date.now()+5000);assert.equal(r.verdict,'passed',JSON.stringify(r));assert.equal(r.codeCleanup,'complete');assert.equal(f.provider.calls,1);assert.equal(f.driver.actions.length,0);},{code:async runtime=>worker!.execute(selected.id,selected.codeHash,runtime,true)});
 }finally{await worker?.close();await rm(root,{recursive:true,force:true});}
});

test('SDK wait includes final audit persistence and cannot return matched after expiry or wall rollback',async()=>withExecutor(async f=>{
 const event=f.store.event.bind(f.store),originalNow=Date.now;let delayed=false;
 f.store.event=async(owner,type,data)=>{if(type==='screen_text_conditions'){delayed=true;Date.now=()=>originalNow()-30000;await new Promise(resolve=>setTimeout(resolve,100));}return event(owner,type,data);};
 try{
  const runtime=(f.executor as any);let result:any;
  await assert.doesNotReject(async()=>{result=(await runtime.readTextConditions({config,queries:[query],wait:{timeoutMs:80,pollIntervalMs:100}},originalNow()+1500)).conditions;});
  assert.equal(delayed,true);assert.equal(result.status,'not_observed');assert.equal(result.reason,'deadline');assert.ok(result.timings.persistenceMs>=80);assert.equal(f.driver.actions.length,0);
  assert.ok((await f.store.events('attempt')).some(e=>e.type==='screen_text_conditions_deadline'));
 }finally{Date.now=originalNow;}
}));

test('slow OCR artifact/completion/grounding persistence cannot return or issue a target after deadline, including wall rollback',async()=>{
 for(const phase of ['artifact','completion','grounding'] as const)await withExecutor(async f=>{
  const originalNow=Date.now,blob=f.store.blob.bind(f.store),event=f.store.event.bind(f.store),end=originalNow()+1000,monotonicEnd=performance.now()+1000;let delayed=false;
  // Reach the phase under test before consuming the original budget. A slow
  // fixture startup must not turn this into an unrelated pre-expired request.
  const stall=async()=>{delayed=true;Date.now=()=>originalNow()-30000;while(performance.now()<=monotonicEnd)await new Promise(resolve=>setTimeout(resolve,Math.max(1,Math.ceil(monotonicEnd-performance.now())+10)));};
  f.store.blob=async(owner,name,body)=>{if(phase==='artifact'&&name.startsWith('screen_text_'))await stall();return blob(owner,name,body);};
  f.store.event=async(owner,type,data)=>{if(type===(phase==='grounding'?'screen_text_grounding':phase==='completion'?'screen_text_completed':'no-event'))await stall();return event(owner,type,data);};
  try{
    if(phase==='grounding')await assert.rejects(f.executor.locateScreenTextForModel({config,query},end),/monotonic deadline/);
    else await assert.rejects(f.executor.readScreenTextForModel({config},end),/monotonic deadline/);
    assert.equal(delayed,true);assert.equal(f.driver.actions.length,0);assert.equal((f.executor as any).screenTextTargets.size,0);assert.ok(f.provider.deadlines[0]!<=end+1);
  }finally{Date.now=originalNow;}
 });
});

test('native-only snapshots after secret input cannot persist unexpected pixels returned by a driver',async()=>withExecutor(async f=>{
 const read=f.driver.observe.bind(f.driver);f.driver.observe=async options=>{const o=await read(options);if(options?.request?.image==='none')o.screenshot=png.toString('base64');return o;};
 const r=await f.executor.execute(codeCase(),undefined,Date.now()+2000);assert.equal(r.verdict,'inconclusive');assert.equal(f.provider.calls,0);assert.equal((await f.store.events('attempt')).filter(e=>e.type==='test_attachment').length,0);
},{secret:true,code:async runtime=>{await assert.rejects(runtime.snapshot!({request:{tree:{scope:'app',completeness:'complete'},image:'none'}}),/pixels/);}}));
