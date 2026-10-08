import {AndroidDriver,AndroidForwardOwner,AndroidCaptureSession,HarmonyArtifactCapture,LocalDriverOwnership,LocalDriverRecord,adbPath,runCommand,HarmonyScreenSource,HarmonyWebViews,DeviceTunnel,DeviceLock,processExited,iosSimulatorRunnerStopped,iosWdaWorkRoot,verifyIosWdaWorkspace,type DeviceAllocator} from '@vela/device/integration';
import path from 'node:path';
import {hostname} from 'node:os';
import {DeviceSchema} from '@vela/device/protocol';
import {z} from 'zod';
import {AndroidProxyLease,proxyRecoveryStatus,type ProxyTransport} from './proxy-lease.js';
import type {Store} from './store.js';
import {NetworkWorker} from './network.js';

const SessionSchema=z.object({
  id:z.string(),ownerPid:z.number().int().positive(),device:DeviceSchema,leaseOnly:z.boolean().optional(),
  resources:z.array(z.object({name:z.string(),reference:z.string().optional(),parent:z.literal('driver').optional()}).strict()),updatedAt:z.string(),
}).strict();
const NativeProcessSchema=z.object({id:z.string(),sessionId:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),processGroup:z.literal(true).optional(),state:z.enum(['starting','running','closed']),pid:z.number().int().positive().optional()}).passthrough();
const TrafficCleanupSchema=z.object({id:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),workerId:z.string().regex(/^network_[a-f0-9]{32}$/),shared:z.literal(true).optional(),clientIp:z.ipv4().optional()}).strict().refine(value=>Boolean(value.shared)===Boolean(value.clientIp),'Shared traffic cleanup requires exactly one client IP');

