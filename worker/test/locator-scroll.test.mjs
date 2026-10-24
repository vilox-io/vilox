import test from "node:test";
import assert from "node:assert/strict";
import { Locator } from "../dist/index.js";
import { nativeHost, nativeOutcome } from "./native-host.mjs";

test("scroll delegates scoped selection, stability and child inputs to one Engine request",async()=>{
 await nativeHost(async(context,calls)=>{
  const pane=context.ui.getByTestId("left"),target=pane.getByTestId("end");
  await target.scrollIntoViewIfNeeded({container:pane,direction:"down",maxSwipes:0,timeoutMs:100});
  assert.equal(calls.length,1);assert.equal(calls[0].operation,"native.scroll");
  assert.deepEqual(calls[0].params,{operationId:calls[0].params.operationId,selector:target.selector,container:pane.selector,direction:"down",maxSwipes:0,timeoutMs:100});
 },request=>nativeOutcome(request,{status:"noop"}));
});
test("scroll never loops after limit, rejection, changed identity or UNKNOWN",async()=>{
 for(const code of ["LOCATOR_SCROLL_LIMIT","NATIVE_INPUT_REJECTED_BEFORE_EFFECT","ACTIONABILITY_IDENTITY_CHANGED","NATIVE_EXECUTION_INTERRUPTED"]){
  await nativeHost(async(context,calls)=>{await assert.rejects(context.ui.getByTestId("target").scrollIntoViewIfNeeded(),error=>error.code===code);assert.equal(calls.length,1);},request=>nativeOutcome(request,{status:code==="NATIVE_EXECUTION_INTERRUPTED"?"interrupted":"partial",code}));
 }
});
test("foreign and invalid explicit containers fail before Engine admission",async()=>{
 await nativeHost(async(context,calls)=>{for(const container of [null,false,0,"",new Locator({...context},{id:"foreign"})])await assert.rejects(context.ui.getByTestId("target").scrollIntoViewIfNeeded({container}),/LOCATOR_CONTEXT_MISMATCH/);assert.equal(calls.length,0);});
});
