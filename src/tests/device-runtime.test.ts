import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {DeviceRuntime} from '../../packages/device/dist/runtime.js';
import type {Driver} from '../../packages/device/dist/driver.js';
import type {Action,Device,Observation,Element} from '@vela/device/protocol';
import {ActionRejectedError} from '../../packages/device/dist/errors.js';
import {DeviceLock} from '../devices.js';
import {id} from '../../packages/device/dist/identity.js';

import {runtimeFixture} from './support/device-runtime-fixture.js';
import {LocalDriver} from './support/device-runtime-fixture.js';
import {DeviceRuntimeError} from '@vela/device/protocol';

test('iOS no-launch mode fails before driver creation or device mutation', async () => {
  const root = await mkdtemp(path.join(os.tmpdir(), 'vela-ios-no-launch-'));
  const device:Device = {id:'ios-fixture',platform:'ios',kind:'physical',name:'iPhone',status:'device'};
  let created = 0;
  const runtime = new DeviceRuntime(root,{discover:async()=>[device],makeDriver:()=>{created++;throw Error('driver must not start');}});
  try {
    await assert.rejects(runtime.open({deviceId:device.id,appId:'com.bilibili.bilianime',launch:'none',owner:'test'}),/不支持 --launch none/);
    assert.equal(created,0);
    assert.deepEqual(await runtime.listSessions(),[]);
  } finally { await runtime.shutdown(); }
});

test('device sessions reject a second Harmony control path before driver creation',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-harmony-control-'));
  const device:Device={id:'android-fixture',platform:'android',kind:'simulator',name:'Android',status:'device'};
  let created=0;
  const runtime=new DeviceRuntime(root,{discover:async()=>[device],makeDriver:()=>{created++;throw Error('driver must not start');}});
  try{
    await assert.rejects(runtime.open({deviceId:device.id,appId:'dev.vela.demo',owner:'test',harmonyControl:'testkit'}));
    assert.equal(created,0);
    assert.deepEqual(await runtime.listSessions(),[]);
  }finally{await runtime.shutdown();}
});

test('Harmony sessions use the same official driver contract',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-harmony-sessions-'));
  const device:Device={id:'harmony-fixture',platform:'harmony',kind:'simulator',name:'Harmony',status:'device'};
  let created=0;
  const runtime=new DeviceRuntime(root,{discover:async()=>[device],makeDriver:selected=>{created++;return new LocalDriver(selected);}});
  try{
    const first=await runtime.open({deviceId:device.id,appId:'dev.vela.demo',owner:'first'});
    assert.equal('harmonyControl' in first,false);
    await runtime.close(first.id);
    const second=await runtime.open({deviceId:device.id,appId:'dev.vela.demo',owner:'second'});
    assert.equal('harmonyControl' in second,false);
    await runtime.close(second.id);
    assert.equal(created,2);
  }finally{await runtime.shutdown();}
});

test('driver-side target revalidation avoids a redundant pre-action tree read', async () => {
  const f=await runtimeFixture();
  (f.driver as any).validatesCurrentContext=true;
  const originalAct=f.driver.act.bind(f.driver);
  f.driver.act=(async(action:Action,observed:Observation)=>{
    const fresh=await f.driver.observe();
    assert.equal(fresh.appId,observed.appId);
    assert.equal(fresh.elements.find(e=>e.resourceId==='download')?.text,'下载');
    await originalAct(action);
  }) as typeof f.driver.act;
  try {
    const before=f.driver.reads;
    const receipt=await f.runtime.execute(f.session.id,'tap-with-revalidation','batch',{steps:[{kind:'tap',selector:{text:'下载'},timeoutMs:5000}]});
    assert.equal(receipt.status,'completed');
    assert.equal(f.driver.reads-before,3); // Selector read, driver recheck, final batch evidence.
    assert.equal(f.driver.actions.length,1);
  }finally{await f.runtime.shutdown();}
});

