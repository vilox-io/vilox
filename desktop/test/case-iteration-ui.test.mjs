import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import {createElement} from "react";
import {renderToStaticMarkup} from "react-dom/server";
const require = createRequire(import.meta.url);
let temporary, CaseEditor, Verification, VerificationDetails, CaseIterationDiff, GeneratedDraftLink, ReportView, readDraftReference;
before(async () => {
 temporary = await mkdtemp(join(tmpdir(), "vilox-case-iteration-ui-"));
 const output = join(temporary, "case.mjs");
 await build({ stdin: { contents: `export * from ${JSON.stringify(resolve("src/features/Cases.tsx"))}; export {Verification,VerificationDetails} from ${JSON.stringify(resolve("src/features/Verification.tsx"))}; export {CaseIterationDiff} from ${JSON.stringify(resolve("src/features/CaseIterationDiff.tsx"))}; export {GeneratedDraftLink,ReportView} from ${JSON.stringify(resolve("src/features/Runs.tsx"))};`, resolveDir: process.cwd(), loader: "ts" }, outfile: output, bundle: true, format: "esm", platform: "node", define: { "import.meta.env.DEV": "false" }, plugins: [{ name: "case-harness", setup(builder) {
  builder.onResolve({ filter: /^react$/ }, () => ({ path: "hooks", namespace: "case-harness" }));
  builder.onResolve({ filter: /^react\// }, args => ({ path: require.resolve(args.path), external: true }));
  builder.onResolve({ filter: /^\//, namespace: "case-harness" }, args => args.path.endsWith("/src/bridge.ts") ? ({ path: args.path, namespace: "file" }) : ({ path: args.path, external: true }));
  builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({ path: "bridge", namespace: "case-harness" }));
  builder.onLoad({ filter: /.*/, namespace: "case-harness" }, ({path}) => ({ contents: path === "bridge"
   ? `export const call=(...args)=>globalThis.__caseIterationBridge(...args); export {StudioError,requestResultUnconfirmed,readOriginalRequest} from ${JSON.stringify(resolve("src/bridge.ts"))}; export const requestReference=()=>{throw new Error("unexpected verification controller execution");}`
   : `export * from ${JSON.stringify(require.resolve("react"))}; export {default} from ${JSON.stringify(require.resolve("react"))}; export const useState=value=>globalThis.__caseIterationHooks.state(value); export const useRef=value=>globalThis.__caseIterationHooks.ref(value); export const useEffect=(effect,deps)=>globalThis.__caseIterationHooks.effect(effect,deps);` }));
 } }] });
 ({ CaseEditor, Verification, VerificationDetails, CaseIterationDiff, GeneratedDraftLink, ReportView, readDraftReference } = await import(pathToFileURL(output).href));
});
after(async()=>{if(temporary)await rm(temporary,{recursive:true});});
function elements(element,type){if(!element||typeof element!=="object")return[];const children=[element.props?.children].flat(Infinity);return[...(element.type===type?[element]:[]),...children.flatMap(child=>elements(child,type))];}
function harness(dispatch,draftOverrides={},propOverrides={},component=CaseEditor){
 const slots=[],effects=[],requests=[],errors=[],pending=[];let cursor=0,dirty=false,tree;
 const hooks={state(initial){const index=cursor++;slots[index]??={value:typeof initial==="function"?initial():initial};return[slots[index].value,next=>{const value=typeof next==="function"?next(slots[index].value):next;if(!Object.is(value,slots[index].value)){slots[index].value=value;dirty=true;}}];},ref(initial){const index=cursor++;slots[index]??={value:{current:initial}};return slots[index].value;},effect(effect,deps){const index=cursor++,prior=slots[index];if(!prior||deps.some((value,at)=>!Object.is(value,prior.deps[at])))effects.push(()=>{prior?.cleanup?.();slots[index]={deps,cleanup:effect()};});}};
 const draft={caseId:"search",workspaceId:"w",revision:4,title:"Search",source:"import {test} from '@vilox/test';test(\"Search\",{requires:{}},async()=>{});",sourceKind:"typescript",draft:true,updatedAt:"now",inputs:{query:""},mockScopes:{},documentRefs:[],...draftOverrides};
 const props={workspace:"w",devices:[],drafts:[draft],versions:[],sessions:[],online:true,asOf:"0",openRun(){},openReport(){},...propOverrides,perform(fn){const promise=Promise.resolve().then(fn).catch(error=>errors.push(error));pending.push(promise);return promise;}};
 globalThis.__caseIterationBridge=async(...args)=>{requests.push(args);return dispatch(...args);};
 function render(){globalThis.__caseIterationHooks=hooks;cursor=0;dirty=false;tree=component(props);for(const effect of effects.splice(0))effect();}
 async function settle(){for(let i=0;i<20;i++){if(dirty)render();await Promise.all(pending.splice(0));await new Promise(done=>setImmediate(done));if(!dirty&&pending.length===0)return;}assert.fail("editor did not settle");}
 const label=element=>typeof element==="string"||typeof element==="number"?String(element):element?.props?[element.props.children].flat(Infinity).map(label).join(""):"";
 const button=text=>elements(tree,"button").find(item=>label(item).includes(text));
 render();return {draft,props,requests,errors,render,settle,button,elements:type=>elements(tree,type),tree:()=>tree,verification:()=>elements(tree,Verification)[0],close(){for(const slot of slots)slot?.cleanup?.();delete globalThis.__caseIterationHooks;delete globalThis.__caseIterationBridge;}};
}
const iteration={baseline:{caseId:"search",revision:2,source:"import {test} from '@vilox/test';test(\"Original\",{requires:{}},async()=>{});",inputs:{},mockScopes:{}},baselineHash:"baseline",candidateHash:"candidate",changesHash:"changes",state:"review_required",changes:[{category:"check",operation:"modify",id:"search-result",occurrence:1,before:{ui:{text:{equals:"Original"}}},after:{ui:{id:"result"}}}]};
const deferred=()=>{let resolve;const promise=new Promise(done=>resolve=done);return{promise,resolve};};
const tick=()=>new Promise(done=>setImmediate(done));
const input=(ui,label)=>ui.elements("textarea").find(item=>item.props["aria-label"]===label);
const difference=ui=>elements(ui.tree(),CaseIterationDiff)[0].props;
const reviewForm=ui=>ui.elements("form").find(form=>elements(form,"button").some(button=>/^试跑 r|^冻结 r|^验证 r/.test(String(button.props.children))));
async function confirm(ui,form=reviewForm(ui)){
 const NativeFormData=globalThis.FormData;globalThis.FormData=class{getAll(key){return key==="devices"?["device-a"]:[];}};
 try{form.props.onSubmit({preventDefault(){},currentTarget:{}});await ui.settle();}finally{globalThis.FormData=NativeFormData;}
}
async function select(ui){await ui.settle();ui.button("Search").props.onClick();await ui.settle();}

for(const [button,method] of [["在设备上试跑草稿","case.tryDraft"],["验证无需模型复跑","case.qualify"],["冻结为新版本","case.freeze"]]){
 test(`explicit project reaches ${method} without entering the reusable draft`,async()=>{
  const ui=harness(async(method,_workspace,params)=>method === "case.save" ? {...ui.draft,...params,revision:5,iteration} : {runId:"result",workspaceId:"w"},{iteration});
  try{
   await select(ui);ui.elements("input").find(item=>item.props["aria-label"] === "Vilox 项目名").props.onChange({target:{value:"android-debug"}});await ui.settle();
   ui.button(button).props.onClick();await ui.settle();await confirm(ui);
   assert.equal(ui.requests[0][0],"case.save");assert.equal("project" in ui.requests[0][2],false);
   assert.equal(ui.requests[1][0],method);assert.equal(ui.requests[1][2].project,"android-debug");
  }finally{ui.close();}
 });
}
test("changing project invalidates a retained draft confirmation without editing the source",async()=>{
 const ui=harness(async(_method,_workspace,params)=>({...ui.draft,...params,revision:5,iteration}),{iteration});
 try{
  await select(ui);ui.button("在设备上试跑草稿").props.onClick();await ui.settle();const old=reviewForm(ui);
  ui.elements("input").find(item=>item.props["aria-label"] === "Vilox 项目名").props.onChange({target:{value:"ios-debug"}});await ui.settle();
  assert.equal(reviewForm(ui),undefined);await confirm(ui,old);assert.equal(ui.requests.length,1);assert.match(ui.errors[0].message,/审阅后内容已变化/);
 }finally{ui.close();}
});

test("typing during save preserves newer source and adopts only the saved revision metadata",async()=>{
 const waiting=deferred();let count=0;
 const ui=harness(async(method,_workspace,params)=>{assert.equal(method,"case.save");return ++count===1?waiting.promise:{...ui.draft,...params,revision:6,iteration:{...iteration,candidateHash:"next"}};},{iteration});
 try{await select(ui);input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"Saved A\",{requires:{}},async()=>{});"}});await ui.settle();ui.button("保存草稿").props.onClick();await tick();ui.render();
  assert.equal(ui.button("保存草稿").props.disabled,true);input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"Newer B\",{requires:{}},async()=>{});"}});ui.render();
  waiting.resolve({...ui.draft,source:"import {test} from '@vilox/test';test(\"Saved A\",{requires:{}},async()=>{});",revision:5,iteration});await ui.settle();
  assert.equal(input(ui,"TypeScript 源码").props.value,"import {test} from '@vilox/test';test(\"Newer B\",{requires:{}},async()=>{});");assert.equal(difference(ui).dirty,true);assert.equal(difference(ui).draft.revision,5);assert.equal(difference(ui).draft.source,"import {test} from '@vilox/test';test(\"Saved A\",{requires:{}},async()=>{});");
  ui.button("保存草稿").props.onClick();await ui.settle();assert.equal(ui.requests[1][2].expectedRevision,5);assert.equal(ui.requests[1][2].source,"import {test} from '@vilox/test';test(\"Newer B\",{requires:{}},async()=>{});");assert.equal(difference(ui).dirty,false);assert.equal(difference(ui).draft.iteration.candidateHash,"next");
 }finally{ui.close();}
});
for(const edited of ["source","mock","title","projectEntry"]){test(`${edited} edits invalidate saved diff and the reviewed version`,async()=>{
 const ui=harness(async(_method,_workspace,params)=>({...ui.draft,...params,revision:5,iteration}),{iteration});
 try{await select(ui);assert.equal(difference(ui).dirty,false);ui.button("在设备上试跑草稿").props.onClick();await ui.settle();assert.ok(reviewForm(ui));
  if(edited==="source")input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test('changed',{requires:{}},async()=>{});"}});
  if(edited==="mock")input(ui,"草稿 Mock scopes JSON").props.onChange({target:{value:'{"search":[{"id":"new"}]}'}});
  if(edited==="title")ui.elements("input").find(item=>item.props["aria-label"]==="用例标题").props.onChange({target:{value:"Edited title"}});
  if(edited==="projectEntry"){ui.button("项目文件").props.onClick();ui.render();ui.elements("textarea").find(item=>item.props.name==="entries").props.onChange({target:{value:"tests/new.vilox.ts"}});}
  await ui.settle();assert.equal(difference(ui).dirty,true);assert.equal(reviewForm(ui),undefined);assert.equal(ui.requests.length,1);
 }finally{ui.close();}
});}
test("trial saves once for review and confirmation sends exactly that revision without another save",async()=>{
 const opened=[];const ui=harness(async(method,_workspace,params)=>method==="case.save"?{...ui.draft,...params,revision:5,iteration}:{runId:"trial",workspaceId:"w"},{iteration},{openRun:run=>opened.push(run)});
 try{await select(ui);ui.button("在设备上试跑草稿").props.onClick();await ui.settle();assert.deepEqual(ui.requests.map(item=>item[0]),["case.save"]);assert.equal(elements(ui.tree(),CaseIterationDiff).at(-1).props.draft.revision,5);
  await confirm(ui);assert.deepEqual(ui.requests.map(item=>item[0]),["case.save","case.tryDraft"]);assert.deepEqual(ui.requests[1],["case.tryDraft","w",{caseId:"search",expectedRevision:5,deviceIds:["device-a"]}]);assert.equal(opened[0].runId,"trial");
 }finally{ui.close();}
});
test("retained old confirmation handler cannot execute after a local edit",async()=>{
 const ui=harness(async(_method,_workspace,params)=>({...ui.draft,...params,revision:5,iteration}),{iteration});
 try{await select(ui);ui.button("在设备上试跑草稿").props.onClick();await ui.settle();const oldForm=reviewForm(ui);input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"changed after review\",{requires:{}},async()=>{});"}});await ui.settle();assert.equal(reviewForm(ui),undefined);await confirm(ui,oldForm);assert.deepEqual(ui.requests.map(item=>item[0]),["case.save"]);assert.match(ui.errors[0].message,/审阅后内容已变化/);}finally{ui.close();}
});
test("typing while trial preparation saves cannot open an unreviewed modal",async()=>{
 const waiting=deferred(),ui=harness(async()=>waiting.promise,{iteration});
 try{await select(ui);ui.button("在设备上试跑草稿").props.onClick();await tick();ui.render();input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"later\",{requires:{}},async()=>{});"}});ui.render();waiting.resolve({...ui.draft,revision:5,iteration});await ui.settle();assert.equal(reviewForm(ui),undefined);assert.equal(difference(ui).dirty,true);assert.equal(input(ui,"TypeScript 源码").props.value,"import {test} from '@vilox/test';test(\"later\",{requires:{}},async()=>{});");assert.match(ui.errors[0].message,/后续修改/);}finally{ui.close();}
});
test("freeze confirms the reviewed saved version without re-saving",async()=>{
 const ui=harness(async(method,_workspace,params)=>method==="case.save"?{...ui.draft,...params,revision:5,iteration}:{version:1},{iteration});
 try{await select(ui);ui.button("冻结为新版本").props.onClick();await ui.settle();assert.deepEqual(ui.requests.map(item=>item[0]),["case.save"]);await confirm(ui);assert.deepEqual(ui.requests.map(item=>item[0]),["case.save","case.freeze"]);assert.deepEqual(ui.requests[1],["case.freeze","w",{caseId:"search",expectedRevision:5}]);}finally{ui.close();}
});
test("trial CAS conflict stays explicit without automatically re-saving or retrying",async()=>{
 const ui=harness(async(method,_workspace,params)=>{if(method==="case.save")return{...ui.draft,...params,revision:5,iteration};throw new Error("CASE_REVISION_CONFLICT");},{iteration});
 try{await select(ui);ui.button("在设备上试跑草稿").props.onClick();await ui.settle();await confirm(ui);assert.deepEqual(ui.requests.map(item=>item[0]),["case.save","case.tryDraft"]);assert.match(ui.errors[0].message,/REVISION_CONFLICT/);assert.ok(reviewForm(ui));}finally{ui.close();}
});
test("exploration opens exact ID among equal titles without saving",async()=>{
 const ui=harness(async()=>{await tick();return{...ui.draft,caseId:"device-b-draft",title:"Shared title",source:"import {test} from '@vilox/test';test(\"B exact\",{requires:{}},async()=>{});",revision:1};},{}, {openRequest:{workspaceId:"w",caseId:"device-b-draft",revision:1,request:1}});
 try{await ui.settle();assert.equal(input(ui,"TypeScript 源码").props.value,"import {test} from '@vilox/test';test(\"B exact\",{requires:{}},async()=>{});");assert.equal(difference(ui).draft.caseId,"device-b-draft");assert.deepEqual(ui.requests.map(item=>item[0]),["case.get"]);}finally{ui.close();}
});
test("changed exploration revision requires explicit opening of current version and re-read",async()=>{
 const ui=harness(async()=>{await tick();return{...ui.draft,revision:3,source:"import {test} from '@vilox/test';test(\"latest r3\",{requires:{}},async()=>{});"};},{}, {openRequest:{workspaceId:"w",caseId:"search",revision:1,request:1}});
 try{await ui.settle();assert.equal(difference(ui).draft,undefined);assert.ok(ui.button("明确打开当前 r"));assert.equal(input(ui,"TypeScript 源码").props.value.includes("latest"),false);ui.button("明确打开当前 r").props.onClick();await ui.settle();assert.equal(difference(ui).draft.revision,3);assert.equal(input(ui,"TypeScript 源码").props.value,"import {test} from '@vilox/test';test(\"latest r3\",{requires:{}},async()=>{});");assert.deepEqual(ui.requests.map(item=>item[0]),["case.get","case.get"]);}finally{ui.close();}
});
for(const condition of ["missing","offline","wrong-workspace"]){test(`exploration ${condition} never selects a different or cached draft`,async()=>{
 const ui=harness(async()=>{throw Object.assign(new Error("missing"),{code:"NOT_FOUND"});},{}, {online:condition!=="offline",openRequest:{workspaceId:condition==="wrong-workspace"?"other":"w",caseId:"search",revision:1,request:1}});
 try{await ui.settle();assert.equal(difference(ui).draft,undefined);assert.equal(ui.requests.length,condition==="missing"?1:0);}finally{ui.close();}
});}
test("workspace changes and local typing discard a late source draft read",async()=>{
 for(const change of ["workspace","typing"]){const waiting=deferred(),ui=harness(async()=>waiting.promise,{}, {openRequest:{workspaceId:"w",caseId:"search",revision:4,request:1}});
  try{await tick();ui.render();if(change==="workspace"){ui.props.workspace="other";ui.props.openRequest=undefined;}else input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"keep typing\",{requires:{}},async()=>{});"}});ui.render();waiting.resolve(ui.draft);await ui.settle();assert.equal(difference(ui).draft,undefined);if(change==="typing")assert.equal(input(ui,"TypeScript 源码").props.value,"import {test} from '@vilox/test';test(\"keep typing\",{requires:{}},async()=>{});");}finally{ui.close();}
 }
});
test("verification snapshot loading checks latest revision instead of exposing old content as current",async()=>{
 const ui=harness(async()=>({...ui.draft,revision:6,source:"import {test} from '@vilox/test';test(\"Current six\",{requires:{}},async()=>{});"}));
 try{await select(ui);ui.verification().props.loadDraft({...ui.draft,revision:3,source:"import {test} from '@vilox/test';test(\"Old three\",{requires:{}},async()=>{});"});await ui.settle();assert.equal(input(ui,"TypeScript 源码").props.value,ui.draft.source);assert.ok(ui.button("明确打开当前 r"));assert.equal(difference(ui).draft.revision,4);ui.button("明确打开当前 r").props.onClick();await ui.settle();assert.equal(difference(ui).draft.revision,6);}finally{ui.close();}
});

