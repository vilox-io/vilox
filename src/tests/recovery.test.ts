import assert from 'node:assert/strict';
import test from 'node:test';
import {spawn,type ChildProcess} from 'node:child_process';
import {once} from 'node:events';
import {mkdtemp,rm,readFile,stat,mkdir,symlink,writeFile} from 'node:fs/promises';
import {pathToFileURL} from 'node:url';
import path from 'node:path';
import os from 'node:os';
import {DeviceLock,OwnedNativeProcess,type DeviceAllocator} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {AndroidProxyLease,type ProxyTransport} from '../proxy-lease.js';
import {recoverDevice,recoveryStatus} from '../recovery.js';

const device:Device={id:'recovery-device',name:'Recovery',platform:'android',kind:'physical',status:'device'};
await test('abandoned Android capture recovery preserves live launchers and removes only the pinned owned server',async()=>{
 const {AndroidCaptureSession}=await import('@vilox/device/integration');
 const reference='12345678-1234-4234-8234-123456789abc',scid='abc123',remote='/data/local/tmp/vilox-capture-'+reference+'.jar';
 const record={id:reference,deviceId:device.id,sessionId:'session_fixture',ownerPid:123,state:'unresolved',version:'3.3.3',serverHash:'7e70323ba7f259649dd4acce97ac4fefbae8102b2c6d91e2e7be613fd5354be0',remote,scid};
 let mode='both',hash=record.serverHash;const commands:string[][]=[];let saved:any=record;
 const store:any={get:async()=>saved,put:async(_kind:string,_key:string,value:any)=>{saved=structuredClone(value);}};
 const suffix=Array(20).fill('0');suffix[0]='S';suffix[19]='123';
 const shell=async(args:string[])=>{
  commands.push(args);
  if(args[0]==='ps')return Buffer.from(mode==='gone'?'':`11 sh -c CLASSPATH=${remote} app_process / com.genymobile.scrcpy.Server 3.3.3 scid=${scid}\n`+(mode==='both'?`12 app_process / com.genymobile.scrcpy.Server 3.3.3 scid=${scid}\n`:''));
  if(args[0]==='sh')return Buffer.from(args.at(-1)===remote?'present':'live');
  if(args[0]==='cat')return Buffer.from(args[1]!.endsWith('/stat')?'11 (app_process) '+suffix.join(' '):args[1]!.includes('/11/')?`sh\0-c\0CLASSPATH=${remote} app_process / com.genymobile.scrcpy.Server 3.3.3 scid=${scid}\0`:['app_process','/','com.genymobile.scrcpy.Server','3.3.3','scid='+scid,''].join('\0'));
  if(args[0]==='sha256sum')return Buffer.from(hash+'  '+remote);
  if(args[0]==='rm')return Buffer.alloc(0);
  throw Error('Unexpected recovery command');
 };
 const restore=()=>AndroidCaptureSession.restoreAbandoned(device.id,reference,{store,sessionId:record.sessionId,deviceId:device.id},record.ownerPid,{shell,adb:async()=>{throw Error('Unexpected recovery ADB command');}});
 assert.equal(await restore(),false);mode='launcher';assert.equal(await restore(),false);
 assert.equal(commands.some(args=>args[0]==='kill'||args[0]==='rm'),false);
 mode='gone';hash='a'.repeat(64);await assert.rejects(restore(),/replaced/);assert.equal(saved.state,'unresolved');assert.equal(commands.some(args=>args[0]==='rm'),false);
 hash=record.serverHash;assert.equal(await restore(),true);assert.equal(saved.state,'closed');assert.deepEqual(commands.filter(args=>args[0]==='rm'),[['rm','-f',remote]]);
});
class Route implements ProxyTransport {
  proxy='null';target='tcp:44000';remote='tcp:35000';mapped=false;writes:string[][]=[];beforeAllocate?:()=>Promise<void>;failAllocate=false;onRestore?:()=>void;
  async shell(args:string[]){
    if(args[1]==='get')return Buffer.from(this.proxy);
    this.writes.push(args);this.proxy=args[1]==='delete'?'null':args[4]!;if(this.proxy==='null')this.onRestore?.();return Buffer.alloc(0);
  }
  async adb(args:string[]){
    if(args[1]==='tcp:0'){await this.beforeAllocate?.();this.mapped=true;if(this.failAllocate)throw new Error('Connection lost after allocation');return Buffer.from(this.remote.slice(4));}
    if(args[1]==='--list')return Buffer.from(this.mapped?`device ${this.remote} ${this.target}\n`:'');
    if(args[1]==='--remove'){this.writes.push(args);this.mapped=false;return Buffer.alloc(0);}
    throw new Error('Unexpected transport operation');
  }
}
async function workspace(){
  const root=await mkdtemp(path.join(os.tmpdir(),'vilox-recovery-')),previous=process.env.VILOX_DEVICE_LOCK_ROOT;
  process.env.VILOX_DEVICE_LOCK_ROOT=path.join(root,'machine-locks');const store=new Store(root);await store.init();
  return{root,store,close:async()=>{store.close();if(previous===undefined)delete process.env.VILOX_DEVICE_LOCK_ROOT;else process.env.VILOX_DEVICE_LOCK_ROOT=previous;await rm(root,{recursive:true,force:true});}};
}
async function killedOwner(root:string,mode:'clean-network'|'clean-network-shared'|'active'|'clean'|'reservation'){
  const source=`
import {Store} from ${JSON.stringify(pathToFileURL(path.resolve('dist/store.js')).href)};
import {DeviceLock,DeviceSession,DevicePool} from ${JSON.stringify(pathToFileURL(path.resolve('packages/device/dist/integration.js')).href)};
import {hostname} from 'node:os';
import {localMachineIdentity} from ${JSON.stringify(pathToFileURL(path.resolve('dist/local-machine.js')).href)};
const machineId=await localMachineIdentity();
const store=new Store(${JSON.stringify(root)});await store.init();const device=${JSON.stringify(device)};
const allocator={acquisitionScope:'lease-only',list:async()=>[device],open:()=>({device,close:async()=>{}}),acquire:async(store,id,sessionId)=>{const lock=new DeviceLock();await lock.acquire(store,id,sessionId);return ${JSON.stringify(mode)}==='clean'?async()=>{}:()=>lock.release();}};
const session=${JSON.stringify(mode)}==='reservation'?undefined:await DeviceSession.acquire(allocator,store,device);
if(${JSON.stringify(mode)}==='reservation')await new DevicePool(allocator).reserve(store,{id:device.id});
if(['active','clean-network','clean-network-shared'].includes(${JSON.stringify(mode)})){
 await session.addCleanup('network',async()=>{throw new Error('Proxy transport unavailable');},'attempt_recovery');
 if(${JSON.stringify(mode)}!=='clean-network-shared')await store.put('proxy-leases','proxy_recovery',{id:'proxy_recovery',deviceId:device.id,runId:'attempt_recovery',previous:'null',installed:'127.0.0.1:35000',remote:'tcp:35000',target:'tcp:44000',state:'attached',ownerPid:process.pid,ownerHost:hostname(),ownerMachineId:machineId});
 const workerId='network_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa';
 const shared=${JSON.stringify(mode)}==='clean-network-shared';
 await store.put('traffic-cleanup','attempt_recovery',{id:'attempt_recovery',deviceId:device.id,ownerPid:process.pid,workerId,...(shared?{shared:true,clientIp:'192.168.1.7'}:{})});
 await store.put('network-workers',workerId,{id:workerId,ownerPid:process.pid,ownerHost:hostname(),ownerMachineId:machineId,...(shared?{}:{deviceId:device.id}),state:${JSON.stringify(['clean-network','clean-network-shared'].includes(mode)?'closed':'starting')},token:'b'.repeat(64),process:workerId+'_network'});
 await store.put('native-processes',workerId+'_network',{id:workerId+'_network',ownerPid:process.pid,sessionId:workerId,...(shared?{}:{deviceId:device.id}),state:'starting'});
}
if(${JSON.stringify(mode)}!=='active')try{await session?.close();}catch{}
console.log('ready');setInterval(()=>{},1000);
`;
  const child=spawn(process.execPath,['--input-type=module','-e',source],{env:{...process.env},stdio:['ignore','pipe','pipe']});
  let errors='';child.stderr!.on('data',chunk=>{errors+=chunk;});
  try{
    await new Promise<void>((resolve,reject)=>{
      const timer=setTimeout(()=>reject(new Error('Child setup timed out: '+errors)),10000);
      child.stdout!.on('data',chunk=>{if(String(chunk).includes('ready')){clearTimeout(timer);resolve();}});
      child.once('error',error=>{clearTimeout(timer);reject(error);});
      child.once('exit',code=>{clearTimeout(timer);reject(new Error(`Child exited ${code}: ${errors}`));});
    });
    await kill(child);
  }catch(error){await kill(child);throw error;}
}
async function kill(child:ChildProcess){if(child.exitCode!==null||child.signalCode!==null)return;const exited=once(child,'exit');child.kill('SIGKILL');await exited;}
const allocator:DeviceAllocator={list:async()=>[device],open:()=>{throw new Error('Recovery must not open a test driver');},acquire:async()=>{throw new Error('Recovery must not start a new run');}};

