import test from 'node:test';
import assert from 'node:assert/strict';
import {EventEmitter,once} from 'node:events';
import {spawn} from 'node:child_process';
import {createHash} from 'node:crypto';
import {mkdtemp,mkdir,writeFile,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {pathToFileURL} from 'node:url';
import {DeviceSession,OwnedNativeProcess,type Driver,type DeviceOwnership,type DeviceAllocator} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {IosDriver,startWda} from '../../packages/device/dist/ios-wda.js';
import {describeApplicationOperations} from '../../packages/device/dist/operation-catalog.js';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {recoverDevice,recoveryStatus} from '../recovery.js';

const device:Device={id:'isolated-ios-contract',name:'Fixture',platform:'ios',kind:'simulator',status:'device'};

test('iOS read prerequisites never bootstrap a Runner and explicit preparation permits the existing native control session',async()=>{
 let opened=0;const calls:string[]=[];
 const transport={call:async(method:string,route:string)=>{
  calls.push(method+' '+route);
  if(route==='/status')return{value:{ready:true}};
  if(route==='/session')return{sessionId:'prepared'};
  if(route.endsWith('/wda/activeAppInfo'))return{value:{bundleId:'dev.example.app'}};
  if(route.endsWith('/orientation'))return{value:'PORTRAIT'};
  if(route.includes('/source'))return{value:{type:'Application',children:[]}};
  throw Error('Unexpected native call '+route);
 },close:async()=>{}};
 const driver=new IosDriver(device,async()=>{opened++;return transport;});
 try{
  await assert.rejects(driver.foreground(),/explicitly prepared control session/);
  await assert.rejects(driver.system({operation:'keyboard.read',deviceId:device.id}),/explicitly prepared control session/);
  await assert.rejects(driver.system({operation:'orientation.read',deviceId:device.id}),/explicitly prepared control session/);
  await assert.rejects(driver.logs('dev.example.app',{} as any),/explicitly prepared control session/);
  assert.equal(opened,0);assert.deepEqual(calls,[]);
  await driver.prepare();assert.equal((await driver.foreground()).appId,'dev.example.app');
  assert.deepEqual(await driver.system({operation:'orientation.read',deviceId:device.id}),{orientation:'PORTRAIT'});
  assert.deepEqual(await driver.system({operation:'keyboard.read',deviceId:device.id}),{visible:false});
  assert.equal(opened,1);assert.equal(calls.filter(call=>call==='POST /session').length,1);
  assert.ok(describeApplicationOperations(device).find(operation=>operation.operation==='apps.foreground')!.conditions.some(condition=>condition.includes('standalone reads never start WDA')));
 }finally{await driver.close();}
});

test('a failed native bootstrap cannot be replayed by preparation, attachment or a subsequent read',async()=>{
 let starts=0;const failure=Error('WDA startup outcome requires review');
 const driver=new IosDriver(device,async()=>{starts++;throw failure;});
 try{
  await assert.rejects(driver.prepare!(),error=>error===failure);
  await assert.rejects(driver.prepare!(),error=>error===failure);
  await assert.rejects(driver.attach('dev.example.app'),error=>error===failure);
  await assert.rejects(driver.foreground(),error=>error===failure);
  assert.equal(starts,1);
 }finally{await driver.close();}
});

async function products(root:string){
 const host='Debug-iphonesimulator/WebDriverAgentRunner-Runner.app',run='fixture.xctestrun',directory=path.join(root,'simulator');
 const files:Record<string,string>={
  [run]:JSON.stringify({TestConfigurations:[{TestTargets:[{TestHostPath:'__TESTROOT__/'+host,TestBundlePath:'__TESTHOST__/PlugIns/WebDriverAgentRunner.xctest',UITargetAppPath:'__TESTROOT__/'+host,DependentProductPaths:['__TESTROOT__/'+host]}]}]}),
  [host+'/Info.plist']:JSON.stringify({CFBundleIdentifier:'dev.vilox.WebDriverAgentRunner.xctrunner',CFBundleExecutable:'runner'}),
  [host+'/runner']:'isolated runner fixture',
  [host+'/PlugIns/WebDriverAgentRunner.xctest/runner']:'isolated test bundle fixture',
 };
 const hash=(bytes:string)=>createHash('sha256').update(bytes).digest('hex');
 for(const [name,bytes]of Object.entries(files)){const file=path.join(directory,'Products',name);await mkdir(path.dirname(file),{recursive:true});await writeFile(file,bytes);}
 await writeFile(path.join(directory,'manifest.json'),JSON.stringify({backend:'vilox-vendored-wda',kind:'simulator',frameStream:'authenticated-loopback-mjpeg',snapshotSource:'xctest-paired-raw-values-v2',upstreamCommit:'478b4ef00be2b9dcc12805418fa6e9911c9db51b',sourceFiles:{'vendor/WebDriverAgent/source.m':hash('fixture source')},xctestrun:run,productFiles:Object.fromEntries(Object.entries(files).map(([name,bytes])=>['Products/'+name,{bytes:Buffer.byteLength(bytes),sha256:hash(bytes)}]))}));
}

test('exited XCTest cannot certify remote Runner shutdown, dependent channels survive and cleanup retries do not replay acknowledged shutdown',async t=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-wda-unknown-contract-')),store=new Store(path.join(root,'workspace'));await store.init();
 const previous=process.env.VILOX_IOS_WDA_ROOT;process.env.VILOX_IOS_WDA_ROOT=path.join(root,'products');await products(process.env.VILOX_IOS_WDA_ROOT);
 let session:DeviceSession|undefined,acknowledge=false,shutdowns=0,releases=0,stops=0,stopped=false,failStop=true;
 const native=t.mock.method(OwnedNativeProcess,'start',async(_file:string,_args:string[],_options:unknown,ownership:DeviceOwnership|undefined,name:string)=>{
  assert.equal(name,'wda_runner');assert.ok(ownership);
  const reference=ownership.sessionId+'_'+name,record={id:reference,sessionId:ownership.sessionId,deviceId:device.id,ownerPid:process.pid,role:name,command:'xcodebuild',state:'running'};
  await ownership.store.put('native-processes',reference,record);
  const stop=async()=>{if(stopped)return;stops++;if(failStop){failStop=false;throw Error('Host close receipt unavailable');}stopped=true;await ownership.store.put('native-processes',reference,{...record,state:'closed'});};
  await ownership.retainProcess!(reference,stop);
  return{child:Object.assign(new EventEmitter(),{exitCode:65,signalCode:null}),stop} as unknown as OwnedNativeProcess;
 });
 const requests=t.mock.method(globalThis,'fetch',async(url:Parameters<typeof fetch>[0])=>{
  assert.ok(String(url).endsWith('/wda/shutdown'));shutdowns++;
  if(!acknowledge)throw Error('Owned WDA endpoint unavailable');
  return new Response('Shutting down',{status:200});
 });
 const allocator:DeviceAllocator={acquisitionScope:'lease-only',list:async()=>[device],acquire:async()=>async()=>{releases++;},open:(selected,ownership)=>new IosDriver(selected,()=>startWda(selected,ownership),ownership)};
 try{
  session=await DeviceSession.acquire(allocator,store,device);
  await assert.rejects(session.driver.prepare!(),/WDA startup and cleanup failed/);
  await assert.rejects(session.close(),/cleanup incomplete/);
  assert.equal(releases,0);assert.equal(stops,0);assert.equal(native.mock.callCount(),1);
  const pending=await store.get<any>('device-sessions',session.id);assert.ok(pending.resources.some((resource:any)=>resource.name==='native-process'&&resource.parent==='driver'));
  assert.equal((await store.get<any>('native-drivers',session.id)).state,'starting');
  acknowledge=true;await assert.rejects(session.close(),/cleanup incomplete/);
  const acknowledged=shutdowns;assert.equal(releases,0);assert.equal((await store.get<any>('native-drivers',session.id)).remoteStopProof,'authenticated-shutdown');
  await Promise.all([session.close(),session.close()]);await session.close();
  assert.equal(shutdowns,acknowledged);assert.equal(releases,1);assert.equal(native.mock.callCount(),1);
  const complete=await store.get<any>('native-drivers',session.id);assert.equal(complete.state,'closed');assert.equal(complete.remoteStopped,true);assert.ok(complete.nativeIdentity);
 }finally{
  acknowledge=true;failStop=false;await session?.close();native.mock.restore();requests.mock.restore();store.close();if(previous===undefined)delete process.env.VILOX_IOS_WDA_ROOT;else process.env.VILOX_IOS_WDA_ROOT=previous;await rm(root,{recursive:true,force:true});
 }
});

