import test from 'node:test';import assert from 'node:assert/strict';
import {AndroidTreeReader,normalizeTree,portalTree} from '../android-tree.js';
import {AndroidDriver} from '../devices.js';
const device={id:'fake',name:'fixture',platform:'android' as const,kind:'physical' as const,status:'device'};
const xml='<?xml version="1.0"?><hierarchy><node text="Search" class="Button" resource-id="search" clickable="true" bounds="[0,0][100,40]"/></hierarchy>';
function png(){const b=Buffer.alloc(24);Buffer.from('89504e470d0a1a0a','hex').copy(b);b.writeUInt32BE(100,16);b.writeUInt32BE(200,20);return b;}
function unlockedDriver(){const driver=new AndroidDriver(device,'legacy-system');driver.screenState=async()=>({locked:false});return driver;}
test('Portal and helper node formats preserve target identity and explicit hidden state',()=>{
 const nodes=[{text:'搜索',resourceId:'search',className:'Button',isClickable:true,boundsInScreen:{left:0,top:0,right:100,bottom:40}},{text:'hidden',visible:false,rect:{x:0,y:0,width:20,height:20}}];
 const tree=portalTree('Row: 0 result='+JSON.stringify({data:{a11y_tree:nodes}}));
 const result=normalizeTree(tree);assert.equal(result.length,2);assert.equal(result[1]!.visible,false);assert.deepEqual(result[0]!.bounds,[0,0,100,40]);assert.equal(result[0]!.resourceId,'search');assert.equal(result[0]!.clickable,true);
});
test('stream fallback never installs helpers or changes accessibility settings',async()=>{
 const commands:string[][]=[];
 const transport={async adb(args:string[]){commands.push(args);throw new Error('No adb fallback expected')},async shell(args:string[]){commands.push(args);return Buffer.from(args[0]==='pm'?'package:app.test':xml+'\nUI hierarchy dumped');}};
 const reader=new AndroidTreeReader(transport,'fake',false,'legacy-system');const result=await reader.read();assert.equal(result.source,'uiautomator-stream');assert.equal(result.raw,xml);
 assert.ok(commands.every(c=>!c.includes('install')&&!c.includes('put')));await reader.close();
});
test('ordinary semantic observation skips screenshot when current display geometry is available',async()=>{
 const driver=unlockedDriver();let screenshots=0;
 driver.shell=async(args)=>Buffer.from(args[0]==='pm'?'':args[0]==='dumpsys'?'Display: mDisplayId=0 cur=100x200\nmCurrentFocus=Window{a u0 app.test/Main}':xml);
 driver.adb=async()=>{screenshots++;return png()};
 const obs=await driver.observe({screenshot:false});assert.equal(screenshots,0);assert.equal(obs.screenshot,undefined);assert.equal(obs.width,100);assert.equal(obs.appId,'app.test');assert.equal(obs.elements[0]!.text,'Search');assert.ok(obs.timings?.treeMs!==undefined);
});

test('initial cold-launch frame never starts a tree traversal and cannot prove UI absence',async()=>{
 const driver=unlockedDriver();const calls:string[]=[];
 driver.shell=async args=>{calls.push(args[0]!);assert.equal(args[0],'dumpsys');return Buffer.from('mCurrentFocus=Window{a u0 app.test/Main}');};
 driver.adb=async args=>{calls.push(args[1]!);assert.equal(args[1],'screencap');return png();};
 const obs=await driver.observe({screenshot:true,tree:false});
 assert.ok(obs.screenshot);assert.equal(obs.appId,'app.test');assert.deepEqual(obs.elements,[]);assert.ok(obs.treeError);assert.equal(obs.timings?.treeMs,undefined);assert.equal(calls.length,2);
 const {evaluate}=await import('../oracles.js');const {CheckSchema}=await import('../contracts.js');
 assert.equal(evaluate(CheckSchema.parse({id:'no-button',kind:'ui_element',description:'absent',elementSelector:{text:'button'},expected:false}),obs,undefined).verdict,'inconclusive');
});
test('unknown geometry uses a real screenshot instead of guessing screen dimensions',async()=>{
 const driver=unlockedDriver();let screenshots=0;
 driver.shell=async(args)=>Buffer.from(args[0]==='pm'?'':args[0]==='dumpsys'?'mCurrentFocus=Window{a u0 app.test/Main}':xml);
 driver.adb=async()=>{screenshots++;return png()};
 const obs=await driver.observe({screenshot:false});assert.equal(screenshots,1);assert.equal(obs.height,200);assert.ok(obs.screenshot);assert.ok(obs.timings?.geometryScreenshotMs!==undefined);
});
test('explicit external Portal collector failure falls back with a visible warning',async()=>{
 const transport={async adb(){throw new Error('Unexpected adb')},async shell(args:string[]){if(args[0]==='pm')return Buffer.from('package:com.mobilerun.portal');if(args[0]==='content')return Buffer.from('error');return Buffer.from(xml)}};
 const result=await new AndroidTreeReader(transport,'fake',true).read();assert.equal(result.source,'uiautomator-stream');assert.ok(result.warnings.some(w=>w.includes('Portal')));
});

