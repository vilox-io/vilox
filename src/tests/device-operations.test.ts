import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp,writeFile,rm} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {applicationOperation,describeApplicationOperations,parseApplicationCommand,type Driver} from '@vela/device/integration';
import type {Device} from '@vela/device/protocol';

const device:Device={id:'local',platform:'android',kind:'simulator',name:'Fixture',status:'device'};
await test('native app commands share CLI/schema semantics and do not invent successful installation evidence',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-app-ops-')),calls:string[][]=[];let installed=true;
 const driver={device,shell:async(args:string[])=>{calls.push(args);return Buffer.from(installed?'package:dev.vela.demo\n':'package:android\n');},adb:async(args:string[])=>{calls.push(args);if(args[0]==='uninstall')installed=false;return Buffer.from('Success\n');}} as unknown as Driver;
 try{
  const apk=path.join(root,'Vela demo.apk');await writeFile(apk,'fixture');
  const request=parseApplicationCommand('install',apk,device.id);assert.equal(request.operation,'apps.install');
  const receipt:any=await applicationOperation(device,driver,request);assert.equal(receipt.receipt,'native-package-manager-acknowledged');assert.equal(receipt.installed,undefined);assert.deepEqual(calls[0],['install','--no-incremental','-r',apk]);
  const removed:any=await applicationOperation(device,driver,parseApplicationCommand('uninstall','dev.vela.demo',device.id));assert.equal(removed.installed,false);assert.ok(calls.some(args=>args[0]==='pm'));
  assert.throws(()=>parseApplicationCommand('uninstall','bad; shell',device.id));
 }finally{await rm(root,{recursive:true,force:true});}
});
await test('native mutation errors remain unknown and a read-only inventory has a discoverable schema',async()=>{
 const driver={device,shell:async()=>{throw new Error('transport lost');}} as unknown as Driver;
 await assert.rejects(applicationOperation(device,driver,{operation:'apps.terminate',deviceId:device.id,appId:'dev.vela.demo'}),(error:any)=>error.code==='ACTION_OUTCOME_UNKNOWN');
 const catalog=describeApplicationOperations(device),list=catalog.find(c=>c.operation==='apps.list')!;
 assert.equal(list.readOnly,true);assert.equal(list.inputSchema.type,'object');assert.equal(catalog.find(c=>c.operation==='apps.uninstall')!.readOnly,false);
});

await test('the device pool assigns distinct matching devices, queues local owners and cancels pending allocation',async()=>{
 const {DevicePool}=await import('@vela/device/integration');const second={...device,id:'second'},held=new Set<string>();
 const pool=new DevicePool({list:async()=>[device,second],open:()=>{throw Error('unused');},acquire:async(_store,id)=>{assert.equal(held.has(id),false);held.add(id);return async()=>{held.delete(id);};}});
 const store:any={file:(...parts:string[])=>path.join(os.tmpdir(),...parts)};
 try{
  const first=await pool.reserve(store,{platform:'android'}),next=await pool.reserve(store,{platform:'android'});assert.notEqual(first.device.id,next.device.id);
  const controller=new AbortController(),cancelled=pool.reserve(store,{platform:'android'},{signal:controller.signal});controller.abort(new Error('cancel queue'));await assert.rejects(cancelled,/cancel queue/);
  const queued=pool.reserve(store,{id:first.device.id});let resolved=false;void queued.then(()=>{resolved=true;});await new Promise(resolve=>setImmediate(resolve));assert.equal(resolved,false);
  await first.releaseUnclaimed();const third=await queued;assert.equal(third.device.id,first.device.id);await next.releaseUnclaimed();await third.releaseUnclaimed();assert.equal(pool.inventory.length,0);
 }finally{pool.close();await pool.closeReservations();}
});

await test('system controls distinguish native receipts, readback failures and unsupported platform surfaces',async()=>{
 const {deviceOperation,describeSystemOperations}=await import('@vela/device/integration');const calls:string[][]=[];let keyboard=true,rotation='free';
 const driver={device,shell:async(args:string[])=>{calls.push(args);if(args[0]==='dumpsys')return Buffer.from('mInputShown='+keyboard);if(args[0]==='input'){keyboard=false;return Buffer.alloc(0);}if(args[0]==='cmd'&&args[2]==='user-rotation'){if(args[3])rotation=args[3]+' '+args[4];return Buffer.from(rotation);}throw Error('unexpected');}} as unknown as Driver;
 assert.deepEqual(await deviceOperation(device,driver,{operation:'keyboard.hide',deviceId:device.id}),{visible:false,changed:true});assert.equal(calls.filter(c=>c[0]==='input').length,1);
 await deviceOperation(device,driver,{operation:'keyboard.hide',deviceId:device.id});assert.equal(calls.filter(c=>c[0]==='input').length,1);
 assert.equal((await deviceOperation(device,driver,{operation:'orientation.set',deviceId:device.id,orientation:'landscape'}) as any).policy,'lock 1');
 await assert.rejects(deviceOperation(device,driver,{operation:'clipboard.write',deviceId:device.id,text:'text'}),(error:any)=>error.code==='UNSUPPORTED_CAPABILITY');
 assert.equal(describeSystemOperations({...device,platform:'harmony'}).find(c=>c.operation==='keyboard.hide')?.availability,'unsupported');
});

await test('package inventory errors cannot become proof that an App was uninstalled',async()=>{
 const {parseHarmonyApplications}=await import('../../packages/device/dist/applications.js');
 assert.throws(()=>parseHarmonyApplications('error: permission denied'),/inventory/);assert.throws(()=>parseHarmonyApplications('ID: 100:\ncom.example\nerror'),/inventory/);
 assert.deepEqual(parseHarmonyApplications('ID: 100:\n\tdev.vela.demo\nID: 101:\n\tdev.vela.demo'),[{appId:'dev.vela.demo'}]);
 const {installedApplications}=await import('@vela/device/integration');const broken={device,shell:async()=>Buffer.from('Failure [unknown package manager state]')} as unknown as Driver;
 await assert.rejects(installedApplications(device,broken),/inventory/);
});