test("canonical iteration rendering shows baseline, saved revision, actual before/after and unknown state",()=>{
 const draft={caseId:"search",revision:5,iteration};
 const html=renderToStaticMarkup(createElement(CaseIterationDiff,{draft}));
 for(const text of ["比较基线","r2","r5","原有条件改变，需审阅","修改前","修改后","Original","search-result","第 1 次"])
  assert.ok(html.includes(text),text);
 assert.ok(!html.includes("第 2 次"));
 const dirty=renderToStaticMarkup(createElement(CaseIterationDiff,{draft,dirty:true}));
 assert.match(dirty,/内容尚未保存/);assert.doesNotMatch(dirty,/search-result|Original|原有条件改变，需审阅/);
 const unavailable=renderToStaticMarkup(createElement(CaseIterationDiff,{draft:{...draft,iteration:{...iteration,state:"unavailable",changes:[],error:"Cannot parse source"}}}));
 assert.match(unavailable,/差异无法可靠计算/);assert.match(unavailable,/Cannot parse source/);assert.doesNotMatch(unavailable,/未发现条件差异/);
});

test("review_required verification clearly remains a saved snapshot without run or report",()=>{
 const draft={caseId:"search",revision:5,iteration};const loaded=[];
 const props={view:{busy:false,error:"",locator:{verificationId:"verification_saved"},status:{state:"review_required",draft}},online:true,loadDraft:draft=>loaded.push(draft),openRun(){throw new Error("no run");},openReport(){throw new Error("no report");}};
 const html=renderToStaticMarkup(createElement(VerificationDetails,props));
 for(const text of ["待审阅","候选已保存","尚未自动执行","生成时保存的 r5 快照","比较基线","核对并载入生成草稿 r5"])
  assert.ok(html.includes(text),text);
 assert.doesNotMatch(html,/打开封存报告|查看运行/);
 const tree=VerificationDetails(props);elements(tree,"button").find(button=>String(button.props.children).includes("核对并载入")).props.onClick();assert.deepEqual(loaded,[draft]);
});

