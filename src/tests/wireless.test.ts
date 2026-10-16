import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,readFile,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {wirelessOperation,wirelessDevices,WirelessInputSchema,AndroidDriver,devices} from '@vilox/device/integration';
test('wireless enrollment verifies hardware before publishing an alias and never disconnects a pre-existing foreign endpoint',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-wireless-')),oldAdb=process.env.VILOX_ADB_PATH,old=process.env.VILOX_CONNECTION_ROOT;process.env.VILOX_CONNECTION_ROOT=path.join(root,'registry');
 const binary=path.join(root,'adb'),log=path.join(root,'calls');await writeFile(binary,`#!/bin/sh\nprintf '%s\\n' "$*" >> '${log}'\ncase "$1" in\n devices) printf 'List of devices attached\\nexact-hardware\\tdevice\\n192.0.2.1:5555\\tdevice\\n';;\n connect) printf 'connected to %s\\n' "$2";;\n -s) printf 'exact-hardware\\n';;\n disconnect) printf 'disconnected\\n';;\n *) exit 2;;\nesac\n`,{mode:0o755});
 try{
  process.env.VILOX_ADB_PATH=binary;
  await assert.rejects(wirelessOperation(binary,{operation:'connect',address:'192.0.2.1:5555',deviceId:'foreign'}),/identity differs/);assert.equal((await readFile(log,'utf8')).includes('disconnect'),false);assert.equal((await wirelessDevices()).length,0);
  const connected:any=await wirelessOperation(binary,{operation:'connect',address:'192.0.2.1:5555',deviceId:'exact-hardware'});assert.equal(connected.connected,true);assert.equal((await wirelessDevices())[0]!.id,'exact-hardware');const inventory=await devices({platform:'android',inventoryOnly:true});assert.equal(inventory.filter(d=>d.id==='exact-hardware').length,1);assert.equal(inventory.find(d=>d.id==='exact-hardware')?.transportId,'192.0.2.1:5555','An explicitly connected wireless route is used even while USB is present');
  await assert.rejects(wirelessOperation(binary,{operation:'connect',address:'192.0.2.2:5555',deviceId:'wrong'}));assert.match(await readFile(log,'utf8'),/disconnect 192\.0\.2\.2:5555/);assert.equal((await wirelessDevices()).length,1);
  await wirelessOperation(binary,{operation:'forget',deviceId:'exact-hardware'});assert.equal((await wirelessDevices()).length,0);
  for(const address of ['192.0.2.1:99999','bad;command:5555','999.1.1.1:5555'])assert.equal(WirelessInputSchema.safeParse({operation:'connect',address,deviceId:'x'}).success,false);
 }finally{if(oldAdb===undefined)delete process.env.VILOX_ADB_PATH;else process.env.VILOX_ADB_PATH=oldAdb;if(old===undefined)delete process.env.VILOX_CONNECTION_ROOT;else process.env.VILOX_CONNECTION_ROOT=old;await rm(root,{recursive:true,force:true});}
});
test('a saved wireless address cannot install or inspect another phone before preparation',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-wireless-driver-')),old=process.env.VILOX_ADB_PATH,binary=path.join(root,'adb'),log=path.join(root,'calls');
 await writeFile(binary,`#!/bin/sh\nprintf '%s\\n' "$*" >> '${log}'\nprintf 'different-phone\\n'\n`,{mode:0o755});process.env.VILOX_ADB_PATH=binary;
 try{const driver=new AndroidDriver({id:'expected-phone',transportId:'192.0.2.1:5555',platform:'android',name:'Phone',kind:'physical',status:'device'});await assert.rejects(driver.adb(['install','owned.apk']),/hardware changed/);assert.equal((await readFile(log,'utf8')).includes('install'),false);await driver.close();}
 finally{if(old===undefined)delete process.env.VILOX_ADB_PATH;else process.env.VILOX_ADB_PATH=old;await rm(root,{recursive:true,force:true});}
});
