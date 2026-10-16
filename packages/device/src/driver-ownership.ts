import {z} from 'zod';
import {id,bytesHash} from './identity.js';
import {processExited,DeviceLock} from './lease.js';
import {ActionRejectedError,settingsIntentWasRejected,UnknownActionOutcomeError} from './errors.js';
import {RunControlStateSchema} from './run-control.js';
import type {Driver} from './driver.js';
import type {DeviceOwnership} from './native-process.js';
import type {DeviceLeaseStore} from './allocator.js';
import type {Recording,RecordingResult} from './recording.js';
import {FrameWaitTimeoutError,type DeviceFrameSource} from './frames.js';
import {AndroidChannelStateSchema} from './android-channel.js';

export const LocalDriverRecord=z.object({
 id:z.string(),sessionId:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),
 kind:z.literal('local-driver'),backend:z.enum(['android','harmony']),state:z.enum(['idle','closing','closed']),
 active:z.array(z.object({id:z.string(),method:z.string()}).strict()),uncertain:z.boolean(),
 children:z.array(z.object({name:z.string(),reference:z.string()}).strict()),background:z.array(z.string()),
 androidChannel:AndroidChannelStateSchema.optional(),
 remoteInputUnknown:z.boolean().optional(),
 helperRemovalProof:z.string().uuid().optional(),
}).strict().superRefine((record,context)=>{
 const channel=record.androidChannel;
 if(record.remoteInputUnknown&&(record.backend!=='harmony'||!record.uncertain||record.state==='closed'))context.addIssue({code:'custom',message:'Unknown Harmony input cannot be certified closed'});
 if(record.helperRemovalProof&&(record.backend!=='harmony'||record.remoteInputUnknown||record.active.length||record.background.length))context.addIssue({code:'custom',message:'Helper removal cannot certify unknown or active native inputs'});
 if(channel&&(record.backend!=='android'||channel.deviceId!==record.deviceId||channel.sessionId!==record.sessionId||channel.ownerPid!==record.ownerPid))context.addIssue({code:'custom',message:'Android channel ownership differs from the driver'});
});
export type LocalDriverRecord=z.infer<typeof LocalDriverRecord>;
export function localDriverRecoveryBlocked(record:LocalDriverRecord){
 const channel=record.androidChannel;
 return Boolean(record.remoteInputUnknown||record.active.length||record.uncertain||record.background.length||channel&&(channel.pending||['allocating','unconfirmed','reconciling'].includes(channel.phase)||channel.reconciliations.some(item=>item.status==='started'||item.candidateCleanupPending)));
}

