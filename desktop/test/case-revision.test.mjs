import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
const require = createRequire(import.meta.url);
let temporary, CaseEditor, Verification, caseSaveParams;
before(async () => {
 temporary = await mkdtemp(join(tmpdir(), "vilox-case-revision-"));
 const output = join(temporary, "case.mjs");
 await build({ stdin: { contents: `export * from ${JSON.stringify(resolve("src/features/Cases.tsx"))}; export {Verification} from ${JSON.stringify(resolve("src/features/Verification.tsx"))};`, resolveDir: process.cwd(), loader: "ts" }, outfile: output, bundle: true, format: "esm", platform: "node", define: { "import.meta.env.DEV": "false" }, plugins: [{ name: "case-harness", setup(builder) {
  builder.onResolve({ filter: /^react$/ }, () => ({ path: "hooks", namespace: "case-harness" }));
  builder.onResolve({ filter: /^react\// }, args => ({ path: require.resolve(args.path), external: true }));
  builder.onResolve({ filter: /^\//, namespace: "case-harness" }, args => args.path.endsWith("/src/bridge.ts") ? ({ path: args.path, namespace: "file" }) : ({ path: args.path, external: true }));
  builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({ path: "bridge", namespace: "case-harness" }));
  builder.onLoad({ filter: /.*/, namespace: "case-harness" }, ({path}) => ({ contents: path === "bridge"
   ? `export const call=(...args)=>globalThis.__caseRevisionBridge(...args); export {StudioError,requestResultUnconfirmed,readOriginalRequest} from ${JSON.stringify(resolve("src/bridge.ts"))}; export const requestReference=()=>{throw new Error("unexpected verification controller execution");}`
   : `export * from ${JSON.stringify(require.resolve("react"))}; export {default} from ${JSON.stringify(require.resolve("react"))}; export const useState=value=>globalThis.__caseRevisionHooks.state(value); export const useRef=value=>globalThis.__caseRevisionHooks.ref(value); export const useEffect=(effect,deps)=>globalThis.__caseRevisionHooks.effect(effect,deps);` }));
 } }] });
 ({ CaseEditor, Verification, caseSaveParams } = await import(pathToFileURL(output).href));
});
after(async()=>{if(temporary)await rm(temporary,{recursive:true});});
function elements(element,type){if(!element||typeof element!=="object")return[];const children=[element.props?.children].flat(Infinity);return[...(element.type===type?[element]:[]),...children.flatMap(child=>elements(child,type))];}
function harness(dispatch,draftOverrides={}){
 const slots=[],effects=[],requests=[],errors=[],pending=[];let cursor=0,dirty=false,tree;
 const hooks={state(initial){const index=cursor++;slots[index]??={value:typeof initial==="function"?initial():initial};return[slots[index].value,next=>{const value=typeof next==="function"?next(slots[index].value):next;if(!Object.is(value,slots[index].value)){slots[index].value=value;dirty=true;}}];},ref(initial){const index=cursor++;slots[index]??={value:{current:initial}};return slots[index].value;},effect(effect,deps){const index=cursor++,prior=slots[index];if(!prior||deps.some((value,at)=>!Object.is(value,prior.deps[at])))effects.push(()=>{prior?.cleanup?.();slots[index]={deps,cleanup:effect()};});}};
 const draft={caseId:"search",workspaceId:"w",revision:4,title:"Search",source:"import {test} from '@vilox/test';test(\"Search\",{requires:{}},async()=>{});",sourceKind:"typescript",draft:true,updatedAt:"now",inputs:{query:""},mockScopes:{},documentRefs:[],...draftOverrides};
 const props={workspace:"w",devices:[],drafts:[draft],versions:[],sessions:[],online:true,asOf:"0",openRun(){},openReport(){},perform(fn){const promise=Promise.resolve().then(fn).catch(error=>errors.push(error));pending.push(promise);return promise;}};
 globalThis.__caseRevisionBridge=async(...args)=>{requests.push(args);return dispatch(...args);};
 function render(){globalThis.__caseRevisionHooks=hooks;cursor=0;dirty=false;tree=CaseEditor(props);for(const effect of effects.splice(0))effect();}
 async function settle(){for(let i=0;i<20;i++){if(dirty)render();await Promise.all(pending.splice(0));await new Promise(done=>setImmediate(done));if(!dirty&&pending.length===0)return;}assert.fail("editor did not settle");}
 const label=element=>typeof element==="string"||typeof element==="number"?String(element):element?.props?[element.props.children].flat(Infinity).map(label).join(""):"";
 const button=text=>elements(tree,"button").find(item=>label(item).includes(text));
 render();return {draft,props,requests,errors,render,settle,button,tree:()=>tree,verification:()=>elements(tree,Verification)[0],close(){for(const slot of slots)slot?.cleanup?.();delete globalThis.__caseRevisionHooks;delete globalThis.__caseRevisionBridge;}};
}
test("manual create omits identity while editing requires the exact current revision",()=>{
 assert.deepEqual(caseSaveParams({caseId:"",title:"New",source:"Flow",sourceKind:"typescript"}),{title:"New",source:"Flow",sourceKind:"typescript"});
 assert.equal(caseSaveParams({caseId:"search",revision:4,title:"Edit",source:"Flow",sourceKind:"typescript"}).expectedRevision,4);
 for(const revision of [undefined,0,1.5,Number.MAX_SAFE_INTEGER+1])assert.throws(()=>caseSaveParams({caseId:"search",revision,title:"Edit",source:"Flow",sourceKind:"typescript"}),/当前草稿版本/);
});
for(const value of ["9007199254740993","-9007199254740993","1e309","-1e309"]){
 test(`an unrepresentable Mock value ${value} cannot save, freeze, export or become a planning base`,async()=>{
  const ui=harness(async()=>{throw new Error("unexpected dispatch");});
  try{
   await ui.settle();ui.button("Search").props.onClick();await ui.settle();
   const source=`{"search":[{"id":"exact","action":"jsonPatch","direction":"response","jsonPatches":[{"op":"replace","path":"/id","value":${value}}],"onError":"failClosed"}]}`;
   elements(ui.tree(),"textarea").find(item=>item.props["aria-label"]==="草稿 Mock scopes JSON").props.onChange({target:{value:source}});await ui.settle();
   for(const label of ["保存草稿","冻结为新版本","导出 TypeScript 与 Mock","基于此用例"]){
    ui.button(label).props.onClick();await ui.settle();
   }
   assert.equal(ui.requests.length,0);
   assert.equal(ui.errors.length,4);
   for(const error of ui.errors)assert.match(error.message,/精确范围/);
   assert.equal(elements(ui.tree(),"textarea").find(item=>item.props["aria-label"]==="草稿 Mock scopes JSON").props.value,source);
   assert.equal(ui.verification().props.baseCase,undefined);
  }finally{ui.close();}
 });
}
test("saving an ordinary Mock JSON value preserves types, fractions and int64 strings",async()=>{
 const value={id:"9007199254740993",ratio:0.125,flag:false,empty:null,boundary:9007199254740991};
 const mockScopes={search:[{id:"exact",action:"jsonPatch",direction:"response",jsonPatches:[{op:"replace",path:"/data",value}],onError:"failClosed"}]};
 const ui=harness(async(_method,_workspace,params)=>({...ui.draft,...params,revision:5}));
 try{
  await ui.settle();ui.button("Search").props.onClick();await ui.settle();
  elements(ui.tree(),"textarea").find(item=>item.props["aria-label"]==="草稿 Mock scopes JSON").props.onChange({target:{value:JSON.stringify(mockScopes)}});await ui.settle();
  ui.button("保存草稿").props.onClick();await ui.settle();
  assert.equal(ui.errors.length,0);assert.equal(ui.requests.length,1);
  assert.equal(ui.requests[0][0],"case.save");assert.deepEqual(ui.requests[0][2].mockScopes,mockScopes);
 }finally{ui.close();}
});
test("selecting an existing draft saves its exact revision then continues the same case and freezes the next saved revision",async()=>{
 let revision=4;const ui=harness(async(method,workspace,params)=>method==="case.save"?{...ui.draft,...params,revision:++revision}:{version:1});
 try{
  await ui.settle();ui.button("Search").props.onClick();await ui.settle();
  ui.button("基于此用例").props.onClick();await ui.settle();
  assert.equal(ui.requests.length,1);assert.equal(ui.requests[0][0],"case.save");assert.equal(ui.requests[0][2].caseId,"search");assert.equal(ui.requests[0][2].expectedRevision,4);
  assert.deepEqual(ui.verification().props.baseCase,{caseId:"search",revision:5});
  ui.button("冻结为新版本").props.onClick();await ui.settle();
  assert.equal(ui.requests[1][2].expectedRevision,5);
  assert.equal(ui.requests.length,2);
  const NativeFormData=globalThis.FormData;
  globalThis.FormData=class {getAll(){return [];}};
  try { elements(ui.tree(),"form").find(form=>elements(form,"button").some(button=>button.props.children==="冻结 r6")).props.onSubmit({preventDefault(){},currentTarget:{}}); await ui.settle(); } finally { globalThis.FormData=NativeFormData; }
  assert.deepEqual(ui.requests[2],["case.freeze","w",{caseId:"search",expectedRevision:6}]);
  assert.equal(ui.errors.length,0);
 }finally{ui.close();}
});
test("a failed CAS neither selects a proposed base nor freezes or discards the local source",async()=>{
 const ui=harness(async()=>{throw new Error("REVISION_CONFLICT");});
 try{
  await ui.settle();ui.button("Search").props.onClick();await ui.settle();
  const source=elements(ui.tree(),"textarea").find(item=>item.props.value===ui.draft.source);
  source.props.onChange({target:{value:ui.draft.source+"# locally edited\n"}});await ui.settle();
  ui.button("基于此用例").props.onClick();await ui.settle();
  assert.equal(ui.verification().props.baseCase,undefined);assert.equal(ui.requests.length,1);
  assert.equal(ui.requests[0][2].source,ui.draft.source+"# locally edited\n");
  assert.equal(elements(ui.tree(),"textarea").some(item=>item.props.value===ui.draft.source+"# locally edited\n"),true);
  assert.match(ui.errors[0].message,/REVISION_CONFLICT/);
 }finally{ui.close();}
});
test("a late save from a previous editor visit cannot select a base in a new workspace",async()=>{
 let release;const waiting=new Promise(done=>release=done);const ui=harness(async()=>waiting);
 try{
  await ui.settle();ui.button("Search").props.onClick();await ui.settle();
  ui.button("基于此用例").props.onClick();await new Promise(done=>setImmediate(done));
  ui.props.workspace="other";ui.props.drafts=[];ui.render();
  release({...ui.draft,revision:5});await ui.settle();
  assert.equal(ui.verification().props.baseCase,undefined);
  assert.equal(elements(ui.tree(),"input").find(item=>item.props["aria-label"]==="用例标题").props.value,"登录后首页");
 }finally{ui.close();}
});
function entriesInput(ui){return elements(ui.tree(),"textarea").find(item=>item.props.name==="entries");}
function collect(ui){elements(ui.tree(),"form").find(form=>elements(form,"textarea").some(item=>item.props.name==="entries")).props.onSubmit({preventDefault(){}});}
const collection={definitionHash:"collected-current",manifest:[{testId:"screen",title:"Collected screen"}]};
const projectInput=ui=>elements(ui.tree(),"input").find(item=>item.props["aria-label"]==="Vilox 项目名");
test("explicit workspace project selects collection, never overwrites its later frozen identity",async()=>{
 const ui=harness(async()=>collection);
 try{
  await ui.settle();projectInput(ui).props.onChange({target:{value:"android-debug"}});await ui.settle();
  ui.button("项目文件").props.onClick();await ui.settle();entriesInput(ui).props.onChange({target:{value:"screen.vilox.ts"}});await ui.settle();collect(ui);await ui.settle();
  assert.equal(ui.requests[0][2].project,"android-debug");
  projectInput(ui).props.onChange({target:{value:"ios-release"}});await ui.settle();
  ui.button("冻结此项目收集").props.onClick();await ui.settle();
  assert.deepEqual(ui.requests[1],["case.freeze","w",{collectionId:collection.definitionHash}]);
  assert.equal(ui.verification().props.project,"ios-release");
  ui.props.workspace="other";ui.render();await ui.settle();assert.equal(projectInput(ui).props.value,"");assert.equal(ui.verification().props.project,"");
 }finally{ui.close();}
});
test("project files collect independently without replacing a saved TypeScript draft source",async()=>{
 const ui=harness(async()=>collection);
 try{await ui.settle();ui.button("Search").props.onClick();await ui.settle();const original=ui.draft.source;
  ui.button("项目文件").props.onClick();await ui.settle();entriesInput(ui).props.onChange({target:{value:"screen.vilox.ts"}});await ui.settle();
  for(const label of ["冻结为新版本","在设备上试跑草稿","保存草稿","基于此用例"])assert.equal(ui.button(label).props.disabled,true,label);
  collect(ui);await ui.settle();assert.deepEqual(ui.requests,[["case.collect","w",{entryPoints:["screen.vilox.ts"],config:{}}]]);
  assert.equal(ui.button("冻结此项目收集").props.disabled,false);
  ui.button("TypeScript 草稿").props.onClick();await ui.settle();assert.equal(elements(ui.tree(),"textarea").find(item=>item.props["aria-label"]==="TypeScript 源码").props.value,original);
  assert.equal(ui.requests.length,1);
 }finally{ui.close();}
});
test("a project collection freezes its exact identity without saving entry paths as draft source",async()=>{
 const ui=harness(async method=>method==="case.collect"?collection:{});
 try{await ui.settle();ui.button("项目文件").props.onClick();await ui.settle();entriesInput(ui).props.onChange({target:{value:"screen.vilox.ts"}});await ui.settle();collect(ui);await ui.settle();ui.button("冻结此项目收集").props.onClick();await ui.settle();assert.deepEqual(ui.requests.map(x=>x[0]),["case.collect","case.freeze"]);assert.deepEqual(ui.requests[1],["case.freeze","w",{collectionId:collection.definitionHash}]);}finally{ui.close();}
});
for(const change of ["entries","workspace","draft","source"]){
 test(`a late project collection cannot replace the current editor after ${change} changes`,async()=>{
  let release;const waiting=new Promise(done=>release=done);const ui=harness(async()=>waiting);
  try{await ui.settle();ui.button("Search").props.onClick();await ui.settle();ui.button("项目文件").props.onClick();await ui.settle();entriesInput(ui).props.onChange({target:{value:"screen.vilox.ts"}});await ui.settle();collect(ui);ui.render();await new Promise(done=>setImmediate(done));
   if(change==="entries")entriesInput(ui).props.onChange({target:{value:"next.vilox.ts"}});
   if(change==="workspace"){ui.props.workspace="other";ui.props.drafts=[];}
   if(change==="draft")ui.button("Search").props.onClick();
   if(change==="source"){ui.button("TypeScript 草稿").props.onClick();ui.render();elements(ui.tree(),"textarea").find(item=>item.props["aria-label"]==="TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test('Local',{requires:{}},async()=>{});"}});}
   ui.render();release(collection);await ui.settle();assert.equal(elements(ui.tree(),"code").some(item=>item.props.children===collection.definitionHash),false);assert.equal(elements(ui.tree(),"div").some(item=>item.props.className==="matrix-preview"),false);if(change==="entries")assert.equal(entriesInput(ui).props.value,"next.vilox.ts");assert.equal(ui.errors.length,0);
  }finally{ui.close();}
 });
}
test("an invalidated collection finishing cannot clear a newer request's pending guard",async()=>{
 const releases=[];const ui=harness(async()=>new Promise(done=>releases.push(done)));
 try{await ui.settle();ui.button("项目文件").props.onClick();await ui.settle();entriesInput(ui).props.onChange({target:{value:"screen.vilox.ts"}});await ui.settle();collect(ui);ui.render();await new Promise(done=>setImmediate(done));entriesInput(ui).props.onChange({target:{value:"next.vilox.ts"}});ui.render();collect(ui);ui.render();await new Promise(done=>setImmediate(done));releases[0](collection);await new Promise(done=>setImmediate(done));ui.render();assert.equal(ui.button("TypeScript 用例").props.disabled,true);releases[1]({...collection,definitionHash:"next-collection"});await ui.settle();assert.equal(ui.button("冻结此项目收集").props.disabled,false);assert.equal(elements(ui.tree(),"code").some(item=>item.props.children==="next-collection"),true);assert.equal(elements(ui.tree(),"code").some(item=>item.props.children===collection.definitionHash),false);}finally{ui.close();}
});
