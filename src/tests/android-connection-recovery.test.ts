import assert from 'node:assert/strict';
import test from 'node:test';
import {createServer,type Server,type Socket} from 'node:net';
import {mkdtemp,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {AndroidTreeReader,AndroidDriver,LocalDriverOwnership,LocalDriverRecord,localDriverRecoveryBlocked,AndroidForwardOwner,DeviceSession,SessionQueue,ActionRejectedError,SUPPORTED_COLLECTOR_REVISION,type AndroidChannelState,type DeviceOwnership,type DeviceAllocator} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {Store} from '../store.js';
import {operationError} from '../errors.js';
import {NativeActionScope} from '../../packages/device/dist/action-execution.js';

const device:Device={id:'connection-fixture',name:'Isolated Helper',platform:'android',kind:'simulator',status:'device'};
async function fixture(serial=device.id){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-connection-')),store=new Store(root);await store.init();
 const channels=new Map<number,{server:Server;sockets:Set<Socket>}>(),commands:Array<{port:number;command:string;requestId:string}>=[],removals:string[]=[],states:AndroidChannelState[]=[];
 const behavior={instance:'original-helper',revision:SUPPORTED_COLLECTOR_REVISION,busy:false,connected:true,dropAction:false,malformed:false,failRemove:false,failSave:false,settlement:'settled',settlementRequestId:undefined as string|undefined,recoveryProtocol:1,failRecoverySave:undefined as 'intent'|'adoption'|'receipt'|undefined};
 let allocations=0,observeWrite:(request:any)=>void=()=>{};
 const ownership:DeviceOwnership={deviceId:serial,sessionId:'session_fixture',store,recordAndroidChannel:async state=>{
  if(behavior.failSave&&state.pending?.stage==='write_intent'){behavior.failSave=false;throw Error('Fixture durable write unavailable');}
  const attempt=state.reconciliations.at(-1),fail=behavior.failRecoverySave;
  if(attempt&&(fail==='intent'&&!attempt.to||fail==='adoption'&&attempt.status==='started'&&attempt.nativeQuiescent||fail==='receipt'&&attempt.status==='proved')){behavior.failRecoverySave=undefined;throw Error('Fixture recovery persistence unavailable');}
  states.push(structuredClone(state));await store.put('channels',serial,state);
 }};
 const allocate=async()=>{
  allocations++;const sockets=new Set<Socket>();
  const server=createServer(socket=>{
   sockets.add(socket);socket.on('close',()=>sockets.delete(socket));let input=Buffer.alloc(0),handled=false;
   socket.on('data',chunk=>{
    input=Buffer.concat([input,Buffer.from(chunk)]);if(handled||input.length<4||input.length<input.readUInt32BE(0)+4)return;handled=true;
    const request=JSON.parse(input.toString('utf8',4));commands.push({port:(server.address() as {port:number}).port,command:request.command,requestId:request.requestId});observeWrite(request);
    if(request.command==='action'&&behavior.dropAction){socket.end();return;}
    const value={protocol:1,requestId:request.requestId,collectorRevision:behavior.revision,instance:behavior.instance,busy:behavior.busy,ok:true,connected:behavior.connected,screenshotBackend:'accessibility',phase:behavior.busy?'snapshot':'idle',appId:'dev.vilox.demo',activeWindowId:9,snapshotId:'original-helper:1',capturedAtMs:Date.now(),screen:{width:100,height:100,rotation:0},hierarchy:[{windowId:9,package:'dev.vilox.demo',bounds:[0,0,100,100],children:[]}],treeComplete:true,treeScope:'all-unfiltered-windows',actionsAvailable:true,actionStatus:'completed',dispatched:true};
    const reply={...value,recoveryProtocol:behavior.recoveryProtocol,...(request.settleRequestId?{settlement:{requestId:behavior.settlementRequestId??request.settleRequestId,status:behavior.settlement}}:{})};
    const body=Buffer.from(behavior.malformed?'invalid-json':JSON.stringify(reply)),header=Buffer.alloc(4);header.writeUInt32BE(body.length);socket.end(Buffer.concat([header,body]));
   });
  });
  await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));const port=(server.address() as {port:number}).port;channels.set(port,{server,sockets});return Buffer.from(String(port));
 };
 const stopPort=async(local:string)=>{const channel=channels.get(Number(local.slice(4)));if(!channel)return;for(const socket of channel.sockets)socket.destroy();if(channel.server.listening)await new Promise<void>(resolve=>channel.server.close(()=>resolve()));};
 const transport={adb:async(args:string[])=>{
  if(args[1]==='tcp:0')return allocate();
  if(args[1]==='--remove'){removals.push(args[2]!);if(behavior.failRemove)throw Error('Fixture route cleanup unavailable');await stopPort(args[2]!);return Buffer.alloc(0);}
  throw Error('Fixture prohibits native ADB command '+JSON.stringify(args));
 },shell:async(args:string[])=>Buffer.from(args[0]==='pm'?'package:dev.vilox.helper':'dev.vilox.helper/.TreeService')};
 const reader=new AndroidTreeReader(transport,serial,ownership),request=(id='repair_one')=>{const state=reader.connectionState();return{requestId:id,expectedGeneration:state.generation,expectedHelperInstance:state.helper!.instance};};
 return{root,store,reader,transport,ownership,behavior,commands,removals,states,request,allocations:()=>allocations,stopPort,setWriteObserver:(observer:typeof observeWrite)=>{observeWrite=observer;},close:async()=>{for(const port of channels.keys())await stopPort('tcp:'+port);store.close();await rm(root,{recursive:true,force:true});}};
}

