import {constants} from 'node:fs';
import {mkdir,open,readdir,rename,lstat} from 'node:fs/promises';
import {createHash,randomUUID} from 'node:crypto';
import os from 'node:os';
import path from 'node:path';
import {z} from 'zod';
import {ActionRejectedError} from './errors.js';
import {AppFileMutationBinding,strictAppFileJson,type AppFileMutationOwner} from './app-file-mutations.js';
import {AppFilePushRequest,AppFilePushOutcome,AppFilePushResult,type AppFilePushOptions} from './app-file-upload-contract.js';
import {AppFileTransferId} from './app-file-pull-contract.js';

const at=()=>new Date().toISOString(),digest=(value:string)=>createHash('sha256').update(value).digest('hex');
function requestHash(request:AppFilePushOptions){return digest(JSON.stringify(AppFilePushRequest.parse(request)));}
function validateNativeAppFilePush(value:unknown,request:AppFilePushOptions){
 const result=AppFilePushResult.parse(value);if(result.transferId!==request.transferId.slice(9)||result.path!==request.path||result.mode!==request.mode||result.publication!==request.publication||result.bytes!==request.bytes||result.sha256!==request.sha256||!['stdin:'+request.sourceId,'tcp:'+request.sourceId].includes(result.sourceIdentity)||result.namespaceAtomic!==(request.publication==='atomic')||result.journalName!=='.vela-push-'+request.transferId.slice(9)+'.json')throw new AppFilePushLedgerError('Push result does not match its admitted source/destination');return result;
}
const owner={ownerToken:z.string().regex(/^[a-f0-9]{32}$/),hostPid:z.number().int().positive()};
const Record=z.discriminatedUnion('state',[AppFilePushOutcome.options[0].extend(owner),AppFilePushOutcome.options[1].extend(owner),AppFilePushOutcome.options[2].extend(owner),AppFilePushOutcome.options[3].extend(owner)]);
type Stored=z.infer<typeof Record>;
export class AppFilePushLedgerError extends Error {}
export class AppFilePushPendingError extends ActionRejectedError {}
export {AppFilePushOutcome} from './app-file-upload-contract.js';
function publicOutcome(record:Stored):AppFilePushOutcome {const {ownerToken,hostPid,...result}=record;return AppFilePushOutcome.parse(result);}

export function validateAppFilePushOutcome(value:unknown,scope:Pick<AppFileMutationOwner,'deviceId'|'appId'|'platform'>,request?:AppFilePushOptions):AppFilePushOutcome {
 const result=AppFilePushOutcome.parse(value);
 if(result.binding.deviceId!==scope.deviceId||result.binding.appId!==scope.appId||result.binding.platform!==scope.platform||result.requestHash!==requestHash(result.request)||request&&requestHash(request)!==result.requestHash)throw new AppFilePushLedgerError('Public upload outcome does not belong to its admitted App/device/request');
 if(result.state!=='intent'&&Date.parse(result.endedAt)<Date.parse(result.startedAt)||result.acknowledgedAt&&Date.parse(result.acknowledgedAt)<Date.parse(result.startedAt)||result.acknowledgedAt&&!['intent','unknown'].includes(result.state))throw new AppFilePushLedgerError('Public upload outcome timestamps/acknowledgment are inconsistent');
 if(result.artifactsRemovedAt&&(Date.parse(result.artifactsRemovedAt)<Date.parse(result.acknowledgedAt??(result.state==='intent'?result.startedAt:result.endedAt))||['intent','unknown'].includes(result.state)&&!result.acknowledgedAt))throw new AppFilePushLedgerError('Upload artifacts were removed before settlement or acknowledgment');
 if(result.state==='completed'){validateNativeAppFilePush(result.result,result.request);if(result.result.parentIdentity!==result.parentIdentity)throw new AppFilePushLedgerError('Upload completion parent changed');}
 return result;
}

/** Used only under the selected device's exclusive machine lease. Its data
 * outlives drivers, sessions and UI recovery. It never dispatches or replays.
 * Unfinished intent is unresolved even if the former host PID no longer exists.
 */
