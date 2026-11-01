import test from "node:test";
import assert from "node:assert/strict";
import {expect} from "../dist/index.js";
import {nativeHost} from "./native-host.mjs";
const revision="a".repeat(64);
const registration={mockId:"dynamic",bindingId:"binding",version:"2",rulesHash:revision,ruleRevision:"revision"};
const rule={id:"dynamic-rule",action:"mock",host:"example.test",path:"/events",status:200,body:"{}"};
const facts={bindingId:"binding",readAt:new Date().toISOString(),requests:[],count:0,complete:false};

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

test("network waits and assertions send matchers and exact zero to Engine without scanning flow history",async()=>{
 await nativeHost(async(context,calls)=>{
  const handle=context.net.request({host:"example.test",path:"/events",query:{source:"app"}},"observed-event");
  const result=await handle.wait({times:0,timeoutMs:0});assert.equal(result.complete,false);
  const check=await expect(handle).toHaveBeenCalledWith({headers:{"x-test":"value"},query:{id:"chosen"},body:{fields:{"event.id":"chosen"}}},{times:1,timeoutMs:10});
  assert.equal(check.status,"fail","incomplete facts must retain the Engine verdict");
  await expect(handle).toHaveBeenCalled({timeoutMs:0});
  assert.equal(calls.length,3);assert.ok(calls.every(c=>c.operation==="net.request"));
  assert.deepEqual(calls[0].params,{match:{host:"example.test",path:"/events",query:{source:"app"}},times:0,timeoutMs:0});
  assert.equal(calls[1].params.obligationId,"observed-event");assert.equal(calls[1].params.times,1);
  assert.deepEqual(calls[1].params.match.query,{source:"app",id:"chosen"});
  assert.equal(Object.hasOwn(calls[2].params,"times"),false,"default means at least one, explicit times means exact");
 },request=>({...facts,...(request.params.obligationId?{check:{checkId:"check",obligationId:request.params.obligationId,source:"network",status:"fail",evidenceRefs:[]}}:{})}));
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