test('Helper writes follow durable exact session/instance/generation intent and never store UI payload',async()=>{
 const f=await fixture();try{
  f.setWriteObserver(request=>{if(request.command!=='health'){const state=f.states.at(-1)!;assert.equal(state.pending?.requestId,request.requestId);assert.equal(state.pending?.stage,'write_intent');assert.equal(state.helper?.instance,'original-helper');assert.equal(state.sessionId,'session_fixture');}});
  await f.reader.read();await f.reader.action({operation:'tap',text:'PRIVATE_UI_PAYLOAD'});
  const state=f.reader.connectionState();assert.equal(state.generation,1);assert.equal(state.pending,undefined);assert.equal(state.lastRequest?.stage,'response');assert.ok(!JSON.stringify(f.states).includes('PRIVATE_UI_PAYLOAD'));
  state.helper!.instance='caller mutation';assert.equal(f.reader.connectionState().helper!.instance,'original-helper');
 }finally{await f.close();}
});
test('connect refusal proves no dispatch and does not create a pending native request',async()=>{
 const f=await fixture();try{await f.reader.read();await f.stopPort(f.reader.connectionState().local!);const before=f.commands.length;
  await assert.rejects(f.reader.action({operation:'tap'}),(error:any)=>{const result=operationError(error);return result.code==='HELPER_REQUEST_NOT_SENT'&&error.dispatched===false&&(result.details as any).generation===1;});
  assert.equal(f.commands.length,before);assert.equal(f.reader.connectionState().pending,undefined);assert.equal(f.reader.connectionState().lastRequest?.dispatched,'no');await f.reader.close();
 }finally{await f.close();}
});
test('durable intent failure refuses the write and can close without native idle heuristics',async()=>{
 const f=await fixture();try{await f.reader.read();f.behavior.failSave=true;const before=f.commands.length;
  await assert.rejects(f.reader.action({operation:'tap'}),(error:any)=>error.code==='HELPER_REQUEST_NOT_SENT');
  assert.equal(f.commands.length,before);assert.equal(f.reader.connectionState().pending,undefined);await f.reader.close();assert.equal(f.commands.length,before);
 }finally{await f.close();}
});
test('one explicit new-channel health recovers the exact Helper without replaying lost input',async()=>{
 const f=await fixture();try{await f.reader.read();f.behavior.dropAction=true;
  await assert.rejects(f.reader.action({operation:'tap'}),(error:any)=>error.code==='HELPER_CONNECTION_CLOSED');
  const before=f.reader.connectionState(),pending=before.pending!.requestId;await f.stopPort(before.local!);const sent=f.commands.length,receipt=await f.reader.reconcileConnection(f.request());
  assert.equal(receipt.status,'proved');assert.equal(receipt.nativeQuiescent,true);assert.equal(receipt.inputReplayed,false);assert.equal(receipt.businessOutcome,'unchanged');assert.equal(receipt.retiredPrevious,true);assert.notEqual(receipt.to,receipt.from);assert.equal(receipt.generation,2);
  assert.deepEqual(f.commands.slice(sent).map(c=>c.command),['health']);assert.equal(f.commands.filter(c=>c.command==='action').length,1);
  assert.equal(f.reader.connectionState().pending,undefined);assert.equal(f.reader.connectionState().lastRequest?.requestId,pending);assert.equal(f.reader.connectionState().lastRequest?.stage,'unconfirmed');
  assert.equal(await f.reader.action({operation:'tap'}),false,'Recovery invalidates old target admission');
  await f.reader.read();assert.equal(f.reader.connectionState().generation,2);assert.equal(f.reader.connectionState().unknownRequests[0]!.requestId,pending);
 }finally{await f.close();}
});
for(const condition of ['instance','revision','busy','connected','malformed'] as const)test('new channel refuses '+condition+' without removing the original or clearing its pending request',async()=>{
 const f=await fixture();try{await f.reader.read();f.behavior.dropAction=true;await assert.rejects(f.reader.action({operation:'tap'}));const before=f.reader.connectionState(),input=f.request();
  if(condition==='instance')f.behavior.instance='replacement';else if(condition==='revision')f.behavior.revision--;else if(condition==='busy')f.behavior.busy=true;else if(condition==='connected')f.behavior.connected=false;else f.behavior.malformed=true;
  const count=f.commands.length;await assert.rejects(f.reader.reconcileConnection(input),(error:any)=>error.code==='RECOVERY_REQUIRED');const after=f.reader.connectionState();
  assert.equal(after.generation,before.generation);assert.equal(after.local,before.local);assert.deepEqual(after.pending,before.pending);assert.equal(after.helper!.instance,before.helper!.instance);assert.ok(!f.removals.includes(before.local!));
  assert.deepEqual(f.commands.slice(count).map(c=>c.command),['health']);assert.equal(after.reconciliations.at(-1)!.status,'failed');assert.equal(after.reconciliations.at(-1)!.candidateCleanupPending,false);
  const allocations=f.allocations();await assert.rejects(f.reader.reconcileConnection(input),/already attempted/);assert.equal(f.allocations(),allocations);
 }finally{await f.close();}
});
test('duplicate proved recovery is a historical receipt; stale binding and reused request ID cannot dispatch',async()=>{
 const f=await fixture();try{await f.reader.read();const input=f.request(),first=await f.reader.reconcileConnection(input),count=f.commands.length,allocations=f.allocations();
  assert.deepEqual(await f.reader.reconcileConnection(input),first);assert.equal(f.commands.length,count);assert.equal(f.allocations(),allocations);
  await assert.rejects(f.reader.reconcileConnection({...input,requestId:'stale'}),/current live channel/);
  await assert.rejects(f.reader.reconcileConnection({...input,expectedGeneration:2}),/different binding/);assert.equal(f.allocations(),allocations);
 }finally{await f.close();}
});
test('candidate cleanup failure is durable and never dismantles the original channel',async()=>{
 const f=await fixture();try{await f.reader.read();f.behavior.busy=true;f.behavior.failRemove=true;const before=f.reader.connectionState();
  await assert.rejects(f.reader.reconcileConnection(f.request()));const receipt=f.reader.connectionState().reconciliations[0]!;
  assert.equal(receipt.candidateCleanupPending,true);assert.ok(!f.removals.includes(before.local!));
 }finally{await f.close();}
});
test('old-route retirement failure retains the proved replacement and reports cleanup separately',async()=>{
 const f=await fixture();try{await f.reader.read();f.behavior.failRemove=true;
  await assert.rejects(f.reader.reconcileConnection(f.request()));const after=f.reader.connectionState(),receipt=after.reconciliations[0]!;
  assert.equal(receipt.nativeQuiescent,true);assert.equal(receipt.retiredPrevious,false);assert.equal(receipt.code,'PREVIOUS_CHANNEL_CLEANUP_UNCONFIRMED');assert.equal(after.local,receipt.to);assert.equal(after.generation,2);assert.equal(receipt.businessOutcome,'unchanged');
  f.behavior.failRemove=false;await f.reader.close();
 }finally{await f.close();}
});
test('two devices keep independent identities, requests and generation after one lost response',async()=>{
 const [a,b]=await Promise.all([fixture('fixture_a'),fixture('fixture_b')]);try{b.behavior.instance='second-helper';await Promise.all([a.reader.read(),b.reader.read()]);a.behavior.dropAction=true;await assert.rejects(a.reader.action({operation:'tap'}));await a.stopPort(a.reader.connectionState().local!);
  await Promise.all([a.reader.reconcileConnection(a.request()),b.reader.action({operation:'tap'})]);assert.equal(a.reader.connectionState().generation,2);assert.equal(b.reader.connectionState().generation,1);assert.equal(b.reader.connectionState().helper!.instance,'second-helper');assert.equal(b.removals.length,0);assert.equal(a.commands.filter(c=>c.command==='action').length,1);assert.equal(b.commands.filter(c=>c.command==='action').length,1);
 }finally{await Promise.all([a.close(),b.close()]);}
});
test('LocalDriver ledger preserves original uncertainty and accepts only matching channel ownership',async()=>{
 const f=await fixture();try{const ownership=new LocalDriverOwnership(f.ownership,'android'),driver=ownership.bind(new AndroidDriver(device,ownership.scope));
  (driver as any).foreground=async()=>{throw Error('old result unknown');};await assert.rejects(driver.foreground!());
  (driver as any).act=async()=>{throw new ActionRejectedError('known rejection');};await assert.rejects(driver.act({type:'back',observationId:'fixture'},{} as any));assert.equal((await f.store.get<any>('native-drivers','session_fixture')).uncertain,true);
  await assert.rejects(ownership.scope.recordAndroidChannel!({...f.reader.connectionState(),deviceId:'foreign'}),/ownership differs/);
 }finally{await f.close();}
});
test('new rejected input does not poison idle ownership; pending channel intents fence cold child cleanup',async()=>{
 const f=await fixture();try{const ownership=new LocalDriverOwnership(f.ownership,'android'),raw=new AndroidDriver(device,ownership.scope);raw.act=async()=>{throw new ActionRejectedError('not sent');};const driver=ownership.bind(raw);
  await assert.rejects(driver.act({type:'back',observationId:'fixture'},{} as any));let record=LocalDriverRecord.parse(await f.store.get('native-drivers','session_fixture'));assert.equal(record.uncertain,false);
  const channel:AndroidChannelState={version:1,deviceId:device.id,sessionId:'session_fixture',ownerPid:process.pid,generation:1,local:'tcp:12345',helper:{instance:'original',collectorRevision:38},phase:'unconfirmed',pending:{requestId:'lost',command:'action',generation:1,stage:'unconfirmed',dispatched:'possible'},unknownRequests:[],reconciliations:[]};
  await ownership.scope.recordAndroidChannel!(channel);record=LocalDriverRecord.parse(await f.store.get('native-drivers','session_fixture'));assert.equal(localDriverRecoveryBlocked(record),true);
  for(const value of [{...channel,deviceId:'other'},{...channel,sessionId:'other'},{...channel,ownerPid:process.pid+1}])assert.equal(LocalDriverRecord.safeParse({...record,androidChannel:value}).success,false);
  const legacy={...record};delete legacy.androidChannel;assert.equal(LocalDriverRecord.safeParse(legacy).success,true,'Legacy schema remains readable without fabricated identity');
 }finally{await f.close();}
});
test('failed cleanup permits only serialized reconciliation and never reopens normal input',async()=>{
 const queue=new SessionQueue(),order:string[]=[];await assert.rejects(queue.close(async()=>{throw Error('retained');}));
 let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve;}),repair=queue.reconcile(async()=>{order.push('repair');await gate;order.push('proved');});
 await assert.rejects(queue.run(async()=>{throw Error('input must not run');}),/cleanup_failed/);
 const close=queue.close(async()=>{order.push('close');});await new Promise(resolve=>setImmediate(resolve));assert.deepEqual(order,['repair']);release();await Promise.all([repair,close]);assert.deepEqual(order,['repair','proved','close']);await assert.rejects(queue.reconcile(async()=>{}),/closed/);
});
test('real ForwardOwner replacement allocations use no-rebind and only their exact owned tuples',async()=>{
 const f=await fixture();try{const routes=new Map<string,string>(),calls:string[][]=[],forward=new AndroidForwardOwner(device.id,async args=>{calls.push(args);if(args[1]==='--list')return Buffer.from([...routes].map(([local,remote])=>`${device.id} ${local} ${remote}`).join('\n'));if(args[1]==='--no-rebind'){assert.ok(!routes.has(args[2]!));routes.set(args[2]!,args[3]!);return Buffer.alloc(0);}if(args[1]==='--remove'){routes.delete(args[2]!);return Buffer.alloc(0);}throw Error('Unsafe ADB command');},path.join(f.root,'forwards'));
  const first='tcp:'+(await forward.allocate('localabstract:vilox_a11y_v1')).toString(),second='tcp:'+(await forward.allocate('localabstract:vilox_a11y_v1',undefined,first)).toString();assert.notEqual(first,second);assert.equal(calls.filter(args=>args[1]==='--no-rebind').length,2);routes.set('tcp:65534','localabstract:foreign');await forward.close();assert.deepEqual([...routes],[['tcp:65534','localabstract:foreign']]);
 }finally{await f.close();}
});