test('a wait budget expiring before native dispatch is not an unknown earlier mutation',async t=>{
 const f=await runtimeFixture();
 const native=(f.runtime as any).native.bind(f.runtime);
 t.mock.method(f.runtime as any,'native',async(...args:any[])=>{
  if(args[1]==='等待目标状态'&&f.driver.actions.length){
   await new Promise(resolve=>setTimeout(resolve,125));
   throw new DeviceRuntimeError('BUDGET_EXHAUSTED','No new native call dispatched',true);
  }
  return native(...args);
 });
 try{
  const result=await f.runtime.execute(f.session.id,'budget-edge','batch',{timeoutMs:10000,steps:[{kind:'tap',selector:{text:'下载'},timeoutMs:5000},{kind:'wait',condition:{selector:{text:'missing'},timeoutMs:100,stableMs:0}},{kind:'back'}]});
  assert.equal(result.status,'rejected');assert.equal(result.errorCode,'WAIT_TIMEOUT');assert.equal(f.driver.actions.length,1);
  assert.equal((result.result as any).nextStep,1);
 }finally{await f.runtime.shutdown();}
});

test('snapshot delta survives backend node-ID churn, and old refs cannot be rebound to a new observation',async()=>{
  const f=await runtimeFixture();
  try{
    const first=(await f.runtime.execute(f.session.id,'read1','snapshot',{})).result as any;
    const next=(await f.runtime.execute(f.session.id,'read2','snapshot',{since:first.id})).result as any;
    assert.deepEqual(next.delta,{from:first.id,added:[],changed:[],removed:[]});
    assert.equal(first.elements[1].ref,next.elements[1].ref);
    const stale=await f.runtime.execute(f.session.id,'stale','act',{snapshotId:first.id,action:{type:'tap',ref:first.elements[1].ref}});
    assert.equal(stale.status,'rejected');assert.equal(f.driver.actions.length,0);
  }finally{await f.runtime.shutdown();}
});
test('repeated request content returns the same receipt and dispatches exactly once',async()=>{
  const f=await runtimeFixture();
  try{
    const snapshot=(await f.runtime.execute(f.session.id,'snapshot','snapshot',{})).result as any;
    const input={snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}};
    const [a,b]=await Promise.all([f.runtime.execute(f.session.id,'tap-once','act',input),f.runtime.execute(f.session.id,'tap-once','act',input)]);
    assert.equal(a.status,'completed');assert.deepEqual(a,b);assert.equal(f.driver.actions.length,1);
    assert.deepEqual(await f.runtime.execute(f.session.id,'tap-once','act',input),a);
    await assert.rejects(f.runtime.execute(f.session.id,'tap-once','act',{...input,observeAfter:false}),/请求编号/);
  }finally{await f.runtime.shutdown();}
});
test('uncertain action is not retried and requires explicit recovery',async()=>{
  const f=await runtimeFixture();
  try{
    const snapshot=(await f.runtime.execute(f.session.id,'s','snapshot',{})).result as any;
    f.driver.failAfterAction=true;
    const receipt=await f.runtime.execute(f.session.id,'lost','act',{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}});
    assert.equal(receipt.status,'unknown');assert.equal(f.driver.actions.length,1);
    await assert.rejects(f.runtime.execute(f.session.id,'new','snapshot',{}),/恢复/);
    f.driver.failAfterAction=false;
    const recovered=await f.runtime.execute(f.session.id,'recover','recover',{});
    assert.equal(recovered.status,'completed');assert.equal((recovered.result as any).replayedActions,0);assert.equal(f.driver.actions.length,1);
  }finally{await f.runtime.shutdown();}
});
test('unfinished native call retains lease after timeout and close; cannot dispatch another command',async()=>{
  const f=await runtimeFixture(40);let release!:()=>void;
  try{
    const snapshot=(await f.runtime.execute(f.session.id,'s','snapshot',{})).result as any;
    f.driver.pending=new Promise<void>(r=>{release=r;});
    const receipt=await f.runtime.execute(f.session.id,'hang','act',{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}});
    assert.equal(receipt.status,'unknown');
    await assert.rejects(f.runtime.execute(f.session.id,'recover','recover',{}),/尚未返回/);
    await assert.rejects(f.runtime.close(f.session.id),/尚未结束/);
    const other=new DeviceLock();await assert.rejects(other.acquire(f.runtime.journal,f.device.id),/owned/);
    release();await new Promise(r=>setTimeout(r,5));await f.runtime.close(f.session.id);
    await other.acquire(f.runtime.journal,f.device.id);await other.release();
  }finally{release?.();await f.runtime.shutdown();}
});
test('close cancels queued work instead of resetting cancellation after the active action',async()=>{
  const f=await runtimeFixture();let release!:()=>void;
  const snapshot=(await f.runtime.execute(f.session.id,'s','snapshot',{})).result as any;
  f.driver.pending=new Promise<void>(r=>{release=r;});
  const first=f.runtime.execute(f.session.id,'first','act',{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}});
  while(!f.driver.actions.length)await new Promise(r=>setTimeout(r,1));
  const second=f.runtime.execute(f.session.id,'second','batch',{steps:[{kind:'tap',selector:{text:'下载'}}]});
  const rejection=assert.rejects(second,/结束/);
  const closing=f.runtime.close(f.session.id);release();
  const receipt=await first;await rejection;await closing;
  assert.equal(receipt.status,'cancelled');assert.equal(f.driver.actions.length,1);
});
test('an incomplete tree cannot establish absence and an unavailable target never triggers a tap',async()=>{
  const f=await runtimeFixture();
  try{
    f.driver.complete=false;
    const absent=await f.runtime.execute(f.session.id,'absent','wait',{selector:{text:'not-there'},state:'absent',stableMs:0,timeoutMs:120});
    assert.equal(absent.status,'rejected');assert.match(absent.error!,/等待预算/);
    f.driver.complete=true;f.driver.enabled=false;
    const batch=await f.runtime.execute(f.session.id,'disabled','batch',{steps:[{kind:'tap',selector:{text:'下载'},timeoutMs:120}],timeoutMs:500});
    assert.equal(batch.status,'rejected');assert.equal(f.driver.actions.length,0);
  }finally{await f.runtime.shutdown();}
});
test('runtime ownership uses the same device lease as the existing test host',async()=>{
  const f=await runtimeFixture();
  try{const external=new DeviceLock();await assert.rejects(external.acquire(f.runtime.journal,f.device.id),/owned/);}
  finally{await f.runtime.shutdown();}
});

