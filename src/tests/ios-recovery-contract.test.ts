import test from 'node:test';
import assert from 'node:assert/strict';
import {spawn} from 'node:child_process';
import {once} from 'node:events';
import {createServer} from 'node:http';
import {mkdtemp,rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {pendingWdaRecovery,wdaRecordHash,physicalIosReadiness,coreDeviceIdentity,iosWdaClosureConfirmed,type CoreDeviceCommand,type DeviceAllocator} from '@vilox/device/integration';
import {Store} from '../store.js';
import {recoverNativeWda,recoverIosByReboot,recoverIosAfterManualReboot} from '../recovery.js';
import {executionTimings} from '../report-trace.js';

const device={id:'00008101-000000000000000E',platform:'ios' as const,kind:'physical' as const,name:'Fixture',status:'device' as const};
const details={info:{outcome:'success'},result:{identifier:'core-device-fixture',properties:{hardware:{udid:device.id},state:{bootState:'booted',developerModeStatus:{enabled:{mode:1}}},connection:{state:'connected',authenticationType:'manualPairing',transportType:'wired'}}}};
async function fixture(){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-ios-recovery-')),store=new Store(root);await store.init();
 const child=spawn(process.execPath,['-e','process.exit(0)']);await once(child,'close');const ownerPid=child.pid!;
 const id='session_123456789abcdef0',record={id,ownerPid,deviceId:device.id,kind:'wda',state:'closed',url:'http://127.0.0.1:1',token:'a'.repeat(72),processes:[id+'_runner'],runnerDispatched:true};
 await store.put('native-drivers',id,record);await store.put('device-sessions',id,{id,ownerPid,device,resources:[],updatedAt:new Date().toISOString()});
 await store.put('native-processes',id+'_runner',{id:id+'_runner',ownerPid,sessionId:id,deviceId:device.id,state:'closed'});
 const allocator:DeviceAllocator={list:async()=>[device],open:()=>{throw Error('No native driver can be opened by recovery');},acquire:async()=>{throw Error('Unexpected allocator acquire');}};
 return{root,store,id,record,allocator,close:async()=>{store.close();await rm(root,{recursive:true,force:true});}};
}
test('legacy closed WDA journals remain visible without a device lease or stop receipt',async()=>{
 const f=await fixture();try{const pending=await pendingWdaRecovery(f.store);assert.equal(pending.length,1);assert.equal(pending[0]!.id,f.id);assert.equal(pending[0]!.canRecover,true);assert.equal(iosWdaClosureConfirmed(f.record,'physical'),false);}finally{await f.close();}
});
test('authenticated orphan reconciliation preserves its original journal and adds exact closure proof',async()=>{
 const f=await fixture();let requests=0;const server=createServer((req,res)=>{requests++;assert.equal(req.headers['x-vilox-token'],'a'.repeat(72));res.end('Shutting down');});server.listen(0,'127.0.0.1');await once(server,'listening');
 try{const record={...f.record,url:'http://127.0.0.1:'+(server.address() as any).port};await f.store.put('native-drivers',f.id,record);const hash=wdaRecordHash(record);
  const result=await recoverNativeWda(f.store,f.allocator,f.id);assert.equal(result.released,true);assert.equal(requests,1);assert.equal(wdaRecordHash(await f.store.get('native-drivers',f.id)),hash);assert.deepEqual(await pendingWdaRecovery(f.store),[]);
  const receipt=await f.store.get<any>('native-recovery-receipts',f.id);assert.equal(iosWdaClosureConfirmed(receipt.closedRecord,'physical'),true);
 }finally{server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));await f.close();}
});
test('lost orphan stop ACK remains quarantined and an explicit retry does not resend it',async()=>{
 const f=await fixture();let requests=0;const server=createServer((req)=>{requests++;req.socket.destroy();});server.listen(0,'127.0.0.1');await once(server,'listening');
 try{await f.store.put('native-drivers',f.id,{...f.record,url:'http://127.0.0.1:'+(server.address() as any).port});assert.equal((await recoverNativeWda(f.store,f.allocator,f.id)).released,false);assert.equal((await recoverNativeWda(f.store,f.allocator,f.id)).released,false);assert.equal(requests,1);assert.equal((await pendingWdaRecovery(f.store)).length,1);}finally{server.closeAllConnections();await new Promise<void>(resolve=>server.close(()=>resolve()));await f.close();}
});
test('full reboot recovery is exact, idempotent, keeps old journals and reports required first unlock',async()=>{
 const f=await fixture();let reboots=0;const command:CoreDeviceCommand=async(args)=>{
  if(args[1]==='reboot'){reboots++;assert.deepEqual(args,['device','reboot','--device',device.id,'--style','full','--wait-for-device']);return{info:{outcome:'success',commandType:'devicectl.device.reboot'},result:{}};}
  if(args[2]==='lockState')return{info:{outcome:'success'},result:{deviceIdentifier:'core-device-fixture',passcodeRequired:true,unlockedSinceBoot:false}};
  return details;
 };
 try{const request={deviceId:device.id,requestId:'reboot-fixture',journals:{[f.id]:wdaRecordHash(f.record)}};
  const result=await recoverIosByReboot(f.store,f.allocator,request,command);assert.equal(result.state,'confirmed');assert.equal((result as any).ready,false);assert.equal((result as any).requiresUnlock,true);assert.equal(reboots,1);assert.equal(wdaRecordHash(await f.store.get('native-drivers',f.id)),wdaRecordHash(f.record));assert.deepEqual(await pendingWdaRecovery(f.store),[]);
  await recoverIosByReboot(f.store,f.allocator,request,command);assert.equal(reboots,1);
 }finally{await f.close();}
});
test('reboot rejects stale bindings before dispatch and does not replay an unknown result',async()=>{
 const f=await fixture();let reboots=0;const command:CoreDeviceCommand=async args=>{if(args[1]==='reboot'){reboots++;throw Error('Lost native completion');}return details;};
 try{await assert.rejects(recoverIosByReboot(f.store,f.allocator,{deviceId:device.id,requestId:'wrong',journals:{[f.id]:'f'.repeat(64)}},command),/exact current/);assert.equal(reboots,0);
  const request={deviceId:device.id,requestId:'unknown',journals:{[f.id]:wdaRecordHash(f.record)}};await assert.rejects(recoverIosByReboot(f.store,f.allocator,request,command),/unknown/);assert.equal((await recoverIosByReboot(f.store,f.allocator,request,command)).state,'unknown');assert.equal(reboots,1);assert.equal((await pendingWdaRecovery(f.store)).length,1);
 }finally{await f.close();}
});