async function nativeProcessClosed(store:Store,reference:string,sessionId:string,deviceId:string,ownerPid:number){
  const record=NativeProcessSchema.parse(await store.get('native-processes',reference));
  if(record.id!==reference||record.sessionId!==sessionId||record.deviceId!==deviceId||record.ownerPid!==ownerPid)throw new Error('Native process ownership differs');
  if(record.state==='closed')return true;
  if(!record.pid||!processExited(record.pid))return false;
  if(record.processGroup)try{process.kill(-record.pid,0);return false;}catch(error:any){if(error.code!=='ESRCH')throw error;}
  await store.put('native-processes',reference,{...record,state:'closed',closeProof:record.processGroup?'recorded PID and process group no longer exist':'recorded PID no longer exists',closedAt:new Date().toISOString()});
  return true;
}
async function recoverWda(store:Store,sessionId:string,deviceId:string,ownerPid:number,kind:'simulator'|'physical'){
  // `work` is the per-run xctestrun scratch directory the WDA bootstrap wrote
  // at startup. It participates in the cold-recovery proof below and MUST be
  // bound to this session's private runtime directory to prevent a tampered journal from
  // steering `iosSimulatorRunnerStopped` at arbitrary filesystem paths.
  const workRoot=iosWdaWorkRoot({store,sessionId});
  const record=z.object({id:z.string(),ownerPid:z.number(),deviceId:z.string(),kind:z.literal('wda'),state:z.enum(['starting','closed']),url:z.string().regex(/^http:\/\/127\.0\.0\.1:[1-9]\d{0,4}$/).optional(),token:z.string().regex(/^[a-f0-9-]{72}$/).optional(),processes:z.array(z.string()).optional(),remoteStopped:z.boolean().optional(),work:z.string().refine(value=>{const resolved=path.resolve(value);return path.dirname(resolved)===workRoot&&path.basename(resolved).startsWith('run-')&&!resolved.includes('\0');},'work must be inside this session private WDA runtime directory').optional()}).passthrough().parse(await store.get('native-drivers',sessionId));
  if(record.id!==sessionId||record.ownerPid!==ownerPid||record.deviceId!==deviceId)throw new Error('Native driver ownership differs');
  if(record.state==='closed')return true;
  if(!record.url||!record.token||!record.processes?.length)return false;
  // A lost shutdown response may outlive the already-ended simulator runner.
  // Require closed host resources, the exact saved token/port/launch destination,
  // and a complete native process inventory. Never infer this from PID loss alone.
  if(!record.remoteStopped&&kind==='simulator'&&typeof record.work==='string'){
    await verifyIosWdaWorkspace({store,sessionId},record.work);
    const processes=await Promise.all(record.processes.map(reference=>store.get<any>('native-processes',reference)));
    if(processes.every((p,index)=>p.id===record.processes![index]&&p.sessionId===sessionId&&p.deviceId===deviceId&&p.ownerPid===ownerPid&&p.state==='closed')){
      const runners=processes.filter(p=>p.role==='wda_runner'&&p.command==='xcodebuild');
      const args=runners.length===1?runners[0].args:undefined,runFile=path.join(record.work,'run.xctestrun');
      if(Array.isArray(args)&&args[args.indexOf('-destination')+1]===`platform=iOS Simulator,id=${deviceId}`&&args[args.indexOf('-xctestrun')+1]===runFile){
        const proof=await iosSimulatorRunnerStopped(deviceId,runFile,record.token,new URL(record.url).port);
        if(proof.stopped){record.remoteStopped=true;record.remoteStopProof=proof;await store.put('native-drivers',sessionId,record);}
      }
    }
  }
  // The per-run authenticated WDA endpoint is the only cold shutdown channel.
  // Never signal a PID read from disk, and never stop an unrelated runner by name.
  if(!record.remoteStopped){
    try{const response=await fetch(record.url+'/wda/shutdown',{headers:{'X-Vela-Token':record.token},signal:AbortSignal.timeout(2000)});if(!response.ok||(await response.text()).trim()!=='Shutting down')return false;}
    catch{return false;}
    record.remoteStopped=true;await store.put('native-drivers',sessionId,record);
  }
  const deadline=Date.now()+5000;
  while(true){
    const complete=await Promise.all(record.processes.map(reference=>nativeProcessClosed(store,reference,sessionId,deviceId,ownerPid)));
    if(complete.every(Boolean)){await store.put('native-drivers',sessionId,{id:sessionId,ownerPid,deviceId,kind:'wda',state:'closed',recovered:true,remoteStopProof:record.remoteStopProof??'authenticated-shutdown'});return true;}
    if(Date.now()>=deadline)return false;
    await new Promise(resolve=>setTimeout(resolve,100));
  }
}

export async function recoveryStatus(store:Store){
  const [devices,proxies]=await Promise.all([DeviceLock.pending(store),proxyRecoveryStatus(store)]);
  const networks=(await store.list<{id:string;ownerPid:number;ownerHost:string;deviceId?:string;state:string}>('network-workers')).filter(record=>record.state!=='closed').map(record=>({id:record.id,ownerPid:record.ownerPid,deviceId:record.deviceId,state:record.state,canRecover:record.ownerHost===hostname()&&processExited(record.ownerPid)}));
  return{devices,proxies,networks};
}