test('explicit external helper socket returns tree and removes only its own forward',async()=>{
 const {createServer}=await import('node:net');
 const tree={hierarchy:[{text:'搜索',class:'Button','resource-id':'search',clickable:true,visible:true,rect:{x:0,y:0,width:100,height:40}}]};
 const server=createServer(socket=>socket.once('data',()=>socket.end(JSON.stringify({json:JSON.stringify(tree)})+'\n')));
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const port=(server.address() as import('node:net').AddressInfo).port;
 const calls:string[][]=[];
 const transport={async adb(args:string[]){calls.push(args);if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:goblinx_a11y\nother tcp:9000 localabstract:goblinx_a11y`);return Buffer.alloc(0)},async shell(args:string[]){calls.push(args);return Buffer.from(args[0]==='pm'?'package:com.bilibili.goblinx':'com.bilibili.goblinx/.ViewTreeAccessibilityService')}};
 const reader=new AndroidTreeReader(transport,'fake',true);
 try{const result=await reader.read();assert.equal(result.source,'goblin-a11y');assert.equal(result.elements?.[0]?.text,'搜索');await reader.close();assert.ok(calls.some(c=>c.join(' ')===`forward --remove tcp:${port}`));assert.ok(calls.every(c=>!c.includes('put')&&!c.includes('--remove-all')));}finally{await new Promise<void>(resolve=>server.close(()=>resolve()));}
});

test('confirmed nonstreaming devices do not pay for a second dump every observation',async()=>{
 let stream=0,files=0;
 const transport={async adb(args:string[]){if(args[0]==='exec-out')return Buffer.from(xml);throw new Error('Unexpected adb')},async shell(args:string[]){if(args[0]==='pm')return Buffer.from('');if(args.includes('/dev/tty')){stream++;return Buffer.from('UI hierchary dumped to: /dev/tty');}if(args[0]==='uiautomator')files++;return Buffer.alloc(0)}};
 const reader=new AndroidTreeReader(transport,'fake',false,'legacy-system');await reader.read();const second=await reader.read();assert.equal(stream,1);assert.equal(files,2);assert.equal(second.source,'uiautomator-file');assert.ok(second.warnings.some(w=>w.includes('已确认')));
});

test('Portal cached degraded snapshots cannot become current device evidence',()=>{
 const response={a11y_tree:[{text:'old button',bounds:[0,0,10,10]}],degraded:true,degradedReason:'a11y_timeout',snapshotAgeMs:12000};
 assert.throws(()=>portalTree(JSON.stringify(response)),/valid accessibility tree/);
 assert.throws(()=>portalTree(JSON.stringify({data:JSON.stringify(response)})),/valid accessibility tree/);
});

test('MTest helper requires matching request identity and bounded fresh capture',async()=>{
 const {validateMtestSnapshot}=await import('../android-tree.js');
 const value={ok:true,protocol:1,requestId:'r',snapshotId:'instance:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:100,captureFinishedElapsedMs:120,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[{windowId:1,package:'app.test'}]};
 assert.equal(validateMtestSnapshot(value,'r').snapshotId,'instance:1');
 assert.throws(()=>validateMtestSnapshot({...value,hierarchy:[{windowId:1,package:'dev.mtest.helper'}]},'r'),/active App/);
 assert.throws(()=>validateMtestSnapshot(value,'other'),/fresh matching/);
 assert.throws(()=>validateMtestSnapshot({...value,degraded:true},'r'),/fresh matching/);
 assert.throws(()=>validateMtestSnapshot({...value,captureFinishedElapsedMs:3000},'r'),/fresh matching/);
 assert.throws(()=>validateMtestSnapshot({...value,screen:{width:0,height:200,rotation:0}},'r'),/display/);
});

test('MTest helper supplies window and geometry without extra dumpsys or screenshots',async()=>{
 const {createServer}=await import('node:net');
 const server=createServer(socket=>socket.once('data',bytes=>{const request=JSON.parse(bytes.toString());socket.end(JSON.stringify({ok:true,protocol:1,requestId:request.requestId,snapshotId:'instance:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:100,captureFinishedElapsedMs:110,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[{windowId:1,package:'app.test',text:'搜索',class:'Button','resource-id':'search',clickable:true,bounds:[0,0,100,40]}]})+'\n')}));
 await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const port=(server.address() as import('node:net').AddressInfo).port;
 const driver=unlockedDriver();const calls:string[][]=[];
 driver.shell=async(args)=>{calls.push(args);if(args[0]==='pm')return Buffer.from('package:dev.mtest.helper');if(args[0]==='settings')return Buffer.from('dev.mtest.helper/.TreeService');throw new Error('Unexpected shell command')};
 driver.adb=async(args)=>{calls.push(args);if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:mtest_a11y_v1`);if(args[1]==='--remove')return Buffer.alloc(0);throw new Error('Unexpected adb command')};
 try{const obs=await driver.observe({screenshot:false});assert.equal(obs.treeSource,'mtest-helper');assert.equal(obs.appId,'app.test');assert.equal(obs.height,200);assert.equal(obs.deviceSnapshotId,'instance:1');assert.equal(obs.screenshot,undefined);assert.equal(obs.elements[0]?.text,'搜索');assert.ok(calls.every(c=>!c.includes('dumpsys')&&!c.includes('screencap')));}finally{await driver.close();await new Promise<void>(r=>server.close(()=>r()));}
});

