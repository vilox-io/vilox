import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createRequire } from "node:module";

const require=createRequire(import.meta.url);
let temporary, configureMockSequence, mockStateSelections, reusableRuleRevision, MockSequenceEditor, FrozenMockStates;
before(async()=>{
  temporary=await mkdtemp(join(tmpdir(),"vilox-mock-state-")); const output=join(temporary,"state.mjs");
  await build({stdin:{contents:'export * from "./network-state"; export * from "./features/NetworkState";',resolveDir:resolve("src"),loader:"ts"},outfile:output,bundle:true,format:"esm",platform:"node",plugins:[{name:"shared-react",setup(b){b.onResolve({filter:/^react(?:\/.*)?$/},args=>({path:require.resolve(args.path),external:true}));}}]});
  ({configureMockSequence,mockStateSelections,reusableRuleRevision,MockSequenceEditor,FrozenMockStates}=await import(pathToFileURL(output).href));
});
after(async()=>{if(temporary)await rm(temporary,{recursive:true});});

test("sequence authoring has one response source and explicit finite/exhaustion semantics",()=>{
  const source=JSON.stringify([{id:"r",action:"mock",method:"POST",status:200,headers:{"X-Old":["static"]},body:"static"}]);
  const steps=[{count:1,response:{status:503,body:"busy"}},{count:2,response:{status:200,body:"ok"}}];
  const rule=JSON.parse(configureMockSequence(source,"r","shared","failClosed",JSON.stringify(steps)))[0];
  assert.deepEqual(rule.state,{stateId:"shared",sequence:steps,exhaustion:"failClosed"});
  for(const key of ["status","headers","body"])assert.equal(Object.hasOwn(rule,key),false);
  assert.equal(rule.method,"POST");
  assert.throws(()=>configureMockSequence(source,"r","","",JSON.stringify(steps)),/耗尽策略/);
  assert.throws(()=>configureMockSequence(source,"r","","repeatLast",JSON.stringify([{count:0,response:{status:200}}])),/正整数/);
  assert.throws(()=>configureMockSequence(source,"r"," shared ","repeatLast",JSON.stringify(steps)),/首尾空格/);
});

test("explicit state generation selections preserve default isolation and saved revision",()=>{
  const pin={ruleId:"r",stateRef:"state",generation:"2",programHash:"hash"};
  const choice={revision:"rules_A",sessionId:"A",scope:"binding",pin};
  assert.deepEqual(mockStateSelections("rules_A",[{sessionId:"A"},{sessionId:"B"}],[choice]),[{sessionId:"A",ruleId:"r",stateRef:"state",generation:"2"}]);
  assert.throws(()=>mockStateSelections("rules_A",[{sessionId:"B"}],[choice]),/原会话/);
  assert.throws(()=>mockStateSelections("rules_B",[{sessionId:"A"}],[choice]),/另一个/);
  assert.equal(mockStateSelections("rules_A",[{sessionId:"A"},{sessionId:"B"}],[{...choice,scope:"shared"}]).length,2);
});

test("unchanged apply reuses asset identity without merging a different source session",()=>{
  const rules=[{id:"r",action:"mock",status:200}],source=JSON.stringify(rules);
  const a={sessionId:"A",workspaceId:"w",ruleRevision:"rules_A",rules};
  const saved={workspace:"w",sessionId:"A",canonical:source,revision:"saved_new"};
  assert.equal(reusableRuleRevision("w",source,a,null),"rules_A");
  assert.equal(reusableRuleRevision("w",source,a,saved),"saved_new");
  assert.equal(reusableRuleRevision("w",source,{...a,sessionId:"B",ruleRevision:"rules_B"},saved),"rules_B");
  assert.equal(reusableRuleRevision("w",JSON.stringify([{...rules[0],body:"changed"}]),a,saved),"");
});

test("state editor and frozen view explain sharing and never present historical global count as binding count",()=>{
  const editor=renderToStaticMarkup(createElement(MockSequenceEditor,{source:'[{"id":"r","action":"mock","status":200}]',disabled:false,change(){}}));
  assert.match(editor,/响应序列/);assert.match(editor,/此绑定独立/);assert.match(editor,/共享 stateId/);assert.match(editor,/请选择明确行为/);assert.match(editor,/交付未知不返还/);
  const frozen=renderToStaticMarkup(createElement(FrozenMockStates,{snapshot:{asOf:"8",states:[{ruleId:"r",generation:"1",bindingAllocated:"2",globalAllocated:"9"}]}}));
  assert.match(frozen,/此绑定分配 2/);assert.match(frozen,/全域分配 9/);assert.match(frozen,/不查询当前状态/);
});