await test('SIGKILL retains exclusion; confirmed driver/worker cleanup plus exact proxy recovery permits reuse',async()=>{
  const f=await workspace();try{
    await killedOwner(f.root,'clean-network');const pending=await recoveryStatus(f.store);assert.equal(pending.devices.length,1);
    const blocked=new DeviceLock();await assert.rejects(blocked.acquire(f.store,device.id),/retained/);
    const route=new Route();route.proxy='127.0.0.1:35000';route.mapped=true;
    const result=await recoverDevice(f.store,allocator,pending.devices[0]!.id,route);
    assert.equal(result.released,true);assert.deepEqual(result.restoredProxies,['proxy_recovery']);assert.equal(route.proxy,'null');assert.equal(route.mapped,false);
    assert.equal((await recoveryStatus(f.store)).devices.length,0);
    const next=new DeviceLock();await next.acquire(f.store,device.id);await next.release();
  }finally{await f.close();}
});
await test('shared LAN worker cleanup is certified once and releases each client device without pretending the worker belongs to it',async()=>{
  const f=await workspace();try{await killedOwner(f.root,'clean-network-shared');const owner=(await recoveryStatus(f.store)).devices[0]!,result=await recoverDevice(f.store,allocator,owner.id);assert.equal(result.released,true);assert.deepEqual(result.restoredProxies,[]);const next=new DeviceLock();await next.acquire(f.store,device.id);await next.release();}
  finally{await f.close();}
});
await test('active native resources survive in the journal; restoring the proxy alone never unlocks the device',async()=>{
  const f=await workspace();try{
    await killedOwner(f.root,'active');const owner=(await recoveryStatus(f.store)).devices[0]!;
    const route=new Route();route.proxy='127.0.0.1:35000';route.mapped=true;
    const result=await recoverDevice(f.store,allocator,owner.id,route);assert.equal(result.released,false);assert.equal(result.unresolved.length,2);assert.equal(route.proxy,'null');
    await assert.rejects(new DeviceLock().acquire(f.store,device.id),/retained/);
    const writes=route.writes.length;const retried=await recoverDevice(f.store,allocator,owner.id,route);assert.equal(retried.released,false);assert.equal(route.writes.length,writes);
    const worker=await f.store.get<any>('network-workers','network_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa');await f.store.put('network-workers',worker.id,{...worker,state:'closed',closeProof:'fixture-confirmed-worker-exit'});
    const quiet=await recoverDevice(f.store,allocator,owner.id,route);assert.equal(quiet.released,false);assert.deepEqual(quiet.unresolved,['driver: cleanup completion is unconfirmed']);
    await assert.rejects(new DeviceLock().acquire(f.store,device.id),/retained/);
  }finally{await f.close();}
});
await test('Service status discovers an abandoned clean journal and existing cleanup command finalizes it',async()=>{
  const f=await workspace();let service:Service|undefined;try{
    await killedOwner(f.root,'clean');service=new Service(f.store,{deviceAllocator:allocator,profilePlugins:[]});await service.init();
    const state=await service.call<any>('workspace.state');const recovered=await service.call<any>('cleanup.retry',{id:state.pendingRecovery.devices[0].id});assert.equal(recovered.released,true);
    assert.equal((await service.call<any>('workspace.state')).pendingRecovery.devices.length,0);
  }finally{await service?.close();await f.close();}
});
await test('proxy allocation intent is durable before ADB and unknown allocation is never guessed',async()=>{
  const f=await workspace();try{
    const route=new Route();route.failAllocate=true;route.beforeAllocate=async()=>{const records=await f.store.list<any>('proxy-leases');assert.equal(records.length,1);assert.equal(records[0].state,'allocating');assert.equal(records[0].remote,undefined);};
    const lease=new AndroidProxyLease(f.store,device,route);await assert.rejects(lease.attach('attempt_unknown','127.0.0.1:44000'),/Connection lost/);
    await assert.rejects(lease.restore(),/allocation result is unknown/);assert.equal(route.writes.length,0);assert.equal(route.mapped,true);
  }finally{await f.close();}
});
await test('replaced reverse routes are preserved and a failed cleanup evidence write remains retryable',async()=>{
  const f=await workspace();try{
    const route=new Route(),lease=new AndroidProxyLease(f.store,device,route);await lease.attach('attempt_conflict','127.0.0.1:44000');route.target='tcp:45000';const writes=route.writes.length;
    await assert.rejects(lease.restore(),/another owner/);assert.equal(route.writes.length,writes);assert.equal(route.proxy,'127.0.0.1:35000');assert.equal(route.mapped,true);
    route.target='tcp:44000';route.onRestore=()=>{route.target='tcp:45000';};
    await assert.rejects(lease.restore(),/changed during/);assert.equal(route.mapped,true);assert.equal(route.writes.some(args=>args[1]==='--remove'),false);
    route.onRestore=undefined;route.target='tcp:44000';const original=f.store.put.bind(f.store);let fail=true;
    f.store.put=async(kind,key,value,immutable)=>{if(kind==='proxy-leases'&&(value as any).state==='restored'&&fail){fail=false;throw new Error('Persistence unavailable');}return original(kind,key,value,immutable);};
    await assert.rejects(lease.restore(),/cleanup evidence/);assert.equal(route.proxy,'null');assert.equal(route.mapped,false);
    await lease.restore();assert.equal((await f.store.list<any>('proxy-leases'))[0].state,'restored');
  }finally{await f.close();}
});
await test('recovery refuses live owners and another workspace without invoking any cleanup',async()=>{
  const f=await workspace();try{
    const lock=new DeviceLock();await lock.acquire(f.store,device.id);let called=false;
    await assert.rejects(DeviceLock.recoverResources(f.store,device.id,async()=>{called=true;}),/alive/);assert.equal(called,false);
    await lock.release();await killedOwner(f.root,'active');
    const other={file:(...parts:string[])=>path.join(f.root,'other',...parts)};
    await assert.rejects(DeviceLock.recoverResources(other,device.id,async()=>{called=true;}),/different device or workspace/);assert.equal(called,false);
  }finally{await f.close();}
});

