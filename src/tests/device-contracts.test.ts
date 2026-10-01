import test from 'node:test';
import assert from 'node:assert/strict';
import {normalizeTree,redactAndroidTree} from '../../packages/device/dist/android-tree.js';
import {parseElements} from '../../packages/device/dist/index.js';
import {selectElements,resolveFresh,waitForTarget,TargetWaitError,SelectorSchema} from '@vela/device/selectors';
import {targetGeometry,targetRect} from '../../packages/device/dist/viewport.js';
import {evaluateCondition} from '../../packages/device/dist/condition.js';
import {evaluate} from '../oracles.js';
import {CheckSchema,type Observation} from '../contracts.js';
import {deviceCapabilities} from '../../packages/device/dist/capabilities.js';
const raw={text:'卡片',enabled:true,visible:true,bounds:[0,0,200,300],children:[{text:'下载',enabled:false,visible:true,bounds:[0,0,100,40],selected:false},{text:'隐藏',enabled:true,visible:false,bounds:[0,50,100,80]}]};
const observation=():Observation=>({id:'obs',deviceId:'test',at:new Date().toISOString(),appId:'app.test',width:200,height:300,tree:'',treeComplete:true,treeScope:'visible-accessibility-windows',elements:normalizeTree(raw)});
test('planned selectors reject roles that no device adapter emits, without rewriting expectations',()=>{
 assert.equal(SelectorSchema.safeParse({text:'For You',role:'tab'}).success,false);
 assert.equal(SelectorSchema.safeParse({text:'For You',within:{role:'card'}}).success,false);
 assert.deepEqual(SelectorSchema.parse({text:'For You'}),{text:'For You'});
 assert.equal(CheckSchema.safeParse({id:'tab',kind:'ui_element',description:'For You is visible',elementSelector:{text:'For You',role:'tab'},elementState:'visible',expected:true}).success,false);
 assert.equal(SelectorSchema.safeParse({role:'textbox'}).success,true);
});
test('text expectations remain strings and malformed historical checks cannot become App failures or passes',()=>{
 const raw={id:'text',kind:'ui_text',description:'For You is visible',target:'For You',expected:true};
 assert.equal(CheckSchema.safeParse(raw).success,false);
 const proper=CheckSchema.parse({...raw,expected:'For You'});
 const base=observation(),observed={...base,elements:[{...base.elements[0]!,text:'For You',visible:true}]};
 assert.equal(evaluate(proper,observed,undefined).verdict,'passed');
 assert.equal(evaluate({...proper,expected:true},observed,undefined).verdict,'blocked');
 assert.equal(evaluate({...proper,operator:'contains',expected:'',target:''},observed,undefined).verdict,'blocked');
 assert.equal(evaluate({...proper,expected:'Missing'},observed,undefined).verdict,'failed');
 assert.equal(CheckSchema.safeParse({...proper,operator:'gte'}).success,false);
 assert.equal(CheckSchema.safeParse({id:'element',kind:'ui_element',description:'visible',elementSelector:{text:'For You'},elementState:'visible',expected:'true'}).success,false);
});
test('disabled control exists; unknown or truncated snapshots cannot prove absence',()=>{
 const obs=observation();
 const check=CheckSchema.parse({id:'absent',kind:'ui_text',description:'按钮不存在',target:'下载',operator:'absent'});
 assert.equal(evaluate(check,obs,undefined).verdict,'failed');
 assert.equal(evaluate({...check,target:'没有'}, {...obs,treeComplete:false},undefined).verdict,'inconclusive');
 assert.equal(evaluate({...check,target:'没有'},obs,undefined).verdict,'passed');
 const state=CheckSchema.parse({id:'state',kind:'ui_element',description:'禁用',elementSelector:{text:'下载'},elementState:'enabled',expected:false});
 assert.equal(evaluate(state,obs,undefined).verdict,'passed');
 assert.equal(evaluate({...state,elementState:'focused'},obs,undefined).verdict,'inconclusive');
});
test('compact snapshots cannot prove absence or actionable geometry from missing nodes',()=>{
 const obs=observation();
 const target={...obs.elements[1]!,enabled:true,visible:true};
 const compact={...obs,elements:[target],filteredElements:2,omittedElements:0};
 assert.deepEqual(evaluateCondition(compact,{selector:{text:'没有'},state:'absent'}).status,'inconclusive');
 assert.deepEqual(evaluateCondition(compact,{selector:{text:'下载'},state:'actionable'}).reason,'partial_geometry');
 assert.equal(evaluateCondition({...compact,elements:[{...target,enabled:false}]},{selector:{text:'下载'},state:'actionable'}).status,'unmatched');
});
test('scoped selectors preserve hierarchy and reject duplicate containers',()=>{
 const elements=normalizeTree([raw,{...raw,text:'另一张卡片'}]);
 assert.equal(selectElements(elements,{text:'下载'}).length,2);
 assert.equal(selectElements(elements,{text:'下载',within:{text:'卡片'}}).length,1);
 assert.throws(()=>selectElements(normalizeTree([raw,raw]),{text:'下载',within:{text:'卡片'}}),/ambiguous/);
});
test('disabled and moved targets cannot dispatch even with unique text',()=>{
 const obs=observation(),target=obs.elements[1]!;
 assert.throws(()=>resolveFresh(target,obs,obs),/disabled/);
 const enabled={...target,enabled:true};
 assert.throws(()=>resolveFresh(enabled,{...obs,elements:[enabled]},{...obs,elements:[{...enabled,bounds:[50,0,150,40]}]}),/moved/);
});
test('stability timeout never becomes permission to act',async()=>{
 let position=0;
 await assert.rejects(waitForTarget(async()=>({...observation(),elements:[{...observation().elements[1]!,enabled:true,bounds:[(position+=10),0,100,40]}]}),{text:'下载'},{timeoutMs:120,actionable:true}),/Timed out/);
});
test('target wait diagnoses the final observation without weakening occlusion or absence guards',async()=>{
 const base=observation(),target={...base.elements[1]!,id:'target',enabled:true,visible:true,clickable:true,bounds:[0,0,100,40] as [number,number,number,number]};
 const overlay={...target,id:'overlay',parentId:undefined,text:'overlay',bounds:[0,0,100,40] as [number,number,number,number]};
 const scenarios:[string,Observation['elements']][]=[
  ['occluded',[target,overlay]],['disabled',[{...target,enabled:false}]],['hidden',[{...target,visible:false}]],
  ['clipped',[{...target,bounds:[300,0,400,40]}]],['not_found',[]],['ambiguous',[target,{...target,id:'other'}]],
 ];
 for(const [reason,elements] of scenarios){
  const current:Observation={...base,id:'current-'+reason,treeComplete:false,elements:structuredClone(elements)};
  await assert.rejects(waitForTarget(async()=>current,{text:'下载'},{timeoutMs:20,actionable:true}),error=>{
   assert.ok(error instanceof TargetWaitError);assert.equal(error.dispatched,false);assert.equal(error.diagnostic.reason,reason);
   assert.equal(error.diagnostic.observationId,current.id);assert.equal(error.diagnostic.treeComplete,false);
   if(reason==='occluded')assert.deepEqual(error.diagnostic.blockerIds,['overlay']);
   return true;
  });
 }
 const partial={...base,elements:[target,{...overlay,bounds:[0,0,50,40] as [number,number,number,number]}]};
 assert.deepEqual(targetRect(target,partial),[50,0,100,40]);assert.deepEqual(targetGeometry(target,partial),{rect:[50,0,100,40]});
});
test('a disappearing occluder can become actionable within the original wait budget',async()=>{
 const base=observation(),target={...base.elements[1]!,id:'target',enabled:true,clickable:true};let reads=0;
 const result=await waitForTarget(async()=>({...base,id:'fresh-'+(++reads),elements:reads===1?[target,{...target,id:'overlay',text:'overlay'}]:[target]}),{text:'下载'},{timeoutMs:1000,actionable:true});
 assert.ok(reads>=2);assert.equal(result.element.id,'target');
});
test('cancellation arriving during a native read cannot return an actionable target',async()=>{
 let cancelled=false;
 await assert.rejects(waitForTarget(async()=>{cancelled=true;return observation();},{text:'卡片'},{timeoutMs:1000,cancelled:()=>cancelled}),/cancelled/);
});
test('XML preserves disabled, selected and parent identity',()=>{
 const nodes=parseElements('<hierarchy><node text="parent" bounds="[0,0][100,100]"><node text="child" enabled="false" selected="true" bounds="[0,0][50,50]"/></node></hierarchy>');
 assert.equal(nodes.length,2);assert.equal(nodes[1]!.enabled,false);assert.equal(nodes[1]!.selected,true);assert.equal(nodes[1]!.parentId,nodes[0]!.id);
});
test('UIAutomator XML role selectors distinguish Android labels, native inputs and custom editable nodes',()=>{
 const elements=parseElements('<hierarchy><node text="Search" class="android.widget.TextView" editable="false" bounds="[0,0][100,30]"/><node text="old" class="android.widget.EditText" editable="true" bounds="[0,40][200,80]"/><node text="readonly" class="android.widget.EditText" editable="false" bounds="[0,90][200,130]"/><node text="custom" class="com.example.PinEntry" editable="true" bounds="[0,140][200,180]"/><node text="unknown" class="com.example.TextView" editable="false" bounds="[0,190][200,230]"/></hierarchy>');
 const textboxes=selectElements(elements,{role:'textbox'}),labels=selectElements(elements,{role:'text'});
 assert.deepEqual(textboxes.map(e=>e.className),['android.widget.EditText','android.widget.EditText']);
 assert.equal(textboxes[1]!.editable,false,'read-only native input retains its semantic role and native editability');
 assert.equal(labels.length,1);assert.equal(labels[0]!.className,'android.widget.TextView');
 assert.equal(elements.find(e=>e.text==='custom')!.editable,true);assert.equal(elements.find(e=>e.text==='custom')!.role,undefined,'editable unknown classes retain the native fact without acquiring an inferred role');
 assert.equal(elements.find(e=>e.text==='unknown')!.role,undefined,'unknown classes do not inherit roles from a name suffix');
});
test('Android password normalizers redact published text and descriptions in JSON and XML',()=>{
 const marker='fixture-only-sensitive-marker';
 const json=redactAndroidTree(JSON.stringify({hierarchy:[{class:'android.widget.EditText',password:true,text:marker,contentDescription:marker,hint:marker,placeholder:marker,bounds:[0,0,20,20]}]}),'json');
 const xml=redactAndroidTree(`<hierarchy><node class="android.widget.EditText" password="true" text="${marker}" content-desc="${marker}" hint="${marker}" placeholder="${marker}" bounds="[0,0][20,20]"/></hierarchy>`,'xml');
 assert.equal(json.includes(marker),false);assert.equal(xml.includes(marker),false);
 const normalized=normalizeTree([{className:'android.widget.EditText',password:true,text:marker,contentDescription:marker,bounds:[0,0,20,20]}])[0]!;
 assert.equal(normalized.password,true);assert.equal(normalized.text,'');assert.equal(normalized.description,'');
});
test('malformed Android JSON errors do not echo source data',()=>{
 const marker='synthetic-sensitive',malformed=`{"text":"${marker}",,}`;
 assert.throws(()=>redactAndroidTree(malformed,'json'),error=>error instanceof Error&&error.message==='Invalid Android JSON tree'&&!('cause' in error));
});
test('mismatched Android XML errors do not echo source tags',()=>{
 const marker='synthetic-sensitive',malformed=`<root><${marker}></other></root>`;
 assert.throws(()=>redactAndroidTree(malformed,'xml'),error=>error instanceof Error&&/^Invalid Android XML tree at \d+:\d+$/.test(error.message)&&!error.message.includes(marker));
});
test('Android XML redaction inherits numeric secure flags without changing ordinary sibling semantics',()=>{
 const secret='fixture-xml-private-value',description='fixture-xml-private-description',hint='fixture-xml-private-hint';
 const source=`<hierarchy><node class="android.widget.FrameLayout" password="1" text="${secret}" content-desc="${description}" hint="${hint}"><node class="android.widget.TextView" text="${secret}" content-desc="${description}" hint="${hint}" bounds="[0,0][80,30]"/><node class="android.widget.EditText" resource-id="protected-input" editable="true" text="${secret}" hint="${hint}" bounds="[0,40][80,80]"/></node><node class="android.widget.TextView" resource-id="ordinary" text="ordinary-sibling" bounds="[0,90][80,120]"/></hierarchy>`;
 const safe=redactAndroidTree(source,'xml');assert.ok(!safe.includes(secret));assert.ok(!safe.includes(description));assert.ok(!safe.includes(hint));
 const elements=parseElements(safe),protectedNodes=elements.filter(element=>element.resourceId==='protected-input'||element.className==='android.widget.TextView'&&element.password);
 assert.equal(protectedNodes.length,2);assert.ok(protectedNodes.every(element=>element.password&&element.text===''&&element.description===''&&element.hint===''));
 const sibling=elements.find(element=>element.resourceId==='ordinary')!;assert.equal(sibling.text,'ordinary-sibling');assert.equal(sibling.password,false);assert.equal(sibling.className,'android.widget.TextView');
 assert.throws(()=>redactAndroidTree('<hierarchy><node></hierarchy>','xml'),/Invalid Android XML tree/);
});