test('a second runtime cannot rewrite a live session journal and can initialize after release',async()=>{
  const f=await runtimeFixture(),second=new DeviceRuntime(f.root,{discover:async()=>[f.device],makeDriver:()=>f.driver});
  try{
    await assert.rejects(second.initialize(),/owned/);
    assert.equal((await f.runtime.listSessions())[0]!.state,'ready');
    await f.runtime.shutdown();await second.initialize();
    assert.equal((await second.listSessions())[0]!.state,'closed');
  }finally{await f.runtime.shutdown();await second.shutdown();}
});

test('restart resolves an unpersisted terminal receipt even after its session closed without replay',async()=>{
 const f=await runtimeFixture();let created=0;
 const next=new DeviceRuntime(f.root,{discover:async()=>[f.device],makeDriver:()=>{created++;return f.driver;}});
 const persist=f.runtime.journal.operation.bind(f.runtime.journal);
 try{
  f.runtime.journal.operation=async receipt=>{
   if(receipt.id==='lost-final'&&receipt.status!=='started')throw Object.assign(Error('terminal receipt write failed'),{code:'EIO'});
   return persist(receipt);
  };
  await assert.rejects(f.runtime.execute(f.session.id,'lost-final','batch',{steps:[{kind:'tap',selector:{text:'下载'}}]}),error=>error instanceof DeviceRuntimeError&&error.code==='RECEIPT_UNAVAILABLE'&&error.dispatched);
  assert.equal(f.driver.actions.length,1);
  const intent=await f.runtime.journal.receipt(f.session.id,'lost-final');assert.equal(intent!.status,'started');
  f.runtime.journal.operation=persist;
  assert.equal((await f.runtime.close(f.session.id)).state,'closed');await f.runtime.shutdown();
  await next.initialize();
  const saved=(await next.listSessions()).find(session=>session.id===f.session.id)!;
  assert.equal(saved.state,'closed');assert.equal(saved.active,false);assert.equal(created,0);
  const receipt=await next.journal.receipt(f.session.id,'lost-final');
  assert.equal(receipt!.status,'unknown');assert.equal(receipt!.requestHash,intent!.requestHash);assert.ok(receipt!.endedAt);assert.equal(receipt!.result,undefined);
  await assert.rejects(next.execute(f.session.id,'lost-final','batch',{steps:[{kind:'tap',selector:{text:'下载'}}]}),error=>error instanceof DeviceRuntimeError&&error.code==='SESSION_NOT_ACTIVE');
  assert.equal(f.driver.actions.length,1);
 }finally{f.runtime.journal.operation=persist;await f.runtime.shutdown();await next.shutdown();}
});