await test('native process ownership is durable before spawn and close is confirmed before completion',async()=>{
  const f=await workspace();try{
    const retained=new Map<string,()=>Promise<void>>();
    const scope={sessionId:'session_1234567890123456',deviceId:device.id,store:f.store,retainProcess:async(id:string,cleanup:()=>Promise<void>)=>{retained.set(id,cleanup);assert.equal((await f.store.get<any>('native-processes',id)).state,'starting');}};
    const owned=await OwnedNativeProcess.start(process.execPath,['-e',"process.on('SIGTERM',()=>{});console.log('ready');setInterval(()=>{},1000)"],{stdio:['ignore','pipe','ignore']},scope,'test_child');
    await once(owned.child.stdout!,'data');
    try{assert.equal((await f.store.get<any>('native-processes',scope.sessionId+'_test_child')).pid,owned.child.pid);await owned.stop('SIGTERM',20);assert.equal(owned.child.signalCode,'SIGKILL');assert.equal((await f.store.get<any>('native-processes',scope.sessionId+'_test_child')).state,'closed');}
    finally{await owned.stop();}
    await assert.rejects(OwnedNativeProcess.start('/vilox/nonexistent/native-tool',[],{stdio:'ignore'},scope,'missing'));
    assert.equal((await f.store.get<any>('native-processes',scope.sessionId+'_missing')).state,'closed');
  }finally{await f.close();}
});

