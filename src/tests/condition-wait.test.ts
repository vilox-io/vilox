import test from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {stripTypeScriptTypes} from 'node:module';
import {ConditionWait,ConditionWaitSummarySchema,conditionWaitSummary,waitForLocatorState,type ConditionDeadline} from '@vilox/wright';
import {executionTimings} from '../report-trace.js';
import {AssertionDeadline} from '../../packages/wright/dist/budget.js';

function clock(limit=1000){
 let elapsed=0;const delays:number[]=[];
 const budget:ConditionDeadline={deadline:1700000000000+limit,budgetMs:limit,get elapsedMs(){return elapsed;},get remainingMs(){return Math.max(0,limit-elapsed);},get expired(){return elapsed>=limit;},accepts:()=>elapsed<=limit};
 return{budget,delays,advance:(ms:number)=>{elapsed+=ms;},sleep:async(ms:number)=>{delays.push(ms);elapsed+=ms;}};
}
test('assertion admission honors its original absolute deadline as well as monotonic elapsed time',()=>{
 const original=Date.now;let wall=original();Date.now=()=>wall;
 try{const budget=new AssertionDeadline(100,wall+50);assert.equal(budget.budgetMs,50);wall+=50;assert.equal(budget.remainingMs,0);assert.equal(budget.expired,true);wall++;assert.equal(budget.accepts(),false);}
 finally{Date.now=original;}
});
test('ready conditions return from the first sample without an initial delay',async()=>{
 const c=clock(),wait=new ConditionWait(c.budget,{source:'native',intervalMs:100},c.sleep);
 const value=await wait.run(async()=>{c.advance(7);return{state:'matched',value:'current observation'};});
 assert.equal(value.reason,'matched');assert.equal(value.summary.attempts,1);assert.equal(value.summary.samplingMs,7);assert.equal(value.summary.waitingMs,0);assert.deepEqual(c.delays,[]);assert.ok(ConditionWaitSummarySchema.safeParse(value.summary).success);
 c.advance(500);assert.deepEqual(wait.summary(),value.summary,'Evidence timing must not grow while reports are being persisted');
 await assert.rejects(wait.run(async()=>({state:'matched',value:1})),/cannot be restarted/);
});
test('slow capture/recognition consumes the interval instead of receiving another fixed sleep',async()=>{
 const c=clock(),wait=new ConditionWait(c.budget,{source:'ocr',intervalMs:100},c.sleep),starts:number[]=[];
 const value=await wait.run(async({index,deadline})=>{starts.push(c.budget.elapsedMs);assert.equal(deadline,c.budget.deadline);c.advance(140);return{state:index===3?'matched':'pending',value:index};});
 assert.deepEqual(starts,[0,140,280]);assert.deepEqual(c.delays,[]);assert.equal(value.summary.elapsedMs,420);assert.equal(value.summary.waitingMs,0);
});
test('fast samples are rate limited from their starts under the original budget',async()=>{
 const c=clock(),wait=new ConditionWait(c.budget,{source:'pixels',intervalMs:100},c.sleep),starts:number[]=[];
 const value=await wait.run(async({index})=>{starts.push(c.budget.elapsedMs);c.advance(30);return{state:index===3?'matched':'pending',value:index};});
 assert.deepEqual(starts,[0,100,200]);assert.deepEqual(c.delays,[70,70]);assert.equal(value.summary.waitingMs,140);assert.equal(value.summary.samplingMs,90);
});
test('deadline prevents a further read and retains a late match separately from timely failure',async()=>{
 const c=clock(125),wait=new ConditionWait(c.budget,{source:'visual',intervalMs:100},c.sleep);
 const value=await wait.run(async({index})=>{c.advance(30);return{state:index===1?'pending':'matched',value:index===1?'missing':'late positive'};});
 assert.equal(value.reason,'deadline');assert.equal(value.lastTimely,'missing');assert.equal(value.value,'late positive');assert.equal(value.summary.attempts,2);assert.deepEqual(c.delays,[70]);
 const expired=clock(0);let reads=0;const result=await new ConditionWait(expired.budget,{source:'network',intervalMs:100},expired.sleep).run(async()=>{reads++;return{state:'matched',value:true};});
 assert.equal(reads,0);assert.equal(result.reason,'deadline');assert.equal(result.summary.attempts,0);
});
test('one-shot reads, terminal decisions and exact deadline do not start a suffix',async()=>{
 for(const mode of ['once','terminal','boundary'] as const){
  const c=clock(10),wait=new ConditionWait(c.budget,{source:'ocr',intervalMs:100,once:mode==='once'},c.sleep);
  const result=await wait.run(async()=>{c.advance(mode==='boundary'?10:2);return{state:mode==='terminal'?'stop':mode==='boundary'?'matched':'pending',value:'original'};});
  assert.equal(result.reason,mode==='once'?'single_sample':mode==='terminal'?'stopped':'deadline');assert.equal(result.summary.attempts,1);assert.equal(c.delays.length,0);
 }
});
test('source failure is returned unchanged with no retry or fallback',async()=>{
 const c=clock(),wait=new ConditionWait(c.budget,{source:'native',intervalMs:100},c.sleep),original=Object.assign(new Error('USB disconnected'),{code:'HELPER_CONNECTION_CLOSED'});
 await assert.rejects(wait.run(async()=>{c.advance(10);throw original;}),error=>error===original&&conditionWaitSummary(error)?.reason==='failed'&&conditionWaitSummary(error)?.attempts===1);
 assert.equal(wait.summary().attempts,1);assert.equal(wait.summary().reason,'failed');assert.equal(wait.summary().samplingMs,10);assert.deepEqual(c.delays,[]);
});
test('a diagnostic persistence failure retains the native source failure as cause and never resumes sampling',async()=>{
 const source=Error('USB source unavailable'),persistence=Error('Store write failed');let reads=0;
 await assert.rejects(waitForLocatorState(async()=>{reads++;throw source;},{resourceId:'target'},{state:'visible',timeoutMs:1000,appId:'test.app',onWait:async()=>{throw persistence;}}),error=>error instanceof AggregateError&&error.cause===source&&error.errors[0]===source&&error.errors[1]===persistence);
 assert.equal(reads,1);
});
test('cancellation settles the admitted sample before rejecting and does not admit a suffix',async()=>{
 const c=clock(),controller=new AbortController(),wait=new ConditionWait(c.budget,{source:'native',intervalMs:100,signal:controller.signal},c.sleep);let settle!:(value:{state:'pending';value:boolean})=>void,reads=0;
 const pending=wait.run(async()=>{reads++;return new Promise<{state:'pending';value:boolean}>(resolve=>{settle=resolve;});});
 const cancelled=Error('caller cancelled');controller.abort(cancelled);let returned=false;void pending.catch(()=>{returned=true;});await Promise.resolve();assert.equal(returned,false);
 settle({state:'pending',value:true});await assert.rejects(pending,error=>error===cancelled);assert.equal(reads,1);assert.equal(wait.summary().reason,'cancelled');assert.deepEqual(c.delays,[]);
});
test('independent device waits do not serialize on one coordinator or share sampled values',async()=>{
 const first=clock(),second=clock();let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve;});
 const waiting=new ConditionWait(first.budget,{source:'native',intervalMs:100},first.sleep).run(async()=>{await gate;return{state:'matched',value:'device A'};});
 const ready=await new ConditionWait(second.budget,{source:'ocr',intervalMs:100},second.sleep).run(async()=>({state:'matched',value:'device B'}));
 assert.equal(ready.value,'device B');release();assert.equal((await waiting).value,'device A');
});
test('report presentation accepts production summaries, ignores old events and rejects malformed evidence',async()=>{
 const source=stripTypeScriptTypes(await readFile(new URL('../../web/src/wait-diagnostic.ts',import.meta.url),'utf8'));
 const {waitDiagnostic}=await import('data:text/javascript;base64,'+Buffer.from(source).toString('base64'));
 const c=clock(),value=await new ConditionWait(c.budget,{source:'ocr',intervalMs:100},c.sleep).run(async()=>{c.advance(9);return{state:'matched',value:true};});
 const display=waitDiagnostic({data:{polling:value.summary}});assert.equal(display.samplingMs,9);assert.equal(display.waitingMs,0);assert.equal(display.source,'文字识别');
 assert.equal(waitDiagnostic({data:{samples:[]}}),undefined);
 for(const change of [{attempts:-1},{elapsedMs:NaN},{samplingMs:Infinity},{source:'unverified'},{source:'toString'},{reason:'__proto__'},{reason:'passed'},{cadence:'fixed-after-sample'}])assert.equal(waitDiagnostic({data:{polling:{...value.summary,...change}}}),undefined);
 const events=[{id:'condition',ownerId:'fixture',at:new Date().toISOString(),type:'screen_text_conditions',data:{polling:{...value.summary,waitingMs:3,samplingMs:6}}},{id:'legacy',ownerId:'fixture',at:new Date().toISOString(),type:'assertion_samples',data:{samples:[]}}];
 const timings=executionTimings(events);assert.equal(timings.details.find(item=>item.key==='condition_wait:ocr')!.milliseconds,3);assert.equal(timings.overlap,true);assert.equal(timings.details.length,1);
});
