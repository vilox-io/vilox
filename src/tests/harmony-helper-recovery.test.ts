import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile,readFile,rm,access} from 'node:fs/promises';
import {randomUUID,createHash} from 'node:crypto';
import path from 'node:path';
import os from 'node:os';
import {DeviceLock,connectionBinding,harmonyCaptureBindingHash,HarmonyScreenSource,type DeviceAllocator} from '@vilox/device/integration';
import {recoverHarmonyHelper,reconcileHarmonyHelperRemoval} from '../harmony-recovery.js';
import {harmonyHelperRemovalAck,harmonyHelperRemovedEvent} from '@vilox/device/integration';
import {Store} from '../store.js';
import {operationError} from '../errors.js';

type Fixture={root:string;store:Store;request:any;capture:any;driver:any;session:any;allocator:DeviceAllocator;owner:any;globalLease:string};
async function fixture(work:(value:Fixture)=>Promise<void>){
 const root=await mkdtemp(path.join(os.tmpdir(),'vilox-harmony-removal-')),saved={locks:process.env.VILOX_DEVICE_LOCK_ROOT,hdc:process.env.HDC_HOME};process.env.VILOX_DEVICE_LOCK_ROOT=path.join(root,'locks');process.env.HDC_HOME=root;
 const store=new Store(path.join(root,'workspace'));await store.init();
 try{
  const deviceId='harmony-removal-fixture',sessionId='session_1234567890abcdef',ownerPid=99999999,reference='1'.repeat(32),connection=connectionBinding({deviceId,platform:'harmony',backend:'hdc',transport:'usb',target:deviceId,nativeIdentity:{kind:'harmony-udid',value:'A'.repeat(64)},aliases:[deviceId]});
  await new DeviceLock().acquire(store,deviceId,sessionId);
  const name=createHash('sha256').update(deviceId).digest('hex')+'.json';let owner:any;
  for(const file of [path.join(process.env.VILOX_DEVICE_LOCK_ROOT,name),store.file('locks',name)]){const row=JSON.parse(await readFile(file,'utf8'));row.pid=ownerPid;await writeFile(file,JSON.stringify(row));if(file.startsWith(process.env.VILOX_DEVICE_LOCK_ROOT))owner=row;}
  const capture={id:reference,kind:'harmony-screen',deviceId,sessionId,ownerPid,bundleId:'dev.vilox.helper',buildId:'b'.repeat(64),connection,routeRequested:true,hostPort:45001,devicePort:45002,processRef:'original-capture-process',state:'unresolved'};
  const driver={id:sessionId,sessionId,deviceId,ownerPid,kind:'local-driver',backend:'harmony',state:'closing',active:[],uncertain:true,children:[{name:'harmony-screen:'+reference,reference},{name:'native-process',reference:capture.processRef}],background:[]};
  await store.put('native-captures',reference,capture);await store.put('native-drivers',sessionId,driver);await store.put('native-processes',capture.processRef,{id:capture.processRef,sessionId,deviceId,ownerPid,state:'closed'});
  const session={id:sessionId,ownerPid,device:{id:deviceId,platform:'harmony',kind:'physical',status:'device',name:'Fixture',connection},leaseOnly:true,resources:[{name:'driver'},{name:'harmony-screen:'+reference,reference,parent:'driver'}],updatedAt:new Date().toISOString()};await store.put('device-sessions',sessionId,session);
  await writeFile(path.join(root,'identity'),'A'.repeat(64));
  await writeFile(path.join(root,'hdc'),`#!${process.execPath}
const fs=require('node:fs'),a=process.argv.slice(2),root=${JSON.stringify(root)},q=a.slice(2).join(' ');fs.appendFileSync(root+'/calls',JSON.stringify(a)+'\\n');
if(q.includes('--udid'))console.log('udid of current device is :\\n'+fs.readFileSync(root+'/identity','utf8'));
else if(a[2]==='uninstall'){fs.writeFileSync(root+'/removed','1');if(fs.existsSync(root+'/lose-ack'))process.exit(1);if(fs.existsSync(root+'/unclassified'))console.log('unclassified response');else if(fs.existsSync(root+'/wrapped'))console.log('[Info]App uninstall path:dev.vilox.helper msg:uninstall bundle successfully.\\nAppMod finish');else console.log('uninstall bundle successfully.');}
else if(q.includes("'date'"))console.log(Math.floor(Date.now()/1000)+(fs.existsSync(root+'/bad-clock')?3600:0));
else if(q.includes("'hilog'"))console.log(fs.readFileSync(root+'/events','utf8'));
else if(q.includes("'dump' '-n'")&&q.includes('com.huawei.hmsapp.appgallery'))console.log(JSON.stringify({name:'com.huawei.hmsapp.appgallery',applicationInfo:{uid:20020024,isSystemApp:!fs.existsSync(root+'/foreign-receiver')}}));
else if(q.includes("'dump' '-n'"))console.log(fs.existsSync(root+'/removed')?'error: bundle is absent':JSON.stringify({name:'dev.vilox.helper',applicationInfo:{debug:true},hapModuleInfos:[{moduleName:'entry_test'}]}));
else if(q.includes("'dump' '-a'"))console.log('ID: 100:\\ndev.vilox.demo\\n');
else if(a[2]==='fport'&&a[3]==='ls')console.log('another-device tcp:45678 tcp:45679 [Forward]');
else {console.error('Unexpected native command');process.exit(1);}
`,{mode:0o755});
  const request={requestId:randomUUID(),cleanupId:owner.token,deviceId,nativeSessionId:sessionId,reference,recordHash:harmonyCaptureBindingHash(capture),confirmBundleId:'dev.vilox.helper'};
  const allocator:DeviceAllocator={list:async()=>[],acquire:async()=>{throw Error('No new owner allowed');},open:()=>{throw Error('No Runner or Driver allowed');}};
  await work({root,store,request,capture,driver,session,allocator,owner,globalLease:path.join(process.env.VILOX_DEVICE_LOCK_ROOT,name)});
 }finally{store.close();for(const[key,value]of Object.entries({VILOX_DEVICE_LOCK_ROOT:saved.locks,HDC_HOME:saved.hdc}))if(value===undefined)delete process.env[key];else process.env[key]=value;await rm(root,{recursive:true,force:true});}
}