test('prepared iOS devices support UI while network and physical recording stay unavailable',()=>{
 const base={id:'x',name:'x',platform:'ios' as const,kind:'simulator' as const,status:'device'};
 assert.equal(deviceCapabilities(base).actions,true);assert.equal(deviceCapabilities(base).network,false);assert.equal(deviceCapabilities({...base,kind:'physical'}).actions,true);assert.equal(deviceCapabilities({...base,kind:'physical'}).recording,false);assert.equal(deviceCapabilities({...base,kind:'physical',status:'driver_unavailable'}).actions,false);
});

test('unchanged local target tolerates unrelated screen animation but not local drift',async()=>{
 const {deflateSync}=await import('node:zlib');const {sameTargetRegion}=await import('../../packages/device/dist/pixels.js');
 function png(change:number){const header=Buffer.alloc(13);header.writeUInt32BE(200,0);header.writeUInt32BE(200,4);header[8]=8;header[9]=6;const rows=Buffer.alloc(200*801);if(change>=0)rows[Math.floor(change/200)*801+1+(change%200)*4]=255;const chunk=(name:string,data:Buffer)=>{const b=Buffer.alloc(data.length+12);b.writeUInt32BE(data.length,0);b.write(name,4);data.copy(b,8);return b};return Buffer.concat([Buffer.from('89504e470d0a1a0a','hex'),chunk('IHDR',header),chunk('IDAT',deflateSync(rows)),chunk('IEND',Buffer.alloc(0))]);}
 assert.equal(sameTargetRegion(png(-1),png(0),.5,.5),true);
 assert.equal(sameTargetRegion(png(-1),png(20100),.5,.5),false);
 assert.equal(sameTargetRegion(Buffer.from('bad'),png(0),.5,.5),false);
});