for(const proof of ['legacy','pending','unavailable','wrong_request'] as const)test('idle health cannot replace exact native settlement proof: '+proof,async()=>{
 const f=await fixture();try{await f.reader.read();f.behavior.dropAction=true;await assert.rejects(f.reader.action({operation:'tap'}));const pending=f.reader.connectionState().pending!;
  if(proof==='legacy')f.behavior.recoveryProtocol=0;else if(proof==='wrong_request')f.behavior.settlementRequestId='foreign_request';else f.behavior.settlement=proof;
  await assert.rejects(f.reader.reconcileConnection(f.request()));const after=f.reader.connectionState();assert.equal(after.pending?.requestId,pending.requestId);assert.equal(after.reconciliations[0]!.code,'REQUEST_SETTLEMENT_UNCONFIRMED');assert.equal(after.reconciliations[0]!.nativeQuiescent,false);
  await assert.rejects(f.reader.close(),/settlement is unconfirmed/);assert.ok(!f.removals.includes(after.local!));
 }finally{await f.close();}
});
test('a request fence proves no future dispatch but preserves the unknown business result',async()=>{
 const f=await fixture();try{await f.reader.read();f.behavior.dropAction=true;await assert.rejects(f.reader.action({operation:'tap'}));const pending=f.reader.connectionState().pending!;f.behavior.settlement='fenced';
  const receipt=await f.reader.reconcileConnection(f.request());assert.deepEqual(receipt.settlement,{protocol:1,requestId:pending.requestId,status:'fenced'});assert.equal(receipt.businessOutcome,'unchanged');assert.equal(f.reader.connectionState().unknownRequests[0]!.requestId,pending.requestId);
 }finally{await f.close();}
});
test('native dispatch accounting remains active when the caller omits execution options',async()=>{
 const scope=new NativeActionScope();
 await assert.rejects(scope.run(undefined,async()=>{await scope.step(async()=>{},true);throw new ActionRejectedError('later guard');}),(error:any)=>error.code==='ACTION_OUTCOME_UNKNOWN');
 await assert.rejects(scope.run(undefined,async()=>{throw new ActionRejectedError('before input');}),ActionRejectedError);
});
test('default native ledger persists the reader identity and unknown request before reconciliation',async()=>{
 const f=await fixture();try{const ownership=new LocalDriverOwnership(f.ownership,'android'),reader=new AndroidTreeReader(f.transport,device.id,ownership.scope),raw=new AndroidDriver(device,ownership.scope);raw.act=async()=>{await reader.action({operation:'tap'});};raw.reconcileConnection=input=>reader.reconcileConnection(input);raw.connectionState=()=>reader.connectionState();const driver=ownership.bind(raw);
  await reader.read();f.behavior.dropAction=true;await assert.rejects(driver.act({type:'back',observationId:'fixture'},{} as any));let journal=LocalDriverRecord.parse(await f.store.get('native-drivers','session_fixture'));assert.equal(journal.androidChannel!.helper!.instance,'original-helper');assert.equal(journal.androidChannel!.pending?.command,'action');assert.equal(journal.uncertain,true);
  const state=driver.connectionState!();await driver.reconcileConnection!({requestId:'ledger_repair',expectedGeneration:state.generation,expectedHelperInstance:state.helper!.instance});journal=LocalDriverRecord.parse(await f.store.get('native-drivers','session_fixture'));assert.equal(journal.androidChannel!.generation,2);assert.equal(journal.androidChannel!.pending,undefined);assert.equal(journal.androidChannel!.reconciliations[0]!.settlement!.status,'settled');assert.equal(journal.uncertain,true,'Native quiescence cannot rewrite the unknown outcome');
 }finally{await f.close();}
});
for(const stage of ['intent','adoption','receipt'] as const)test('recovery persistence failure retains an honest stage and cannot resubmit: '+stage,async()=>{
 const f=await fixture();try{await f.reader.read();const input=f.request(),before=f.reader.connectionState();f.behavior.failRecoverySave=stage;
  await assert.rejects(f.reader.reconcileConnection(input),(error:any)=>error.code==='RECOVERY_REQUIRED');const after=f.reader.connectionState(),receipt=after.reconciliations.at(-1)!;
  assert.equal(receipt.code,'RECONCILIATION_PERSISTENCE_UNCONFIRMED');assert.equal(receipt.status,'failed');if(stage!=='receipt'){assert.equal(after.generation,before.generation);assert.equal(after.local,before.local);}else{assert.equal(receipt.retiredPrevious,true);assert.equal(after.generation,2);}
  const count=f.allocations();await assert.rejects(f.reader.reconcileConnection(input),/already attempted/);assert.equal(f.allocations(),count);if(stage==='intent')assert.equal(count,1);
 }finally{await f.close();}
});
test('cold parent proof blocks all children for a durable unknown Helper request without native probing',async()=>{
 const f=await fixture();try{const deadPid=2147483647,id='session_cold',record={id,sessionId:id,deviceId:device.id,ownerPid:deadPid,kind:'local-driver',backend:'android',state:'closing',active:[],uncertain:false,background:[],children:[{name:'android-forward:original',reference:'original'}],androidChannel:{...f.reader.connectionState(),deviceId:device.id,sessionId:id,ownerPid:deadPid,generation:1,local:'tcp:10001',phase:'unconfirmed',helper:{instance:'original-helper',collectorRevision:38},pending:{requestId:'lost',command:'action',generation:1,stage:'unconfirmed',dispatched:'possible'}}};
  await f.store.put('native-drivers',id,record);let children=0;assert.equal(await LocalDriverOwnership.recover(f.store,id,device.id,deadPid,'android',async()=>{children++;return true;}),false);assert.equal(children,0);assert.equal(f.allocations(),0);assert.deepEqual(await f.store.get('native-drivers',id),record);
 }finally{await f.close();}
});