test('an OS helper-removal ACK recovers only its exact departed capture and is distinct from Runner CLOSED',async()=>fixture(async f=>{
 const result=await recoverHarmonyHelper(f.store,f.allocator,f.request);assert.equal(result.cleanup.released,true);const saved=await f.store.get<any>('native-captures',f.capture.id);assert.equal(saved.state,'closed');assert.equal(saved.proof,undefined);assert.equal(saved.packageRemoval.requestId,f.request.requestId);assert.equal(saved.packageRemoval.connection.generation,f.capture.connection.generation);assert.equal((await f.store.get<any>('native-drivers',f.session.id)).helperRemovalProof,f.request.requestId);await assert.rejects(access(f.globalLease));
 const before=await readFile(f.root+'/calls','utf8');assert.equal(before.split('\n').filter((s:string)=>s.includes('"uninstall"')).length,1);assert.doesNotMatch(before,/uiInput|"aa"|"rm"|tmode|reboot/);assert.equal((await recoverHarmonyHelper(f.store,f.allocator,f.request)).cleanup.released,true);assert.equal(await readFile(f.root+'/calls','utf8'),before);
}));

test('native removal never substitutes for foreign identity, a changed binding, a live owner or unknown UI work',async()=>{
 for(const mode of ['identity','binding','live','unknown'] as const)await fixture(async f=>{
  if(mode==='identity')await writeFile(f.root+'/identity','B'.repeat(64));
  if(mode==='binding')f.request.recordHash='0'.repeat(64);
  if(mode==='live'){const row=JSON.parse(await readFile(f.globalLease,'utf8'));row.pid=process.pid;await writeFile(f.globalLease,JSON.stringify(row));}
  if(mode==='unknown')await f.store.put('native-drivers',f.driver.id,{...f.driver,remoteInputUnknown:true});
  await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request));const calls=await readFile(f.root+'/calls','utf8').catch(()=> '');assert.doesNotMatch(calls,/"uninstall"/);await access(f.globalLease);
 });
});