/** The default driver's ledger is a parent of its existing session resources. */
export class LocalDriverOwnership {
 private readonly record:LocalDriverRecord;
 private initialized?:Promise<void>;
 private persistence=Promise.resolve();
 private readonly work=new Set<Promise<unknown>>();
 private closing?:Promise<void>;
 readonly scope:DeviceOwnership;
 constructor(private readonly ownership:DeviceOwnership,backend:'android'|'harmony'){
  this.record={id:ownership.sessionId,sessionId:ownership.sessionId,deviceId:ownership.deviceId,ownerPid:process.pid,kind:'local-driver',backend,state:'idle',active:[],uncertain:false,children:[],background:[]};
  this.scope={...ownership,recordAndroidChannel:async state=>{
   const parsed=AndroidChannelStateSchema.parse(state);
   if(backend!=='android'||parsed.deviceId!==ownership.deviceId||parsed.sessionId!==ownership.sessionId||parsed.ownerPid!==process.pid)throw new Error('Android channel ownership differs from the native driver');
   this.record.androidChannel=structuredClone(parsed);await this.initialize();await this.save();
  },retainProcess:async(reference,cleanup)=>{await this.child('native-process',reference);await ownership.retainProcess?.(reference,cleanup);},retainResource:async(name,cleanup,reference)=>{await this.child(name,reference);await ownership.retainResource?.(name,cleanup,reference,'driver');}};
 }
 private save(){const saving=this.persistence.then(()=>this.ownership.store.put('native-drivers',this.record.id,this.record));this.persistence=saving.catch(()=>{});return saving;}
 initialize(){if(!this.initialized){const pending=this.save();this.initialized=pending;void pending.catch(()=>{if(this.initialized===pending)this.initialized=undefined;});}return this.initialized;}
 private async child(name:string,reference:string){await this.initialize();if(!this.record.children.some(child=>child.name===name&&child.reference===reference))this.record.children.push({name,reference});await this.save();}
 private async operation<T>(method:string,operation:()=>Promise<T>){
  await this.initialize();if(this.record.state!=='idle'&&!((method==='recording.stop'||method==='frame.close'||method==='reconcileConnection'||method==='reconnectWireless'||method==='runHistory')&&this.record.state==='closing'))throw new ActionRejectedError('Native driver is closing or closed');
  const active={id:id('native_call'),method};this.record.active.push(active);await this.save();
  try{return await operation();}
  catch(error){
   if(this.record.backend==='harmony'&&(error instanceof UnknownActionOutcomeError||['act','launch','system','terminate','webview'].includes(method)&&!(error instanceof ActionRejectedError)))this.record.remoteInputUnknown=true;
   // act uses NativeActionScope: a rejection after an earlier dispatch is already
   // converted to UnknownActionOutcomeError. Never clear previous uncertainty.
   const rejected=error instanceof ActionRejectedError&&(method==='act'||method==='shell'&&error.code==='NATIVE_COMMAND_REJECTED'||error.code==='HELPER_REQUEST_NOT_SENT'&&['observe','prepare','preparationIdentity','attach'].includes(method));
   if(!rejected&&method!=='reconcileConnection'&&!(method==='frame.next'&&error instanceof FrameWaitTimeoutError))this.record.uncertain=true;throw error;
  }
  finally{this.record.active=this.record.active.filter(call=>call.id!==active.id);await this.save();}
 }
 private run<T>(method:string,operation:()=>Promise<T>){const work=this.operation(method,operation);this.work.add(work);void work.then(()=>this.work.delete(work),()=>this.work.delete(work));return work;}
 private close(driver:Driver){
  if(this.closing)return this.closing;if(this.record.state==='closed')return this.save();
  const closing=(async()=>{
   await this.initialize();await this.assertRemoteInputClosed();this.record.state='closing';await this.save();while(this.work.size)await Promise.allSettled([...this.work]);await this.assertRemoteInputClosed();
   await driver.close?.();while(this.work.size)await Promise.allSettled([...this.work]);if(this.record.background.length)throw new Error('Native driver still owns an unfinished recording');
   this.record.active=[];this.record.uncertain=false;this.record.state='closed';await this.save();
  })();this.closing=closing;void closing.then(()=>{this.closing=undefined;},()=>{this.closing=undefined;});return closing;
 }
 private async assertRemoteInputClosed(){
  if(this.record.backend!=='harmony')return;
  const saved=LocalDriverRecord.parse(await this.ownership.store.get('native-drivers',this.record.id));
  if(saved.ownerPid!==this.record.ownerPid||saved.deviceId!==this.record.deviceId||saved.sessionId!==this.record.sessionId)throw Error('Original Harmony driver ownership changed');
  if(this.record.remoteInputUnknown||saved.remoteInputUnknown)throw new Error('Harmony remote input outcome remains unknown; original lease and channel retained. Inspect its original request; process exit or file cleanup is not native completion proof.');
 }
 bind(driver:Driver):Driver{
  return new Proxy(driver,{get:(target,key)=>{
   if(key==='initializeOwnership')return()=>this.initialize();
   if(key==='connectionState'&&target.connectionState)return()=>target.connectionState!();
   if(key==='runStatus'&&target.runStatus)return()=>target.runStatus!();
   if(key==='close')return()=>this.close(target);
   if(key==='platformTransport'&&target.platformTransport){const port=target.platformTransport;return{platform:port.platform,adb:(args:string[],timeout?:number)=>this.run('adb',()=>port.adb(args,timeout)),shell:(args:string[],timeout?:number)=>this.run('shell',()=>port.shell(args,timeout))};}
   const value=Reflect.get(target,key);
   if(key==='openFrameSource'&&typeof value==='function')return()=>this.run('openFrameSource',async()=>{
    const source:DeviceFrameSource=await Reflect.apply(value,target,[]);
    return{
     deviceId:source.deviceId,source:source.source,mode:source.mode,latest:()=>source.latest(),
     next:request=>this.run('frame.next',()=>source.next(request)),
     ...(source.captureFresh?{captureFresh:(request?:Parameters<NonNullable<DeviceFrameSource['captureFresh']>>[0])=>this.run('frame.captureFresh',()=>source.captureFresh!(request))}:{}),
     ...(source.droppedFrames?{droppedFrames:()=>source.droppedFrames!()}:{}),
     ...(source.quality?{quality:()=>source.quality!()}:{}),
     close:()=>this.record.state==='closed'?Promise.resolve():this.run('frame.close',()=>source.close()),
    } satisfies DeviceFrameSource;
   });
   if(key==='createRecording'&&typeof value==='function')return(...args:unknown[])=>{
    const recording:Recording=Reflect.apply(value,target,args),reference=id('recording');let stopped:RecordingResult|undefined;
    return{start:()=>this.run('recording.start',async()=>{this.record.background.push(reference);await this.save();await recording.start();}),quiesce:()=>recording.quiesce(),stop:()=>stopped&&this.record.state==='closed'&&!this.record.background.includes(reference)?Promise.resolve(stopped):this.run('recording.stop',async()=>{const result=stopped??=await recording.stop(),previous=this.record.background;this.record.background=previous.filter(item=>item!==reference);try{await this.save();}catch(error){this.record.background=previous;throw error;}return result;})} satisfies Recording;
   };
   return typeof value==='function'?(...args:unknown[])=>this.run(String(key),async()=>Reflect.apply(value,target,args)):value;
  }});
 }
 /** A departed owner and completed children cannot turn an unknown native call into proof. */
 static async certifyRejectedSettingsCommand(store:DeviceLeaseStore,input:unknown){
  const binding={protocol:z.literal(1),command:z.literal('control'),requestId:z.string().min(1),nativeBootId:z.string().min(1),sessionId:z.string().min(1),leaseEpoch:z.number().int().positive()};
  const reply=z.object({protocol:z.literal(1),requestId:z.string().min(1),ok:z.literal(true),instance:z.string().min(1),busy:z.literal(false),run:RunControlStateSchema}).passthrough();
  const proof=z.object({sessionId:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),recordHash:z.string().regex(/^[a-f0-9]{64}$/),args:z.array(z.string()),exit:z.object({exitCode:z.literal(1),signal:z.null(),killed:z.literal(false),stderr:z.string()}).strict(),end:z.object({request:z.object({...binding,operation:z.literal('external.end'),externalId:z.string().uuid()}).strict(),reply}),release:z.object({request:z.object({...binding,operation:z.literal('release')}).strict(),reply})}).strict().parse(input);
  if(!settingsIntentWasRejected(proof.args,proof.exit))throw Error('Only a definitive, side-effect-free Android settings Intent rejection can be certified');
  return DeviceLock.recoverResources(store,proof.deviceId,async owner=>{
   if(owner.pid!==proof.ownerPid||owner.sessionId!==proof.sessionId)throw Error('Rejected command belongs to another retained owner');
   const before=await store.get('native-drivers',proof.sessionId),record=LocalDriverRecord.parse(before),run=await store.get<any>('run-status',proof.sessionId);
   if(bytesHash(Buffer.from(JSON.stringify(before)))!==proof.recordHash||record.ownerPid!==proof.ownerPid||record.deviceId!==proof.deviceId||record.backend!=='android'||record.state!=='closing'||!record.uncertain||record.active.length||record.background.length||!record.androidChannel||record.androidChannel.phase!=='ready'||record.androidChannel.pending||record.androidChannel.unknownRequests.length||record.androidChannel.reconciliations.some(r=>r.status==='started'||r.candidateCleanupPending))throw Error('Retained driver has unresolved work outside this known rejection');
   const {deviceId:runDevice,observedAt:_observedAt,...nativeRun}=run;RunControlStateSchema.parse(nativeRun);if(runDevice!==record.deviceId||run.sessionId!==record.sessionId)throw Error('Saved Run binding belongs to another device session');
   const end=proof.end,release=proof.release;
   for(const pair of [end,release])if(pair.request.requestId!==pair.reply.requestId||pair.reply.instance!==record.androidChannel.helper?.instance||pair.request.nativeBootId!==run.nativeBootId||pair.reply.run.nativeBootId!==run.nativeBootId||pair.request.sessionId!==record.sessionId||pair.request.leaseEpoch!==run.leaseEpoch||pair.reply.run.leaseEpoch!==run.leaseEpoch||!pair.reply.run.nativeQuiescent)throw Error('Original native command settlement identity is unproved');
   if(end.reply.run.sessionId!==record.sessionId||release.reply.run.sessionId!==''||release.reply.run.taskPhase!=='closed'||end.request.requestId===release.request.requestId)throw Error('Original native Run release is unproved');
   const after={...record,uncertain:false};await store.put('native-driver-command-rejections',record.id,{id:record.id,before,recordHash:proof.recordHash,proof,afterHash:bytesHash(Buffer.from(JSON.stringify(after))),certifiedAt:new Date().toISOString()},true);await store.put('native-drivers',record.id,after);
   return{sessionId:record.sessionId,deviceId:record.deviceId,disposition:'rejected_before_activity_start',nativeReleaseConfirmed:true,deviceLeaseReleased:false};
  });
 }
 static async recover(store:DeviceLeaseStore,sessionId:string,deviceId:string,ownerPid:number,backend:'android'|'harmony',cleanChild:(child:{name:string;reference:string})=>Promise<boolean>){
  if(!processExited(ownerPid))throw new Error('Local driver owner is still live');
  const record=LocalDriverRecord.parse(await store.get('native-drivers',sessionId));
  if(record.id!==sessionId||record.sessionId!==sessionId||record.deviceId!==deviceId||record.ownerPid!==ownerPid||record.backend!==backend)throw new Error('Local driver ownership differs');
  if(record.state==='closed')return true;
  if(localDriverRecoveryBlocked(record))return false;
  // Legacy records cannot acquire a new identity from a replacement Helper.
  // New unresolved write/recovery intents remain fenced even after owner exit.
  if(record.androidChannel){
   const channel=record.androidChannel;
   if(channel.deviceId!==deviceId||channel.sessionId!==sessionId||channel.ownerPid!==ownerPid)throw new Error('Android channel recovery ownership differs');
  }
  for(const child of record.children)if(!await cleanChild(child))return false;
  await store.put('native-drivers',sessionId,{...record,state:'closed'});return true;
 }
}