test('a stopped batch returns completed steps and never executes after a failed wait',async()=>{
  const f=await runtimeFixture();
  try{
    const result=await f.runtime.execute(f.session.id,'partial','batch',{timeoutMs:1000,steps:[{kind:'tap',selector:{text:'下载'},timeoutMs:500},{kind:'wait',condition:{selector:{text:'missing'},timeoutMs:120,stableMs:0}},{kind:'back'}]});
    assert.equal(result.status,'rejected');assert.equal(f.driver.actions.length,1);
    assert.equal((result.result as any).steps.length,1);assert.equal((result.result as any).nextStep,1);
  }finally{await f.runtime.shutdown();}
});

test('validation rejection does not touch the driver or invalidate an already issued current snapshot',async()=>{
  const f=await runtimeFixture();
  try{
    const snapshot=(await f.runtime.execute(f.session.id,'s','snapshot',{})).result as any,reads=f.driver.reads;
    const invalid=await f.runtime.execute(f.session.id,'invalid','act',{snapshotId:snapshot.id,action:{type:'swipe',fromX:99}});
    assert.equal(invalid.status,'rejected');assert.equal(invalid.nativeCalls,0);assert.equal(f.driver.reads,reads);
    const valid=await f.runtime.execute(f.session.id,'valid','act',{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}});
    assert.equal(valid.status,'completed');assert.equal(f.driver.actions.length,1);
  }finally{await f.runtime.shutdown();}
});

test('receipt identity is independent of JSON object key order',async()=>{
  const f=await runtimeFixture();
  try{
    const snapshot=(await f.runtime.execute(f.session.id,'s','snapshot',{})).result as any;
    const first=await f.runtime.execute(f.session.id,'same','act',{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}});
    const second=await f.runtime.execute(f.session.id,'same','act',{action:{ref:snapshot.elements[1].ref,type:'tap'},snapshotId:snapshot.id});
    assert.deepEqual(first,second);assert.equal(f.driver.actions.length,1);
  }finally{await f.runtime.shutdown();}
});

test('journal failure stops before sending a device command',async()=>{
  const f=await runtimeFixture();
  const save=f.runtime.journal.operation.bind(f.runtime.journal);
  try{
    const snapshot=(await f.runtime.execute(f.session.id,'s','snapshot',{})).result as any;
    f.runtime.journal.operation=async()=>{throw Error('disk full');};
    await assert.rejects(f.runtime.execute(f.session.id,'no-journal','act',{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}}),/未派发/);
    assert.equal(f.driver.actions.length,0);
  }finally{f.runtime.journal.operation=save;await f.runtime.shutdown();}
});

test('a disabled element can be visible without being actionable',async()=>{
  const f=await runtimeFixture();
  try{
    f.driver.enabled=false;
    const visible=await f.runtime.execute(f.session.id,'visible-disabled','wait',{selector:{text:'下载'},state:'visible',stableMs:0,timeoutMs:300});
    assert.equal(visible.status,'completed');
    const target=await f.runtime.execute(f.session.id,'not-actionable','wait',{selector:{text:'下载'},state:'actionable',stableMs:0,timeoutMs:120});
    assert.equal(target.status,'rejected');assert.equal(f.driver.actions.length,0);
  }finally{await f.runtime.shutdown();}
});

test('wait budget limits a hanging observation while preserving the pending native call',async()=>{
  const f=await runtimeFixture(2000);let release!:()=>void;
  try{
    f.driver.pendingRead=new Promise<void>(resolve=>{release=resolve;});
    const receipt=await f.runtime.execute(f.session.id,'read-hang','wait',{selector:{text:'下载'},timeoutMs:120,stableMs:0});
    assert.equal(receipt.status,'unknown');assert.ok(receipt.durationMs!<1000);
    await assert.rejects(f.runtime.execute(f.session.id,'read-again','snapshot',{}),/尚未返回/);
    release();await new Promise(r=>setTimeout(r,5));
  }finally{release?.();await f.runtime.shutdown();}
});

