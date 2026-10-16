import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,rm,readFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {AndroidDriver,ActionRejectedError,type Driver} from '@vilox/device/integration';
import {ActionSchema,type Action,type Device,type Element,type Observation} from '@vilox/device/protocol';
import {RunSpecSchema,WrightCorePolicy} from '@vilox/wright';
import {normalizeTree,SUPPORTED_COLLECTOR_REVISION} from '../../packages/device/dist/android-tree.js';
import {CaseExecutor} from '../../packages/wright/dist/case-executor.js';
import {EvidenceCollector} from '../../packages/wright/dist/evidence.js';
import {VerdictEngine} from '../../packages/wright/dist/verdict.js';
import {modelObservation} from '../../packages/wright/dist/observation.js';
import {Store} from '../store.js';

const device:Device={id:'text-limit-fixture',platform:'android',kind:'simulator',name:'Controlled text fixture',status:'device'},appId='dev.vilox.demo';
const nativeNode=(limit?:unknown)=>({nodeId:'field',class:'EditText','resource-id':'field',text:'',bounds:[10,10,90,60],editable:true,enabled:true,visible:true,...(limit===undefined?{}:{maxTextLength:limit})});
let observationSequence=0;
function observation(value='',limit?:number,password=false):Observation{
 const element:Element={id:'field',nativeId:'field',className:'EditText',resourceId:'field',text:password?'':value,textAvailable:!password,description:'',password,editable:true,enabled:true,visible:true,focused:true,clickable:true,bounds:[10,10,90,60],...(limit===undefined?{}:{maxTextLength:limit})};
 return{id:'observation_'+(++observationSequence),deviceId:device.id,appId,at:new Date().toISOString(),width:100,height:100,tree:'{}',treeComplete:true,elements:[element]};
}

test('official known text capacity reaches normalized Elements and model observations without inventing an unknown limit',async()=>{
 for(const limit of [0,10000]){const element=normalizeTree(nativeNode(limit),true)[0]!;assert.equal(element.maxTextLength,limit);assert.equal(modelObservation({...observation(),elements:[element]}).elements[0]!.maxTextLength,limit);}
 for(const limit of [undefined,-1,-200,1.5,'5000',null])assert.equal(normalizeTree(nativeNode(limit),true)[0]!.maxTextLength,undefined);
 const hierarchy=await readFile('agents/android/src/dev/vilox/helper/artemis/HierarchyDumper.java','utf8'),node=await readFile('agents/android/src/dev/vilox/helper/artemis/A11yNode.java','utf8'),demo=await readFile('android-demo/src/dev/vilox/demo/MainActivity.java','utf8'),helper=await readFile('android-helper/src/dev/vilox/helper/NativeInput.java','utf8');
 assert.match(hierarchy,/snapshot\.maxTextLength\s*=\s*node\.getMaxTextLength\(\)/);assert.match(node,/if \(maxTextLength >= 0\) obj\.put\("maxTextLength", maxTextLength\)/);
 assert.ok(demo.indexOf('input.setFilters(new InputFilter[]{new InputFilter.LengthFilter(10000)})')>demo.indexOf('input.setSingleLine(true)'));
 assert.ok(helper.indexOf('requireTextCapacity(value.length()')<helper.indexOf('dispatching(); if (!field.performAction'));
 assert.match(await readFile('android-helper/src/dev/vilox/helper/TreeService.java','utf8'),new RegExp(`COLLECTOR_REVISION = ${SUPPORTED_COLLECTOR_REVISION}`));assert.match(await readFile('android-helper/AndroidManifest.xml','utf8'),new RegExp(`versionCode="${SUPPORTED_COLLECTOR_REVISION}"`));
});

