import {NetworkSession} from './network-session.js';
import {localDriverRecoveryBlocked} from '@vilox/device/integration';
import {AndroidDriver,AndroidForwardOwner,AndroidCaptureSession,HarmonyArtifactCapture,LocalDriverOwnership,LocalDriverRecord,adbPath,runCommand,HarmonyScreenSource,HarmonyWebViews,DeviceTunnel,DeviceLock,processExited,iosSimulatorRunnerStopped,iosWdaWorkRoot,verifyIosWdaWorkspace,iosWdaRemoteStopped,iosWdaClosureConfirmed,type DeviceAllocator} from '@vilox/device/integration';
import path from 'node:path';
import {localMachineIdentity} from './local-machine.js';
import {pendingWdaRecovery,wdaRecordHash} from '@vilox/device/integration';
import {coreDeviceCommand,coreDeviceIdentity,physicalIosReadiness,type CoreDeviceCommand,UnknownActionOutcomeError} from '@vilox/device/integration';
import {DeviceSchema} from '@vilox/device/protocol';
import {z} from 'zod';
import {AndroidProxyLease,proxyRecoveryStatus,type ProxyTransport} from './proxy-lease.js';
import type {Store} from './store.js';
import {NetworkWorker} from './network.js';

const SessionSchema=z.object({
  nativeOperation:z.string().optional(),unresolvedInput:z.object({platform:z.literal('harmony'),nativeSessionId:z.string(),code:z.literal('NATIVE_OUTCOME_UNKNOWN')}).strict().optional(),
  id:z.string(),ownerPid:z.number().int().positive(),device:DeviceSchema,leaseOnly:z.boolean().optional(),
  resources:z.array(z.object({name:z.string(),reference:z.string().optional(),parent:z.literal('driver').optional()}).strict()),updatedAt:z.string(),
}).strict();
export {SessionSchema as DeviceSessionJournalSchema};
const NativeProcessSchema=z.object({id:z.string(),sessionId:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),processGroup:z.literal(true).optional(),state:z.enum(['starting','running','closed']),pid:z.number().int().positive().optional()}).passthrough();
const TrafficCleanupSchema=z.object({id:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),workerId:z.string().regex(/^network_[a-f0-9]{32}$/),networkSessionId:z.string().optional(),shared:z.literal(true).optional(),clientIp:z.ipv4().optional()}).strict().refine(value=>Boolean(value.shared)===Boolean(value.clientIp),'Shared traffic cleanup requires exactly one client IP');

async function nativeProcessClosed(store:Store,reference:string,sessionId:string,deviceId:string,ownerPid:number){
  const record=NativeProcessSchema.parse(await store.get('native-processes',reference));
  if(record.id!==reference||record.sessionId!==sessionId||record.deviceId!==deviceId||record.ownerPid!==ownerPid)throw new Error('Native process ownership differs');
  if(record.state==='closed')return true;
  if(!record.pid||!processExited(record.pid))return false;
  if(record.processGroup)try{process.kill(-record.pid,0);return false;}catch(error:any){if(error.code!=='ESRCH')throw error;}
  await store.put('native-processes',reference,{...record,state:'closed',closeProof:record.processGroup?'recorded PID and process group no longer exist':'recorded PID no longer exists',closedAt:new Date().toISOString()});
  return true;
}

async function iosJournalProcessReferences(store:Store,record:any){
  if(Array.isArray(record.processes)&&record.processes.every((value:any)=>typeof value==='string'&&value.length>0))return [...record.processes];
  const processes=await store.list<any>('native-processes');
  return processes.filter(value=>value?.sessionId===record.id&&value?.deviceId===record.deviceId&&value?.ownerPid===record.ownerPid).map(value=>value.id).sort();
}

async function closeIosHostResources(store:Store,records:any[],deviceId:string){
  for(const record of records){
    const references=await iosJournalProcessReferences(store,record);
    for(const reference of references){
      let resource:any;try{resource=await store.get<any>('native-processes',reference);}catch(error:any){if(error.code==='ENOENT')throw Error(`Native WDA host resource journal is missing: ${reference}`);throw error;}
      if(resource.sessionId!==record.id||resource.deviceId!==deviceId||resource.ownerPid!==record.ownerPid||!await nativeProcessClosed(store,reference,record.id,deviceId,record.ownerPid))throw Error(`Native WDA host resource cleanup remains unconfirmed: ${reference}`);
      const closed=await store.get<any>('native-processes',reference);if(closed.state!=='closed')throw Error(`Native WDA host resource is not closed: ${reference}`);
    }
  }
}