test('operator-confirmed manual reboot reconciliation is explicit, idempotent and never reboots',async()=>{
 const f=await fixture(),hash=wdaRecordHash(f.record),request={deviceId:device.id,requestId:'manual-reboot-fixture',supersedesRequestId:'unknown-reboot',journals:{[f.id]:hash},operatorConfirmedManualReboot:true};
 await f.store.put('native-reboot-recoveries','unknown-reboot',{id:'unknown-reboot',deviceId:device.id,state:'unknown',journals:request.journals,signature:'old-signature',error:'timeout'});
 let reboots=0;const command:CoreDeviceCommand=async args=>{
  if(args[1]==='reboot'){reboots++;throw Error('manual reconciliation must never dispatch reboot');}
  if(args[2]==='lockState')return{info:{outcome:'success'},result:{deviceIdentifier:'core-device-fixture',passcodeRequired:false,unlockedSinceBoot:true}};
  if(args[2]==='processes')return{info:{outcome:'success'},result:{runningProcesses:[]}};
  return details;
 };
 try{
  const result=await recoverIosAfterManualReboot(f.store,f.allocator,request,command);assert.equal(result.state,'confirmed');assert.equal(result.proofSource,'operator-manual-reboot');assert.equal(reboots,0);assert.equal(wdaRecordHash(await f.store.get('native-drivers',f.id)),hash);assert.deepEqual(await pendingWdaRecovery(f.store),[]);
  const receipt=await f.store.get<any>('native-recovery-receipts',f.id);assert.equal(receipt.closedRecord.remoteStopProof.source,'operator-manual-reboot');
  assert.deepEqual(await recoverIosAfterManualReboot(f.store,f.allocator,request,command),result);assert.equal(reboots,0);
 }finally{await f.close();}
});

test('manual reboot reconciliation rejects a current WDA process and leaves quarantine',async()=>{
 const f=await fixture(),request={deviceId:device.id,requestId:'manual-reboot-current-runner',supersedesRequestId:'unknown-runner',journals:{[f.id]:wdaRecordHash(f.record)},operatorConfirmedManualReboot:true};
 await f.store.put('native-reboot-recoveries','unknown-runner',{id:'unknown-runner',deviceId:device.id,state:'unknown',journals:request.journals,signature:'old-signature'});
 const command:CoreDeviceCommand=async args=>args[2]==='lockState'?{info:{outcome:'success'},result:{deviceIdentifier:'core-device-fixture',passcodeRequired:false,unlockedSinceBoot:true}}:args[2]==='processes'?{info:{outcome:'success'},result:{runningProcesses:[{processName:'WebDriverAgentRunner-Runner'}]}}:details;
 try{await assert.rejects(recoverIosAfterManualReboot(f.store,f.allocator,request,command),/current WDA or Vilox process/);assert.equal((await pendingWdaRecovery(f.store)).length,1);}finally{await f.close();}
});