test('device lease retains ownership and safely archives a dead owner',async()=>{
 const {mkdtemp,writeFile,mkdir,readdir}=await import('node:fs/promises');const {tmpdir}=await import('node:os');const path=await import('node:path');const {DeviceLock}=await import('../devices.js');const {Store,bytesHash}=await import('../store.js');
 const store=new Store(await mkdtemp(path.join(tmpdir(),'mtest-lease-')));await store.init();await mkdir(store.file('locks'));
 await writeFile(store.file('locks',bytesHash(Buffer.from('lease-device'))+'.json'),JSON.stringify({pid:2147483647,token:'dead'}));
 const first=new DeviceLock();await first.acquire(store,'lease-device');await assert.rejects(new DeviceLock().acquire(store,'lease-device'),/owned/);await first.release();
 assert.equal((await readdir(store.file('locks'))).filter(f=>f.includes('abandoned')).length,1);
});

test('a target returned after the wait deadline does not dispatch',async()=>{
 await assert.rejects(waitForTarget(async()=>{await new Promise(r=>setTimeout(r,25));return observation();},{text:'卡片'},{timeoutMs:10}),/Timed out/);
});

test('target wait can recover a read-only collector timeout within its existing deadline',async()=>{
 let reads=0;const base=observation();
 const result=await waitForTarget(async()=>++reads===1?{...base,elements:[],treeError:'READ_TIMEOUT'}:base,{text:'卡片'},{timeoutMs:1000,appId:base.appId});
 assert.equal(reads,2);assert.equal(result.element.text,'卡片');
});
test('persistent tree failures retain diagnostic and cannot pass; foreground change is not retried',async()=>{
 const base=observation();
 await assert.rejects(waitForTarget(async()=>({...base,treeError:'READ_TIMEOUT'}),{text:'卡片'},{timeoutMs:20,appId:base.appId}),/Tree unavailable within wait budget: READ_TIMEOUT/);
 let reads=0;await assert.rejects(waitForTarget(async()=>{reads++;return{...base,appId:'other',treeError:'READ_TIMEOUT'};},{text:'卡片'},{timeoutMs:1000,appId:base.appId}),error=>{
  assert.ok(error instanceof TargetWaitError);assert.equal(error.diagnostic.reason,'foreground_changed');
  assert.equal(error.diagnostic.expectedAppId,base.appId);assert.equal(error.diagnostic.actualAppId,'other');
  assert.equal(error.diagnostic.treeError,'READ_TIMEOUT');assert.equal(error.dispatched,false);return true;
 });assert.equal(reads,1);
});

test('executable UI checks reject prose-only targets and distinguish editable from enabled',()=>{
 const input={id:'input',kind:'ui_element',description:'input is editable',target:'search input',elementState:'editable',expected:true};
 assert.throws(()=>CheckSchema.parse(input),/explicit elementSelector/);
 assert.throws(()=>CheckSchema.parse({...input,elementSelector:{}}),/identity/);
 const check=CheckSchema.parse({...input,elementSelector:{role:'textbox'}});
 const state=(editable:boolean|undefined)=>({...observation(),elements:normalizeTree([{className:'android.widget.EditText',text:'',enabled:true,visible:true,editable,bounds:[0,0,100,40]}])});
 assert.equal(evaluate(check,state(true),undefined).verdict,'passed');
 assert.equal(evaluate(check,state(false),undefined).verdict,'failed');
 assert.equal(evaluate(check,state(undefined),undefined).verdict,'inconclusive');
 const ambiguous=state(true);ambiguous.elements.push({...ambiguous.elements[0]!,id:'duplicate'});
 assert.equal(evaluate(check,ambiguous,undefined).verdict,'inconclusive');
});