test('Wright checks whole fill and secret before the first chunk, and preserves fitting or unknown capacity behavior',async()=>{
 for(const example of [{limit:5000,text:'a'.repeat(6000),rejected:true},{limit:6000,text:'a'.repeat(6000),rejected:false},{limit:undefined,text:'a'.repeat(6000),rejected:false},{limit:0,text:'a',rejected:true},{limit:0,text:'',rejected:false},{limit:3,text:'😀😀',rejected:true}]){
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-text-capacity-')),store=new Store(root);await store.init();let value='';const writes:Action[]=[];
  const driver:Driver={device,validatesCurrentContext:true,launch:async()=>{},observe:async()=>observation(value,example.limit),act:async action=>{writes.push(action);if(action.type==='fill')value=action.text;else if(action.type==='append')value+=action.text;},createRecording:()=>{throw new Error('Unexpected recording');}};
  const spec=RunSpecSchema.parse({id:'limit-run',projectId:'limit-project',planId:'limit-plan',caseIds:['input'],deviceId:device.id,appId,platform:device.platform,createdAt:new Date().toISOString()}),executor=new CaseExecutor(driver,new EvidenceCollector(store,'attempt'),new VerdictEngine(new WrightCorePolicy()),spec);
  try{
   const action={type:'fill' as const,selector:{resourceId:'field'},text:example.text,timeoutMs:1000};
   if(example.rejected){await assert.rejects(executor.performAction('fill','Fill whole value',action,observation(value,example.limit),Date.now()+2000),error=>error instanceof ActionRejectedError&&error.dispatched===false);assert.equal(writes.length,0);}
   else{await executor.performAction('fill','Fill whole value',action,observation(value,example.limit),Date.now()+2000);assert.equal(value,example.text);assert.ok(writes.every(action=>action.type!=='fill'&&action.type!=='append'||action.finalTextLength===example.text.length));}
  }finally{store.close();await rm(root,{recursive:true,force:true});}
 }
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-secret-capacity-')),store=new Store(root);await store.init();let writes=0;const secret='private-value';
 const driver:Driver={device,validatesCurrentContext:true,launch:async()=>{},observe:async()=>observation('',3,true),act:async()=>{writes++;},createRecording:()=>{throw new Error('Unexpected recording');}};
 const spec=RunSpecSchema.parse({id:'secret-run',projectId:'limit-project',planId:'limit-plan',caseIds:['secret'],deviceId:device.id,appId,platform:device.platform,createdAt:new Date().toISOString()}),executor=new CaseExecutor(driver,new EvidenceCollector(store,'attempt'),new VerdictEngine(new WrightCorePolicy()),spec,undefined,()=>secret);
 try{await assert.rejects(executor.performAction('secret','Secret input',{type:'fill_secret',selector:{resourceId:'field'},secretName:'password',timeoutMs:1000},observation('',3,true),Date.now()+2000),error=>error instanceof ActionRejectedError&&error.dispatched===false);assert.equal(writes,0);assert.equal(JSON.stringify(await store.events('attempt')).includes(secret),false);}
 finally{store.close();await rm(root,{recursive:true,force:true});}
});

test('fill admission honors its declared deadline when native stability observation exceeds five seconds',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-input-admission-')),store=new Store(root);await store.init();let value='',reads=0;const writes:Action[]=[];
 const driver:Driver={device,validatesCurrentContext:true,launch:async()=>{},observe:async()=>{if(++reads===1)await new Promise(resolve=>setTimeout(resolve,5200));return observation(value);},act:async action=>{writes.push(action);if(action.type==='fill')value=action.text;},createRecording:()=>{throw new Error('Unexpected recording');}};
 const spec=RunSpecSchema.parse({id:'admission-run',projectId:'limit-project',planId:'limit-plan',caseIds:['input'],deviceId:device.id,appId,platform:device.platform,createdAt:new Date().toISOString()}),executor=new CaseExecutor(driver,new EvidenceCollector(store,'attempt'),new VerdictEngine(new WrightCorePolicy()),spec);
 try{
  await executor.performAction('fill','Fill within declared deadline',{type:'fill',selector:{resourceId:'field'},text:'Vilox',timeoutMs:10000},observation(),Date.now()+12000);
  assert.equal(value,'Vilox');assert.equal(writes.length,1);assert.equal(writes[0]!.type,'fill');
  const events=await store.events('attempt');assert.equal(events.filter(event=>event.type==='action_completed').length,1);
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});

test('Android carries the whole value intent to fresh native admission and never mutates or replays after a shrinking limit',async()=>{
 const driver=new AndroidDriver(device),initial=observation('',10000),receipts:Record<string,unknown>[]=[],mutations:string[]=[];
 driver.observe=async()=>observation('',5000);driver.shell=async()=>{throw new Error('No fallback input is allowed');};
 (driver as any).treeReader.action=async(payload:Record<string,unknown>)=>{receipts.push(payload);if(Number(payload.finalTextLength)>5000)throw new ActionRejectedError('TEXT_LIMIT_EXCEEDED');mutations.push(String(payload.text));return true;};
 try{
  await assert.rejects(driver.act({type:'fill',observationId:initial.id,elementId:'field',text:'a'.repeat(4000),finalTextLength:10000},initial),error=>error instanceof ActionRejectedError&&error.dispatched===false);
  assert.equal(receipts.length,1);assert.equal(receipts[0]!.finalTextLength,10000);assert.equal(String(receipts[0]!.text).length,4000);assert.deepEqual(mutations,[]);
  assert.equal(ActionSchema.safeParse({type:'fill',observationId:initial.id,elementId:'field',text:'abcd',finalTextLength:3}).success,false);
  assert.equal(ActionSchema.safeParse({type:'fill',observationId:initial.id,elementId:'field',text:'abcd',finalTextLength:10001}).success,false);
 }finally{await driver.close();}
});