test("exploration source uses immutable origin run and revision instead of the edited draft revision",async()=>{
 const opened=[];const origin={runId:"origin-run",attemptId:"attempt-b",deviceId:"device-b",definitionHash:"origin-definition",recordedRevision:1,evidenceRefs:["evidence-b"]};
 const ui=harness(async()=>{throw new Error("read only");},{revision:7,explorationOrigin:origin},{openReport:runId=>opened.push(runId)});
 try{await select(ui);ui.button("查看来源探索报告").props.onClick();assert.deepEqual(opened,["origin-run"]);assert.equal(difference(ui).draft.revision,7);assert.equal(difference(ui).draft.explorationOrigin.recordedRevision,1);assert.equal(ui.requests.length,0);}finally{ui.close();}
});

function explorationAttempt(id,device,caseId){return{attemptId:id,runId:"explore-run",testId:"same-title",deviceId:device,index:0,lifecycle:"completed",checks:[],obligations:[],cleanup:[],inputs:[],evidenceComplete:true,verdict:{headline:"explored"},generatedDraft:{caseId,revision:1}};}
test("selected exploration Attempt sends its exact distinct draft reference through the report callback",async()=>{
 const first=explorationAttempt("attempt-a","device-a","draft-a"),second=explorationAttempt("attempt-b","device-b","draft-b"),opened=[];
 const report={workspaceId:"w",run:{runId:"explore-run",workspaceId:"w",deviceIds:["device-a","device-b"],cleanup:[],verdict:{headline:"explored",reasons:[],flags:[]}},attempts:[first,second],devices:[{deviceId:"device-a",alias:"Phone A"},{deviceId:"device-b",alias:"Phone B"}],nativeScope:{runId:"explore-run",workspaceId:"w",holds:[]},nativeInputs:[],nativeInputOrigins:[],retryLinks:[]};
 const ui=harness(async()=>{throw new Error("no backend read");},{},{report,online:false,back(){},openDraft:(...args)=>opened.push(args)},ReportView);
 try{await ui.settle();let link=elements(ui.tree(),GeneratedDraftLink)[0];assert.equal(link.props.attempt.attemptId,"attempt-a");
  const tabs=ui.elements("div").find(item=>item.props.className==="attempt-tabs");elements(tabs,"button")[1].props.onClick();await ui.settle();link=elements(ui.tree(),GeneratedDraftLink)[0];assert.equal(link.props.attempt.attemptId,"attempt-b");
  const selected=GeneratedDraftLink({...link.props,online:true});elements(selected,"button")[0].props.onClick();assert.deepEqual(opened,[["w",{caseId:"draft-b",revision:1}]]);
  const offline=renderToStaticMarkup(createElement(GeneratedDraftLink,link.props));assert.match(offline,/执行引擎离线/);assert.match(offline,/<button[^>]*disabled/);
  const foreign=GeneratedDraftLink({...link.props,online:true,reportWorkspace:"other"});assert.equal(elements(foreign,"button")[0].props.disabled,true);
  const emptyChecks=ui.elements("div").find(item=>item.props.className==="dimension-row");assert.ok(renderToStaticMarkup(emptyChecks).includes("未验证（无检查项）"));assert.equal(ui.requests.length,0);
 }finally{ui.close();}
});

