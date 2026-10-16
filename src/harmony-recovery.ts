import {createHash} from 'node:crypto';
import {readFile,lstat} from 'node:fs/promises';
import path from 'node:path';
import {isDeepStrictEqual} from 'node:util';
import {z} from 'zod';
import {DeviceLock,HarmonyScreenRecord,HarmonyHelperRecoveryInputSchema,HarmonyHelperRemovalReceiptSchema,harmonyCaptureBindingHash,LocalDriverRecord,ActionRejectedError,hdc,harmonyShell,parseHarmonyApplications,type DeviceAllocator} from '@vilox/device/integration';
import {DeviceSessionJournalSchema,recoverDevice} from './recovery.js';
import type {Store} from './store.js';
import {harmonyHelperRemovalAck,harmonyHelperRemovedEvent,HarmonyHelperReconcileInputSchema,DeviceConnectionSchema} from '@vilox/device/integration';

/** Explicit first-party component removal is a different proof from Runner CLOSED.
 * This never retries a native uninstall, resolves UI-input uncertainty, or changes
 * an original connection. The departed owner's machine lease remains the guard. */
export async function recoverHarmonyHelper(store:Store,allocator:DeviceAllocator,raw:unknown,signal?:AbortSignal){
 const request=HarmonyHelperRecoveryInputSchema.parse(raw),signature=createHash('sha256').update(JSON.stringify(request)).digest('hex');
 const finishCleanup=async()=>{
  const current=await DeviceLock.readOwner(request.deviceId);
  if(current?.token===request.cleanupId)return recoverDevice(store,allocator,request.cleanupId);
  // A crash after lease release can precede writing the response. Verify every
  // old resource and its native removal proof; never touch a later owner.
  const session=DeviceSessionJournalSchema.parse(await store.get('device-sessions',request.nativeSessionId)),driver=LocalDriverRecord.parse(await store.get('native-drivers',request.nativeSessionId)),capture=HarmonyScreenRecord.parse(await store.get('native-captures',request.reference));
  if(session.id!==request.nativeSessionId||session.device.id!==request.deviceId||session.resources.length||session.nativeOperation||session.unresolvedInput||driver.id!==session.id||driver.deviceId!==request.deviceId||driver.ownerPid!==session.ownerPid||driver.state!=='closed'||driver.uncertain||driver.remoteInputUnknown||driver.active.length||driver.background.length||driver.helperRemovalProof!==request.requestId||capture.state!=='closed'||capture.deviceId!==request.deviceId||capture.sessionId!==session.id||capture.ownerPid!==session.ownerPid||harmonyCaptureBindingHash(capture)!==request.recordHash||capture.packageRemoval?.requestId!==request.requestId)throw Error('Original Harmony cleanup completion is not proved; a missing old lease alone is insufficient');
  return{id:request.cleanupId,deviceId:request.deviceId,released:true,restoredProxies:[],unresolved:[],alreadyCompleted:true};
 };
 let previous:any;try{previous=await store.get('harmony-helper-recovery-requests',request.requestId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
 if(previous){
  if(previous.signature!==signature)throw Error('Harmony recovery request identity changed; no native action dispatched');
  if(previous.state!=='confirmed'){
   let receipt:any;try{receipt=HarmonyHelperRemovalReceiptSchema.parse(await store.get('harmony-helper-removals',request.reference));}catch(error:any){if(error.code!=='ENOENT')throw error;}
   if(!receipt||receipt.requestId!==request.requestId||receipt.recordHash!==request.recordHash)throw Error('Original Harmony removal outcome is unresolved; inspect its existing request, no replay');
  }
  if(previous.cleanup?.released)return previous;
  if(previous.state==='confirmed'){const cleanup=await finishCleanup();const result={...previous,cleanup};await store.put('harmony-helper-recovery-requests',request.requestId,result);return result;}
 }
 const removal=await DeviceLock.recoverResources(store,request.deviceId,async owner=>{
  if(owner.token!==request.cleanupId||owner.sessionId!==request.nativeSessionId)throw Error('Original Harmony recovery lease differs');
  const session=DeviceSessionJournalSchema.parse(await store.get('device-sessions',request.nativeSessionId)),driver=LocalDriverRecord.parse(await store.get('native-drivers',request.nativeSessionId)),capture=HarmonyScreenRecord.parse(await store.get('native-captures',request.reference));
  if(session.id!==owner.sessionId||session.ownerPid!==owner.pid||session.device.id!==owner.deviceId||session.device.platform!=='harmony'||session.leaseOnly!==true||session.nativeOperation||session.unresolvedInput||driver.id!==session.id||driver.ownerPid!==owner.pid||driver.deviceId!==owner.deviceId||driver.backend!=='harmony'||driver.active.length||driver.background.length||driver.remoteInputUnknown)throw Error('Active, foreign or unknown Harmony inputs cannot be recovered by removing the screenshot component');
  if(capture.id!==request.reference||capture.sessionId!==session.id||capture.ownerPid!==owner.pid||capture.deviceId!==owner.deviceId||capture.bundleId!==request.confirmBundleId||!capture.connection||capture.connection.platform!=='harmony'||capture.connection.deviceId!==owner.deviceId||JSON.stringify(session.device.connection)!==JSON.stringify(capture.connection)||!capture.processRef||harmonyCaptureBindingHash(capture)!==request.recordHash)throw Error('Original Harmony capture binding differs; no native uninstall dispatched');
  for(const child of driver.children)if(!(child.name==='harmony-screen:'+capture.id&&child.reference===capture.id||child.name==='native-process'&&child.reference===capture.processRef||child.name.startsWith('harmony-artifacts:')))throw Error('The original driver owns another native channel; component-only recovery is unavailable');
  const connection=capture.connection;
  let stored;try{stored=HarmonyHelperRemovalReceiptSchema.parse(await store.get('harmony-helper-removals',capture.id));}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(stored){
   if(stored.requestId!==request.requestId||stored.recordHash!==request.recordHash||stored.deviceId!==owner.deviceId||stored.nativeSessionId!==session.id||stored.ownerPid!==owner.pid||stored.bundleId!==capture.bundleId||stored.buildId!==capture.buildId)throw Error('Stored native removal receipt belongs to another recovery');
   await store.put('native-drivers',driver.id,{...driver,uncertain:false,helperRemovalProof:request.requestId});
   const confirmed={...previous,state:'confirmed',receipt:stored};await store.put('harmony-helper-recovery-requests',request.requestId,confirmed);return confirmed;
  }
  signal?.throwIfAborted();
  const installed=await harmonyShell(owner.deviceId,['bm','dump','-n',request.confirmBundleId],10000,connection),start=installed.indexOf('{');
  if(start<0)throw Error('First-party Harmony helper is not verifiably installed; absence alone is not a stop proof');
  const bundle=JSON.parse(installed.slice(start));if(bundle.name!==request.confirmBundleId||bundle.applicationInfo?.debug!==true||!bundle.hapModuleInfos?.some((m:any)=>m.moduleName==='entry_test'))throw Error('The selected first-party debug TestKit component is unconfirmed');
  signal?.throwIfAborted();
  let claim:any;try{claim=await store.get('harmony-helper-recovery-claims',request.reference);}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(claim){
   const old:any=await store.get('harmony-helper-recovery-requests',claim.requestId);
   if(old.state!=='not-dispatched'||old.request.recordHash!==request.recordHash||old.request.nativeSessionId!==request.nativeSessionId||old.request.cleanupId!==request.cleanupId)throw Error('Original component-removal claim remains unresolved; no uninstall replay');
  }
  await store.put('harmony-helper-recovery-identities',request.requestId,{signature,request},true);
  await store.put('harmony-helper-recovery-claims',request.reference,{requestId:request.requestId,signature});
  const intent={id:request.requestId,signature,request,state:'dispatched',ownerPid:owner.pid,startedAt:new Date().toISOString()};
  await store.put('harmony-helper-recovery-requests',request.requestId,intent);
  let entered=false;
  try{
   signal?.throwIfAborted();entered=true;
   const acknowledgement=(await hdc(owner.deviceId,['uninstall',request.confirmBundleId],30000,connection,signal)).trim();
   await store.put('harmony-helper-uninstall-responses',request.requestId,{requestId:request.requestId,signature,connection,stdout:acknowledgement,receivedAt:new Date().toISOString()},true);
   if(!harmonyHelperRemovalAck(acknowledgement))throw Error('Harmony package manager did not confirm component removal; raw response retained, no replay');
   const remaining=parseHarmonyApplications(await harmonyShell(owner.deviceId,['bm','dump','-a'],10000,connection));
   if(remaining.some(app=>app.appId===request.confirmBundleId))throw Error('First-party component removal readback is unconfirmed');
   const receipt=HarmonyHelperRemovalReceiptSchema.parse({schema:'vilox-harmony-helper-removal-v1',requestId:request.requestId,reference:capture.id,recordHash:request.recordHash,deviceId:owner.deviceId,nativeSessionId:session.id,ownerPid:owner.pid,bundleId:request.confirmBundleId,buildId:capture.buildId,connection,command:'hdc uninstall dev.vilox.helper',acknowledgement,packageAbsent:true,startedAt:intent.startedAt,completedAt:new Date().toISOString()});
   await store.put('harmony-helper-removals',capture.id,receipt,true);
   // Every possible native input was already settled; only capture uncertainty
   // is certified by this OS package-removal ACK. Preserve the original Driver.
   await store.put('native-drivers',driver.id,{...driver,uncertain:false,helperRemovalProof:request.requestId});
   const confirmed={...intent,state:'confirmed',receipt};await store.put('harmony-helper-recovery-requests',request.requestId,confirmed);return confirmed;
  }catch(error){await store.put('harmony-helper-recovery-requests',request.requestId,{...intent,state:!entered||error instanceof ActionRejectedError||signal?.aborted&&error===signal.reason?'not-dispatched':'unknown',error:String(error)});throw error;}
 });
 const cleanup=await finishCleanup(),result={...removal,cleanup};await store.put('harmony-helper-recovery-requests',request.requestId,result);return result;
}

/** Read-only native reconciliation. It never invokes uninstall, installs a
 * package or starts a Runner. A system package-removal event is a distinct
 * proof; the original unclassified response stays in an immutable snapshot. */
export async function reconcileHarmonyHelperRemoval(store:Store,allocator:DeviceAllocator,raw:unknown){
 const {evidencePath,evidenceSha256,...base}=HarmonyHelperReconcileInputSchema.parse(raw),request=HarmonyHelperRecoveryInputSchema.parse(base),previous:any=await store.get('harmony-helper-recovery-requests',request.requestId);
 if(previous.state==='confirmed')return recoverHarmonyHelper(store,allocator,request);
 if(previous.state!=='unknown'||previous.signature!==createHash('sha256').update(JSON.stringify(request)).digest('hex'))throw Error('Only the exact unresolved removal request can be reconciled');
 let established;try{established=HarmonyHelperRemovalReceiptSchema.parse(await store.get('harmony-helper-removals',request.reference));}catch(error:any){if(error.code!=='ENOENT')throw error;}
 if(established){if(established.requestId!==request.requestId||established.recordHash!==request.recordHash)throw Error('Stored native terminal proof belongs to another request');return recoverHarmonyHelper(store,allocator,request);}
 await DeviceLock.recoverResources(store,request.deviceId,async owner=>{
  const session=DeviceSessionJournalSchema.parse(await store.get('device-sessions',request.nativeSessionId)),driver=LocalDriverRecord.parse(await store.get('native-drivers',request.nativeSessionId)),capture=HarmonyScreenRecord.parse(await store.get('native-captures',request.reference));
  if(owner.token!==request.cleanupId||owner.sessionId!==request.nativeSessionId||session.id!==request.nativeSessionId||owner.pid!==capture.ownerPid||session.ownerPid!==owner.pid||session.device.id!==request.deviceId||session.nativeOperation||session.unresolvedInput||driver.id!==session.id||driver.sessionId!==session.id||driver.remoteInputUnknown||driver.active.length||driver.background.length||driver.ownerPid!==owner.pid||driver.deviceId!==request.deviceId||capture.id!==request.reference||capture.sessionId!==session.id||capture.deviceId!==request.deviceId||capture.bundleId!==request.confirmBundleId||!capture.connection||capture.connection.platform!=='harmony'||JSON.stringify(session.device.connection)!==JSON.stringify(capture.connection)||harmonyCaptureBindingHash(capture)!==request.recordHash)throw Error('Original native reconciliation scope differs or has unknown input');
  const connection=capture.connection,hostBeforeMs=Date.now(),nativeClock=(await harmonyShell(request.deviceId,['date','+%s'],10000,connection)).trim(),hostAfterMs=Date.now();if(!/^\d{10}$/.test(nativeClock))throw Error('Native clock is unavailable');
  const receiverRaw=await harmonyShell(request.deviceId,['bm','dump','-n','com.huawei.hmsapp.appgallery'],10000,connection),receiver=JSON.parse(receiverRaw.slice(receiverRaw.indexOf('{')));if(receiver.name!=='com.huawei.hmsapp.appgallery'||receiver.applicationInfo?.isSystemApp!==true||!Number.isSafeInteger(receiver.applicationInfo.uid)||receiver.applicationInfo.uid<=0)throw Error('Native system event receiver identity is unavailable');
  let logs:string,archivedEvidence:{path:string;sha256:string;capturedAt:string;connectionGeneration:string}|undefined;
  if(evidencePath){
   if(!path.isAbsolute(evidencePath))throw Error('Archived native evidence requires an explicit absolute path');const stat=await lstat(evidencePath);if(!stat.isFile()||stat.isSymbolicLink()||stat.size>4*1024*1024)throw Error('Archived native evidence is not one bounded regular capture');const bytes=await readFile(evidencePath);if(createHash('sha256').update(bytes).digest('hex')!==evidenceSha256)throw Error('Archived native evidence bytes changed');
   const capture=z.object({at:z.string().datetime(),connection:DeviceConnectionSchema,command:z.tuple([z.literal('hilog'),z.literal('-x'),z.literal('-e'),z.literal('dev[.]vilox[.]helper'),z.literal('-v'),z.literal('epoch'),z.literal('-v'),z.literal('nsec')]),raw:z.string().max(4*1024*1024)}).strict().parse(JSON.parse(bytes.toString('utf8')));
   if(!isDeepStrictEqual(capture.connection,connection)||Date.parse(capture.at)<Date.parse(previous.startedAt)||Date.parse(capture.at)>Date.now())throw Error('Archived native capture does not belong to the original binding and request window');logs=capture.raw;archivedEvidence={path:evidencePath,sha256:evidenceSha256!,capturedAt:capture.at,connectionGeneration:connection.generation};
  }else logs=await harmonyShell(request.deviceId,['hilog','-x','-e','dev[.]vilox[.]helper','-v','epoch','-v','nsec'],15000,connection);
  const completedAt=new Date().toISOString(),event=harmonyHelperRemovedEvent(logs,previous.startedAt,archivedEvidence?.capturedAt??completedAt);
  const apps=parseHarmonyApplications(await harmonyShell(request.deviceId,['bm','dump','-a'],10000,connection));if(apps.some(app=>app.appId==='dev.vilox.helper'))throw Error('Native component removal is not the current package state');
  const receipt=HarmonyHelperRemovalReceiptSchema.parse({schema:'vilox-harmony-helper-event-removal-v1',requestId:request.requestId,reference:capture.id,recordHash:request.recordHash,deviceId:owner.deviceId,nativeSessionId:session.id,ownerPid:owner.pid,bundleId:capture.bundleId,buildId:capture.buildId,connection,packageAbsent:true,startedAt:previous.startedAt,completedAt,source:'harmony-hilog-system-event',originalOutcome:'unknown',event,...(archivedEvidence?{archivedEvidence}:{}),receiver:{appId:receiver.name,uid:receiver.applicationInfo.uid,isSystemApp:true,identityMethod:'system-bundle-and-fixed-native-log-tag'},clock:{hostBeforeMs,hostAfterMs,deviceEpochSeconds:Number(nativeClock)}});
  await store.put('harmony-helper-recovery-original-attempts',request.requestId,previous,true);
  await store.put('harmony-helper-removals',capture.id,receipt,true);
 });
 return recoverHarmonyHelper(store,allocator,request);
}
