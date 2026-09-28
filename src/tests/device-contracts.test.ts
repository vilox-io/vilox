import test from 'node:test';
import assert from 'node:assert/strict';
import {normalizeTree} from '../../packages/device/dist/android-tree.js';
import {parseElements} from '../../packages/device/dist/index.js';
import {selectElements,resolveFresh,waitForTarget} from '@vela/device/selectors';
import {evaluate} from '../oracles.js';
import {CheckSchema,type Observation} from '../contracts.js';
import {deviceCapabilities} from '../../packages/device/dist/capabilities.js';
const raw={text:'卡片',enabled:true,visible:true,bounds:[0,0,200,300],children:[{text:'下载',enabled:false,visible:true,bounds:[0,0,100,40],selected:false},{text:'隐藏',enabled:true,visible:false,bounds:[0,50,100,80]}]};
const observation=():Observation=>({id:'obs',deviceId:'test',at:new Date().toISOString(),appId:'app.test',width:200,height:300,tree:'',treeComplete:true,treeScope:'visible-accessibility-windows',elements:normalizeTree(raw)});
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
test('XML preserves disabled, selected and parent identity',()=>{
 const nodes=parseElements('<hierarchy><node text="parent" bounds="[0,0][100,100]"><node text="child" enabled="false" selected="true" bounds="[0,0][50,50]"/></node></hierarchy>');
 assert.equal(nodes.length,2);assert.equal(nodes[1]!.enabled,false);assert.equal(nodes[1]!.selected,true);assert.equal(nodes[1]!.parentId,nodes[0]!.id);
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
 let reads=0;await assert.rejects(waitForTarget(async()=>{reads++;return{...base,appId:'other',treeError:'READ_TIMEOUT'};},{text:'卡片'},{timeoutMs:1000,appId:base.appId}),/Unexpected foreground/);assert.equal(reads,1);
});