test('lost uninstall ACK keeps its old quarantine and neither the same nor a new request replays removal',async()=>fixture(async f=>{
 await writeFile(f.root+'/lose-ack','1');await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request));assert.equal((await f.store.get<any>('harmony-helper-recovery-requests',f.request.requestId)).state,'unknown');await access(f.globalLease);
 await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request),/no replay/);await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,{...f.request,requestId:randomUUID()}));assert.equal((await readFile(f.root+'/calls','utf8')).split('\n').filter(s=>s.includes('"uninstall"')).length,1);assert.equal((await f.store.get<any>('native-drivers',f.driver.id)).uncertain,true);
}));

test('host process exit and absent forwards cannot certify a capture with no native completion receipt',async()=>fixture(async f=>{
 assert.equal(await HarmonyScreenSource.restoreAbandoned(f.request.deviceId,f.request.reference,{store:f.store,deviceId:f.request.deviceId,sessionId:f.request.nativeSessionId},f.capture.ownerPid),false);await access(f.globalLease);assert.equal((await f.store.get<any>('native-captures',f.capture.id)).state,'unresolved');
}));

test('a durable native removal receipt repairs interrupted local finalization without another uninstall',async()=>fixture(async f=>{
 const put=f.store.put.bind(f.store);let reject=true;f.store.put=async(kind,key,value,immutable)=>{if(kind==='native-drivers'&&(value as any).helperRemovalProof&&reject){reject=false;throw Error('Final journal write interrupted');}return put(kind,key,value,immutable);};
 await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request),/interrupted/);assert.equal((await f.store.get<any>('harmony-helper-removals',f.capture.id)).requestId,f.request.requestId);assert.equal((await recoverHarmonyHelper(f.store,f.allocator,f.request)).cleanup.released,true);assert.equal((await readFile(f.root+'/calls','utf8')).split('\n').filter(s=>s.includes('"uninstall"')).length,1);
}));

test('lost final response repairs only the completed old scope and preserves a later device owner',async()=>fixture(async f=>{
 const put=f.store.put.bind(f.store);let reject=true;f.store.put=async(kind,key,value,immutable)=>{if(kind==='harmony-helper-recovery-requests'&&(value as any).cleanup?.released&&reject){reject=false;throw Error('Response write failed after release');}return put(kind,key,value,immutable);};
 await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request),/after release/);await assert.rejects(access(f.globalLease));const next=new DeviceLock();await next.acquire(f.store,f.request.deviceId,'session_fedcba0987654321');const owner=await DeviceLock.readOwner(f.request.deviceId);
 try{const r=await recoverHarmonyHelper(f.store,f.allocator,f.request);assert.equal(r.cleanup.released,true);assert.equal(r.cleanup.alreadyCompleted,true);assert.deepEqual(await DeviceLock.readOwner(f.request.deviceId),owner);assert.equal((await readFile(f.root+'/calls','utf8')).split('\n').filter(s=>s.includes('"uninstall"')).length,1);}finally{await next.release();}
}));

