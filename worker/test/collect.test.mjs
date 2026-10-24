import test from "node:test";
import assert from "node:assert/strict";
import { CollectError, Locator } from "../dist/index.js";
import { nativeHost, nativeOutcome } from "./native-host.mjs";
const collection=(coverage="complete")=>({coverage,reason:coverage==="complete"?"boundaries_and_overlap_confirmed":"max_pages",range:{startObserved:true,endObserved:coverage==="complete",direction:"up"},pages:2,rows:[{key:"a",values:{key:"a",text:"原文 Token=abc"},observationIds:["obs-a","obs-b"]}],observationIds:["obs-a","obs-b"]});
const options=context=>({container:context.ui.getByTestId("pane"),start:context.ui.getByTestId("start"),end:context.ui.getByTestId("end"),fields:{key:{selector:{id:"key"},attribute:"text"},text:{attribute:"text"}},stableKey:"key"});
test("collection is one typed Engine operation; original values and source refs survive unchanged",async()=>{
 await nativeHost(async(context,calls)=>{
  const request=options(context),result=await context.ui.getByTestId("row").collect(request);
  assert.deepEqual(result,collection());assert.equal(calls.length,1);assert.equal(calls[0].operation,"native.collect");
  assert.deepEqual(calls[0].params.rowSelector,{id:"row"});assert.deepEqual(calls[0].params.container,request.container.selector);assert.deepEqual(calls[0].params.fields,request.fields);assert.equal(calls[0].params.stableKey,"key");assert.equal(calls[0].params.timeoutMs,30000);
 },request=>nativeOutcome(request,{collect:collection()}));
});
test("partial collection is returned explicitly and attachments contain the actual partial result",async()=>{
 await nativeHost(async(context,calls)=>{const result=await context.ui.getByTestId("row").collect({...options(context),maxPages:1,artifactName:"list.json"});assert.deepEqual(result,collection("partial"));assert.equal(calls.length,2);assert.equal(calls[1].operation,"artifact.attach");assert.deepEqual(JSON.parse(calls[1].params.text),result);},request=>request.operation==="artifact.attach"?{}:nativeOutcome(request,{status:"partial",collect:collection("partial")}));
});
test("interrupted collection retains partial rows and UNKNOWN fences further input",async()=>{
 await nativeHost(async(context,calls,state)=>{
  await assert.rejects(context.ui.getByTestId("row").collect(options(context)),error=>error instanceof CollectError&&error.code==="NATIVE_EXECUTION_INTERRUPTED"&&error.partial.rows[0].key==="a");
  assert.equal(state.fenced,true);await assert.rejects(context.ui.getByTestId("next").click(),/INPUT_FENCED/);assert.equal(calls.length,1);
 },request=>nativeOutcome(request,{status:"interrupted",code:"NATIVE_EXECUTION_INTERRUPTED",collect:collection("partial")}));
});
test("collection rejects foreign boundary and container Locators before admission",async()=>{
 await nativeHost(async(context,calls)=>{for(const key of ["container","start","end"])await assert.rejects(context.ui.getByTestId("row").collect({...options(context),[key]:new Locator({...context},{id:"foreign"})}),/LOCATOR_CONTEXT_MISMATCH/);assert.equal(calls.length,0);});
});