await test('native startup awaits durable intent and session registration before executing child code',async()=>{
 const f=await workspace(),put=f.store.put.bind(f.store),marker=path.join(f.root,'spawned');let proceed=()=>{},allowRegistration=()=>{},registered=()=>{},entered=()=>{},spawned=false;
 const intent=new Promise<void>(resolve=>{entered=resolve;}),gate=new Promise<void>(resolve=>{proceed=resolve;}),registration=new Promise<void>(resolve=>{registered=resolve;}),registrationGate=new Promise<void>(resolve=>{allowRegistration=resolve;});let starting:ReturnType<typeof OwnedNativeProcess.start>|undefined;
 try{
  f.store.put=async(kind,key,value,immutable)=>{if(kind==='native-processes'&&(value as any).state==='starting'&&!(value as any).pid){entered();await gate;}await put(kind,key,value,immutable);};
  const ownership={store:f.store,sessionId:'session_intent',deviceId:device.id,retainProcess:async()=>{registered();await registrationGate;}};
  starting=OwnedNativeProcess.start(process.execPath,['-e',"require('fs').writeFileSync(process.argv[1],'spawned');setInterval(()=>{},1000)",marker],{stdio:'ignore'},ownership,'gated',()=>{spawned=true;});
  await intent;assert.equal(spawned,false);await assert.rejects(readFile(marker),{code:'ENOENT'});proceed();await registration;assert.equal(spawned,false);await assert.rejects(readFile(marker),{code:'ENOENT'});allowRegistration();const child=await starting;assert.equal(spawned,true);await child.stop();
  const rejected=path.join(f.root,'rejected');
  await assert.rejects(OwnedNativeProcess.start(process.execPath,['-e',"require('fs').writeFileSync(process.argv[1],'spawned')",rejected],{stdio:'ignore'},{...ownership,retainProcess:async()=>{throw Error('Session registration failed');}},'rejected'),/registration failed/);
  await assert.rejects(readFile(rejected),{code:'ENOENT'});assert.equal((await f.store.get<any>('native-processes','session_intent_rejected')).state,'closed');
  await assert.rejects(OwnedNativeProcess.start(process.execPath,['-e',"require('fs').writeFileSync(process.argv[1],'spawned')",rejected],{stdio:'ignore'},{...ownership,retainProcess:async(_id,cleanup)=>{await cleanup();}},'cancelled'),/cancelled before spawn/);
  await assert.rejects(readFile(rejected),{code:'ENOENT'});assert.equal((await f.store.get<any>('native-processes','session_intent_cancelled')).state,'closed');
  let cleanup=async()=>{};
  f.store.put=async(kind,key,value,immutable)=>{await put(kind,key,value,immutable);if(kind==='native-processes'&&(value as any).state==='starting'&&(value as any).pid)await cleanup();};
  await assert.rejects(OwnedNativeProcess.start(process.execPath,['-e','setInterval(()=>{},1000)'],{stdio:'ignore'},{...ownership,retainProcess:async(_id,stop)=>{cleanup=stop;}},'cancel_after_spawn'),/cancelled during registration/);
  assert.equal((await f.store.get<any>('native-processes','session_intent_cancel_after_spawn')).state,'closed');
  f.store.put=async(kind,key,value,immutable)=>{await put(kind,key,value,immutable);if(kind==='native-processes'&&(value as any).state==='running')await cleanup();};
  await assert.rejects(OwnedNativeProcess.start(process.execPath,['-e','setInterval(()=>{},1000)'],{stdio:'ignore'},{...ownership,retainProcess:async(_id,stop)=>{cleanup=stop;}},'cancel_promotion'),/cancelled during registration/);
  assert.equal((await f.store.get<any>('native-processes','session_intent_cancel_promotion')).state,'closed');
  f.store.put=async()=>{throw Error('Intent persistence failed');};
  await assert.rejects(OwnedNativeProcess.start(process.execPath,['-e',"require('fs').writeFileSync(process.argv[1],'spawned')",rejected],{stdio:'ignore'},ownership,'unsaved'),/persistence failed/);
  await assert.rejects(readFile(rejected),{code:'ENOENT'});
 }finally{proceed();allowRegistration();f.store.put=put;await(await starting?.catch(()=>undefined))?.stop();await f.close();}
});