test('simultaneous close calls share cleanup and preserve the closed journal state',async()=>{
  const f=await runtimeFixture();let closes=0;
  f.driver.close=async()=>{closes++;await new Promise(r=>setTimeout(r,10));};
  try{
    const [a,b]=await Promise.all([f.runtime.close(f.session.id),f.runtime.close(f.session.id)]);
    assert.equal(a.state,'closed');assert.deepEqual(a,b);assert.equal(closes,1);
    assert.equal((await f.runtime.listSessions())[0]!.state,'closed');
    await Promise.all([f.runtime.shutdown(),f.runtime.shutdown()]);
  }finally{await f.runtime.shutdown();}
});

test('opening returns its first observation so the first semantic action needs no redundant client snapshot',async()=>{
  const f=await runtimeFixture();
  try{
    assert.equal(f.driver.reads,1);assert.ok(f.session.observation);
    const snapshot=f.session.observation!;
    const result=await f.runtime.execute(f.session.id,'first-action','act',{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1]!.ref},observeAfter:false});
    assert.equal(result.status,'completed');assert.equal(f.driver.actions.length,1);assert.equal(f.driver.reads,1);
  }finally{await f.runtime.shutdown();}
});

test('open waits through missing startup trees, launches once and only returns ready with usable observation',async()=>{
  const f=await runtimeFixture();await f.runtime.close(f.session.id);
  const original=f.driver.observe.bind(f.driver);let calls=0;
  f.driver.observe=async()=>{const obs=await original();return ++calls<3?{...obs,elements:[],treeError:'NO_ACTIVE_WINDOW'}:obs;};
  try{
    const session=await f.runtime.open({deviceId:f.device.id,appId:f.driver.appId,owner:'startup-test',startupTimeoutMs:1000});
    assert.equal(session.state,'ready');assert.equal(session.observation?.treeError,undefined);assert.ok(session.observation!.elements.length>0);
    assert.equal(calls,3);assert.equal(f.driver.launches,2);assert.equal(f.driver.actions.length,0);
  }finally{await f.runtime.shutdown();}
});
test('open fails on consistently empty trees and releases device without a fake ready session',async()=>{
  const f=await runtimeFixture();await f.runtime.close(f.session.id);
  const original=f.driver.observe.bind(f.driver);f.driver.observe=async()=>({...await original(),elements:[]});
  try{
    await assert.rejects(f.runtime.open({deviceId:f.device.id,appId:f.driver.appId,owner:'empty-startup',startupTimeoutMs:120}),/启动观察未在预算内就绪/);
    const sessions=await f.runtime.listSessions();assert.equal(sessions.some(s=>s.active),false);assert.equal(sessions.filter(s=>s.state==='ready').length,0);
    const lock=new DeviceLock();await lock.acquire(f.runtime.journal,f.device.id);await lock.release();assert.equal(f.driver.actions.length,0);
  }finally{await f.runtime.shutdown();}
});

test('failed recovery never returns a ready session or replays prior actions',async()=>{
  const f=await runtimeFixture(),original=f.driver.observe.bind(f.driver);
  try{
    f.driver.observe=async()=>({...await original(),elements:[],treeError:'NO_ACTIVE_WINDOW'});
    const failed=await f.runtime.execute(f.session.id,'recover-empty','recover',{timeoutMs:120});
    assert.equal(failed.status,'rejected');assert.equal((await f.runtime.listSessions())[0]!.state,'needs_recovery');
    await assert.rejects(f.runtime.execute(f.session.id,'no-action','batch',{steps:[{kind:'back'}]}),/恢复/);assert.equal(f.driver.actions.length,0);
    f.driver.observe=original;
    const recovered=await f.runtime.execute(f.session.id,'recover-ready','recover',{timeoutMs:500});assert.equal(recovered.status,'completed');assert.equal((await f.runtime.listSessions())[0]!.state,'ready');assert.equal(f.driver.actions.length,0);
  }finally{await f.runtime.shutdown();}
});

test('context-validating driver skips a duplicate pre-read but still rejects changed foreground',async()=>{
 const f=await runtimeFixture();let validations=0;
 Object.defineProperty(f.driver,'validatesCurrentContext',{value:true});
 f.driver.act=async()=>{validations++;throw new ActionRejectedError('Foreground changed during native validation');};
 try{
  const reads=f.driver.reads;
  const result=await f.runtime.execute(f.session.id,'context-guard','batch',{steps:[{kind:'back'}]});
  assert.equal(result.status,'rejected');assert.equal(validations,1);assert.equal(f.driver.reads,reads);assert.equal(f.driver.actions.length,0);
 }finally{await f.runtime.shutdown();}
});