test('failed streaming collection never starts a second idle-dependent dump',async()=>{
 const calls:string[][]=[];
 const reader=new AndroidTreeReader({async adb(){throw Error('Unexpected adb')},async shell(args,timeout){calls.push(args);if(args[0]==='pm')return Buffer.from('');assert.equal(timeout,6000);throw Error('timeout');}},'fake',false,'legacy-system');
 await assert.rejects(reader.read(),/不重复启动/);
 assert.equal(calls.filter(args=>args[0]==='uiautomator').length,1);
});

test('busy helper remains diagnosable and never stacks system collection or stale actions',async()=>{
 const {createServer}=await import('node:net');
 const server=createServer(socket=>socket.once('data',bytes=>{const request=JSON.parse(bytes.toString());socket.end(JSON.stringify({protocol:1,requestId:request.requestId,...(request.command==='health'?{ok:true,connected:true,busy:true,instance:'instance',collectorRevision:2,phase:'active-tree',operationAgeMs:6000}:{ok:false,error:'READ_BUSY'})})+'\n');}));
 await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const port=(server.address() as import('node:net').AddressInfo).port;
 const reader=new AndroidTreeReader({async adb(args){if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:mtest_a11y_v1`);if(args[1]==='--remove')return Buffer.alloc(0);throw Error('Unexpected adb');},async shell(args){if(args[0]==='pm')return Buffer.from('package:dev.mtest.helper');if(args[0]==='settings')return Buffer.from('dev.mtest.helper/.TreeService');throw Error('Unexpected fallback');}},'fake');
 try{await assert.rejects(reader.read(),/READ_BUSY/);assert.equal((await reader.health()).phase,'active-tree');assert.equal(await reader.action({type:'back'}),false);}finally{await reader.close();await new Promise<void>(r=>server.close(()=>r()));}
});

test('active-window snapshots cannot prove screen-wide absence',async()=>{
 const {evaluate}=await import('../oracles.js');const {CheckSchema}=await import('../contracts.js');
 const observation={id:'obs',deviceId:'fake',at:'now',width:100,height:200,appId:'app.test',tree:'',elements:[],treeComplete:false,treeScope:'active-window'};
 assert.equal(evaluate(CheckSchema.parse({id:'absent',kind:'ui_element',description:'absent',elementSelector:{text:'dialog'},expected:false}),observation,undefined).verdict,'inconclusive');
});

test('a completed timed-out read can be observed once more without replaying an action',async()=>{
 const {createServer}=await import('node:net');let snapshots=0;const commands:string[]=[];
 const server=createServer(socket=>socket.once('data',bytes=>{const r=JSON.parse(bytes.toString());commands.push(r.command);const value=r.command==='health'?{ok:true,connected:true,busy:false,instance:'test',collectorRevision:2,phase:'idle',operationAgeMs:0}:++snapshots===1?{ok:false,error:'READ_TIMEOUT'}:{ok:true,snapshotId:'new:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:1,captureFinishedElapsedMs:2,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[{windowId:1,package:'app.test'}],treeScope:'active-window',treeComplete:false};socket.end(JSON.stringify({protocol:1,requestId:r.requestId,...value})+'\n');}));
 await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const port=(server.address() as import('node:net').AddressInfo).port;
 const reader=new AndroidTreeReader({async adb(args){if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:mtest_a11y_v1`);return Buffer.alloc(0);},async shell(args){return Buffer.from(args[0]==='pm'?'package:dev.mtest.helper':'dev.mtest.helper/.TreeService');}},'fake');
 try{const tree=await reader.read();assert.deepEqual(commands,['snapshot','health','snapshot']);assert.equal(tree.treeComplete,false);assert.equal(tree.treeScope,'active-window');assert.equal(tree.warnings.length,1);}finally{await reader.close();await new Promise<void>(r=>server.close(()=>r()));}
});