/** Reconcile independent workers without inventing a device lease. */
export async function recoverNetwork(store:Store,id:string){
 const pending=(await recoveryStatus(store)).networks.find(record=>record.id===id);
 if(!pending?.canRecover)throw new Error('No recoverable network worker with this identity');
 const released=await NetworkWorker.restoreAbandoned(store,id,pending.ownerPid,pending.deviceId);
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
    const unresolved:string[]=[];
    if(!session)unresolved.push('No complete session resource journal; device cleanup cannot be certified');
    else{
      if(session.leaseOnly!==true)unresolved.push('Allocator acquisition has no verified lease-only contract');
      const remaining:typeof session.resources=[],scope={store,deviceId:owner.deviceId,sessionId:session.id};
      let local:LocalDriverRecord|undefined;
      if(session.device.platform!=='ios')try{const parsed=LocalDriverRecord.safeParse(await store.get('native-drivers',session.id));if(parsed.success){local=parsed.data;if(local.id!==session.id||local.sessionId!==session.id||local.deviceId!==owner.deviceId||local.ownerPid!==owner.pid||local.backend!==session.device.platform)throw new Error('Local driver journal differs from the retained session');}}catch(error:any){if(error.code!=='ENOENT')throw error;}
      const blockedChildren=new Set(local&&(local.active.length||local.uncertain||local.background.length)?local.children.map(child=>child.name+' '+child.reference):[]);
      const completed=new Map<string,boolean>();
      const adb=transport?.adb.bind(transport)??(async(args:string[])=>runCommand(await adbPath(),['-s',owner.deviceId,...args]));
      const cleanResource=async(resource:{name:string;reference?:string;parent?:'driver'}):Promise<boolean>=>{
        if(resource.parent==='driver'&&!local)return false;
        const key=resource.name+' '+(resource.reference??'');if(completed.has(key))return completed.get(key)!;
        if(blockedChildren.has(key))return false;
        let cleaned=false;
        if(resource.name==='driver'){
          if(session!.device.platform==='ios'){try{cleaned=await recoverWda(store,session!.id,owner.deviceId,owner.pid,session!.device.kind);}catch(error:any){if(error.code!=='ENOENT')throw error;}}
          else if(local)cleaned=await LocalDriverOwnership.recover(store,session!.id,owner.deviceId,owner.pid,session!.device.platform,cleanResource);
        }
        if(resource.name==='native-process'&&resource.reference){try{cleaned=await nativeProcessClosed(store,resource.reference,session!.id,owner.deviceId,owner.pid);}catch(error:any){if(error.code!=='ENOENT')throw error;}}
        if(resource.reference&&resource.name==='android-forward:'+resource.reference&&session!.device.platform==='android')cleaned=await AndroidForwardOwner.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid,adb);
        if(resource.reference&&resource.name==='harmony-artifacts:'+resource.reference&&session!.device.platform==='harmony')cleaned=await HarmonyArtifactCapture.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid);
        if(resource.reference&&resource.name==='harmony-webview:'+resource.reference&&session!.device.platform==='harmony')cleaned=await HarmonyWebViews.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid);
        if(resource.reference&&resource.name==='android-capture:'+resource.reference&&session!.device.platform==='android')cleaned=await AndroidCaptureSession.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid,transport??new AndroidDriver(session!.device));
        if(resource.reference&&resource.name==='harmony-screen:'+resource.reference&&session!.device.platform==='harmony')cleaned=await HarmonyScreenSource.restoreAbandoned(owner.deviceId,resource.reference,scope,owner.pid);
        if(resource.name.startsWith('tunnel:')&&resource.reference)cleaned=await DeviceTunnel.restoreAbandoned(session!.device,resource.reference,scope,owner.pid,async args=>(await adb(args)).toString());
        if(resource.name==='network'&&resource.reference){
          try{const traffic=TrafficCleanupSchema.parse(await store.get('traffic-cleanup',resource.reference));cleaned=traffic.id===resource.reference&&traffic.deviceId===owner.deviceId&&traffic.ownerPid===owner.pid&&await NetworkWorker.restoreAbandoned(store,traffic.workerId,owner.pid,traffic.shared?undefined:owner.deviceId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
        }
        completed.set(key,cleaned);return cleaned;
      };
      // Parent Driver proof is evaluated after its exact registered children.
      for(const resource of [...session.resources].sort((a,b)=>Number(a.name==='driver')-Number(b.name==='driver'))){
        if(!await cleanResource(resource)){remaining.push(resource);unresolved.push(`${resource.name}: ${resource.name==='driver'&&local?(local.active.length?'native calls were still in flight':local.uncertain?'a native result remains unknown':local.background.length?'recording shutdown is unconfirmed':'a registered native child remains unconfirmed'):'cleanup completion is unconfirmed'}`);}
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