test('a certified reboot resumes only receipt persistence after failure, never the reboot',async()=>{
 const f=await fixture();let reboots=0,fail=true;const original=f.store.put.bind(f.store);
 f.store.put=async(kind,key,value,immutable)=>{if(kind==='native-recovery-receipts'&&fail){fail=false;throw Error('Receipt storage interrupted');}return original(kind,key,value,immutable);};
 const command:CoreDeviceCommand=async args=>args[1]==='reboot'?(reboots++,{info:{outcome:'success',commandType:'devicectl.device.reboot'},result:{}}):details;
 try{const request={deviceId:device.id,requestId:'persist-once',journals:{[f.id]:wdaRecordHash(f.record)}};await assert.rejects(recoverIosByReboot(f.store,f.allocator,request,command),/storage interrupted/);const result=await recoverIosByReboot(f.store,f.allocator,request,command);assert.equal(result.state,'confirmed');assert.equal(reboots,1);assert.deepEqual(await pendingWdaRecovery(f.store),[]);assert.equal(wdaRecordHash(await f.store.get('native-drivers',f.id)),wdaRecordHash(f.record));}finally{await f.close();}
});
test('a concurrent stale discovery and a new request ID cannot replay an unknown reboot',async()=>{
 const f=await fixture();let reboots=0,listCalls=0,releaseList!:()=>void;
 const held=new Promise<void>(resolve=>{releaseList=resolve;});
 f.allocator.list=async()=>{if(++listCalls===2)await held;return[device];};
 const command:CoreDeviceCommand=async args=>{if(args[1]==='reboot'){reboots++;throw Error('Lost native completion');}return details;};
 try{
  const request={deviceId:device.id,requestId:'concurrent-unknown',journals:{[f.id]:wdaRecordHash(f.record)}};
  const first=recoverIosByReboot(f.store,f.allocator,request,command),second=recoverIosByReboot(f.store,f.allocator,request,command);
  await assert.rejects(first,/unknown/);releaseList();assert.equal((await second).state,'unknown');assert.equal(reboots,1);
  await assert.rejects(recoverIosByReboot(f.store,f.allocator,{...request,requestId:'different-id'},command),/earlier native reboot remains unconfirmed/);assert.equal(reboots,1);
 }finally{releaseList();await f.close();}
});
test('native readiness supports current CoreDevice properties and rejects missing first unlock',async()=>{
 assert.equal(coreDeviceIdentity(details,device.id).deviceId,device.id);
 let unlocked=false;const command:CoreDeviceCommand=async args=>args[2]==='details'?details:{info:{outcome:'success'},result:{deviceIdentifier:'core-device-fixture',passcodeRequired:!unlocked,unlockedSinceBoot:unlocked}};
 await assert.rejects(physicalIosReadiness(device.id,command),/no Runner dispatched/);unlocked=true;assert.equal((await physicalIosReadiness(device.id,command)).coreDeviceId,'core-device-fixture');
 for(const mutation of [{...details,info:{outcome:'failed'}},{...details,result:{...details.result,properties:{...details.result.properties,hardware:{udid:'foreign'}}}},{...details,result:{...details.result,properties:{...details.result.properties,connection:{...details.result.properties.connection,transportType:'network'}}}}])assert.throws(()=>coreDeviceIdentity(mutation,device.id));
});
test('report timing keeps nested phase details separate and never fills unmeasured work with zero',()=>{
 const at=new Date().toISOString();const events:any[]=[{id:'setup',at,type:'phase_completed',data:{phase:'setup',durationMs:100}},{id:'mock',at,type:'mock_activated',data:{durationMs:20}},{id:'obs',at,type:'observation',data:{timings:{totalMs:30}}},{id:'model',at,type:'model_call_completed',data:{role:'insight',durationMs:NaN}}];
 const result=executionTimings(events);assert.equal(result.overlap,true);assert.equal(result.phases[0]!.milliseconds,100);assert.deepEqual(result.details.map(item=>item.milliseconds),[20,30]);assert.equal(result.details.some(item=>item.key.startsWith('model:')),false);
});