await test('a missing in-memory WDA transport cannot certify a pending native driver as closed',async()=>{
 const {IosDriver}=await import(process.cwd()+'/packages/device/dist/ios-wda.js');
 const f=await workspace();try{
  const scope={sessionId:'session_1234567890123456',deviceId:'ios-fixture',store:f.store};
  await f.store.put('native-drivers',scope.sessionId,{id:scope.sessionId,state:'starting'});
  const driver=new IosDriver({id:scope.deviceId,name:'iOS',platform:'ios',kind:'simulator',status:'device'},async()=>{throw new Error('unused');},scope);
  await assert.rejects(driver.close(),/cleanup is unconfirmed/);
 }finally{await f.close();}
});

await test('WDA startup and cold recovery share one private session directory outside report artifacts',async()=>{
 const f=await workspace();const selected:Device={...device,id:'ios-recovery-fixture',platform:'ios',kind:'simulator'};
 try{
  const source=`
import {Store} from ${JSON.stringify(pathToFileURL(path.resolve('dist/store.js')).href)};
import {DeviceSession,DeviceLock} from ${JSON.stringify(pathToFileURL(path.resolve('packages/device/dist/integration.js')).href)};
import {createIosWdaWorkspace} from ${JSON.stringify(pathToFileURL(path.resolve('packages/device/dist/ios-wda.js')).href)};
const store=new Store(${JSON.stringify(f.root)});await store.init();const device=${JSON.stringify(selected)};
const allocator={acquisitionScope:'lease-only',list:async()=>[device],open:()=>({device,close:async()=>{}}),acquire:async(s,id,sessionId)=>{const lock=new DeviceLock();await lock.acquire(s,id,sessionId);return()=>lock.release();}};
const session=await DeviceSession.acquire(allocator,store,device),work=await createIosWdaWorkspace({store,sessionId:session.id,deviceId:device.id}),reference=session.id+'_wda_runner';
await store.put('native-processes',reference,{id:reference,ownerPid:process.pid,sessionId:session.id,deviceId:device.id,state:'closed'});
await store.put('native-drivers',session.id,{id:session.id,ownerPid:process.pid,deviceId:device.id,kind:'wda',state:'starting',work,remoteStopped:true,remoteStopProof:'authenticated-shutdown',url:'http://127.0.0.1:1',token:'a'.repeat(72),processes:[reference]});
store.close();process.exit(0);
`;
  const child=spawn(process.execPath,['--input-type=module','-e',source],{env:{...process.env},stdio:['ignore','ignore','pipe']});let errors='';child.stderr!.on('data',part=>{errors+=part;});const [code]=await once(child,'exit');assert.equal(code,0,errors);
  const [owner]=(await recoveryStatus(f.store)).devices;assert.ok(owner);const record=await f.store.get<any>('native-drivers',owner.sessionId!);
  assert.equal(path.dirname(record.work),f.store.file('runtime','wda',owner.sessionId!));assert.equal((await stat(record.work)).mode&0o077,0);
  await f.store.put('native-drivers',owner.sessionId!,{...record,work:path.join(os.tmpdir(),'foreign-run')});
  await assert.rejects(recoverDevice(f.store,allocator,owner.id),/private WDA runtime directory/);
  const external=path.join(f.root,'foreign-wda'),link=path.join(path.dirname(record.work),'run-link');await mkdir(external);await symlink(external,link);
  await f.store.put('native-drivers',owner.sessionId!,{...record,work:link,remoteStopped:false});
  await assert.rejects(recoverDevice(f.store,allocator,owner.id),/symbolic link/);
  const externalFile=path.join(external,'run.xctestrun');await writeFile(externalFile,'untrusted');await symlink(externalFile,path.join(record.work,'run.xctestrun'));
  await f.store.put('native-drivers',owner.sessionId!,{...record,remoteStopped:false});
  await assert.rejects(recoverDevice(f.store,allocator,owner.id),/symbolic link/);
  await f.store.put('native-drivers',owner.sessionId!,record);
  assert.equal((await recoverDevice(f.store,allocator,owner.id)).released,true);
  assert.equal((await f.store.get<any>('native-drivers',owner.sessionId!)).state,'closed');
 }finally{await f.close();}
});