test("reference reader requires the exact workspace, ID and current revision",async()=>{
 for(const draft of [{caseId:"target",workspaceId:"other",revision:1},{caseId:"other",workspaceId:"w",revision:1},{caseId:"target",workspaceId:"w",revision:0},{}])
  await assert.rejects(readDraftReference("w",{caseId:"target",revision:1},async()=>draft),/身份/);
 let calls=0;
 const draft=await readDraftReference("w",{caseId:"target",revision:1},async(method,workspace,params)=>{calls++;assert.equal(method,"case.get");assert.equal(workspace,"w");assert.deepEqual(params,{caseId:"target"});return{caseId:"target",workspaceId:"w",revision:9};});
 assert.equal(draft.revision,9);assert.equal(calls,1);
});

for(const field of ["source","mock","title"]){test(`a late save cannot overwrite later ${field} edits`,async()=>{
 const waiting=deferred(),ui=harness(async()=>waiting.promise,{iteration});
 try{await select(ui);ui.button("保存草稿").props.onClick();await tick();ui.render();
  if(field==="source")input(ui,"TypeScript 源码").props.onChange({target:{value:"// newer source"}});
  if(field==="mock")input(ui,"草稿 Mock scopes JSON").props.onChange({target:{value:'{"fresh":[{"id":"fresh-rule"}]}'}});
  if(field==="title")ui.elements("input").find(item=>item.props["aria-label"]==="用例标题").props.onChange({target:{value:"Newer title"}});
  ui.render();waiting.resolve({...ui.draft,revision:5,iteration});await ui.settle();assert.equal(difference(ui).dirty,true);assert.equal(difference(ui).draft.revision,5);
  if(field==="source")assert.match(input(ui,"TypeScript 源码").props.value,/newer source/);
  if(field==="mock")assert.match(input(ui,"草稿 Mock scopes JSON").props.value,/fresh-rule/);
  if(field==="title")assert.equal(ui.elements("input").find(item=>item.props["aria-label"]==="用例标题").props.value,"Newer title");
 }finally{ui.close();}
});}
test("a mismatched save response cannot change local identity or enable trial",async()=>{
 const ui=harness(async()=>({...ui.draft,workspaceId:"other",revision:5}),{iteration});
 try{await select(ui);input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"local remains\",{requires:{}},async()=>{});"}});await ui.settle();ui.button("在设备上试跑草稿").props.onClick();await ui.settle();assert.equal(reviewForm(ui),undefined);assert.equal(difference(ui).draft.revision,4);assert.equal(input(ui,"TypeScript 源码").props.value,"import {test} from '@vilox/test';test(\"local remains\",{requires:{}},async()=>{});");assert.match(ui.errors[0].message,/身份或版本不一致/);}finally{ui.close();}
});

