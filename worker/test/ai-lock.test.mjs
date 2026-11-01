import test from "node:test";
import assert from "node:assert/strict";
import {nativeHost} from "./native-host.mjs";
import {hash} from "../dist/index.js";
const entry = (action="tap",extra={}) => ({proposalId:"reviewed-proposal",revision:2,description:"Open login",action,platform:"android",app:"authorized.app",selector:{id:"login"},observationId:"historic-observation",evidenceRefs:["original-tree"],reviewedAt:"2026-10-31T00:00:00Z",...extra});
function installLock(state,entries) {
 const bytes=Buffer.from(JSON.stringify({schemaVersion:1,entries}));
 state.platform="android";state.frozen=true;state.projectConfig.ai={lock:"vilox.ai.lock"};
 state.assets["vilox.ai.lock"]={path:"vilox.ai.lock",hash:hash(bytes),base64:bytes.toString("base64")};
}
test("reviewed AI locks dispatch only their frozen portable selector and exact authored input",async()=>{
 await nativeHost(async(context,calls,state)=>{
  installLock(state,[entry(),entry("type")]);
  await context.app.ai.tap("Open login");
  await context.app.ai.type("Open login","9007199254740993 Ω🙂",{replace:true});
  assert.deepEqual(calls.map(call=>call.operation),["native.action","native.action"]);
  for(const call of calls){assert.deepEqual(call.params.selector,{id:"login"});assert.equal(call.params.app,"authorized.app");assert.equal(Object.hasOwn(call.params,"observationId"),false);}
  assert.equal(calls[1].params.text,"9007199254740993 Ω🙂");assert.equal(calls[1].params.replace,true);
 });
});
test("missing AI locks and platform entries fail before any model or native dispatch",async()=>{
 await nativeHost(async(context,calls,state)=>{
  await assert.rejects(context.app.ai.tap("Open login"),{code:"AI_LOCK_REQUIRED"});
  installLock(state,[entry("tap",{platform:"ios"})]);
  await assert.rejects(context.app.ai.tap("Open login"),{code:"AI_LOCK_ENTRY_MISSING"});
  assert.deepEqual(calls,[]);
 });
});
test("AI lock entries cannot preserve capture handles or ambiguous duplicate targets",async()=>{
 for(const entries of [[entry(),entry()],[entry("tap",{selector:{kind:"descendant",ancestor:{nodeId:"old-root"},locator:{id:"login"}}})]]){
  await nativeHost(async(context,calls,state)=>{
   installLock(state,entries);
   await assert.rejects(context.app.ai.tap("Open login"),{code:entries.length===2?"AI_LOCK_DUPLICATE_ENTRY":"AI_LOCK_CAPTURE_REFERENCE_FORBIDDEN"});
   assert.deepEqual(calls,[]);
  });
 }
});
