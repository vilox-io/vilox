import test from 'node:test';
import assert from 'node:assert/strict';
import {createServer,type AddressInfo} from 'node:net';
import {AndroidTreeReader,normalizeTree,validateMtestSnapshot} from '../../packages/device/dist/android-tree.js';
import {AndroidDriver} from '../../packages/device/dist/index.js';
import {ActionRejectedError} from '../../packages/device/dist/errors.js';
import {targetRect} from '../../packages/device/dist/viewport.js';

const device={id:'artemis-fixture',name:'fixture',platform:'android' as const,kind:'physical' as const,status:'device'};
const root={windowId:4,window_id:4,window_layer:2,package:'tv.danmaku.bili',nodeId:'w4',class:'android.view.View',bounds:'[0,0][1080,2400]',enabled:true,'visible-to-user':true,children:[
 {nodeId:'w4/3',class:'android.widget.EditText','resource-id':'query',text:'',hint:'搜索',editable:true,enabled:true,'visible-to-user':true,bounds:'[20,80][900,180]',rawBounds:[20,80,900,180],'state_description':'未填写','drawing-order':3},
 {nodeId:'w4/5',class:'android.view.View',text:'低学历也能学',clickable:true,enabled:true,'visible-to-user':true,bounds:'[20,200][900,400]',rawBounds:[20,180,900,400]}
]};
function snapshot(requestId:string){return{protocol:1,requestId,ok:true,collector:'artemis',collectorRevision:7,unlocked:true,actionsAvailable:true,visibilityModel:'ancestor-clipped',treeScope:'visible-interactive-windows',treeComplete:true,truncated:false,incomplete:false,snapshotId:'instance:1',appId:'tv.danmaku.bili',activeWindowId:4,capturedAtMs:Date.now(),captureStartedElapsedMs:10,captureFinishedElapsedMs:30,screen:{width:1080,height:2400,rotation:0},hierarchy:[root],windows:[{id:4,type:1,layer:2}]};}
async function fixture(t:test.TestContext,reply:(request:any)=>unknown){
 const requests:any[]=[],shellCalls:string[][]=[];
 const server=createServer(socket=>socket.once('data',bytes=>{
  const request=JSON.parse(bytes.toString());requests.push(request);
  const data=Buffer.from(JSON.stringify(reply(request))+'\n');
  // The transport must assemble both large frames and split UTF-8 sequences.
  const split=data.indexOf(Buffer.from('低'))+1;
  socket.write(data.subarray(0,split));setImmediate(()=>socket.end(data.subarray(split)));
 }));
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
 const port=(server.address() as AddressInfo).port;
 const transport={async adb(args:string[]){if(args[1]==='tcp:0')return Buffer.from(String(port));if(args[1]==='--list')return Buffer.from(`${device.id} tcp:${port} localabstract:mtest_a11y_v1`);if(args[1]==='--remove')return Buffer.alloc(0);throw Error('Unexpected ADB command');},async shell(args:string[]){shellCalls.push(args);if(args[0]==='pm')return Buffer.from('package:dev.mtest.helper');if(args[0]==='settings')return Buffer.from('dev.mtest.helper/.TreeService');throw Error('Unexpected slow-path shell call');}};
 const reader=new AndroidTreeReader(transport,device.id);
 t.after(async()=>{await reader.close();await new Promise<void>(resolve=>server.close(()=>resolve()));});
 return{reader,transport,requests,shellCalls};
}
test('Compose semantics preserve native child paths, clipped/raw geometry and window metadata',()=>{
 const nodes=normalizeTree([root]);const field=nodes[1]!;
 assert.equal(field.nativeId,'w4/3');assert.equal(field.parentId,nodes[0]!.id);assert.equal(field.visible,true);
 assert.equal(field.editable,true);assert.equal(field.hint,'搜索');assert.equal(field.stateDescription,'未填写');
 assert.equal(field.drawingOrder,3);assert.equal(field.windowId,4);assert.equal(field.windowLayer,2);
 assert.deepEqual(nodes[2]!.bounds,[20,200,900,400]);assert.deepEqual(nodes[2]!.rawBounds,[20,180,900,400]);
});
test('truncated or partial trees cannot claim complete observation',()=>{
 for(const changes of [{truncated:true},{incomplete:true},{unlocked:false},{treeScope:'unknown'}])
  assert.throws(()=>validateMtestSnapshot({...snapshot('r'),...changes},'r'));
 assert.equal(validateMtestSnapshot({...snapshot('r'),truncated:true,treeComplete:false},'r').treeComplete,false);
});
test('ARTEMIS observation avoids per-step dumpsys, screenshots, and system tree fallback',async t=>{
 const f=await fixture(t,r=>snapshot(r.requestId));const driver=new AndroidDriver(device);
 driver.adb=f.transport.adb;driver.shell=f.transport.shell;let lockChecks=0;driver.screenState=async()=>{lockChecks++;return{locked:false};};
 t.after(()=>driver.close());
 await driver.observe({screenshot:false});
 const observation=await driver.observe({screenshot:false});
 assert.equal(observation.treeSource,'artemis-helper');assert.equal(observation.visibilityModel,'ancestor-clipped');
 assert.equal(observation.treeComplete,true);assert.equal(observation.elements[2]!.text,'低学历也能学');
 assert.equal(observation.screenshot,undefined);assert.equal(observation.timings?.lockStateMs,undefined);
 assert.deepEqual(f.requests.map(r=>r.command),['snapshot','snapshot']);assert.equal(lockChecks,1);
 assert.deepEqual(f.shellCalls.map(c=>c[0]),['pm','settings']);
});
test('invalid helper observations do not silently switch collectors',async t=>{
 const f=await fixture(t,r=>({...snapshot(r.requestId),incomplete:true}));
 await assert.rejects(f.reader.read(),/completeness/);assert.equal(f.requests.length,1);
 assert.ok(f.shellCalls.every(c=>c[0]!=='uiautomator'));
});
test('gesture rejection differs from dispatched cancellation and unknown completion; no retry',async t=>{
 for(const status of ['rejected','cancelled','unknown','completed'])await t.test(status,async t=>{
  const f=await fixture(t,r=>r.command==='snapshot'?snapshot(r.requestId):{protocol:1,requestId:r.requestId,ok:status==='completed',actionStatus:status,dispatched:status!=='rejected'});
  await f.reader.read();const action=f.reader.action({type:'tap',snapshotId:'instance:1',nativeId:'w4/5'});
  if(status==='completed')assert.equal(await action,true);
  else if(status==='rejected')await assert.rejects(action,ActionRejectedError);
  else await assert.rejects(action,e=>!(e instanceof ActionRejectedError)&&String(e).includes('never replay'));
  assert.equal(f.requests.filter(r=>r.command==='action').length,1);
 });
});
test('higher non-clickable window blocks a lower target, underlying window does not block popup',()=>{
 const base={text:'',description:'',resourceId:'',className:'View',clickable:false,enabled:true,visible:true};
 const lower={...base,id:'low',windowId:1,windowLayer:0,bounds:[0,0,100,100] as [number,number,number,number]};
 const target={...base,id:'target',parentId:'low',windowId:1,windowLayer:0,clickable:true,bounds:[20,20,80,80] as [number,number,number,number]};
 const overlay={...base,id:'overlay',windowId:2,windowLayer:1,bounds:[0,0,100,100] as [number,number,number,number]};
 const observation={id:'o',deviceId:device.id,at:'now',width:100,height:100,appId:'tv.danmaku.bili',tree:'',elements:[lower,target,overlay]};
 assert.equal(targetRect(target,observation),undefined);
 const popupTarget={...target,id:'popup-target',parentId:'overlay',windowId:2,windowLayer:1};
 assert.deepEqual(targetRect(popupTarget,{...observation,elements:[...observation.elements,popupTarget]}),[20,20,80,80]);
});

// Failure diagnostics must survive the host adapter; old helpers can omit them.
test('health exposes bounded phase timings without accepting malformed timing fields',async t=>{
 const f=await fixture(t,r=>({protocol:1,requestId:r.requestId,ok:true,connected:true,busy:false,instance:'r10',collectorRevision:10,phase:'idle',lastFailurePhase:'artemis-multi-window-tree',collectorTimings:{rootMs:12,traversalMs:1501,validationMs:-1,other:999}}));
 const health=await f.reader.health();
 assert.equal(health.lastFailurePhase,'artemis-multi-window-tree');
 assert.deepEqual(health.collectorTimings,{rootMs:12,traversalMs:1501});
 assert.deepEqual(f.requests.map(r=>r.command),['health']);
});
