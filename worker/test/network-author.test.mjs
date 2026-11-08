import test from "node:test";
import assert from "node:assert/strict";
import {expect} from "../dist/index.js";
import {nativeHost} from "./native-host.mjs";
const revision="a".repeat(64);
const registration={mockId:"dynamic",bindingId:"binding",version:"2",rulesHash:revision,ruleRevision:"revision"};
const rule={id:"dynamic-rule",action:"mock",host:"example.test",path:"/events",status:200,body:"{}"};
const facts={bindingId:"binding",readAt:new Date().toISOString(),requests:[],count:0,complete:false};
const recording={recordingId:"record",bindingId:"binding",attemptId:"attempt",state:"recording",startedAt:new Date().toISOString(),afterSeq:0,count:0,evidenceRefs:[]};

test("ending an author context leaves an unstopped recording for Engine cancellation",async()=>{
 await nativeHost(async(context,calls)=>{
  const handle=await context.net.record();assert.equal(handle.recordingId,"record");
 },request=>{assert.equal(request.operation,"net.record.start","cleanup must not wait for streaming responses");return recording});
});

test("network observation forwards independent cursors and explicit zero without hidden defaults",async()=>{
 await nativeHost(async(context,calls)=>{
  const first=await context.net.observe({match:{path:"/events"}});
  const second=await context.net.observe({match:{path:"/events"},afterSeq:first.afterSeq,timeoutMs:0});
  assert.equal(second.afterSeq,18);
  assert.deepEqual(calls[0].params,{match:{path:"/events"}});
  assert.deepEqual(calls[1].params,{match:{path:"/events"},afterSeq:17,timeoutMs:0});
 },request=>{assert.equal(request.operation,"net.observe");return {bindingId:"binding",readAt:new Date().toISOString(),afterSeq:request.params.afterSeq===undefined?17:18,requests:[],complete:true}});
});

test("an explicitly cancelled stop can be explicitly read again without an automatic retry",async()=>{
 let entered,retired;
 const began=new Promise(resolve=>entered=resolve),closed=new Promise(resolve=>retired=resolve);
 let stops=0;
 await nativeHost(async(context,calls)=>{
  const handle=await context.net.record({match:{path:"/stream"}});
  const controller=new AbortController(),reason=new Error("stop cancelled");
  const first=handle.stop({signal:controller.signal});await began;controller.abort(reason);
  await assert.rejects(first,error=>error===reason);await closed;
  assert.equal(stops,1,"cancel must not retry stop");
  const completed=await handle.stop();assert.equal(completed.state,"complete");
  assert.equal(await handle.stop(),completed);assert.equal(stops,2);
 },async(request,req,res)=>{
  if(request.operation==="net.record.start")return recording;
  assert.equal(request.operation,"net.record.stop");stops++;
  if(stops===1){entered();await new Promise(resolve=>res.on("close",()=>{retired();resolve()}));return undefined}
  return {...recording,state:"complete",stoppedAt:new Date().toISOString(),throughSeq:1,archiveEvidenceId:"archive",archiveHash:revision};
 });
});

test("dynamic mocks expose immutable revision ownership, explicit stop and scope cleanup",async()=>{
 let stops=0;
 await nativeHost(async(context,calls)=>{
  const mock=await context.net.mock([rule]);
  assert.equal(mock.rulesHash,revision);assert.equal(mock.ruleRevision,"revision");
  const first=mock.stop();assert.equal(mock.stop(),first);await first;
  await context.net.mock([{...rule,id:"remaining"}]);
  assert.deepEqual(calls.map(c=>c.operation),["net.mock","net.unmock","net.mock"]);
 },request=>{
  if(request.operation==="net.mock")return {...registration,mockId:request.params.rules[0].id};
  if(request.operation==="net.unmock"){stops++;return {bindingId:"binding",version:String(stops+2),rulesHash:revision};}
  throw Error(request.operation);
 });
 assert.equal(stops,2,"context cleanup must remove unclosed registrations");
});