function assertNoCurrentWdaProcess(receipt:any){
  if(receipt?.info?.outcome!=='success')throw Error('Apple process inventory did not complete; manual reboot reconciliation is not admitted');
  const processes=receipt?.result?.runningProcesses;
  if(!Array.isArray(processes))throw Error('Apple process inventory has no complete runningProcesses array; manual reboot reconciliation is not admitted');
  const matching=processes.filter((value:any)=>/webdriveragent|xctrunner|dev\.vilox\.webdriveragentrunner|vilox[_-](?:helper|runner)|vilox\.helper/i.test(JSON.stringify(value)));
  if(matching.length)throw Error('A current WDA or Vilox process is still present; manual reboot reconciliation is not admitted');
  return processes.length;
}

async function persistIosClosureReceipts(store:Store,records:any[],journals:Record<string,string>,deviceId:string,proof:any,confirmedAt:string){
  for(const record of records){
    if(record.deviceId!==deviceId||wdaRecordHash(await store.get('native-drivers',record.id))!==journals[record.id])throw Error('Native WDA journal changed; recovery proof is not applied');
    const closedRecord={...record,state:'closed',remoteStopped:true,remoteStopProof:proof};
    let existing:any;try{existing=await store.get('native-recovery-receipts',record.id);}catch(error:any){if(error.code!=='ENOENT')throw error;}
    if(existing){if(existing.recordHash!==journals[record.id]||existing.deviceId!==deviceId||existing.closedRecord?.remoteStopProof?.requestId!==proof.requestId)throw Error('Native WDA recovery receipt identity differs');}
    else await store.put('native-recovery-receipts',record.id,{id:record.id,deviceId,ownerPid:record.ownerPid,recordHash:journals[record.id],hostCleanupConfirmed:true,closedRecord,confirmedAt},true);
  }
}
async function recoverWda(store:Store,sessionId:string,deviceId:string,ownerPid:number,kind:'simulator'|'physical',persist?:(record:any)=>Promise<void>){
  // `work` is the per-run xctestrun scratch directory the WDA bootstrap wrote
  // at startup. It participates in the cold-recovery proof below and MUST be
  // bound to this session's private runtime directory to prevent a tampered journal from
  // steering `iosSimulatorRunnerStopped` at arbitrary filesystem paths.
  const workRoot=iosWdaWorkRoot({store,sessionId});
  const record=z.object({id:z.string(),ownerPid:z.number(),deviceId:z.string(),kind:z.literal('wda'),state:z.enum(['starting','closed']),url:z.string().regex(/^http:\/\/127\.0\.0\.1:[1-9]\d{0,4}$/).optional(),token:z.string().regex(/^[a-f0-9-]{72}$/).optional(),processes:z.array(z.string()).optional(),remoteStopped:z.boolean().optional(),work:z.string().refine(value=>{const resolved=path.resolve(value);return path.dirname(resolved)===workRoot&&path.basename(resolved).startsWith('run-')&&!resolved.includes('\0');},'work must be inside this session private WDA runtime directory').optional()}).passthrough().parse(await store.get('native-drivers',sessionId));
  if(record.id!==sessionId||record.ownerPid!==ownerPid||record.deviceId!==deviceId)throw new Error('Native driver ownership differs');
  if(iosWdaClosureConfirmed(record,kind))return true;
  const save=persist??(record=>store.put('native-drivers',sessionId,record));
  if(!record.url||!record.token||!record.processes?.length)return false;
  // A lost shutdown response may outlive the already-ended simulator runner.
  // Require closed host resources, the exact saved token/port/launch destination,
  // and a complete native process inventory. Never infer this from PID loss alone.
  if(!iosWdaRemoteStopped(record,kind)&&kind==='simulator'&&typeof record.work==='string'){
    await verifyIosWdaWorkspace({store,sessionId},record.work);
    const hostClosed=await Promise.all(record.processes.map(reference=>nativeProcessClosed(store,reference,sessionId,deviceId,ownerPid)));
    const processes=await Promise.all(record.processes.map(reference=>store.get<any>('native-processes',reference)));
    if(hostClosed.every(Boolean)&&processes.every((p,index)=>p.id===record.processes![index]&&p.sessionId===sessionId&&p.deviceId===deviceId&&p.ownerPid===ownerPid&&p.state==='closed')){
      const runners=processes.filter(p=>p.role==='wda_runner'&&p.command==='xcodebuild');
      const args=runners.length===1?runners[0].args:undefined,runFile=path.join(record.work,'run.xctestrun');
      if(Array.isArray(args)&&args[args.indexOf('-destination')+1]===`platform=iOS Simulator,id=${deviceId}`&&args[args.indexOf('-xctestrun')+1]===runFile){
        const proof=await iosSimulatorRunnerStopped(deviceId,runFile,record.token,new URL(record.url).port);
        if(proof.stopped){record.remoteStopped=true;record.remoteStopProof=proof;await save(record);}
      }
    }
  }
  // The per-run authenticated WDA endpoint is the only cold shutdown channel.
  // Never signal a PID read from disk, and never stop an unrelated runner by name.
  if(!iosWdaRemoteStopped(record,kind)){
    let previous:any;try{previous=await store.get('native-stop-attempts',sessionId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
    if(previous&&previous.state!=='not-dispatched'){
      if(previous.state!=='confirmed'||previous.deviceId!==deviceId||previous.ownerPid!==ownerPid||previous.recordHash!==wdaRecordHash(record))return false;
      record.remoteStopped=true;record.remoteStopProof='authenticated-shutdown';await save(record);
    }
    if(!record.remoteStopped){
    const intent={id:sessionId,deviceId,ownerPid,recordHash:wdaRecordHash(record),state:'dispatched',startedAt:new Date().toISOString()};
    await store.put('native-stop-attempts',sessionId,intent);
    try{
      const response=await fetch(record.url+'/wda/shutdown',{headers:{'X-Vilox-Token':record.token},signal:AbortSignal.timeout(2000)});
      if(!response.ok||(await response.text()).trim()!=='Shutting down'){
        await store.put('native-stop-attempts',sessionId,{...intent,state:[401,403].includes(response.status)?'not-dispatched':'unknown',status:response.status});return false;
      }
      await store.put('native-stop-attempts',sessionId,{...intent,state:'confirmed',confirmedAt:new Date().toISOString()});
    }catch{await store.put('native-stop-attempts',sessionId,{...intent,state:'unknown'});return false;}
    record.remoteStopped=true;record.remoteStopProof='authenticated-shutdown';await save(record);
    }
  }
  const deadline=Date.now()+5000;
  while(true){
    const complete=await Promise.all(record.processes.map(reference=>nativeProcessClosed(store,reference,sessionId,deviceId,ownerPid)));
    if(complete.every(Boolean)){await save({...record,state:'closed',recovered:true});return true;}
    if(Date.now()>=deadline)return false;
    await new Promise(resolve=>setTimeout(resolve,100));
  }
}

export async function recoveryStatus(store:Store){
  const [devices,proxies]=await Promise.all([DeviceLock.pending(store),proxyRecoveryStatus(store)]);
  const networks=(await store.list<{id:string;ownerPid:number;ownerMachineId:string;deviceId?:string;state:string}>('network-workers')).filter(record=>record.state!=='closed');
  const sessions=(await store.list<{id:string;ownerPid:number;ownerMachineId:string;deviceId:string;state:string}>('network-sessions')).filter(record=>record.state!=='released');
  const pending=[...networks,...sessions],machineId=pending.length?await localMachineIdentity():undefined;
  return{devices,proxies,native:await pendingWdaRecovery(store),networks:pending.map(record=>({id:record.id,ownerPid:record.ownerPid,deviceId:record.deviceId,state:record.state,canRecover:record.ownerMachineId===machineId&&processExited(record.ownerPid)}))};
}

/** Repair a legacy orphan without editing its historical native journal. The
 * temporary lease excludes concurrent device use; unresolved journals continue
 * to quarantine new Runner admission even after that recovery call settles. */
export async function recoverNativeWda(store:Store,allocator:DeviceAllocator,id:string){
 const pending=(await pendingWdaRecovery(store)).find(record=>record.id===id);
 if(!pending?.canRecover||!pending.kind)throw Error('No exited native WDA owner with this exact recovery identity');
 const existing=(await DeviceLock.pending(store)).find(owner=>owner.sessionId===id);
 if(existing)return recoverDevice(store,allocator,existing.id);
 const device=(await allocator.list()).find(device=>device.id===pending.deviceId&&device.platform==='ios'&&device.kind===pending.kind&&device.status==='device');
 if(!device)throw Error('The exact iOS device is unavailable; native quarantine retained');
 const guard=new DeviceLock();await guard.acquire(store,device.id);
 try{
  const before=await store.get('native-drivers',id);if(wdaRecordHash(before)!==pending.recordHash)throw Error('Native recovery journal changed before admission');
  let closedRecord:unknown;
  const resolved=await recoverWda(store,id,device.id,pending.ownerPid,pending.kind,async record=>{closedRecord=record;});
  if(wdaRecordHash(await store.get('native-drivers',id))!==pending.recordHash)throw Error('Native recovery journal changed during reconciliation');
  if(resolved)await store.put('native-recovery-receipts',id,{id,deviceId:device.id,ownerPid:pending.ownerPid,recordHash:pending.recordHash,hostCleanupConfirmed:true,closedRecord,confirmedAt:new Date().toISOString()},true);
  return{id,released:resolved,quarantineRetained:!resolved,proof:resolved?'native-recovery-receipts/'+id:undefined};
 }finally{await guard.release();}
}

export const IosRebootRecoverySchema=z.object({deviceId:z.string().regex(/^[A-Fa-f0-9-]+$/),requestId:z.string().regex(/^[A-Za-z0-9_.-]{1,80}$/),journals:z.record(z.string().regex(/^session_[a-f0-9]{16}$/),z.string().regex(/^[a-f0-9]{64}$/))}).strict();
/** An operator-confirmed reboot is a separate, explicit reconciliation path.
 * It never dispatches a reboot. It requires the exact pending journal set,
 * the prior unknown reboot request, fresh Apple first-unlock/readback facts,
 * and a current process inventory with no WDA/Vilox process. The proof is
 * deliberately recorded with a different source from Apple's receipt. */
export const IosManualRebootRecoverySchema=z.object({
 deviceId:z.string().regex(/^[A-Fa-f0-9-]+$/),
 requestId:z.string().regex(/^[A-Za-z0-9_.-]{1,80}$/),
 supersedesRequestId:z.string().regex(/^[A-Za-z0-9_.-]{1,80}$/),
 journals:z.record(z.string().regex(/^session_[a-f0-9]{16}$/),z.string().regex(/^[a-f0-9]{64}$/)),
 operatorConfirmedManualReboot:z.literal(true),
}).strict();
/** Explicit full reboot is a distinct recovery choice, not an implicit startup
 * retry. It reconciles only the exact predeclared journals after host drain and
 * Apple's completion receipt plus fresh exact-device boot readback. */
export async function recoverIosByReboot(store:Store,allocator:DeviceAllocator,input:unknown,command:CoreDeviceCommand=coreDeviceCommand){
 const request=IosRebootRecoverySchema.parse(input),signature=wdaRecordHash(request);let previous:any;
 try{previous=await store.get('native-reboot-recoveries',request.requestId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
 if(previous){
  if(previous.signature!==signature)throw Error('Native reboot request identity differs');if(previous.result)return previous.result;
  let certified:any;try{certified=await store.get('native-reboot-receipts',request.requestId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(!certified)return{requestId:request.requestId,state:previous.state,quarantineRetained:true};
  if(certified.id!==request.requestId||certified.signature!==signature||certified.deviceId!==request.deviceId)throw Error('Native reboot completion receipt differs');
  const guard=new DeviceLock();await guard.acquire(store,request.deviceId);
  try{
   for(const [id,recordHash] of Object.entries(request.journals)){
    const record=await store.get<any>('native-drivers',id),closedRecord={...record,state:'closed',remoteStopped:true,remoteStopProof:certified.proof};
    if(record.deviceId!==request.deviceId||wdaRecordHash(record)!==recordHash||!iosWdaClosureConfirmed(closedRecord,'physical'))throw Error('Certified native reboot journal differs; no new reboot dispatched');
    let existing:any;try{existing=await store.get('native-recovery-receipts',id);}catch(error:any){if(error.code!=='ENOENT')throw error;}
    if(existing){if(existing.recordHash!==recordHash||existing.deviceId!==record.deviceId||existing.closedRecord?.remoteStopProof?.requestId!==request.requestId)throw Error('Native recovery receipt identity differs');}
    else await store.put('native-recovery-receipts',id,{id,deviceId:record.deviceId,ownerPid:record.ownerPid,recordHash,hostCleanupConfirmed:true,closedRecord,confirmedAt:certified.confirmedAt},true);
   }
   const result={requestId:request.requestId,state:'confirmed',deviceId:request.deviceId,reconciledNativeSessions:Object.keys(request.journals),requiresUnlock:'unknown',ready:false};
   await store.put('native-reboot-recoveries',request.requestId,{...previous,state:'confirmed',result,receiptId:request.requestId});return result;
  }finally{await guard.release();}
 }
 const selected=(await allocator.list()).find(device=>device.id===request.deviceId&&device.platform==='ios'&&device.kind==='physical'&&device.status==='device');
 if(!selected)throw Error('The exact physical iPhone is unavailable');
 const guard=new DeviceLock();await guard.acquire(store,selected.id);
 try{
  // Discovery may precede a concurrent call's completion. Recheck durable
  // intent under the device guard; a released lock never permits redispatch.
  let admitted:any;try{admitted=await store.get('native-reboot-recoveries',request.requestId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(admitted){if(admitted.signature!==signature)throw Error('Native reboot request identity differs');return admitted.result??{requestId:request.requestId,state:admitted.state,quarantineRetained:true};}
  const unfinished=(await store.list<any>('native-reboot-recoveries')).filter(record=>record.deviceId===selected.id&&record.state!=='confirmed');
  if(unfinished.length)throw Error('An earlier native reboot remains unconfirmed; reconcile its exact request without dispatching another reboot');
  const pending=(await pendingWdaRecovery(store,selected.id));
  if(!pending.length||pending.some(record=>record.kind!=='physical'||!record.canRecover)||wdaRecordHash(Object.fromEntries(pending.map(record=>[record.id,record.recordHash])))!==wdaRecordHash(request.journals))throw Error('Native reboot requires the exact current exited-owner journal inventory');
  const records=await Promise.all(pending.map(record=>store.get<any>('native-drivers',record.id)));
  for(const record of records){for(const reference of record.processes??[]){
   let resource:any;try{resource=await store.get<any>('native-processes',reference);}catch(error:any){if(error.code==='ENOENT'&&record.runnerDispatched===false)continue;throw error;}
   if(resource.sessionId!==record.id||resource.deviceId!==selected.id||resource.ownerPid!==record.ownerPid||!await nativeProcessClosed(store,reference,record.id,selected.id,record.ownerPid))throw Error('Native host process cleanup remains unconfirmed; no reboot dispatched');
  }}
  const before=coreDeviceIdentity(await command(['device','info','details','--device',selected.id],15000),selected.id);
  await store.put('native-reboot-recoveries',request.requestId,{id:request.requestId,signature,deviceId:selected.id,journals:request.journals,state:'dispatched',startedAt:new Date().toISOString()});
  let reboot:any,after:ReturnType<typeof coreDeviceIdentity>;
  try{
   reboot=await command(['device','reboot','--device',selected.id,'--style','full','--wait-for-device'],90000);
   if(reboot.info?.outcome!=='success'||reboot.info.commandType!=='devicectl.device.reboot')throw Error('Native reboot has no completion receipt');
   after=coreDeviceIdentity(await command(['device','info','details','--device',selected.id],15000),selected.id);
   if(after.coreDeviceId!==before.coreDeviceId)throw Error('Native device identity changed after reboot');
  }catch(error){await store.put('native-reboot-recoveries',request.requestId,{id:request.requestId,signature,deviceId:selected.id,journals:request.journals,state:'unknown',error:error instanceof Error?error.message:String(error)});throw new UnknownActionOutcomeError('Native reboot outcome is unknown; do not repeat it. Quarantine retained',{cause:error});}
  const proof={source:'coredevice-full-reboot',requestId:request.requestId,deviceId:selected.id,readbackDeviceId:after.deviceId,commandOutcome:'success',hostCleanupConfirmed:true};
  await store.put('native-reboot-receipts',request.requestId,{id:request.requestId,signature,deviceId:selected.id,journals:request.journals,proof,rebootReceipt:reboot,confirmedAt:new Date().toISOString()},true);
  for(const record of records){if(wdaRecordHash(await store.get('native-drivers',record.id))!==request.journals[record.id])throw Error('Native journal changed during reboot; recovery proof is not applied');}
  for(const record of records)await store.put('native-recovery-receipts',record.id,{id:record.id,deviceId:selected.id,ownerPid:record.ownerPid,recordHash:request.journals[record.id],hostCleanupConfirmed:true,closedRecord:{...record,state:'closed',remoteStopped:true,remoteStopProof:proof},confirmedAt:new Date().toISOString()},true);
  let requiresUnlock:boolean|'unknown'='unknown';try{const lock=await command(['device','info','lockState','--device',selected.id],15000);if(lock.result?.deviceIdentifier===after.coreDeviceId&&typeof lock.result.passcodeRequired==='boolean'&&typeof lock.result.unlockedSinceBoot==='boolean')requiresUnlock=lock.result.passcodeRequired||!lock.result.unlockedSinceBoot;}catch{}
  const result={requestId:request.requestId,state:'confirmed',deviceId:selected.id,reconciledNativeSessions:records.map(record=>record.id),requiresUnlock,ready:requiresUnlock===false};
  await store.put('native-reboot-recoveries',request.requestId,{id:request.requestId,signature,deviceId:selected.id,journals:request.journals,state:'confirmed',result,receiptId:request.requestId,confirmedAt:new Date().toISOString()});
  return result;
 }finally{await guard.release();}
}

/** Reconcile a manually completed reboot without issuing another reboot. This
 * is intentionally explicit and weaker than an Apple completion receipt. It
 * preserves every historical WDA journal and adds per-session receipts only
 * after exact current-device, host-resource and process-inventory checks. */
export async function recoverIosAfterManualReboot(store:Store,allocator:DeviceAllocator,input:unknown,command:CoreDeviceCommand=coreDeviceCommand){
 const request=IosManualRebootRecoverySchema.parse(input),signature=wdaRecordHash(request);let existing:any;
 try{existing=await store.get('native-manual-reboot-recoveries',request.requestId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
 if(existing){
  if(existing.signature!==signature)throw Error('Manual iOS recovery request identity differs');
  if(existing.state==='confirmed'&&existing.result)return existing.result;
  if(existing.state!=='pending'||!existing.proof)throw Error('Manual iOS recovery has an invalid durable state');
 }
 const selected=(await allocator.list()).find(device=>device.id===request.deviceId&&device.platform==='ios'&&device.kind==='physical'&&device.status==='device');
 if(!selected)throw Error('The exact physical iPhone is unavailable; manual recovery retained');
 const guard=new DeviceLock();await guard.acquire(store,selected.id);
 try{
  let prior:any;try{prior=await store.get('native-reboot-recoveries',request.supersedesRequestId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(!prior||prior.deviceId!==selected.id||prior.state!=='unknown')throw Error('Manual iOS recovery must supersede the exact earlier unknown reboot request');
  const unfinished=(await store.list<any>('native-reboot-recoveries')).filter(record=>record.deviceId===selected.id&&record.state!=='confirmed');
  if(unfinished.some(record=>record.id!==request.supersedesRequestId))throw Error('Another native reboot remains unconfirmed; manual recovery identity is ambiguous');
  const pending=await pendingWdaRecovery(store,selected.id);
  const currentJournals=Object.fromEntries(pending.map(record=>[record.id,record.recordHash]));
  if(!pending.length||pending.some(record=>record.kind!=='physical'||!record.canRecover)||wdaRecordHash(currentJournals)!==wdaRecordHash(request.journals))throw Error('Manual iOS recovery requires the exact current exited-owner journal inventory');
  const records=await Promise.all(pending.map(record=>store.get<any>('native-drivers',record.id)));
  await closeIosHostResources(store,records,selected.id);
  const identity=await physicalIosReadiness(selected.id,command,'usb');
  const processCount=assertNoCurrentWdaProcess(await command(['device','info','processes','--device',selected.id],15000));
  const proof=existing?.proof?{...existing.proof,lastVerifiedAt:new Date().toISOString(),processInventoryCount:processCount}:{
   source:'operator-manual-reboot',requestId:request.requestId,supersedesRequestId:request.supersedesRequestId,
   deviceId:selected.id,readbackDeviceId:identity.deviceId,coreDeviceId:identity.coreDeviceId,commandOutcome:'operator-attested',
   hostCleanupConfirmed:true,deviceBootState:identity.bootState,developerMode:identity.developerMode,pairingState:'paired',
   transportType:identity.transport,passcodeRequired:false,unlockedSinceBoot:true,noRunnerProcessObserved:true,
   processInventoryCount:processCount,operatorConfirmed:true,operatorPid:process.pid,operatorConfirmedAt:new Date().toISOString(),
  };
  if(existing?.proof&&(proof.coreDeviceId!==identity.coreDeviceId||proof.deviceId!==identity.deviceId||proof.noRunnerProcessObserved!==true))throw Error('Manual iOS recovery evidence no longer matches the exact device');
  const confirmedAt=existing?.confirmedAt??new Date().toISOString();
  await store.put('native-manual-reboot-recoveries',request.requestId,{id:request.requestId,signature,deviceId:selected.id,supersedesRequestId:request.supersedesRequestId,journals:request.journals,state:'pending',proof,confirmedAt});
  await persistIosClosureReceipts(store,records,request.journals,selected.id,proof,confirmedAt);
  const result={requestId:request.requestId,state:'confirmed',deviceId:selected.id,reconciledNativeSessions:records.map(record=>record.id),proofSource:'operator-manual-reboot',requiresUnlock:false,ready:false};
  await store.put('native-manual-reboot-recoveries',request.requestId,{id:request.requestId,signature,deviceId:selected.id,supersedesRequestId:request.supersedesRequestId,journals:request.journals,state:'confirmed',proof,confirmedAt,result});
  return result;
 }finally{await guard.release();}
}

/** Reconcile independent workers without inventing a device lease. */
export async function recoverNetwork(store:Store,id:string){
 const pending=(await recoveryStatus(store)).networks.find(record=>record.id===id);
 if(!pending?.canRecover)throw new Error('No recoverable network worker with this identity');
 const released=id.startsWith('network_session_')?await NetworkSession.restoreAbandoned(store,id,pending.ownerPid,pending.deviceId!):await NetworkWorker.restoreAbandoned(store,id,pending.ownerPid,pending.deviceId);
 return{id,released,unresolved:released?[]:['Network worker exit is not yet confirmed']};
}

/** Reconcile persisted ownership. Resource repair does not imply that a device is reusable. */
export async function recoverDevice(store:Store,allocator:DeviceAllocator,recoveryId:string,transport?:ProxyTransport){
  const pending=(await DeviceLock.pending(store)).find(owner=>owner.id===recoveryId);
  if(!pending?.deviceId||!pending.canRecover)throw new Error('No recoverable device owner with this ID; inspect pendingRecovery');
  return DeviceLock.recoverResources(store,pending.deviceId,async(owner,release)=>{
    // Token is checked again after taking the recovery guard, not only at discovery.
    if(owner.token!==recoveryId)throw new Error('Device recovery identity changed');
    const proxies=(await proxyRecoveryStatus(store,owner.deviceId)).filter(lease=>lease.state!=='restored');
    const restored:string[]=[];
    if(proxies.length){
      const device=(await allocator.list()).find(device=>device.id===owner.deviceId&&device.status==='device');
      if(!device)throw new Error('Device is offline; recovery retained until it reconnects');
      for(const proxy of proxies){
        await AndroidProxyLease.restoreAbandoned(store,device,proxy.id,owner.pid,transport);
        restored.push(proxy.id);
      }
    }
    let session:z.infer<typeof SessionSchema>|undefined;
    if(owner.sessionId){
      try{session=SessionSchema.parse(await store.get('device-sessions',owner.sessionId));}
      catch(error:any){if(error.code!=='ENOENT')throw error;}
    }
    if(session&&(session.id!==owner.sessionId||session.ownerPid!==owner.pid||session.device.id!==owner.deviceId))throw new Error('Device session journal differs from the retained lease');
    if(session?.nativeOperation||session?.unresolvedInput){const unresolved=['Original Harmony native calls were still in flight or their result remains unknown; no completion proof. Original lease/resources retained; no replay or inference from process exit.'];await store.event(recoveryId,'resources_reconciled',{deviceId:owner.deviceId,restored,unresolved});return{id:recoveryId,deviceId:owner.deviceId,restoredProxies:restored,released:false,unresolved};}
    const unresolved:string[]=[];
    if(!session)unresolved.push('No complete session resource journal; device cleanup cannot be certified');
    else{
      if(session.leaseOnly!==true)unresolved.push('Allocator acquisition has no verified lease-only contract');
      const remaining:typeof session.resources=[],scope={store,deviceId:owner.deviceId,sessionId:session.id};
      let local:LocalDriverRecord|undefined;
      if(session.device.platform!=='ios')try{const parsed=LocalDriverRecord.safeParse(await store.get('native-drivers',session.id));if(parsed.success){local=parsed.data;if(local.id!==session.id||local.sessionId!==session.id||local.deviceId!==owner.deviceId||local.ownerPid!==owner.pid||local.backend!==session.device.platform)throw new Error('Local driver journal differs from the retained session');}}catch(error:any){if(error.code!=='ENOENT')throw error;}
      const blockedChildren=new Set(local&&localDriverRecoveryBlocked(local)?local.children.map(child=>child.name+' '+child.reference):[]);
      const completed=new Map<string,boolean>();
      const adb=transport?.adb.bind(transport)??(async(args:string[])=>runCommand(await adbPath(),['-s',owner.deviceId,...args]));
      const cleanResource=async(resource:{name:string;reference?:string;parent?:'driver'}):Promise<boolean>=>{
        const key=resource.name+' '+(resource.reference??'');if(completed.has(key))return completed.get(key)!;
        if(resource.parent==='driver'){
          if(session!.device.platform==='ios'){const driver=session!.resources.find(candidate=>candidate.name==='driver');if(!driver||!await cleanResource(driver))return false;}
          else if(!local)return false;
        }
        if(blockedChildren.has(key))return false;
        let cleaned=false;
        if(resource.name==='driver'){
          if(session!.device.platform==='ios'){try{cleaned=await recoverWda(store,session!.id,owner.deviceId,owner.pid,session!.device.kind);}catch(error:any){if(error.code!=='ENOENT')throw error;}}
          else if(local)cleaned=await LocalDriverOwnership.recover(store,session!.id,owner.deviceId,owner.pid,session!.device.platform,cleanResource);
        }
        if(resource.reference&&resource.name==='observation_evidence:'+resource.reference){
          const attempt=await store.get<{id:string;device:{id:string}}>('run-attempts',resource.reference);
          if(attempt.id!==resource.reference||attempt.device.id!==owner.deviceId)throw new Error('Observation evidence ownership differs');
          // This callback owns only writes in the exited local process. It
          // proves no pending writer remains, never evidence or business success.
          cleaned=true;
        }
        if(resource.name==='native-process'&&resource.reference){try{cleaned=await nativeProcessClosed(store,resource.reference,session!.id,owner.deviceId,owner.pid);}catch(error:any){if(error.code!=='ENOENT')throw error;}}
        if(resource.reference&&resource.name==='android-forward:'+resource.reference&&session!.device.platform==='android')cleaned=await AndroidForwardOwner.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid,adb);
        if(resource.reference&&resource.name==='harmony-artifacts:'+resource.reference&&session!.device.platform==='harmony')cleaned=await HarmonyArtifactCapture.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid);
        if(resource.reference&&resource.name==='harmony-webview:'+resource.reference&&session!.device.platform==='harmony')cleaned=await HarmonyWebViews.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid);
        if(resource.reference&&resource.name==='android-capture:'+resource.reference&&session!.device.platform==='android')cleaned=await AndroidCaptureSession.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid,transport??new AndroidDriver(session!.device));
        if(resource.reference&&resource.name==='harmony-screen:'+resource.reference&&session!.device.platform==='harmony')cleaned=await HarmonyScreenSource.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid);
        if(resource.name.startsWith('tunnel:')&&resource.reference)cleaned=await DeviceTunnel.restoreAbandoned(session!.device,resource.reference,scope,owner.pid,async args=>(await adb(args)).toString());
        if((resource.name==='network'||resource.name.startsWith('network:'))&&resource.reference){
          try{const traffic=TrafficCleanupSchema.parse(await store.get('traffic-cleanup',resource.reference));if(traffic.id!==resource.reference||traffic.deviceId!==owner.deviceId||traffic.ownerPid!==owner.pid)throw new Error('Traffic cleanup ownership differs');
            if(traffic.networkSessionId){cleaned=await NetworkSession.restoreAbandoned(store,traffic.networkSessionId,owner.pid,owner.deviceId);if(cleaned&&await NetworkSession.ownsInfrastructure(store,traffic.networkSessionId))cleaned=await NetworkWorker.restoreAbandoned(store,traffic.workerId,owner.pid);}
            else cleaned=await NetworkWorker.restoreAbandoned(store,traffic.workerId,owner.pid,traffic.shared?undefined:owner.deviceId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
        }
        completed.set(key,cleaned);return cleaned;
      };
      // Parent Driver proof is evaluated after its exact registered children.
      for(const resource of [...session.resources].sort((a,b)=>Number(a.name==='driver')-Number(b.name==='driver'))){
        if(!await cleanResource(resource)){remaining.push(resource);unresolved.push(`${resource.name}: ${resource.name==='driver'&&local?(local.active.length?'native calls were still in flight':local.uncertain?'a native result remains unknown':local.background.length?'recording shutdown is unconfirmed':localDriverRecoveryBlocked(local)?'Android channel write or reconciliation proof is incomplete':'a registered native child remains unconfirmed'):'cleanup completion is unconfirmed'}`);}
      }
      session.resources=remaining;session.updatedAt=new Date().toISOString();
      await store.put('device-sessions',session.id,session);
    }
    // Commit reconciliation evidence before removing the machine-wide exclusion.
    await store.event(recoveryId,'resources_reconciled',{deviceId:owner.deviceId,restored,unresolved});
    if(!unresolved.length)await release();
    return{id:recoveryId,deviceId:owner.deviceId,restoredProxies:restored,released:unresolved.length===0,unresolved};
  });
}
