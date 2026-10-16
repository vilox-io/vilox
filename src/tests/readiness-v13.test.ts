import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,readFile,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {devices,type Device} from '@vilox/device/integration';
import {doctor} from '../diagnostics.js';
import {operationError} from '../errors.js';

const selected:Device={id:'emulator-v13',platform:'android',kind:'simulator',name:'Demo',status:'device'};
function ports(services='dev.vilox.helper/.TreeService',enabled='1'){
 const calls:Array<{file:string;args:string[];timeout:number}>=[];
 return{calls,dependencies:{list:async()=>[selected,{...selected,id:'foreign-phone',kind:'physical' as const}],adb:async()=>'/fake/adb',hdc:async()=>'/fake/hdc',wda:async()=>true,run:async(file:string,args:string[],timeout=15000)=>{
  calls.push({file,args,timeout});return Buffer.from(args.includes('enabled_accessibility_services')?services:args.includes('accessibility_enabled')?enabled:args.includes('http_proxy')?'10.0.0.1:8899':'fixture tool version');
 }}};
}
test('default diagnosis samples inventory, not any phone settings or native channels',async()=>{
 const p=ports(),result=await doctor({},p.dependencies);
 assert.equal(result.schema,'vilox-doctor-v2');assert.equal(result.scope.mode,'inventory');
 assert.equal(p.calls.some(call=>call.args.includes('-s')),false);
 assert.deepEqual(result.contract,{opensDeviceSession:false,preparesDevice:false,createsDeviceChannel:false,mutatesDevice:false});
 for(const entry of result.devices){assert.equal(entry.readiness,'needs_verification');assert.equal(entry.capabilities.runtimeVerified,false);assert.ok(entry.checks.every(check=>check.status==='not_checked'));assert.ok(entry.nextActions.every(action=>action.automatic===false));}
});
test('target diagnosis reads exactly one serial and never treats enabled settings as collector health',async()=>{
 const p=ports(),result=await doctor({deviceId:selected.id,platform:'android'},p.dependencies);
 assert.equal(result.devices.length,1);assert.equal(result.devices[0]!.checks.find(check=>check.name==='collector')!.status,'not_checked');
 assert.equal(result.devices[0]!.checks.find(check=>check.name==='helper')!.status,'observed');
 const deviceCalls=p.calls.filter(call=>call.args.includes('-s'));assert.equal(deviceCalls.length,3);
 assert.ok(deviceCalls.every(call=>call.args[1]===selected.id&&call.args.includes('get')));
 assert.ok(p.calls.every(call=>!call.args.some(arg=>['forward','install','start','health','attach'].includes(arg))));
 assert.ok(result.timings.totalMs>=result.timings.inventoryMs);
});
test('a similar helper package, disabled accessibility and missing facts cannot report configured',async()=>{
 for(const [service,enabled] of [['dev.vilox.helper.fake/.TreeService','1'],['dev.vilox.helper/.TreeService','0']]){
  const p=ports(service,enabled),result=await doctor({deviceId:selected.id,platform:'android'},p.dependencies);
  assert.equal(result.devices[0]!.readiness,'blocked');assert.ok(result.devices[0]!.blockers.includes('helper_not_enabled'));
 }
 const p=ports();p.dependencies.run=async()=>{throw Error('read failed');};const result=await doctor({deviceId:selected.id,platform:'android'},p.dependencies);
 assert.ok(result.devices[0]!.blockers.includes('helper_configuration_unknown'));
});
test('unobserved target is an inventory uncertainty, and cached WDA products do not prove running Runner',async()=>{
 const p=ports();const missing=await doctor({deviceId:'not-in-inventory'},p.dependencies);assert.equal(missing.targetIssue?.code,'DEVICE_UNOBSERVED');assert.equal(missing.devices.length,0);
 const result=await doctor({deviceId:'ios-fixture',platform:'ios'},{...p.dependencies,list:async()=>[{...selected,id:'ios-fixture',platform:'ios'}]});
 assert.equal(result.devices[0]!.checks[0]!.name,'runner_products');assert.equal(result.devices[0]!.checks[0]!.status,'observed');assert.equal(result.devices[0]!.readiness,'needs_verification');
});
test('doctor rejects late inventory after its original budget',async()=>{
 const p=ports();await assert.rejects(doctor({timeoutMs:100},{...p.dependencies,list:async()=>{await new Promise(resolve=>setTimeout(resolve,130));return[selected];}}),(error:any)=>error.code==='TIMEOUT');
});
test('real Android inventory only invokes the host inventory command even with online sibling devices',async()=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-inventory-v13-')),file=path.join(root,'adb.cjs'),log=path.join(root,'calls.jsonl'),previous=process.env.VILOX_ADB_PATH;
 await writeFile(file,`#!/usr/bin/env node\nconst fs=require('node:fs');const args=process.argv.slice(2);fs.appendFileSync(${JSON.stringify(log)},JSON.stringify(args)+'\\n');if(args.join(' ')==='devices -l')process.stdout.write('List of devices attached\\nemulator-v13 device model:Demo\\nforeign-phone device model:Personal\\n');else throw Error('Unexpected device contact');`,{mode:0o700});
 process.env.VILOX_ADB_PATH=file;
 try{const list=await devices({platform:'android',deviceId:selected.id,inventoryOnly:true,deadline:Date.now()+5000});assert.equal(list.length,1);assert.equal(list[0]!.id,selected.id);const calls=(await readFile(log,'utf8')).trim().split('\n').map(line=>JSON.parse(line));assert.deepEqual(calls,[['devices','-l']]);}
 finally{if(previous===undefined)delete process.env.VILOX_ADB_PATH;else process.env.VILOX_ADB_PATH=previous;await rm(root,{recursive:true,force:true});}
});
test('error guidance preserves unknown outcomes and provides only explicit non-automatic next steps',()=>{
 for(const code of ['ACTION_OUTCOME_UNKNOWN','RECOVERY_REQUIRED','CLEANUP_TIMEOUT','DEVICE_BUSY','RUNTIME_CHANGED','FRAME_WAIT_TIMEOUT','TARGET_NOT_READY']){
  const error=Object.assign(new Error('original'),{code,diagnostic:{requestId:'original-request'}}),result=operationError(error);
  assert.equal(result.code,code);assert.equal(result.retryable,false);assert.equal((result.details as any).requestId,'original-request');assert.ok(result.nextActions.length);assert.ok(result.nextActions.every(action=>!action.automatic));
  if(['ACTION_OUTCOME_UNKNOWN','RECOVERY_REQUIRED','CLEANUP_TIMEOUT'].includes(code)){assert.equal(result.nextActions[0]!.id,'inspect_receipt');assert.ok(result.nextActions[1]!.requiredEvidence.includes('supported native closure receipt'));}
 }
});