test('visual observations bracket screenshots with fresh trees and discard mismatched frames',async()=>{
 for(const changed of [false,true]){
  const driver=unlockedDriver(),calls:string[]=[];let reads=0;
  (driver as any).treeReader.read=async()=>{calls.push('tree');reads++;return{source:'mtest-helper',raw:'{}',format:'json',treeComplete:false,treeScope:'active-window',warnings:[],deviceState:{appId:'app.test',width:100,height:200,rotation:0,snapshotId:'s'+reads,capturedAtMs:Date.now()},elements:[{id:'0',text:changed&&reads===2?'new page':'old page',description:'',resourceId:'label',className:'Text',clickable:false,bounds:[0,0,80,30]}]};};
  driver.adb=async args=>{if(args[0]==='forward'&&args[1]==='--list')return Buffer.alloc(0);assert.deepEqual(args,['exec-out','screencap','-p']);calls.push('shot');return png();};
  driver.shell=async()=>{throw Error('Fresh helper geometry should avoid fallback');};
  const observation=await driver.observe({screenshot:true});assert.deepEqual(calls,['tree','shot','tree']);assert.equal(Boolean(observation.screenshot),!changed);assert.equal(observation.treeError,undefined);assert.equal(observation.elements[0]!.text,changed?'new page':'old page');
  if(changed)assert.ok(observation.warnings?.some(w=>w.includes('丢弃')));
  await driver.close();
 }
});

test('default device backend never silently uses Goblin or Portal collectors',async()=>{
 const calls:string[][]=[];
 const transport={async adb(args:string[]){calls.push(args);throw Error('unexpected external socket');},async shell(args:string[]){calls.push(args);if(args[0]==='pm')return Buffer.from('package:com.bilibili.goblinx\npackage:com.mobilerun.portal');if(args[0]==='uiautomator')return Buffer.from(xml);throw Error('unexpected external collector probe');}};
 const reader=new AndroidTreeReader(transport,'independent');
 await assert.rejects(reader.read(),/no automatic backend switch/);
 assert.ok(calls.every(args=>!['content','settings','forward'].includes(args[0]!)));await reader.close();
});