await test('simulator runner recovery requires matching launch identity and a complete native inventory',async()=>{
 const {iosSimulatorRunnerStopped}=await import('@vilox/device/integration');
 const deviceId='C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4',bundleId='dev.vilox.runner.xctrunner',configuration={target:{TestBundlePath:'/product/runner.xctest',TestHostPath:'/product/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app',EnvironmentVariables:{VILOX_WDA_TOKEN:'fixture-token',USE_PORT:'9101',USE_IP:'127.0.0.1'}}};let nativeReads=0,inventory='PID\tStatus\tLabel\n1\t0\tcom.apple.init\n';
 const read=async(file:string,args:string[])=>{if(file==='xcrun'){nativeReads++;assert.deepEqual(args,['simctl','spawn',deviceId,'launchctl','list']);return inventory;}return JSON.stringify(args.at(-1)==='/work/run.xctestrun'?configuration:{CFBundleIdentifier:bundleId});};
 assert.equal((await iosSimulatorRunnerStopped(deviceId,'/work/run.xctestrun','fixture-token','9101',read)).stopped,true);
 inventory+='82\t0\tUIKitApplication:'+bundleId+'[owned]\n';assert.equal((await iosSimulatorRunnerStopped(deviceId,'/work/run.xctestrun','fixture-token','9101',read)).stopped,false);
 const before=nativeReads;await assert.rejects(iosSimulatorRunnerStopped(deviceId,'/work/run.xctestrun','wrong-token','9101',read),/identity differs/);assert.equal(nativeReads,before);
 inventory='launchctl failed';await assert.rejects(iosSimulatorRunnerStopped(deviceId,'/work/run.xctestrun','fixture-token','9101',read),/inventory/);
});