test('native child cleanup preserves parent dependencies while independent resources can complete',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-native-parent-contract-')),store=new Store(root);await store.init();
 let driverReady=false,dependent=0,independent=0,releases=0,scope:DeviceOwnership|undefined;
 const driver={device,close:async()=>{if(!driverReady)throw Error('Native Driver cleanup unconfirmed');}} as Driver;
 const allocator:DeviceAllocator={acquisitionScope:'lease-only',list:async()=>[device],acquire:async()=>async()=>{releases++;},open:(_device,ownership)=>{scope=ownership;return driver;}};
 const session=await DeviceSession.acquire(allocator,store,device);
 try{
  await scope!.retainProcess!('owned-forward',async()=>{dependent++;},'driver');await scope!.retainProcess!('independent-log',async()=>{independent++;});
  await assert.rejects(session.close(),/cleanup incomplete/);assert.equal(dependent,0);assert.equal(independent,1);assert.equal(releases,0);
  driverReady=true;await session.close();assert.equal(dependent,1);assert.equal(independent,1);assert.equal(releases,1);
 }finally{driverReady=true;await session.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('standalone device operation retains both the startup root cause and its unresolved cleanup',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-device-root-cause-')),store=new Store(root);
 let pending=true,releases=0;
 const selected:Device={...device,kind:'physical'},failure=Error('Timed out while enabling automation mode; original startup diagnostics');
 const driver={device:selected,foreground:async()=>{throw failure;},close:async()=>{if(pending)throw Error('Remote shutdown unconfirmed');}} as unknown as Driver;
 const service=new Service(store,{profilePlugins:[],deviceAllocator:{acquisitionScope:'lease-only',list:async()=>[selected],open:()=>driver,acquire:async()=>async()=>{releases++;}}});
 try{
  await service.init();await assert.rejects(service.call('device.execute',{operation:'apps.foreground',deviceId:selected.id}),(error:any)=>{
   assert.ok(error instanceof AggregateError);assert.equal(error.cause,failure);assert.equal(error.errors[0],failure);assert.match(error.message,/Timed out while enabling automation mode/);assert.match(error.message,/cleanup remains pending/);return true;
  });
  const state:any=await service.call('workspace.state',{});assert.equal(state.pendingCleanup.length,1);assert.equal(state.activeOperations.length,0);assert.equal(releases,0);
 }finally{pending=false;await service.close();store.close();await rm(root,{recursive:true,force:true});}
});

test('cold recovery cannot release unproved closed WDA records and reconciles parented native children after a real stop proof',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-wda-cold-proof-')),store=new Store(root);await store.init();
 const selected:Device={...device,kind:'physical'},moduleUrl=(file:string)=>JSON.stringify(pathToFileURL(path.resolve(file)).href);
 const source=`
import {Store} from ${moduleUrl('dist/store.js')};
import {DeviceLock,DeviceSession} from ${moduleUrl('packages/device/dist/integration.js')};
const store=new Store(${JSON.stringify(root)});await store.init();const device=${JSON.stringify(selected)};
const allocator={acquisitionScope:'lease-only',list:async()=>[device],open:()=>({device,close:async()=>{}}),acquire:async(s,id,sessionId)=>{const lock=new DeviceLock();await lock.acquire(s,id,sessionId);return()=>lock.release();}};
const session=await DeviceSession.acquire(allocator,store,device),reference=session.id+'_wda_forward';
await session.ownership.retainProcess(reference,async()=>{},'driver');
await store.put('native-processes',reference,{id:reference,ownerPid:process.pid,sessionId:session.id,deviceId:device.id,state:'closed'});
await store.put('native-drivers',session.id,{id:session.id,ownerPid:process.pid,deviceId:device.id,kind:'wda',state:'closed'});
store.close();process.exit(0);
`;
 const allocator:DeviceAllocator={list:async()=>[selected],acquire:async()=>{throw Error('Recovery must not reacquire a device');},open:()=>{throw Error('Recovery must not start a Runner');}};
 try{
  const child=spawn(process.execPath,['--input-type=module','-e',source],{stdio:['ignore','ignore','pipe']});let errors='';child.stderr!.on('data',part=>{errors+=part;});const [code]=await once(child,'exit');assert.equal(code,0,errors);
  const [owner]=(await recoveryStatus(store)).devices;assert.ok(owner);
  assert.equal((await recoverDevice(store,allocator,owner.id)).released,false);
  const pending=await store.get<any>('device-sessions',owner.sessionId!);assert.ok(pending.resources.some((resource:any)=>resource.name==='driver'));assert.ok(pending.resources.some((resource:any)=>resource.parent==='driver'));
  const native=await store.get<any>('native-drivers',owner.sessionId!);await store.put('native-drivers',owner.sessionId!,{...native,remoteStopped:true,remoteStopProof:'authenticated-shutdown'});
  assert.equal((await recoverDevice(store,allocator,owner.id)).released,true);assert.equal((await recoveryStatus(store)).devices.length,0);
 }finally{store.close();await rm(root,{recursive:true,force:true});}
});