test('failed startup retains the device lease when native cleanup is unconfirmed',async()=>{
 const f=await runtimeFixture();await f.runtime.close(f.session.id);const originalClose=f.driver.close.bind(f.driver);
 f.driver.launch=async()=>{throw Error('startup failure');};f.driver.close=async()=>{throw Error('native daemon still running');};
 try{
  await assert.rejects(f.runtime.open({deviceId:f.device.id,appId:f.driver.appId,owner:'cleanup-failure'}),/OPEN|建立设备会话失败/);
  const active=(await f.runtime.listSessions()).find(s=>s.active);assert.equal(active?.state,'needs_recovery');assert.match(active!.error!,/cleanup unconfirmed/);
  const lock=new DeviceLock();await assert.rejects(lock.acquire(f.runtime.journal,f.device.id),/owned/);
 }finally{f.driver.close=originalClose;await f.runtime.shutdown();}
});
test('explicit transient window reads can settle inside the wait budget without replaying actions',async()=>{
 const {ObservationUnavailableError}=await import('../../packages/device/dist/errors.js');const f=await runtimeFixture();const read=f.driver.observe.bind(f.driver);let calls=0;
 f.driver.observe=async()=>{if(++calls<3)throw new ObservationUnavailableError('window transition');return read();};
 try{const r=await f.runtime.execute(f.session.id,'transition-wait','wait',{selector:{resourceId:'download'},state:'visible',timeoutMs:1000,stableMs:0});assert.equal(r.status,'completed');assert.equal(calls,3);assert.equal(f.driver.actions.length,0);}finally{await f.runtime.shutdown();}
});

test('startup observes the launch transition without acting on the previous app',async()=>{
 const f=await runtimeFixture();await f.runtime.close(f.session.id);
 const read=f.driver.observe.bind(f.driver);let calls=0;
 f.driver.observe=async()=>{const obs=await read();return ++calls<3?{...obs,appId:'previous.app'}:obs;};
 try{
  const session=await f.runtime.open({deviceId:f.device.id,appId:f.driver.appId,owner:'launch-transition',startupTimeoutMs:1000});
  assert.equal(session.observation!.appId,f.driver.appId);assert.equal(calls,3);assert.equal(f.driver.actions.length,0);
 }finally{await f.runtime.shutdown();}
});

test('close allows a timed-out read to settle before releasing its lease',async()=>{
 const f=await runtimeFixture(40);let release!:()=>void;let timer:NodeJS.Timeout|undefined;
 try{
  f.driver.pendingRead=new Promise<void>(r=>{release=r;});
  const receipt=await f.runtime.execute(f.session.id,'pending-read','snapshot',{});
  assert.equal(receipt.status,'unknown');
  const closing=f.runtime.close(f.session.id),lock=new DeviceLock();
  await assert.rejects(lock.acquire(f.runtime.journal,f.device.id),/owned/);
  timer=setTimeout(release,20);await closing;
  assert.equal(f.driver.closed,true);await lock.acquire(f.runtime.journal,f.device.id);await lock.release();
 }finally{if(timer)clearTimeout(timer);release?.();await f.runtime.shutdown();}
});

test('late Harmony absence proof cannot pass a timed-out batch or dispatch its next action',async()=>{
 const f=await runtimeFixture(),observe=f.driver.observe.bind(f.driver);
 let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve});
 f.driver.observe=async()=>{await gate;return{...await observe(),elements:[],treeComplete:false,absenceProof:{source:'uitest-native-query',selector:{text:'missing'}}}};
 try{
  const receipt=await f.runtime.execute(f.session.id,'late-harmony-proof','batch',{timeoutMs:1000,steps:[{kind:'wait',condition:{selector:{text:'missing'},state:'absent',timeoutMs:100,stableMs:0}},{kind:'back'}]});
  assert.notEqual(receipt.status,'completed');assert.equal(f.driver.actions.length,0);
  release();await new Promise(resolve=>setTimeout(resolve,20));
  assert.equal(f.driver.actions.length,0);
  const recorded=await f.runtime.journal.receipt(f.session.id,'late-harmony-proof');
  assert.ok(recorded);assert.notEqual(recorded.status,'completed');
 }finally{release();await f.runtime.shutdown()}
});
