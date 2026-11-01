import test from "node:test";
import assert from "node:assert/strict";
import {nativeHost} from "./native-host.mjs";
const target={pluginId:"fixture-sdk",pluginVersion:"1.0.0",bridgeId:"app-sdk",expectedSDKDeviceId:"opaque-app-identity"};
test("App SDK sends exact declared plugin scope and creates a unique input identity per author call",async()=>{
 await nativeHost(async(context,calls)=>{
  const session=await context.app.sdk.connect(target);assert.equal(session.sdkSessionId,"actual-sdk-session");
  const first=await context.app.sdk.call({...target,tool:"read",params:{value:"字🙂",__proto__:null}});
  const second=await context.app.sdk.call({...target,tool:"write",params:{value:2}});
  assert.equal(first.result.value,"字🙂");assert.equal(second.settlement,"completed");
  assert.deepEqual(calls[0],{attemptId:"attempt",operation:"app.sdk.connect",params:target});
  assert.notEqual(calls[1].params.inputId,calls[2].params.inputId);
  assert.match(calls[1].params.inputId,/^[a-f0-9-]{36}$/);
  assert.deepEqual(calls[1].params.params,{value:"字🙂"});
 },request=>request.operation==="app.sdk.connect"?{sdkSessionId:"actual-sdk-session"}:{sdkSessionId:"actual-sdk-session",effect:request.params.tool==="read"?"read":"write",dispatched:true,settlement:"completed",result:request.params.params});
});
test("unknown App SDK write fences later native actions without replay",async()=>{
 await nativeHost(async(context,calls,state)=>{
  await assert.rejects(context.app.sdk.call({...target,tool:"write",params:{}}),{code:"APP_SDK_UNCONFIRMED"});
  assert.equal(state.fenced,true);
  await assert.rejects(context.app.getByTestId("button").tap(),{code:"INPUT_FENCED"});
  assert.equal(calls.length,1);
 },()=>({sdkSessionId:"actual-sdk-session",effect:"write",dispatched:true,settlement:"unknown"}));
});
test("completed remote errors preserve their author error and known reads do not invent a write fence",async()=>{
 await nativeHost(async(context,calls,state)=>{
  await assert.rejects(context.app.sdk.call({...target,tool:"read",params:{}}),{code:"APP_SDK_RPC_ERROR"});
  assert.equal(state.fenced,false);assert.equal(calls.length,1);
 },()=>({sdkSessionId:"actual-sdk-session",effect:"read",dispatched:true,settlement:"completed",errorCode:"APP_SDK_RPC_ERROR"}));
});