test('cancellation before uninstall is recorded as not dispatched and never removes the helper',async()=>fixture(async f=>{
 const controller=new AbortController(),put=f.store.put.bind(f.store);f.store.put=async(kind,key,value,immutable)=>{const result=await put(kind,key,value,immutable);if(kind==='harmony-helper-recovery-requests'&&(value as any).state==='dispatched')controller.abort(new Error('Cancelled before native dispatch'));return result;};
 await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request,controller.signal));assert.equal((await f.store.get<any>('harmony-helper-recovery-requests',f.request.requestId)).state,'not-dispatched');assert.doesNotMatch(await readFile(f.root+'/calls','utf8'),/"uninstall"/);await access(f.globalLease);
}));

test('nested Harmony cleanup failures retain their actionable contract without masking unknown UI input',()=>{
 const original=Object.assign(Error('Native close ACK missing'),{code:'HARMONY_CAPTURE_STOP_UNCONFIRMED',diagnostic:{reference:'1'.repeat(32)}}),wrapped=new AggregateError([new AggregateError([original],'Driver retained')],'Device lease retained');
 const failure=operationError(wrapped);assert.equal(failure.code,'HARMONY_CAPTURE_STOP_UNCONFIRMED');assert.deepEqual(failure.details,{reference:'1'.repeat(32)});assert.ok(failure.nextActions.every(action=>action.automatic===false));assert.equal(failure.nextActions.at(-1)?.operation,'cleanup.harmony.helper');
 const input=Object.assign(Error('Lost UI ACK'),{code:'ACTION_OUTCOME_UNKNOWN'});assert.equal(operationError(new AggregateError([wrapped,input],'Both unresolved')).code,'ACTION_OUTCOME_UNKNOWN');
});

function nativeRemovalLine(epochMs:number){return Math.floor(epochMs/1000)+'.'+String((epochMs%1000)*1e6).padStart(9,'0')+' 29059 29059 I A06666/AppGalleryService/AG/AppGallery: random:1792166622232, index:0,[InstallStaticPackageEvent]:onReceiveRemove event: usual.event.PACKAGE_REMOVED, bundleName: dev.vilox.helper';}
test('HDC app-mod envelope is scoped to the exact helper and raw stdout is persisted before parsing',async()=>fixture(async f=>{
 await writeFile(f.root+'/wrapped','1');const result=await recoverHarmonyHelper(f.store,f.allocator,f.request);assert.equal(result.cleanup.released,true);const raw=await f.store.get<any>('harmony-helper-uninstall-responses',f.request.requestId);assert.match(raw.stdout,/App uninstall path:dev.vilox.helper/);assert.equal(harmonyHelperRemovalAck(raw.stdout),true);assert.equal(harmonyHelperRemovalAck(raw.stdout.replace('dev.vilox.helper','dev.other.app')),false);
}));
test('one native package terminal event resolves an earlier unclassified response without replay or fabricated ACK',async()=>fixture(async f=>{
 await writeFile(f.root+'/unclassified','1');await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request),/raw response retained/);const prior=await f.store.get<any>('harmony-helper-recovery-requests',f.request.requestId);assert.equal((await f.store.get<any>('harmony-helper-uninstall-responses',f.request.requestId)).stdout,'unclassified response');await writeFile(f.root+'/events',nativeRemovalLine(Date.now()));
 const result=await reconcileHarmonyHelperRemoval(f.store,f.allocator,f.request);assert.equal(result.cleanup.released,true);assert.deepEqual(await f.store.get('harmony-helper-recovery-original-attempts',f.request.requestId),prior);const receipt=await f.store.get<any>('harmony-helper-removals',f.capture.id);assert.equal(receipt.schema,'vilox-harmony-helper-event-removal-v1');assert.equal(receipt.originalOutcome,'unknown');assert.equal(receipt.acknowledgement,undefined);assert.equal((await readFile(f.root+'/calls','utf8')).split('\n').filter(s=>s.includes('"uninstall"')).length,1);
}));
test('native event reconciliation rejects missing, foreign, ambiguous and stale evidence and bad native clocks',async()=>{
 for(const kind of ['missing','foreign','ambiguous','stale','clock','receiver'])await fixture(async f=>{
  await writeFile(f.root+'/unclassified','1');await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request));const now=Date.now(),line=nativeRemovalLine(now);await writeFile(f.root+'/events',kind==='missing'?'':kind==='foreign'?line.replace('dev.vilox.helper','dev.other.app'):kind==='ambiguous'?line+'\n'+nativeRemovalLine(now+1):kind==='stale'?nativeRemovalLine(now-86400000):line);if(kind==='clock')await writeFile(f.root+'/bad-clock','1');if(kind==='receiver')await writeFile(f.root+'/foreign-receiver','1');await assert.rejects(reconcileHarmonyHelperRemoval(f.store,f.allocator,f.request));await access(f.globalLease);assert.equal((await f.store.get<any>('native-drivers',f.driver.id)).uncertain,true);assert.equal((await readFile(f.root+'/calls','utf8')).split('\n').filter(s=>s.includes('"uninstall"')).length,1);
 });
 const line=nativeRemovalLine(Date.now());assert.throws(()=>harmonyHelperRemovedEvent(line.replace('A06666/AppGalleryService','A06666/OtherApp'),new Date(0).toISOString(),new Date(Date.now()+1000).toISOString()));
});