await test('an abandoned unclaimed pool reservation has a pre-acquisition journal and can be cold-recovered',async()=>{
 const f=await workspace();try{
  await killedOwner(f.root,'reservation');const [owner]=(await recoveryStatus(f.store)).devices;assert.ok(owner);
  const session=await f.store.get<any>('device-sessions',owner.sessionId!);assert.deepEqual(session.resources,[]);
  const recovered=await recoverDevice(f.store,allocator,owner.id);assert.equal(recovered.released,true);
  const next=new DeviceLock();await next.acquire(f.store,device.id);await next.release();
 }finally{await f.close();}
});

async function departedLocalDriver(root:string,platform:'android'|'harmony',mode:'idle'|'completed'|'active'|'uncertain'|'custom'|'forward'|'artifacts'){
 const selected={...device,platform};
 const source=`
import {Store} from ${JSON.stringify(pathToFileURL(path.resolve('dist/store.js')).href)};
import {DeviceLock,DeviceSession,LocalDeviceAllocator,HarmonyArtifactCapture} from ${JSON.stringify(pathToFileURL(path.resolve('packages/device/dist/integration.js')).href)};
import {readFile,writeFile} from 'node:fs/promises';
const store=new Store(${JSON.stringify(root)});await store.init();const device=${JSON.stringify(selected)},mode=${JSON.stringify(mode)};
const allocator=new LocalDeviceAllocator();allocator.list=async()=>[device];allocator.acquire=async(store,id,sessionId)=>{const lock=new DeviceLock();await lock.acquire(store,id,sessionId);return()=>lock.release();};
if(mode==='custom')allocator.open=()=>({device,close:async()=>{}});
const session=await DeviceSession.acquire(allocator,store,device);
if(mode==='forward'){
 session.driver.rawAdb=async args=>{const file=store.file('forward.json');if(args[0]!=='forward')throw Error('unexpected native command');if(args[1]==='--list'){try{const row=JSON.parse(await readFile(file,'utf8'));return Buffer.from(row?device.id+' '+row.local+' '+row.remote+'\\n':'');}catch(error){if(error.code==='ENOENT')return Buffer.alloc(0);throw error;}}if(args[1]==='--no-rebind'){await writeFile(file,JSON.stringify({local:args[2],remote:args[3]}));return Buffer.alloc(0);}throw Error('Unexpected recovery during host run');};
 await session.trackedDriver.adb(['forward','tcp:0','localabstract:fixture']);
}else if(mode==='artifacts'){
 const raw={attributes:{bounds:'[0,0][100,100]'},children:[{attributes:{bounds:'[0,0][100,100]',bundleName:'dev.vilox.demo',focused:'true',hashcode:'window'}}]};
 const capture=new HarmonyArtifactCapture(device.id,{shell:async()=>'',receive:async(_serial,args)=>{await writeFile(args[3],JSON.stringify(raw));return'';}},session.driver.ownership);
 session.driver.control={source:'harmony-uitest-cli',ready:async()=>{},tree:async()=>JSON.parse((await capture.capture('json')).toString()),close:()=>capture.close()};
 await session.trackedDriver.foreground();
}else if(mode!=='idle'&&mode!=='custom'){
 session.driver.foreground=mode==='active'?async()=>new Promise(()=>{}):mode==='uncertain'?async()=>{throw Error('native reply lost');}:async()=>({appId:'dev.vilox.demo'});
 const operation=session.trackedDriver.foreground();if(mode==='active'){void operation.catch(()=>{});while(!(await store.get('native-drivers',session.id)).active.length)await new Promise(resolve=>setTimeout(resolve,2));}else try{await operation;}catch{}
}
console.log('ready');setInterval(()=>{},1000);`;
 const child=spawn(process.execPath,['--input-type=module','-e',source],{env:{...process.env},stdio:['ignore','pipe','pipe']});let errors='';child.stderr!.on('data',chunk=>{errors+=chunk;});
 try{await new Promise<void>((resolve,reject)=>{const timer=setTimeout(()=>reject(Error('Local driver host timeout: '+errors)),10000);child.stdout!.once('data',()=>{clearTimeout(timer);resolve();});child.once('exit',code=>{clearTimeout(timer);reject(Error('Local driver host exited '+code+': '+errors));});child.once('error',reject);});await kill(child);}finally{await kill(child);}
 return selected;
}

