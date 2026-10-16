import test from 'node:test';
import assert from 'node:assert/strict';
import {ScreenTextConditionsRequestSchema,ScreenTextConditionsResultSchema,readScreenTextConditions,screenTextConfigHash,type ScreenTextConditionsRequest,type ScreenTextResult} from '@vilox/wright';
import {BudgetExceededError} from '../../packages/wright/dist/budget.js';
const config={provider:'apple-vision' as const,languages:['en-US'],recognitionLevel:'accurate' as const,revision:3,languageCorrection:false,minimumTextHeight:0};
const query=(text:string)=>({text,match:'exact' as const,minConfidence:.8});
let sequence=0;
function result(texts:string[]):ScreenTextResult{
 const n=++sequence,at=new Date().toISOString();return{protocolVersion:1,resultId:'result_'+n,scope:'screen_text',source:'apple-vision',status:'completed',imageHash:'c'.repeat(64),configHash:screenTextConfigHash(config),config,capture:{deviceId:'fixture-device',appId:'dev.vilox.demo',observationId:'frame_'+n,captureStartedAt:at,captureEndedAt:at,imageSource:'device-screen',rotation:0,logicalGeometry:{width:128,height:256}},pixelWidth:128,pixelHeight:256,helperSha256:'a'.repeat(64),assetsDigest:'b'.repeat(64),host:{platform:'darwin',arch:'arm64',release:'fixture'},engine:{revision:3,hostVersion:'fixture'},lines:texts.map((text,i)=>({id:'line_'+n+'_'+i,text,confidence:.99,geometry:'full',readonlyOnly:false,rawBounds:{x:4,y:8+i*16,width:80,height:8},bounds:{x:4,y:8+i*16,width:80,height:8}})),truncated:false,timings:{totalMs:2,validationMs:0,assetsMs:0,recognitionMs:1,cleanupMs:1},limitations:['visual positive evidence only']};
}
const request:ScreenTextConditionsRequest={config,queries:[query('Alpha'),query('Beta')]};
test('batch positive queries share one exact capture and ready content has no initial sleep',async()=>{
 let reads=0;const value=await readScreenTextConditions({...request,wait:{timeoutMs:1000,pollIntervalMs:100}},{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>{reads++;return{result:result(['Alpha','Beta']),timings:{captureMs:2,recognitionMs:1,cleanupMs:1,persistenceMs:2}};}});
 assert.equal(reads,1);assert.equal(value.status,'matched');assert.equal(value.timings.waitMs,0);assert.equal(value.matches.length,2);assert.equal(value.samples.length,1);assert.ok(value.matches.every(match=>match.lineIds.length===1));assert.equal(value.timings.captureMs,2);
});
test('delayed content repeats bounded reads then returns immediately without resetting deadline',async()=>{
 const deadlines:number[]=[];const value=await readScreenTextConditions({...request,wait:{timeoutMs:1000,pollIntervalMs:100}},{deadline:Date.now()+2000,signal:new AbortController().signal,read:async end=>{deadlines.push(end);return{result:result(deadlines.length===1?['Alpha']:['Alpha','Beta'])};}});
 assert.equal(value.status,'matched');assert.equal(value.attempts,2);assert.ok(value.timings.waitMs>=75);assert.ok(deadlines[1]!<=deadlines[0]!+2);
});
test('conditions from different pages are never unioned and a static missing screen cannot pass',async()=>{
 let reads=0;const value=await readScreenTextConditions({...request,wait:{timeoutMs:260,pollIntervalMs:100}},{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>({result:result(++reads%2?['Alpha']:['Beta'])})});
 assert.equal(value.status,'not_observed');assert.equal(value.reason,'deadline');assert.ok(value.attempts>=2);assert.ok(value.samples.every(sample=>sample.matchedIndexes.length===1));
 const once=await readScreenTextConditions(request,{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>({result:result([])})});assert.equal(once.reason,'single_capture');assert.equal(once.status,'not_observed');
});
test('late matching capture is retained as late evidence and cannot pass',async()=>{
 const value=await readScreenTextConditions({...request,wait:{timeoutMs:5,pollIntervalMs:100}},{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>{await new Promise(resolve=>setTimeout(resolve,20));return{result:result(['Alpha','Beta'])};}});
 assert.equal(value.status,'not_observed');assert.equal(value.reason,'deadline');assert.equal(value.samples[0]!.withinBudget,false);
});
test('failed or unavailable provider ends polling with its original issue',async()=>{
 for(const status of ['failed','unavailable'] as const){let reads=0;const value=await readScreenTextConditions({...request,wait:{timeoutMs:1000,pollIntervalMs:100}},{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>{reads++;const raw=result([]);raw.status=status;raw.issue={code:status==='failed'?'CLEANUP_UNCONFIRMED':'HOST_UNAVAILABLE',stage:status==='failed'?'cleanup':'host',nextAction:'Inspect original owner and close receipt'};return{result:raw};}});assert.equal(value.status,status);assert.equal(reads,1);assert.ok(value.result!.issue);}
});
test('cancellation waits for the original read to settle and never begins another sample',async()=>{
 const controller=new AbortController();let settled=false,reads=0;const task=readScreenTextConditions({...request,wait:{timeoutMs:1000,pollIntervalMs:100}},{deadline:Date.now()+2000,signal:controller.signal,read:async()=>{reads++;await new Promise(resolve=>setTimeout(resolve,20));settled=true;return{result:result([])};}});controller.abort(new Error('cancelled'));
 await assert.rejects(task,/cancelled/);assert.equal(settled,true);assert.equal(reads,1);
});
test('configuration, App/device binding and capture identity cannot change during a wait',async()=>{
 for(const mode of ['config','device','app','same_frame']){let reads=0;let old:ScreenTextResult|undefined;await assert.rejects(readScreenTextConditions({...request,wait:{timeoutMs:1000,pollIntervalMs:100}},{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>{const raw=result(++reads===1?[]:['Alpha','Beta']);if(reads>1){if(mode==='config'){raw.config={...config,languageCorrection:true};raw.configHash=screenTextConfigHash(raw.config);}else if(mode==='device')raw.capture.deviceId='another-device';else if(mode==='app')raw.capture.appId='another-app';else raw.capture=old!.capture;}old=raw;return{result:raw};}}),/configuration changed|new capture/);}
});
test('requests require explicit positive queries and bounded polling; snapshots have bounded summaries',()=>{
 assert.equal(ScreenTextConditionsRequestSchema.safeParse({...request,queries:[]}).success,false);assert.equal(ScreenTextConditionsRequestSchema.safeParse({...request,wait:{timeoutMs:1000}}).success,false);assert.equal(ScreenTextConditionsRequestSchema.safeParse({...request,wait:{timeoutMs:1000,pollIntervalMs:0}}).success,false);
 assert.equal(ScreenTextConditionsResultSchema.safeParse({samples:Array(65).fill({})}).success,false);
});
test('wire summaries reject fabricated matches, changed capture identities and late success',async()=>{
 const value=await readScreenTextConditions(request,{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>({result:result(['Alpha','Beta'])})});
 for(const mutate of [(r:any)=>r.matches[0].lineIds=['not-from-this-frame'],(r:any)=>r.samples[0].observationId='old-frame',(r:any)=>r.samples[0].configHash='d'.repeat(64),(r:any)=>r.samples[0].matchedIndexes=[0],(r:any)=>r.timings.totalMs=r.budgetMs+1,(r:any)=>r.reason='provider_failed']){
  const changed=structuredClone(value);mutate(changed);assert.equal(ScreenTextConditionsResultSchema.safeParse(changed).success,false);
 }
});
test('an attempt without a completed capture is not a discarded sample',async()=>{
 const value=await readScreenTextConditions(request,{deadline:Date.now()+2000,signal:new AbortController().signal,read:async()=>{throw new BudgetExceededError('capture',1);}});
 assert.equal(value.attempts,1);assert.equal(value.samples.length,0);assert.equal(value.omittedSamples,0);assert.equal(value.status,'not_observed');
});