test("live waits keep minimum counts and exact assertions read the stopped recording around the trigger",async()=>{
 let throughSeq=0,closed;
 await nativeHost(async(context,calls)=>{
  const handle=context.net.request({host:"example.test",path:"/events",query:{source:"app"}},"observed-event");
  const result=await handle.wait({times:0,timeoutMs:0});assert.equal(result.complete,false);
  const window=await context.net.record({match:handle.match});
  await context.ui.key("Enter");
  closed=await window.stop();
  const check=await expect(handle).toHaveBeenCalledWith({headers:{"x-test":"value"},query:{id:"chosen"},body:{fields:{"event.id":"chosen"}}},{recordingId:closed.recordingId,times:1});
  assert.equal(check.status,"fail","incomplete facts must retain the Engine verdict");
  await context.ui.key("Enter");
  const original=await handle.wait({recordingId:closed.recordingId});
  assert.equal(original.count,1,"later traffic must not be included in the stopped window");
  assert.deepEqual(original.window,{recordingId:"record",afterSeq:0,throughSeq:1,match:handle.match});
  await expect(handle).toHaveBeenCalled({timeoutMs:0});
  assert.deepEqual(calls.map(call=>call.operation),["net.request","net.record.start","key","net.record.stop","net.request","key","net.request","net.request"]);
  assert.deepEqual(calls[0].params,{match:{host:"example.test",path:"/events",query:{source:"app"}},times:0,timeoutMs:0});
  assert.equal(calls[4].params.obligationId,"observed-event");assert.equal(calls[4].params.times,1);
  assert.equal(calls[4].params.recordingId,"record");assert.equal(Object.hasOwn(calls[4].params,"timeoutMs"),false);
  assert.deepEqual(calls[4].params.match.query,{source:"app",id:"chosen"});
  assert.equal(Object.hasOwn(calls[7].params,"times"),false,"live existence checks do not claim an exact count");
 },request=>{
  if(request.operation==="net.record.start")return recording;
  if(request.operation==="key"){throughSeq++;return {settlement:"settled_ok"};}
  if(request.operation==="net.record.stop")return {...recording,state:"complete",stoppedAt:new Date().toISOString(),throughSeq,count:throughSeq,archiveEvidenceId:"archive",archiveHash:revision};
  assert.equal(request.operation,"net.request");
  return {...facts,...(request.params.recordingId?{count:closed.count,window:{recordingId:closed.recordingId,afterSeq:closed.afterSeq,throughSeq:closed.throughSeq,match:request.params.match}}:{}),...(request.params.obligationId?{check:{checkId:"check",obligationId:request.params.obligationId,source:"network",status:"fail",evidenceRefs:[]}}:{})};
 });
});

test("request and capture cancellation close only their own RPC and admit the next read",async()=>{
 for(const operation of ["net.request","net.capture"]){
  let began,closed;const entered=new Promise(resolve=>began=resolve),retired=new Promise(resolve=>closed=resolve);
  await nativeHost(async(context,calls,runtime)=>{
   const controller=new AbortController();const reason=new Error("caller cancelled wait");
   const read=operation==="net.request"?context.net.request({path:"/pending"}).wait({signal:controller.signal}):context.net.capture({path:"/pending"},{signal:controller.signal,decode:{format:"json"}});
   await entered;controller.abort(reason);await assert.rejects(read,error=>error===reason);await retired;
   assert.equal(runtime.fenced,false);assert.equal(runtime.signal.aborted,false);
   await context.net.request({path:"/next"}).wait({times:0,timeoutMs:0});
   assert.deepEqual(calls.map(c=>c.operation),[operation,"net.request"]);
  },async(request,req,res)=>{
   if(request.params.match.path==="/pending"){began();await new Promise(resolve=>res.on("close",()=>{closed();resolve()}));return undefined;}
   return {...facts,complete:true};
  });
 }
});

test("capture returns original Engine payload and evidence without decoding or rewriting in Worker",async()=>{
 const captured={flow:{flowId:"flow",rulesHash:revision},headers:{"content-type":["application/json"]},query:{id:["a"]},bodyBase64:"eyJuIjoiOTIyMzM3MjAzNjg1NDc3NTgwNyJ9",decoded:{n:"9223372036854775807"},evidenceRefs:["request-evidence"]};
 await nativeHost(async(context,calls)=>{
  assert.deepEqual(await context.net.capture({path:"/one"},{decode:{format:"json"},timeoutMs:20000}),captured);
  assert.equal(calls.length,1);assert.deepEqual(calls[0].params.decode,{format:"json"});
 },()=>captured);
});
