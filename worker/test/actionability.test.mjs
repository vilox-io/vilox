import test from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import { nativeHost, nativeOutcome } from "./native-host.mjs";

test("native actions send exactly one Engine operation and preserve portable selectors and fixed budget",async()=>{
 await nativeHost(async(context,calls)=>{
  const source=context.ui.getByTestId("pane").getByLabel("Input"),target=context.ui.getByTestId("target");
  await source.click();await source.fill("原文 Token=abc");await source.clear();await source.type(" append");await source.check();await source.uncheck();await source.dragTo(target,{durationMs:900,timeoutMs:1500});await source.pinch(1.5,{durationMs:700});
  assert.equal(calls.length,8);assert.ok(calls.every(call=>call.operation==="native.action"));
  assert.deepEqual(calls.map(call=>call.params.action),["tap","type","type","type","setChecked","setChecked","drag","pinch"]);
  assert.deepEqual(calls[0].params.selector,source.selector);assert.equal(calls[0].params.timeoutMs,2000);
  assert.deepEqual(calls.slice(1,4).map(call=>[call.params.text,call.params.replace]),[["原文 Token=abc",true],["",true],[" append",false]]);
  assert.equal(calls[4].params.checked,true);assert.equal(calls[5].params.checked,false);
  assert.deepEqual(calls[6].params.targetSelector,target.selector);assert.equal(calls[6].params.timeoutMs,1500);
  assert.equal(new Set(calls.map(call=>call.params.operationId)).size,8);
 });
});
test("failed readiness and persisted running outcomes are surfaced once with no SDK reads or retry",async()=>{
 for(const extra of [{status:"failed",code:"CAPABILITY_UNAVAILABLE"},{status:"partial",code:"NATIVE_OPERATION_TIMEOUT"},{status:"running"}]){
  await nativeHost(async(context,calls)=>{await assert.rejects(context.ui.getByTestId("target").click(),new RegExp(extra.code||"NATIVE_OPERATION_IN_PROGRESS"));assert.equal(calls.length,1);},request=>nativeOutcome(request,extra));
 }
});
test("uncertain compound result fences every subsequent native operation without replay",async()=>{
 await nativeHost(async(context,calls,state)=>{
  await assert.rejects(context.ui.getByTestId("one").click(),error=>error.code==="NATIVE_EXECUTION_INTERRUPTED"&&error.details.inputRefs[0]==="actual-child");
  assert.equal(state.fenced,true);await assert.rejects(context.ui.getByTestId("two").fill("next"),/INPUT_FENCED/);assert.equal(calls.length,1);
 },request=>nativeOutcome(request,{status:"interrupted",code:"NATIVE_EXECUTION_INTERRUPTED",inputRefs:["actual-child"]}));
});
test("compound transport loss fences later input rather than rerunning the operation",async()=>{
 await nativeHost(async(context,calls,state)=>{await assert.rejects(context.ui.getByTestId("one").click(),/socket hang up|ECONNRESET/);assert.equal(state.fenced,true);await assert.rejects(context.ui.getByTestId("two").click(),/INPUT_FENCED/);assert.equal(calls.length,1);},(_request,req)=>{req.socket.destroy();});
});

test("compound transport awaits the Engine budget result without a second HTTP timer",async()=>{
 const original=http.ClientRequest.prototype.setTimeout,timeouts=[];
 http.ClientRequest.prototype.setTimeout=function(milliseconds,...args){timeouts.push(milliseconds);return original.call(this,milliseconds,...args)};
 try {
  await nativeHost(async(context,calls)=>{
   await assert.rejects(context.ui.getByTestId("target").dragTo(context.ui.getByTestId("end"),{timeoutMs:1}),error=>error.code==="NATIVE_OPERATION_TIMEOUT"&&error.details.observationRefs[0]==="actual-capture");
   assert.deepEqual(timeouts,[]);
   assert.equal(calls.length,1);
   await context.ui.observe();
   assert.deepEqual(timeouts,[120000],"ordinary reads lost their existing transport limit");
  },async request=>{
   if(request.operation==="observe")return {obsId:"explicit-read"};
   // Simulate the Engine retaining its result publication after the one-ms
   // readiness budget; this is a transport contract test, not device timing.
   await new Promise(resolve=>setTimeout(resolve,25));
   return nativeOutcome(request,{status:"failed",code:"NATIVE_OPERATION_TIMEOUT",observationRefs:["actual-capture"]});
  });
 } finally {http.ClientRequest.prototype.setTimeout=original;}
});
