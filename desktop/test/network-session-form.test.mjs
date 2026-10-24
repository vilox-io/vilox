import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const require = createRequire(import.meta.url);
let temporary, RunForm;
before(async () => {
 temporary = await mkdtemp(join(tmpdir(), "vilox-network-session-form-"));
 const output = join(temporary,"forms.mjs");
 await build({ entryPoints:[resolve("src/features/Forms.tsx")], outfile:output,bundle:true,format:"esm",platform:"node",
  plugins:[{name:"shared-react",setup(builder){builder.onResolve({filter:/^react(?:\/.*)?$/},args=>({path:require.resolve(args.path),external:true}));}}] });
 ({RunForm}=await import(pathToFileURL(output).href));
});
after(async()=>{if(temporary)await rm(temporary,{recursive:true});});
const devices=[{deviceId:"A",alias:"Phone A",capabilities:{},readiness:{}},{deviceId:"B",alias:"Phone B",capabilities:{},readiness:{}}];
const session=(sessionId,deviceId,extra={})=>({sessionId,deviceId,state:"active",address:`127.0.0.1:${sessionId}`,generation:"1",...extra});
const sessions=[session("one","A"),session("two","A"),session("three","B"),session("standalone",undefined),session("borrowed","A",{borrowedBy:"run"}),session("paused","A",{state:"paused"})];
const props={devices,versions:[],sessions,submit:async()=>{}};
test("multiple listeners for one phone remain explicit choices, standalone and unavailable sessions are not device borrow choices",()=>{
 const html=renderToStaticMarkup(createElement(RunForm,props));
 for(const id of ["one","two","three"])assert.ok(html.includes(`value="${id}"`),id);
 for(const id of ["standalone","borrowed","paused"])assert.ok(!html.includes(`value="${id}"`),id);
 assert.match(html,/name="network:A"/);assert.match(html,/不借用手工会话/);
 assert.doesNotMatch(html,/name="borrow"/);
});
test("run submission includes only a specifically selected session for checked devices",async()=>{
 const savedFormData=globalThis.FormData,savedWindow=globalThis.window;
 try {
  let selected="two",confirmations=0,result;
  globalThis.FormData=class{getAll(key){return key==="devices"?["A"]:[];}get(key){return {definition:"frozen","network:A":selected,"network:B":"three"}[key]??null;}};
  globalThis.window={confirm(){confirmations++;return true;}};
  const form=RunForm({...props,submit:async value=>{result=value;}});
  await form.props.onSubmit({preventDefault(){},currentTarget:{}});
  assert.deepEqual(result.networkSessions,{A:"two"});assert.deepEqual(result.deviceIds,["A"]);assert.equal(confirmations,1);
  selected="";await form.props.onSubmit({preventDefault(){},currentTarget:{}});
  assert.deepEqual(result.networkSessions,{});assert.equal(confirmations,1);
 } finally {globalThis.FormData=savedFormData;globalThis.window=savedWindow;}
});
