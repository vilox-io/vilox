import test from 'node:test';import assert from 'node:assert/strict';
import {AndroidTreeReader,HelperReadError,normalizeTree,portalTree,redactAndroidTree} from '../android-tree.js';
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
test('Portal native editability and focus aliases retain explicit false with nullish precedence',()=>{
 const nodes=[
  {className:'android.widget.EditText',resourceId:'readonly',isEditable:false,isFocused:true,isEnabled:true,boundsInScreen:{left:0,top:0,right:100,bottom:30}},
  {className:'android.widget.EditText',resourceId:'precedence',editable:false,isEditable:true,focused:false,isFocused:true,isEnabled:true,boundsInScreen:{left:0,top:40,right:100,bottom:70}},
  {className:'com.example.CustomInput',resourceId:'custom',isEditable:true,isFocused:true,isEnabled:true,boundsInScreen:{left:0,top:80,right:100,bottom:110}},
 ];
 const elements=normalizeTree(portalTree(JSON.stringify({data:{a11y_tree:nodes}})));
 const readonly=elements.find(element=>element.resourceId==='readonly')!,precedence=elements.find(element=>element.resourceId==='precedence')!,custom=elements.find(element=>element.resourceId==='custom')!;
 assert.equal(readonly.editable,false);assert.equal(readonly.focused,true);
 assert.equal(precedence.editable,false);assert.equal(precedence.focused,false);
 assert.equal(custom.editable,true);assert.equal(custom.focused,true);assert.equal(custom.role,undefined);
});
test('stream fallback never installs helpers or changes accessibility settings',async()=>{
 const commands:string[][]=[];
 const transport={async adb(args:string[]){commands.push(args);throw new Error('No adb fallback expected')},async shell(args:string[]){commands.push(args);return Buffer.from(args[0]==='pm'?'package:app.test':xml+'\nUI hierarchy dumped');}};
 const reader=new AndroidTreeReader(transport,'fake',false,'legacy-system');const result=await reader.read();assert.equal(result.source,'uiautomator-stream');assert.equal(result.format,'xml');assert.ok(result.raw.includes('text="Search"'));assert.ok(result.raw.includes('resource-id="search"'));assert.ok(result.raw.includes('class="Button"'));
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

test('cache-clear diagnostics retain helper errors without retry, unsupported fallback, or action dispatch',async()=>{
 const {createServer}=await import('node:net');
 const timings={rootMs:3,traversalMs:0,validationMs:0,scrollSettleMs:0};
 const exercise=async(errorCode:'CACHE_CLEAR_UNSUPPORTED'|'CACHE_CLEAR_FAILED',backend:'helper'|'legacy-system')=>{
  const requests:any[]=[],shellCalls:string[][]=[];
  const server=createServer(socket=>socket.once('data',bytes=>{
   const request=JSON.parse(bytes.toString());requests.push(request);
   const response=request.command==='health'
    ?{ok:true,connected:true,busy:false,instance:'fixture',collectorRevision:15,phase:'idle',operationAgeMs:0}
    :{ok:false,error:errorCode,phase:'idle',failurePhase:'cache-clear',collectorTimings:timings};
   socket.end(JSON.stringify({protocol:1,requestId:request.requestId,...response})+'\n');
  }));
  await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
  const port=(server.address() as import('node:net').AddressInfo).port;
  const transport={
   async adb(args:string[]){
    if(args[1]==='tcp:0')return Buffer.from(String(port));
    if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:vela_a11y_v1`);
    if(args[1]==='--remove')return Buffer.alloc(0);
    throw new Error('Unexpected adb command '+args.join(' '));
   },
   async shell(args:string[]){
    shellCalls.push(args);
    if(args[0]==='pm')return Buffer.from('package:dev.vela.helper');
    if(args[0]==='settings')return Buffer.from('dev.vela.helper/.TreeService');
    if(args[0]==='uiautomator')return Buffer.from(xml+'\nUI hierarchy dumped');
    return Buffer.alloc(0);
   }
  };
  const reader=new AndroidTreeReader(transport,'fake',false,backend);
  try{
   await assert.rejects(reader.read({clearCache:true}),(error:unknown)=>{
    assert.ok(error instanceof HelperReadError);
    assert.equal(error.code,errorCode);assert.equal(error.phase,'cache-clear');assert.deepEqual(error.timings,timings);
    return true;
   });
   assert.deepEqual(requests.map(request=>request.command),['snapshot']);
   assert.equal(requests[0]?.clearCache,true);
   assert.equal(requests.filter(request=>request.command==='health').length,0);
   assert.equal(await reader.action({type:'back'}),false);
   assert.deepEqual(requests.map(request=>request.command),['snapshot']);
   if(errorCode==='CACHE_CLEAR_UNSUPPORTED')assert.equal(shellCalls.some(args=>args[0]==='uiautomator'),false);
  }finally{
   await reader.close();
   await new Promise<void>(resolve=>server.close(()=>resolve()));
  }
 };
 await exercise('CACHE_CLEAR_UNSUPPORTED','legacy-system');
 await exercise('CACHE_CLEAR_FAILED','helper');
});

test('Vela helper requires matching request identity and bounded fresh capture',async()=>{
 const {validateVelaSnapshot}=await import('../android-tree.js');
 const value={ok:true,protocol:1,requestId:'r',snapshotId:'instance:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:100,captureFinishedElapsedMs:120,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[{windowId:1,package:'app.test'}]};
 assert.equal(validateVelaSnapshot(value,'r').snapshotId,'instance:1');
 assert.throws(()=>validateVelaSnapshot({...value,hierarchy:[{windowId:1,package:'dev.vela.helper'}]},'r'),/active App/);
 assert.throws(()=>validateVelaSnapshot(value,'other'),/fresh matching/);
 assert.throws(()=>validateVelaSnapshot({...value,degraded:true},'r'),/fresh matching/);
 assert.throws(()=>validateVelaSnapshot({...value,captureFinishedElapsedMs:3000},'r'),/fresh matching/);
 assert.throws(()=>validateVelaSnapshot({...value,screen:{width:0,height:200,rotation:0}},'r'),/display/);
});

test('Vela helper supplies window and geometry without extra dumpsys or screenshots',async()=>{
 const {createServer}=await import('node:net');
 const server=createServer(socket=>socket.once('data',bytes=>{const request=JSON.parse(bytes.toString());socket.end(JSON.stringify({ok:true,protocol:1,requestId:request.requestId,snapshotId:'instance:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:100,captureFinishedElapsedMs:110,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[{windowId:1,package:'app.test',text:'搜索',class:'Button','resource-id':'search',clickable:true,bounds:[0,0,100,40]}]})+'\n')}));
 await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const port=(server.address() as import('node:net').AddressInfo).port;
 const driver=unlockedDriver();const calls:string[][]=[];
 driver.shell=async(args)=>{calls.push(args);if(args[0]==='pm')return Buffer.from('package:dev.vela.helper');if(args[0]==='settings')return Buffer.from('dev.vela.helper/.TreeService');throw new Error('Unexpected shell command')};
 driver.adb=async(args)=>{calls.push(args);if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:vela_a11y_v1`);if(args[1]==='--remove')return Buffer.alloc(0);throw new Error('Unexpected adb command')};
 try{const obs=await driver.observe({screenshot:false});assert.equal(obs.treeSource,'vela-helper');assert.equal(obs.appId,'app.test');assert.equal(obs.height,200);assert.equal(obs.deviceSnapshotId,'instance:1');assert.equal(obs.screenshot,undefined);assert.equal(obs.elements[0]?.text,'搜索');assert.ok(calls.every(c=>!c.includes('dumpsys')&&!c.includes('screencap')));}finally{await driver.close();await new Promise<void>(r=>server.close(()=>r()));}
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
 const reader=new AndroidTreeReader({async adb(args){if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:vela_a11y_v1`);if(args[1]==='--remove')return Buffer.alloc(0);throw Error('Unexpected adb');},async shell(args){if(args[0]==='pm')return Buffer.from('package:dev.vela.helper');if(args[0]==='settings')return Buffer.from('dev.vela.helper/.TreeService');throw Error('Unexpected fallback');}},'fake');
 try{await assert.rejects(reader.read(),/READ_BUSY/);assert.equal((await reader.health()).phase,'active-tree');assert.equal(await reader.action({type:'back'}),false);}finally{await reader.close();await new Promise<void>(r=>server.close(()=>r()));}
});

test('active-window snapshots cannot prove screen-wide absence',async()=>{
 const {evaluate}=await import('../oracles.js');const {CheckSchema}=await import('../contracts.js');
 const observation={id:'obs',deviceId:'fake',at:'now',width:100,height:200,appId:'app.test',tree:'',elements:[],treeComplete:false,treeScope:'active-window'};
 assert.equal(evaluate(CheckSchema.parse({id:'absent',kind:'ui_element',description:'absent',elementSelector:{text:'dialog'},expected:false}),observation,undefined).verdict,'inconclusive');
});

test('window boundaries never imply complete subtrees and absence reads explicitly request all windows',async()=>{
 const {validateVelaSnapshot}=await import('../android-tree.js');
 const value={protocol:1,requestId:'r',ok:true,snapshotId:'instance:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:1,captureFinishedElapsedMs:2,activeWindowId:1,hierarchy:[{windowId:1,package:'app.test'}],screen:{width:100,height:200,rotation:0},treeComplete:true,treeScope:'active-window-and-ime-with-occluders'};
 assert.equal(validateVelaSnapshot(value,'r').treeComplete,false);
 const requests:any[]=[];
 const reader=new AndroidTreeReader({async adb(){return Buffer.alloc(0);},async shell(args){return Buffer.from(args[0]==='pm'?'package:dev.vela.helper':'dev.vela.helper/.TreeService');}},'fake');
 (reader as any).exchange=async(_socket:string,text:string)=>{const request=JSON.parse(text);requests.push(request);return{...value,requestId:request.requestId,treeScope:request.scope==='all'?'all-interactive-windows':value.treeScope};};
 try{
  assert.equal((await reader.read()).treeComplete,false);
  assert.equal((await reader.read({includeInvisible:true})).treeComplete,true);
  assert.deepEqual(requests.map(r=>[r.includeInvisible,r.scope]),[[false,'active'],[true,'all']]);
 }finally{await reader.close();}
});

test('a completed timed-out read can be observed once more without replaying an action',async()=>{
 const {createServer}=await import('node:net');let snapshots=0;const commands:string[]=[];
 const server=createServer(socket=>socket.once('data',bytes=>{const r=JSON.parse(bytes.toString());commands.push(r.command);const value=r.command==='health'?{ok:true,connected:true,busy:false,instance:'test',collectorRevision:2,phase:'idle',operationAgeMs:0}:++snapshots===1?{ok:false,error:'READ_TIMEOUT'}:{ok:true,snapshotId:'new:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:1,captureFinishedElapsedMs:2,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[{windowId:1,package:'app.test'}],treeScope:'active-window',treeComplete:false};socket.end(JSON.stringify({protocol:1,requestId:r.requestId,...value})+'\n');}));
 await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const port=(server.address() as import('node:net').AddressInfo).port;
 const reader=new AndroidTreeReader({async adb(args){if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`fake tcp:${port} localabstract:vela_a11y_v1`);return Buffer.alloc(0);},async shell(args){return Buffer.from(args[0]==='pm'?'package:dev.vela.helper':'dev.vela.helper/.TreeService');}},'fake');
 try{const tree=await reader.read();assert.deepEqual(commands,['snapshot','health','snapshot']);assert.equal(tree.treeComplete,false);assert.equal(tree.treeScope,'active-window');assert.equal(tree.warnings.length,1);}finally{await reader.close();await new Promise<void>(r=>server.close(()=>r()));}
});

test('visual observations bracket screenshots with fresh trees and discard mismatched frames',async()=>{
 for(const changed of [false,true]){
  const driver=unlockedDriver(),calls:string[]=[];let reads=0;
  (driver as any).treeReader.read=async()=>{calls.push('tree');reads++;return{source:'vela-helper',raw:'{}',format:'json',treeComplete:false,treeScope:'active-window',warnings:[],deviceState:{appId:'app.test',width:100,height:200,rotation:0,snapshotId:'s'+reads,capturedAtMs:Date.now()},elements:[{id:'0',text:changed&&reads===2?'new page':'old page',description:'',resourceId:'label',className:'Text',clickable:false,bounds:[0,0,80,30]}]};};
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
test('Android secure subtree publication agrees across raw and elements and blocks descendant fill',async()=>{
 const privateText='fixture-private-secure-value',privateDescription='fixture-private-secure-description',privateHint='fixture-private-secure-hint';
 const tree:any={appId:'app.test',snapshotId:'snapshot:1',capturedAtMs:Date.now(),screen:{width:100,height:200,rotation:0},hierarchy:[
  {className:'android.widget.FrameLayout',password:1,text:privateText,contentDescription:privateDescription,hint:privateHint,children:[
   {className:'android.widget.TextView',text:privateText,contentDescription:privateDescription,hint:privateHint,bounds:[0,0,80,30]},
   {className:'android.widget.EditText',nodeId:'protected-input',text:privateText,contentDescription:privateDescription,hint:privateHint,editable:true,focused:true,enabled:true,bounds:[0,40,80,80]}
  ]},
  {className:'android.widget.FrameLayout',password:'1',children:[{className:'android.widget.TextView',text:privateText,bounds:[0,90,80,120]}]},
  {className:'android.widget.TextView',text:'ordinary-sibling',contentDescription:'ordinary-description',hint:'ordinary-hint',bounds:[0,130,80,160]}
 ]};
 const reader=new AndroidTreeReader({async adb(){return Buffer.alloc(0);},async shell(){return Buffer.alloc(0);}},'fixture');
 (reader as any).discover=async()=>{(reader as any).velaEnabled=true;};(reader as any).vela=async()=>tree;
 const snapshot=await reader.read(),raw=JSON.parse(snapshot.raw),elements=snapshot.elements!;
 assert.equal(raw.hierarchy[0].text,'');assert.equal(raw.hierarchy[0].children[0].contentDescription,'');assert.equal(raw.hierarchy[0].children[1].hint,'');
 assert.equal(raw.hierarchy[2].text,'ordinary-sibling');assert.ok(!snapshot.raw.includes(privateText));assert.ok(!snapshot.raw.includes(privateDescription));assert.ok(!snapshot.raw.includes(privateHint));
 const protectedNodes=elements.filter(element=>element.className==='android.widget.TextView'&&element.password||element.nativeId==='protected-input');
 assert.equal(protectedNodes.length,3);assert.ok(protectedNodes.every(element=>element.password&&element.text===''&&element.description===''&&element.hint===''));
 const ordinary=elements.find(element=>element.text==='ordinary-sibling')!;assert.equal(ordinary.password,false);assert.equal(ordinary.description,'ordinary-description');assert.equal(ordinary.hint,'ordinary-hint');
 const driver=unlockedDriver();let dispatches=0;driver.observe=async()=>({id:'obs',deviceId:'fake',at:new Date().toISOString(),appId:'app.test',width:100,height:200,tree:'',elements});
 (driver as any).treeReader.action=async()=>{dispatches++;return true;};driver.shell=async()=>{dispatches++;return Buffer.alloc(0);};
 const input=elements.find(element=>element.nativeId==='protected-input')!;
 await assert.rejects(driver.act({type:'fill',observationId:'obs',elementId:input.id,text:'new'},await driver.observe({screenshot:false})),/password-protected subtree/);assert.equal(dispatches,0);
 assert.throws(()=>redactAndroidTree('{','json'),/Invalid Android JSON tree/);
 assert.throws(()=>redactAndroidTree('<hierarchy><node></hierarchy>','xml'),/Invalid Android XML tree/);
 await reader.close();await driver.close();
});

test('Android type action refuses explicit read-only inputs before dispatch and accepts custom editable nodes',async()=>{
 const make=async(className:string,editable:boolean)=>{
  const driver=unlockedDriver();let mutations=0;
  const observation:any={id:'obs',deviceId:'fake',at:new Date().toISOString(),appId:'app.test',width:100,height:200,elements:[{id:'field',nativeId:'node-1',className,editable,focused:true,enabled:true,visible:true,password:false,text:'a',description:'',resourceId:'',clickable:false,bounds:[0,0,100,40]}]};
  driver.observe=async()=>observation;
  (driver as any).treeReader.action=async(payload:any)=>{mutations++;assert.equal(payload.text,'ab');return true;};
  driver.shell=async()=>{mutations++;return Buffer.alloc(0)};
  if(!editable){await assert.rejects(driver.act({type:'type',observationId:observation.id,text:'b'},observation),/one identified focused editable field/);assert.equal(mutations,0);}
  else{await driver.act({type:'type',observationId:observation.id,text:'b'},observation);assert.equal(mutations,1);}
 };
 await make('android.widget.EditText',false);
 await make('android.widget.TextView',false);
 await make('com.example.CustomInput',true);
});

test('Android fill rejects Portal read-only and password inputs before helper dispatch without role-gating editable custom classes',async()=>{
 const elements=normalizeTree([
  {className:'android.widget.EditText',resourceId:'readonly',nodeId:'readonly',isEditable:false,isEnabled:true,boundsInScreen:{left:0,top:0,right:100,bottom:30}},
  {className:'android.widget.EditText',resourceId:'secret',nodeId:'secret',isEditable:true,isEnabled:true,password:true,text:'private',boundsInScreen:{left:0,top:40,right:100,bottom:70}},
  {className:'com.example.CustomInput',resourceId:'custom',nodeId:'custom',isEditable:true,isEnabled:true,boundsInScreen:{left:0,top:80,right:100,bottom:110}},
 ]);
 const custom=elements.find(element=>element.resourceId==='custom')!;assert.equal(custom.editable,true);assert.equal(custom.role,undefined);
 const driver=unlockedDriver();let dispatches=0;
 const observation:any={id:'obs',deviceId:'fake',at:new Date().toISOString(),appId:'app.test',width:100,height:200,elements};driver.observe=async()=>observation;
 (driver as any).treeReader.action=async()=>{dispatches++;return true;};driver.shell=async()=>{dispatches++;return Buffer.alloc(0);};
 const readonly=elements.find(element=>element.resourceId==='readonly')!,secret=elements.find(element=>element.resourceId==='secret')!;
 await assert.rejects(driver.act({type:'fill',observationId:observation.id,elementId:readonly.id,text:'new'},observation),/read-only/);assert.equal(dispatches,0);
 await assert.rejects(driver.act({type:'fill',observationId:observation.id,elementId:secret.id,text:'new'},observation),/password-protected subtree/);assert.equal(dispatches,0);
 await driver.act({type:'fill',observationId:observation.id,elementId:custom.id,text:'new'},observation);assert.equal(dispatches,1);
 await driver.close();
});

test('closed helper transport reports bounded diagnostics without replaying a read or leaking partial payload',async()=>{
 const {createServer}=await import('node:net');
 for(const partial of ['', '{"secret":"private partial tree"']){
  let requests=0;
  const server=createServer(socket=>socket.once('data',()=>{requests++;socket.end(partial)}));
  await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
  const port=(server.address() as import('node:net').AddressInfo).port;
  const reader=new AndroidTreeReader({
   adb:async args=>Buffer.from(args[1]==='tcp:0'?String(port):args[1]==='--list'?`fake tcp:${port} localabstract:vela_a11y_v1`:''),
   shell:async args=>Buffer.from(args[0]==='pm'?'package:dev.vela.helper':'dev.vela.helper/.TreeService'),
  },'fake');
  try{
   await assert.rejects(reader.read(),(error:any)=>{
    assert.equal(error.code,'HELPER_CONNECTION_CLOSED');assert.equal(error.receivedBytes,Buffer.byteLength(partial));
    assert.match(error.message,/操作结果未知/);assert.ok(!error.message.includes('private partial tree'));return true;
   });
   await assert.rejects(reader.read(),(error:any)=>error.code==='HELPER_CONNECTION_CLOSED');
   assert.equal(requests,1,'a closed connection stays unavailable until explicit device recovery');assert.equal(await reader.action({type:'back'}),false);
  }finally{await reader.close();await new Promise<void>(resolve=>server.close(()=>resolve()));}
 }
});


test('ARTEMIS root consistency evidence must agree with the serialized active root',async()=>{
 const {validateVelaSnapshot}=await import('../android-tree.js');
 const b=[0,0,100,200],root={windowId:1,package:'app.test',rawBounds:b};
 const value={ok:true,protocol:1,requestId:'r',snapshotId:'instance:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:100,captureFinishedElapsedMs:120,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[root],collector:'artemis',collectorRevision:22,unlocked:true,visibilityModel:'ancestor-clipped',treeScope:'active-window-and-ime-with-occluders',rootGeometry:{before:b,collected:b,after:b,consistent:true}};
 assert.equal(validateVelaSnapshot(value,'r').snapshotId,'instance:1');
 for(const collectorRevision of [undefined,'23',23.5])assert.throws(()=>validateVelaSnapshot({...value,collectorRevision,rootGeometry:undefined},'r'),/Unsupported ARTEMIS/);
 for(const geometry of [undefined,{...value.rootGeometry,consistent:false},{...value.rootGeometry,after:[0,2,100,202]},{...value.rootGeometry,before:[0,0,100.5,200]},{before:[0,0,0,0],collected:[0,0,0,0],after:[0,0,0,0],consistent:true}])assert.throws(()=>validateVelaSnapshot({...value,rootGeometry:geometry},'r'),/root geometry/);
 assert.throws(()=>validateVelaSnapshot({...value,hierarchy:[{...root,rawBounds:[0,2,100,202]}]},'r'),/root geometry/);
 assert.equal(validateVelaSnapshot({...value,collectorRevision:19,rootGeometry:undefined},'r').snapshotId,'instance:1');
});

test('contradictory root evidence cannot authorize a helper action or trigger a read retry',async()=>{
 const requests:any[]=[],b=[0,0,100,200];
 const reader=new AndroidTreeReader({async adb(){return Buffer.alloc(0)},async shell(args){return Buffer.from(args[0]==='pm'?'package:dev.vela.helper':'dev.vela.helper/.TreeService')}},'fake');
 (reader as any).exchange=async(_socket:string,text:string)=>{const request=JSON.parse(text);requests.push(request);return{ok:true,protocol:1,requestId:request.requestId,snapshotId:'instance:1',appId:'app.test',capturedAtMs:Date.now(),captureStartedElapsedMs:100,captureFinishedElapsedMs:120,screen:{width:100,height:200,rotation:0},activeWindowId:1,hierarchy:[{windowId:1,package:'app.test',rawBounds:b}],collector:'artemis',collectorRevision:22,unlocked:true,visibilityModel:'ancestor-clipped',treeScope:'active-window-and-ime-with-occluders',rootGeometry:{before:b,collected:b,after:[0,2,100,202],consistent:true}};};
 try{await assert.rejects(reader.read(),/root geometry/);assert.equal(await reader.action({type:'tap'}),false);assert.deepEqual(requests.map(r=>r.command),['snapshot']);}finally{await reader.close();}
});


test('screenshot-only observations retain one explicit rotation without another tree or shell read',async()=>{
 for(const [state,rotation] of [
  ['Display: mDisplayId=0 cur=100x200\nmRotation=ROTATION_180',2],
  ['Display: mDisplayId=0 cur=100x200\nmRotation=3',3],
  ['Display: mDisplayId=0 cur=100x200',undefined],
  ['Display: mDisplayId=0 cur=100x200\nmRotation=0\nDisplay: mDisplayId=1 cur=100x200\nmRotation=0',undefined],
 ] as const){
  const driver=unlockedDriver();let reads=0;
  (driver as any).treeReader.read=async()=>{throw Error('screenshot-only must not read a tree');};
  driver.shell=async args=>{reads++;assert.deepEqual(args,['dumpsys','window']);return Buffer.from(state+'\nmCurrentFocus=Window{a u0 app.test/Main}');};
  driver.adb=async()=>png();
  const observation=await driver.observe({screenshot:true,tree:false});assert.equal(observation.rotation,rotation);assert.equal(reads,1);
  await driver.close();
 }
});
