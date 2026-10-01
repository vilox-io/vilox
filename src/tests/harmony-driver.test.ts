import test from 'node:test';import assert from 'node:assert/strict';
import {harmonyTree,harmonyEntry,HarmonyDriver} from '../../packages/device/dist/harmony.js';
import {selectElements} from '@vela/device/selectors';
import {evaluateCondition} from '../../packages/device/dist/condition.js';
import {targetGeometry} from '../../packages/device/dist/viewport.js';
const root=(children:any[])=>({attributes:{bounds:'[0,0][400,800]'},children});
const window=(children:any[]=[],bundle='app.test')=>({attributes:{bounds:'[0,0][400,800]',focused:'true',bundleName:bundle},children});
test('Harmony preserves ancestry, raw identities and redacts secret fields',()=>{
 const o=harmonyTree(root([window([{attributes:{bounds:'[5,5][100,60]',type:'TextInput',id:'password',password:'true',text:'secret',description:'secret',enabled:'true',visible:'true'}}])]));
 assert.equal(o.appId,'app.test');assert.equal(o.treeComplete,false);assert.equal(o.elements[2]!.parentId,'1');assert.equal(o.elements[2]!.packageName,'app.test');assert.equal(o.elements[2]!.text,'');assert.equal(o.elements[2]!.description,'');
 assert.equal(evaluateCondition(o,{selector:{text:'hidden target'},state:'absent'}).status,'inconclusive');
 assert.throws(()=>harmonyTree(root([window([], 'one'),window([],'two')])),/ambiguous/);
 assert.throws(()=>harmonyTree({}),/geometry/);
});
test('Harmony launch resolves the bundle declared entry, without invented abilities',()=>{
 assert.deepEqual(harmonyEntry('bundle:\n'+JSON.stringify({name:'app.test',entryModuleName:'entry',versionCode:7,versionName:'1.0',hapModuleInfos:[{moduleName:'entry',mainElementName:'MainAbility'}]}),'app.test'),{module:'entry',ability:'MainAbility',versionCode:7,versionName:'1.0'});
 assert.throws(()=>harmonyEntry('{"name":"other"}','app.test'),/identity/);
 assert.throws(()=>harmonyEntry('{"name":"app.test"}','app.test'),/entry/);
 assert.throws(()=>harmonyEntry('error: failed to get information','app.test'),/未安装/);
});
test('Harmony role selectors use exact input types and preserve native read-only state',()=>{
 const observation=harmonyTree(root([window([
  {attributes:{bounds:'[10,10][180,50]',type:'Text',id:'label',text:'Label'}},
  {attributes:{bounds:'[10,60][180,100]',type:'TextInput',id:'input',editable:'true',text:'value'}},
  {attributes:{bounds:'[10,110][180,150]',type:'TextArea',id:'area',isEditable:'false',text:'readonly'}},
  {attributes:{bounds:'[10,160][180,200]',type:'Search',id:'search',editable:'false'}},
  {attributes:{bounds:'[10,210][180,250]',type:'SearchIcon',id:'icon'}},
  {attributes:{bounds:'[10,260][180,300]',type:'CustomTextInput',id:'custom',editable:'true'}}
 ])]));
 const inputs=selectElements(observation.elements,{role:'textbox'});
 assert.deepEqual(inputs.map(element=>element.className),['TextInput','TextArea','Search']);
 assert.equal(inputs.find(element=>element.className==='TextArea')!.editable,false);
 assert.equal(inputs.find(element=>element.className==='Search')!.editable,false);
 assert.equal(selectElements(observation.elements,{role:'text'}).length,1);
 assert.equal(observation.elements.find(element=>element.className==='SearchIcon')!.role,undefined);
 assert.equal(observation.elements.find(element=>element.className==='CustomTextInput')!.editable,true);
 assert.equal(observation.elements.find(element=>element.className==='CustomTextInput')!.role,undefined);
});
test('Harmony nested paint order does not let a background catch-all block a foreground control',()=>{
 const background={attributes:{bounds:'[0,0][400,800]',type:'Stack',clickable:'true',visible:'true',zIndex:'0',hostWindowId:'7'}};
 const button={attributes:{bounds:'[100,100][200,150]',type:'Button',id:'front',clickable:'true',visible:'true',enabled:'true',zIndex:'0',hostWindowId:'7'}};
 const column={attributes:{bounds:'[0,0][400,800]',type:'Column',zIndex:'0',hostWindowId:'7'},children:[button]};
 const base={...harmonyTree(root([window([{attributes:{bounds:'[0,0][400,800]',type:'Stack'},children:[background,column]}])])),visibilityModel:'per-node' as const};
 const target=base.elements.find(e=>e.resourceId==='front')!;
 assert.deepEqual(targetGeometry(target,base),{rect:[100,100,200,150]});
 const overlay={attributes:{bounds:'[0,0][400,800]',type:'Stack',clickable:'true',visible:'true',zIndex:'0',hostWindowId:'7'}};
 const covered={...harmonyTree(root([window([{attributes:{bounds:'[0,0][400,800]',type:'Stack'},children:[background,column,overlay]}])])),visibilityModel:'per-node' as const};
 assert.equal(targetGeometry(covered.elements.find(e=>e.resourceId==='front')!,covered).reason,'occluded');
});
test('Harmony read-only native input rejects fill before UiTest mutation dispatch',async()=>{
 const device={id:'harmony-fixture',name:'fixture',platform:'harmony' as const,kind:'physical' as const,status:'device'};
 let mutations=0;
 const driver=new HarmonyDriver(device,()=>({source:'harmony-uitest-cli',inputText:async()=>{mutations++;}} as any));
 const tree=harmonyTree(root([window([{attributes:{bounds:'[10,10][180,50]',type:'TextInput',id:'read-only',editable:'false',enabled:'true',text:'value'}}])]));
 const observation:any={...tree,id:'obs',deviceId:device.id,at:new Date().toISOString()};
 driver.observe=async()=>observation;
 const target=observation.elements.find((element:any)=>element.resourceId==='read-only');
 await assert.rejects(driver.act({type:'fill',observationId:observation.id,elementId:target.id,text:'next'},observation),/non-password editable field/);
 assert.equal(mutations,0);
});
test('Harmony fill uses one native replacement and requires exact readback without replay',async()=>{
 for(const requested of ['中文 🎯','']){
  for(const mismatch of [false,true]){
   const device={id:'harmony-fixture',name:'fixture',platform:'harmony' as const,kind:'simulator' as const,status:'device'};
   const calls:{api:string,args:unknown[]}[]=[];
   const driver=new HarmonyDriver(device,()=>({source:'harmony-uitest-cli',inputText:async(_target:any,_x:number,_y:number,text:string)=>{calls.push({api:'inputText',args:[text]});}} as any));
   const tree=harmonyTree(root([window([{attributes:{bounds:'[10,10][180,50]',type:'TextInput',id:'input',editable:'true',enabled:'true',text:'old'}}])]));
   const observation:any={...tree,id:'obs',deviceId:device.id,at:new Date().toISOString()};
   const target=observation.elements.find((element:any)=>element.resourceId==='input');
   driver.observe=async()=>calls.length?{...observation,elements:observation.elements.map((e:any)=>e===target?{...e,text:mismatch?'unexpected':requested}:e)}:observation;
   const action=driver.act({type:'fill',observationId:'obs',elementId:target.id,text:requested},observation);
   if(mismatch)await assert.rejects(action,/readback mismatch; no replay/);else await action;
   assert.deepEqual(calls,[{api:'inputText',args:[requested]}]);
  }
 }
});
test('Harmony fill skips an already-matching value from the fresh observation',async()=>{
 const device={id:'harmony-fixture',name:'fixture',platform:'harmony' as const,kind:'simulator' as const,status:'device'};
 let mutations=0;
 const driver=new HarmonyDriver(device,()=>({source:'harmony-uitest-cli',inputText:async()=>{mutations++;}} as any));
 const tree=harmonyTree(root([window([{attributes:{bounds:'[10,10][180,50]',type:'TextInput',id:'input',editable:'true',enabled:'true',text:'already'}}])]));
 const observation:any={...tree,id:'obs',deviceId:device.id,at:new Date().toISOString()};
 const target=observation.elements.find((element:any)=>element.resourceId==='input');
 driver.observe=async()=>observation;
 await driver.act({type:'fill',observationId:'obs',elementId:target.id,text:'already'},observation);
 assert.equal(mutations,0);
});