await test('default Android and Harmony driver recovery requires idle call provenance; unknown drivers and calls remain fenced',async()=>{
 for(const platform of ['android','harmony'] as const)for(const mode of ['idle','completed','active','uncertain','custom'] as const){
  const f=await workspace();try{
   const selected=await departedLocalDriver(f.root,platform,mode),pending=(await recoveryStatus(f.store)).devices[0]!;
   const result=await recoverDevice(f.store,{...allocator,list:async()=>[selected]},pending.id);
   if(mode==='idle'||mode==='completed'){
    assert.equal(result.released,true,platform+' '+mode);assert.equal((await f.store.get<any>('native-drivers',pending.sessionId!)).state,'closed');
   }else{
    assert.equal(result.released,false,platform+' '+mode);assert.ok(result.unresolved.some(reason=>reason.includes(mode==='active'?'in flight':mode==='uncertain'?'unknown':'unconfirmed')));
    await assert.rejects(new DeviceLock().acquire(f.store,device.id),/retained/);
   }
  }finally{await f.close();}
 }
});

await test('default Android cold recovery closes only its session-bound forward before releasing its parent driver',async()=>{
 const f=await workspace();try{
  await departedLocalDriver(f.root,'android','forward');const owner=(await recoveryStatus(f.store)).devices[0]!,journal=await f.store.get<any>('native-drivers',owner.sessionId!);assert.equal(journal.children.length,1);
  const resource=(await f.store.get<any>('device-sessions',owner.sessionId!)).resources.find((r:any)=>r.name.startsWith('android-forward:'));assert.equal(resource.parent,'driver');
  let route=JSON.parse(await readFile(f.store.file('forward.json'),'utf8')),removes=0;
  const transport:ProxyTransport={shell:async()=>{throw Error('No Helper idle heuristic permitted');},adb:async args=>{if(args[1]==='--list')return Buffer.from(route?`${device.id} ${route.local} ${route.remote}\n`:'');if(args[1]==='--remove'){assert.equal(args[2],route.local);removes++;route=undefined;return Buffer.alloc(0);}throw Error('Unexpected bridge mutation');}};
  const result=await recoverDevice(f.store,allocator,owner.id,transport);assert.equal(result.released,true);assert.equal(removes,1);assert.equal((await f.store.get<any>('android-forward-resources',resource.reference)).state,'closed');assert.equal((await f.store.get<any>('native-drivers',owner.sessionId!)).state,'closed');
 }finally{await f.close();}
});


await test('Harmony cold artifact cleanup verifies its precise paths, retries bridge failure, then releases the proven idle driver',async()=>{
 const {HarmonyArtifactCapture}=await import('@vilox/device/integration'),f=await workspace();try{
  const selected=await departedLocalDriver(f.root,'harmony','artifacts'),owner=(await recoveryStatus(f.store)).devices[0]!,journal=await f.store.get<any>('native-drivers',owner.sessionId!),child=journal.children[0];assert.ok(child.name.startsWith('harmony-artifacts:'));
  const record=await f.store.get<any>('harmony-artifacts',child.reference),scope={store:f.store,sessionId:owner.sessionId!,deviceId:selected.id},calls:string[][]=[];let fail=true;
  const shell=async(_serial:string,args:string[])=>{calls.push(args);if(fail)throw Error('Bridge unavailable');return args[0]==='rm'?'':'VILOX_ARTIFACTS_ABSENT';};
  await assert.rejects(HarmonyArtifactCapture.restoreAbandoned(selected.id,child.reference,scope,owner.ownerPid!,shell),/Bridge unavailable/);assert.equal((await f.store.get<any>('harmony-artifacts',child.reference)).state,'open');fail=false;
  assert.equal(await HarmonyArtifactCapture.restoreAbandoned(selected.id,child.reference,scope,owner.ownerPid!,shell),true);assert.deepEqual(calls[1],['rm','-f','/data/local/tmp/vilox-'+record.id+'.json','/data/local/tmp/vilox-'+record.id+'.png']);await assert.rejects(readFile(path.join(record.localDirectory,'capture.json')),{code:'ENOENT'});
  const result=await recoverDevice(f.store,{...allocator,list:async()=>[selected]},owner.id);assert.equal(result.released,true);assert.equal((await f.store.get<any>('native-drivers',owner.sessionId!)).state,'closed');
 }finally{await f.close();}
});