test("actual editor export shares the guarded save and downloads only its exact returned revision",async()=>{
 const archive={archiveBase64:Buffer.from("PK exact bytes").toString("base64"),fileName:"search.zip",contentType:"application/zip"};
 const downloads=[],originalDocument=globalThis.document,create=URL.createObjectURL,revoke=URL.revokeObjectURL;
 const anchor={click(){downloads.push(this.download);},remove(){}};
 globalThis.document={createElement(){return anchor;},body:{appendChild(){}}};URL.createObjectURL=()=>"blob:export";URL.revokeObjectURL=()=>{};
 const ui=harness(async(method,_workspace,params)=>method==="case.save"?{...ui.draft,...params,revision:5,iteration}:archive,{iteration});
 try{await select(ui);input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"export latest source\",{requires:{}},async()=>{});"}});input(ui,"草稿 Mock scopes JSON").props.onChange({target:{value:'{"search":[{"id":"new-mock"}]}'}});await ui.settle();
  ui.button("导出 TypeScript 与 Mock").props.onClick();await ui.settle();assert.deepEqual(ui.requests.map(item=>item[0]),["case.save","case.exportTS"]);assert.equal(ui.requests[0][2].source,"import {test} from '@vilox/test';test(\"export latest source\",{requires:{}},async()=>{});");assert.equal(Object.hasOwn(ui.requests[0][2],"inputs"),false);assert.deepEqual(ui.requests[0][2].mockScopes,{search:[{id:"new-mock"}]});assert.deepEqual(ui.requests[1],["case.exportTS","w",{caseId:"search",expectedRevision:5}]);assert.deepEqual(downloads,["search.zip"]);assert.equal(ui.errors.length,0);
 }finally{ui.close();if(originalDocument===undefined)delete globalThis.document;else globalThis.document=originalDocument;URL.createObjectURL=create;URL.revokeObjectURL=revoke;}
});
for(const failure of ["invalid-mock","save-failed","late-edit"]){test(`export ${failure} never exports the previously saved draft`,async()=>{
 const waiting=deferred(),ui=harness(async()=>{if(failure==="save-failed")throw new Error("save failed");return waiting.promise;},{iteration});
 try{await select(ui);if(failure==="invalid-mock"){input(ui,"草稿 Mock scopes JSON").props.onChange({target:{value:"[]"}});await ui.settle();}ui.button("导出 TypeScript 与 Mock").props.onClick();
  if(failure==="late-edit"){await tick();ui.render();input(ui,"TypeScript 源码").props.onChange({target:{value:"import {test} from '@vilox/test';test(\"newer than export save\",{requires:{}},async()=>{});"}});ui.render();waiting.resolve({...ui.draft,revision:5,iteration});}
  await ui.settle();assert.deepEqual(ui.requests.map(item=>item[0]),failure==="invalid-mock"?[]:["case.save"]);assert.equal(ui.errors.length,1);
 }finally{ui.close();}
});}