export class AppFilePushLedger {
 readonly directory:string;
 private tail:Promise<unknown>=Promise.resolve();
 constructor(readonly scope:Pick<AppFileMutationOwner,'deviceId'|'appId'|'platform'>,root=process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks')){
  this.directory=path.join(root,'file-pushes',digest(JSON.stringify([scope.platform,scope.deviceId,scope.appId])));
 }
 private serial<T>(run:()=>Promise<T>){const next=this.tail.catch(()=>{}).then(run);this.tail=next;return next;}
 private file(id:string){return path.join(this.directory,AppFileTransferId.parse(id)+'.json');}
 private async admitDirectory(){
  const created=await mkdir(this.directory,{recursive:true,mode:0o700});
  const info=await lstat(this.directory);
  if(!info.isDirectory()||info.isSymbolicLink()||info.uid!==process.getuid?.()||(info.mode&0o077)!==0)
   throw new AppFilePushLedgerError('Upload ledger directory is not private and owned');
  if(created){
   const stop=path.dirname(created);let current=path.dirname(this.directory);
   for(;;){const handle=await open(current,'r');try{await handle.sync();}finally{await handle.close();}if(current===stop)break;current=path.dirname(current);}
  }
 }
 private validate(record:Stored){
  validateAppFilePushOutcome(publicOutcome(record),this.scope);
  const {binding}=record;
  if(binding.deviceId!==this.scope.deviceId||binding.appId!==this.scope.appId||binding.platform!==this.scope.platform||record.requestHash!==requestHash(record.request))throw new AppFilePushLedgerError('Upload ledger scope/request changed');
  if(record.state==='completed'){validateNativeAppFilePush(record.result,record.request);if(record.result.parentIdentity!==record.parentIdentity)throw new AppFilePushLedgerError('Upload completion parent changed');}
  if(record.state!=='intent'&&Date.parse(record.endedAt)<Date.parse(record.startedAt)||record.acknowledgedAt&&Date.parse(record.acknowledgedAt)<Date.parse(record.startedAt))throw new AppFilePushLedgerError('Upload ledger timestamps are inconsistent');
  if(record.acknowledgedAt&&!['intent','unknown'].includes(record.state))throw new AppFilePushLedgerError('Only an unresolved outcome can be acknowledged');
  return record;
 }
 private async read(id:string):Promise<Stored|undefined>{
  let handle;
  try{handle=await open(this.file(id),constants.O_RDONLY|constants.O_NOFOLLOW|constants.O_NONBLOCK);}
  catch(error:any){if(error.code==='ENOENT')return;throw new AppFilePushLedgerError('Upload ledger receipt cannot be opened; retain uncertainty');}
  try{
   const info=await handle.stat(),named=await lstat(this.file(id));
   if(!info.isFile()||info.nlink!==1||info.uid!==process.getuid?.()||(info.mode&0o077)!==0||info.size>65536||info.dev!==named.dev||info.ino!==named.ino||named.isSymbolicLink())throw Error('invalid receipt identity');
   const buffer=Buffer.alloc(65537);let size=0;
   while(size<buffer.length){const {bytesRead}=await handle.read(buffer,size,buffer.length-size,size);if(!bytesRead)break;size+=bytesRead;}
   if(size>65536)throw Error('receipt bound');const data=buffer.subarray(0,size);
   const record=this.validate(Record.parse(strictAppFileJson(new TextDecoder('utf-8',{fatal:true}).decode(data))));
   if(record.request.transferId!==id)throw Error('receipt filename mismatch');
   return record;
  }catch{throw new AppFilePushLedgerError('Upload ledger receipt is invalid; inspect without replay');}
  finally{await handle.close();}
 }
 private async all(){
  await this.admitDirectory();const names=await readdir(this.directory);
  if(names.length>5000||names.some(name=>!/^transfer_[a-f0-9]{32}\.json$/.test(name)))throw new AppFilePushLedgerError('Upload ledger inventory is invalid or interrupted; inspect retained artifacts');
  const records:Stored[]=[];
  for(const name of names){const record=await this.read(name.slice(0,-5));if(!record)throw new AppFilePushLedgerError('Upload receipt disappeared');records.push(record);}
  return records;
 }
 private async syncDirectory(){const handle=await open(this.directory,'r');try{await handle.sync();}finally{await handle.close();}}
 private async save(record:Stored,create=false){
  this.validate(Record.parse(record));await this.admitDirectory();
  const target=this.file(record.request.transferId),temporary=create?target:target+'.'+randomUUID()+'.tmp';
  const handle=await open(temporary,'wx',0o600);
  // A failed write/sync keeps its artifact. Do not turn an incomplete intent
  // into permission to dispatch or discard a terminal receipt's uncertainty.
  try{await handle.writeFile(JSON.stringify(record));await handle.sync();}finally{await handle.close();}
  if(!create)await rename(temporary,target);
  await this.syncDirectory();
 }
 async begin(input:AppFilePushOptions,owner:AppFileMutationOwner,parentIdentity:string){return this.serial(async()=>{
  const request=AppFilePushRequest.parse(input),binding=AppFileMutationBinding.parse(owner);await this.admitDirectory();
  const existing=await this.read(request.transferId);
  if(existing){if(existing.requestHash!==requestHash(request))throw new AppFilePushPendingError('Upload ID cannot be reused with changed input');return{created:false as const,outcome:publicOutcome(existing)};}
  if((await this.all()).some(record=>!record.acknowledgedAt&&['intent','unknown'].includes(record.state)))throw new AppFilePushPendingError('Unresolved file upload must be inspected and explicitly acknowledged before a new upload');
  const record:Stored={version:1,state:'intent',request,requestHash:requestHash(request),binding,parentIdentity,ownerToken:randomUUID().replaceAll('-',''),hostPid:process.pid,startedAt:at()};
  try{await this.save(record,true);}catch(error){throw new AppFilePushLedgerError('Upload intent persistence failed; no launch is authorized: '+String(error));}
  return{created:true as const,ownerToken:record.ownerToken,outcome:publicOutcome(record)};
 });}
 existing(input:AppFilePushOptions){return this.serial(async()=>{
  const request=AppFilePushRequest.parse(input);await this.admitDirectory();const value=await this.read(request.transferId);
  if(value&&value.requestHash!==requestHash(request))throw new AppFilePushPendingError('Upload ID cannot be reused with changed input');
  return value?publicOutcome(value):undefined;
 });}
 private async finish(id:string,token:string,terminal:{state:'completed';result:z.infer<typeof AppFilePushResult>}|{state:'rejected';nativeCode:string}|{state:'unknown';reason:string}){return this.serial(async()=>{
  const previous=await this.read(id);
  if(!previous||previous.ownerToken!==token||previous.hostPid!==process.pid||previous.state!=='intent'||previous.acknowledgedAt)throw new AppFilePushLedgerError('Upload outcome ownership changed; retain uncertainty');
  const record=this.validate(Record.parse({...previous,...terminal,endedAt:at()}));await this.save(record);return publicOutcome(record);
 });}
 complete(id:string,token:string,result:z.infer<typeof AppFilePushResult>){return this.finish(id,token,{state:'completed',result});}
 reject(id:string,token:string,nativeCode:string){return this.finish(id,token,{state:'rejected',nativeCode});}
 unknown(id:string,token:string,reason:string){return this.finish(id,token,{state:'unknown',reason:reason.slice(0,2048)});}
 pending(){return this.serial(async()=>(await this.all()).filter(record=>!record.acknowledgedAt&&['intent','unknown'].includes(record.state)).map(publicOutcome));}
 outcome(id:string){return this.serial(async()=>{await this.admitDirectory();const record=await this.read(id);return record?publicOutcome(record):undefined;});}
 artifactsRemoved(id:string,expected:AppFilePushOutcome){return this.serial(async()=>{const previous=await this.read(id);if(!previous||JSON.stringify(publicOutcome(previous))!==JSON.stringify(expected))throw new AppFilePushLedgerError('Upload changed during cleanup');if(previous.artifactsRemovedAt)return publicOutcome(previous);if(['intent','unknown'].includes(previous.state)&&!previous.acknowledgedAt)throw new AppFilePushPendingError('Unresolved upload requires explicit acknowledgment before cleanup');const record={...previous,artifactsRemovedAt:at()};await this.save(record);return publicOutcome(record);});}
 async acknowledge(id:string,acceptUnknown:true,confirmResourceQuiescence:(owner:AppFileMutationOwner)=>Promise<void>){return this.serial(async()=>{
  if(acceptUnknown!==true)throw new AppFilePushPendingError('Acknowledgment requires explicit acceptUnknown:true');
  const previous=await this.read(id);
  if(!previous||!['intent','unknown'].includes(previous.state))throw new AppFilePushPendingError('No unresolved file upload exists for this ID');
  if(previous.acknowledgedAt)return publicOutcome(previous);
  // This callback must confirm the recorded resource's drain/revocation, not
  // merely an empty current driver's process set or the old host PID's absence.
  await confirmResourceQuiescence(structuredClone(previous.binding));
  const current=await this.read(id);
  if(!current||JSON.stringify(current)!==JSON.stringify(previous))throw new AppFilePushLedgerError('Upload receipt changed during quiescence confirmation');
  const record={...previous,acknowledgedAt:at()};await this.save(record);return publicOutcome(record);
 });}
}
