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
 const output = join(temporary,"forms.mjs"), react = JSON.stringify(require.resolve("react"));
 await build({ entryPoints:[resolve("src/features/Forms.tsx")], outfile:output,bundle:true,format:"esm",platform:"node",
  plugins:[{name:"shared-react",setup(builder){
   builder.onResolve({filter:/^react$/},()=>({path:"hooks",namespace:"run-form"}));
   builder.onResolve({filter:/^react\//},args=>({path:require.resolve(args.path),external:true}));
   builder.onResolve({filter:/^\//,namespace:"run-form"},args=>({path:args.path,external:true}));
   builder.onLoad({filter:/.*/,namespace:"run-form"},()=>({contents:`import * as React from ${react}; export * from ${react};
    export const useState=(...args)=>globalThis.__runFormHooks?globalThis.__runFormHooks.state(...args):React.useState(...args);
    export const useRef=(...args)=>globalThis.__runFormHooks?globalThis.__runFormHooks.ref(...args):React.useRef(...args);
    export const useEffect=(...args)=>globalThis.__runFormHooks?globalThis.__runFormHooks.effect(...args):React.useEffect(...args);`}));
  }}] });
 ({RunForm}=await import(pathToFileURL(output).href));
});
after(async()=>{if(temporary)await rm(temporary,{recursive:true});});
const devices=["A","B"].map(deviceId=>({deviceId,alias:"Phone "+deviceId,platform:"android",control:{status:"connected"},capabilities:{},readiness:{program:{status:"ready"}}}));
const session=(sessionId,deviceId,extra={})=>({workspaceId:"project",sessionId,deviceId,state:"active",owner:{kind:"manual",principalId:"human"},address:`127.0.0.1:${sessionId}`,generation:"1",...extra});
const sessions=[session("one","A"),session("two","A"),session("three","B"),session("standalone",undefined),session("borrowed","A",{owner:{kind:"run",runId:"run"}}),session("paused","A",{state:"paused"})];
const props={workspace:"project",devices,versions:[],initialDefinition:"frozen",initialDevices:["A","B"],deviceApps:{},sessions,online:true,perform:fn=>fn(),onStarted(){}};
test("multiple listeners for one phone remain explicit choices, standalone and unavailable sessions are not device borrow choices",()=>{
 const html=renderToStaticMarkup(createElement(RunForm,props));
 for(const id of ["one","two","three"])assert.ok(html.includes(`value="${id}"`),id);
 for(const id of ["standalone","borrowed","paused"])assert.ok(!html.includes(`value="${id}"`),id);
 assert.match(html,/aria-label="Phone A 的网络会话"/);assert.match(html,/不接入已有会话/);
 assert.doesNotMatch(html,/name="borrow"/);
});
test("run submission includes only a specifically selected session for checked devices",async()=>{
 const saved=["FormData","window","localStorage","fetch"].map(name=>[name,Object.getOwnPropertyDescriptor(globalThis,name)]);
 const slots=[],effects=[],storage=new Map();let cursor=0,result,confirmations=0;
 globalThis.__runFormHooks={
  state(initial){const at=cursor++;slots[at]??={value:typeof initial==="function"?initial():initial};return[slots[at].value,next=>{slots[at].value=typeof next==="function"?next(slots[at].value):next;}];},
  ref(initial){const at=cursor++;slots[at]??={value:{current:initial}};return slots[at].value;},
  effect(fn,deps){const at=cursor++,old=slots[at];if(!old||deps.some((value,index)=>!Object.is(value,old.deps[index])))effects.push(()=>{old?.cleanup?.();slots[at]={deps,cleanup:fn()};});},
 };
 const target=new EventTarget();target.confirm=()=>{confirmations++;return true;};
 const localStorage={getItem:key=>storage.get(key)??null,setItem:(key,value)=>storage.set(key,value),removeItem:key=>storage.delete(key)};
 const formProps={...props,initialDevices:["A"],initialNetworkSessions:{A:"two",B:"three"},onStarted:run=>{result=run;}};
 function render(){cursor=0;const form=RunForm(formProps);for(const effect of effects.splice(0))effect();return form;}
 function preparation(form){return form.props.children.flat(Infinity).find(child=>typeof child?.props?.onReady==="function");}
 try {
  for(const[name,value]of[["window",target],["localStorage",localStorage],["FormData",class{getAll(key){return key==="devices"?["A"]:[];}get(){return null;}}],["fetch",async(_url,request)=>{const wire=JSON.parse(request.body);return{ok:true,json:async()=>({result:{...wire.params,workspaceId:wire.workspaceId,runId:"run"}})};}]])Object.defineProperty(globalThis,name,{configurable:true,writable:true,value});
  let form=render();preparation(form).props.onReady(true,false);form=render();
  form.props.onSubmit({preventDefault(){},currentTarget:{}});await new Promise(done=>setImmediate(done));
  assert.deepEqual(result.networkSessions,{A:"two"});assert.deepEqual(result.deviceIds,["A"]);assert.equal(confirmations,0);
  form=render();preparation(form).props.onSelect("A","");preparation(form).props.onReady(true,false);form=render();
  form.props.onSubmit({preventDefault(){},currentTarget:{}});await new Promise(done=>setImmediate(done));
  assert.deepEqual(result.networkSessions,{});assert.equal(confirmations,0);
 } finally {
  for(const slot of slots)slot?.cleanup?.();delete globalThis.__runFormHooks;
  for(const[name,descriptor]of saved){if(descriptor)Object.defineProperty(globalThis,name,descriptor);else delete globalThis[name];}
 }
});
