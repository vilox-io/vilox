import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,rm,writeFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import os from 'node:os';
import path from 'node:path';
import {AndroidDriver,DeviceLock,SUPPORTED_COLLECTOR_REVISION,type DeviceAllocator} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {Store} from '../store.js';
import {Service} from '../service.js';
import {androidCollectorReadiness} from '../diagnostics.js';

await test('Desktop collector preparation reports incompatible revisions before ready or busy without auto-installing',async()=>{
 const health={phase:'idle',operationAgeMs:0,screenshotBackend:'accessibility'};
 assert.equal(androidCollectorReadiness({...health,collectorRevision:SUPPORTED_COLLECTOR_REVISION,busy:false}).status,'ready');
 assert.equal(androidCollectorReadiness({...health,collectorRevision:SUPPORTED_COLLECTOR_REVISION,busy:true}).status,'busy');
 for(const revision of [SUPPORTED_COLLECTOR_REVISION-1,SUPPORTED_COLLECTOR_REVISION+1])for(const busy of [false,true]){
  const check=androidCollectorReadiness({...health,collectorRevision:revision,busy});assert.equal(check.status,'incompatible');assert.ok(check.detail.includes('版本 '+revision));assert.ok(check.detail.includes('所需版本 '+SUPPORTED_COLLECTOR_REVISION));assert.match(check.detail,/显式更新/);
 }
});

await test('Helper status and installation retain failed cleanup in the shared device session and can retry it',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-helper-ownership-')),store=new Store(root),previous=process.env.VILOX_HELPER_APK,bytes=Buffer.from('fixture APK'),hash=createHash('sha256').update(bytes).digest('hex');
 process.env.VILOX_HELPER_APK=path.join(root,'vilox-helper.apk');await writeFile(process.env.VILOX_HELPER_APK,bytes);await writeFile(path.join(root,'vilox-helper.json'),JSON.stringify({package:'dev.vilox.helper',protocol:1,collectorRevision:SUPPORTED_COLLECTOR_REVISION,sha256:hash,version:1}));
 const device:Device={id:'helper-fixture',platform:'android',name:'Fixture',kind:'simulator',status:'device'};
 let failClose=true,installed=false,installs=0,releases=0;const driver=new AndroidDriver(device);
 driver.shell=async args=>Buffer.from(args[0]==='am'?'0':args[0]==='pm'?args[1]==='path'?'package:/data/app/fixture/base.apk':installed?'package:dev.vilox.helper':'':args[0]==='sha256sum'?hash:'');
 driver.adb=async args=>{assert.equal(args[0],'install');installed=true;installs++;return Buffer.from('Success');};
 driver.close=async()=>{if(failClose)throw Error('Native forward cleanup unconfirmed');};
 const allocator:DeviceAllocator={list:async()=>[device],open:()=>driver,acquire:async(workspace,id,sessionId)=>{const lock=new DeviceLock();await lock.acquire(workspace,id,sessionId);return async()=>{await lock.release();releases++;};}},service=new Service(store,{deviceAllocator:allocator,profilePlugins:[]});
 try{
  await service.init();
  for(const operation of ['helper.status','helper.install']){
   failClose=true;await assert.rejects(service.call(operation,{deviceId:device.id}),(error:any)=>error.code==='RECOVERY_REQUIRED'&&typeof error.diagnostic.operationId==='string');assert.equal(releases,operation==='helper.status'?0:1);
   const pending=(await service.call<any>('workspace.state')).pendingCleanup;assert.equal(pending.length,1);
   assert.ok((await store.events(pending[0].id)).some(event=>event.type==='helper_cleanup_failed'));
   const session=(await store.list<any>('device-sessions')).find(row=>row.resources.length>0);assert.ok(session);assert.equal(session.resources[0].name,'driver');
   await assert.rejects(new DeviceLock().acquire(store,device.id),/alive|owned|retained/);
   failClose=false;assert.equal((await service.call<any>('cleanup.retry',{id:pending[0].id})).released,true);assert.equal((await service.call<any>('workspace.state')).pendingCleanup.length,0);
  }
  assert.equal(installs,1);assert.equal(releases,2);const status=await service.call<any>('helper.status',{deviceId:device.id});assert.equal(status.current,true);assert.equal(releases,3);
 }finally{failClose=false;await service.close();store.close();if(previous===undefined)delete process.env.VILOX_HELPER_APK;else process.env.VILOX_HELPER_APK=previous;await rm(root,{recursive:true,force:true});}
});