test('durable native event proof resumes interrupted bookkeeping without reading or replacing its original evidence',async()=>fixture(async f=>{
 await writeFile(f.root+'/unclassified','1');await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request));await writeFile(f.root+'/events',nativeRemovalLine(Date.now()));const put=f.store.put.bind(f.store);let fail=true;f.store.put=async(kind,key,value,immutable)=>{if(kind==='native-drivers'&&(value as any).helperRemovalProof&&fail){fail=false;throw Error('Interrupted after native event proof');}return put(kind,key,value,immutable);};
 await assert.rejects(reconcileHarmonyHelperRemoval(f.store,f.allocator,f.request),/Interrupted/);const receipt=await f.store.get('harmony-helper-removals',f.capture.id);await rm(f.root+'/events');assert.equal((await reconcileHarmonyHelperRemoval(f.store,f.allocator,f.request)).cleanup.released,true);assert.deepEqual(await f.store.get('harmony-helper-removals',f.capture.id),receipt);
}));

test('deliberately selected frozen native capture survives ring rotation and rejects changed bytes or producer binding',async()=>{
 for(const mode of ['valid','hash','binding','producer'])await fixture(async f=>{
  await writeFile(f.root+'/unclassified','1');await assert.rejects(recoverHarmonyHelper(f.store,f.allocator,f.request));const capturedMs=Date.now(),evidence={at:new Date(capturedMs).toISOString(),connection:f.capture.connection,command:['hilog','-x','-e','dev[.]vilox[.]helper','-v','epoch','-v','nsec'],raw:nativeRemovalLine(capturedMs)};
  if(mode==='binding')evidence.connection={...evidence.connection,generation:randomUUID()};if(mode==='producer')evidence.command[0]='fabricated';const bytes=Buffer.from(JSON.stringify(evidence)),file=f.root+'/native-capture.json';await writeFile(file,bytes);const input={...f.request,evidencePath:file,evidenceSha256:mode==='hash'?'0'.repeat(64):createHash('sha256').update(bytes).digest('hex')};
  if(mode==='valid'){const r=await reconcileHarmonyHelperRemoval(f.store,f.allocator,input);assert.equal(r.cleanup.released,true);assert.equal((await f.store.get<any>('harmony-helper-removals',f.capture.id)).archivedEvidence.sha256,input.evidenceSha256);assert.doesNotMatch(await readFile(f.root+'/calls','utf8'),/'hilog'/);}else{await assert.rejects(reconcileHarmonyHelperRemoval(f.store,f.allocator,input));await access(f.globalLease);}assert.equal((await readFile(f.root+'/calls','utf8')).split('\n').filter(s=>s.includes('"uninstall"')).length,1);
 });
});