test('Harmony missing native text cannot pass an empty fill or become an append prefix',async()=>{
 const device={id:'harmony-value-fixture',name:'fixture',platform:'harmony' as const,kind:'simulator' as const,status:'device'};let mutations=0;
 const driver=new HarmonyDriver(device,()=>({source:'harmony-uitest-cli',inputText:async()=>{mutations++;}} as any));
 const tree=harmonyTree(root([window([{attributes:{bounds:'[10,10][180,50]',type:'TextInput',id:'input',editable:'true',enabled:'true',focused:'true'}}])]));
 const observation:any={...tree,id:'obs',deviceId:device.id,at:new Date().toISOString()};driver.observe=async()=>observation;
 const target=tree.elements.find(element=>element.resourceId==='input')!;assert.equal(target.textAvailable,false);
 await assert.rejects(driver.act({type:'fill',observationId:'obs',elementId:target.id,text:''},observation),/native input value is unavailable/);
 await assert.rejects(driver.act({type:'type',observationId:'obs',text:'append'},observation),/native input value is unavailable/);assert.equal(mutations,0);
});

test('Harmony final missing text is an uncertain readback and cannot prove a clear',async()=>{
 const device={id:'harmony-clear-fixture',name:'fixture',platform:'harmony' as const,kind:'simulator' as const,status:'device'};let mutations=0;
 const driver=new HarmonyDriver(device,()=>({source:'harmony-uitest-cli',inputText:async()=>{mutations++;}} as any));
 const tree=harmonyTree(root([window([{attributes:{bounds:'[10,10][180,50]',type:'TextInput',id:'input',editable:'true',enabled:'true',text:'old'}}])]));
 const observation:any={...tree,id:'obs',deviceId:device.id,at:new Date().toISOString()},target=tree.elements.find(element=>element.resourceId==='input')!;
 driver.observe=async()=>mutations?{...observation,elements:observation.elements.map((e:any)=>e===target?{...e,text:'',textAvailable:false}:e)}:observation;
 await assert.rejects(driver.act({type:'fill',observationId:'obs',elementId:target.id,text:''},observation),/readback mismatch; no replay/);assert.equal(mutations,1);
});

test('a missing native text field cannot turn an unobserved text requirement into a product failure',async()=>{
 const {evaluate}=await import('../oracles.js'),{CheckSchema}=await import('../contracts.js');
 const tree=harmonyTree(root([window([{attributes:{bounds:'[10,10][180,50]',type:'TextInput',id:'input',editable:'true',visible:'true'}}])]));
 const observation:any={...tree,id:'obs',deviceId:'fixture',at:new Date().toISOString()};
 const check=CheckSchema.parse({id:'text',kind:'ui_text',description:'required text',textSource:'text',expected:'required'});
 assert.equal(evaluate(check,observation,undefined).verdict,'inconclusive');
 const known={...tree.elements.at(-1)!,text:'required',textAvailable:true};
 assert.equal(evaluate(check,{...observation,elements:[...tree.elements,known]},undefined).verdict,'passed');
 assert.equal(evaluate({...check,textSource:'description'},observation,undefined).verdict,'failed');
});
