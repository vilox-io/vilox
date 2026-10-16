import {mkdir,readFile,readdir,rename,unlink,writeFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {createServer} from 'node:net';
import {z} from 'zod';
import {DeviceLock,processExited} from './lease.js';
import type {DeviceOwnership} from './native-process.js';
import {bytesHash,id} from './identity.js';
import {ActionRejectedError} from './errors.js';

export class AndroidForwardOwnershipError extends ActionRejectedError {override readonly code='RECOVERY_REQUIRED';}

type Adb=(args:string[],timeout?:number)=>Promise<Buffer>;
const RecordSchema=z.object({
 version:z.literal(1),id:z.string().regex(/^forward_[a-f0-9]{16}$/),serial:z.string().min(1),transportSerial:z.string().min(1).optional(),
 pid:z.number().int().positive(),sessionId:z.string().optional(),remote:z.string().regex(/^localabstract:[A-Za-z0-9_.-]+$/),
 state:z.enum(['allocating','owned']),local:z.string().regex(/^tcp:[1-9][0-9]{0,4}$/),
}).strict();
type ForwardRecord=z.infer<typeof RecordSchema>;
const ScopedRecordSchema=RecordSchema.extend({sessionId:z.string(),state:z.enum(['allocating','owned','closed'])});

async function reservePort(){
 const server=createServer();
 await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});
 const address=server.address();if(!address||typeof address==='string')throw Error('Android forward port reservation failed');
 return{local:'tcp:'+address.port,close:()=>new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()))};
}

/** Durable ownership for AndroidDriver's helper/CDP forwards, separate from device effects. */
export class AndroidForwardOwner {
 private owned=new Map<string,ForwardRecord>();
 private readonly closedPorts=new Set<string>();
 private directory:string;
 constructor(private serial:string,private adb:Adb,root=path.join(process.env.VILOX_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vilox','device-locks'),'android-forwards'),private ownership?:DeviceOwnership,private transportSerial=serial){
  this.directory=path.join(root,bytesHash(Buffer.from(serial)));
 }
 setTransportSerial(serial:string){this.transportSerial=serial;}
 private file(record:ForwardRecord){return path.join(this.directory,record.id+'.json');}
 private async save(record:ForwardRecord){
  await mkdir(this.directory,{recursive:true,mode:0o700});
  const file=this.file(record),temporary=file+'.'+id('write')+'.tmp';
  await writeFile(temporary,JSON.stringify(record),{mode:0o600});await rename(temporary,file);
  if(this.ownership)await this.ownership.store.put('android-forward-resources',record.id,record);
 }
 private async records(){
  let names:string[];try{names=await readdir(this.directory);}catch(error:any){if(error.code==='ENOENT')return[];throw error;}
  return Promise.all(names.filter(name=>name.endsWith('.json')).map(async name=>{
   let record:ForwardRecord;
   try{record=RecordSchema.parse(JSON.parse(await readFile(path.join(this.directory,name),'utf8')));}catch{throw new AndroidForwardOwnershipError('Android forward ownership record is unavailable or invalid: '+path.join(this.directory,name));}
   if(record.serial!==this.serial||name!==record.id+'.json'||record.local&&Number(record.local.slice(4))>65535)throw new AndroidForwardOwnershipError('Android forward ownership record does not match its device or identity');
   return record;
  }));
 }
 private async exclusive<T>(fn:()=>Promise<T>){
  const lock=new DeviceLock({kind:'mutex'});await lock.acquire({file:(...parts)=>path.join(this.directory,...parts)},'android-forwards:'+this.serial);
  try{return await fn();}finally{await lock.release();}
 }
 private async remove(record:ForwardRecord){
  if(this.ownership){try{const scoped=ScopedRecordSchema.parse(await this.ownership.store.get('android-forward-resources',record.id));if(scoped.sessionId!==record.sessionId||scoped.serial!==record.serial||scoped.transportSerial!==record.transportSerial||scoped.pid!==record.pid||scoped.local!==record.local||scoped.remote!==record.remote)throw new AndroidForwardOwnershipError('Android forward session ownership changed');if(scoped.state==='closed'){this.owned.delete(record.id);this.closedPorts.add(record.local);return;}}catch(error:any){if(error.code!=='ENOENT')throw error;}}
  let saved:ForwardRecord|undefined;
  try{saved=RecordSchema.parse(JSON.parse(await readFile(this.file(record),'utf8')));}catch(error:any){if(error.code!=='ENOENT')throw error;}
  if(saved&&(saved.id!==record.id||saved.pid!==record.pid||saved.sessionId!==record.sessionId||saved.serial!==record.serial||saved.remote!==record.remote||saved.local!==record.local))throw new AndroidForwardOwnershipError('Android forward durable ownership changed; cleanup blocked');
  const rows=await this.inventory();
  if(rows.some(row=>row[0]===(record.transportSerial??record.serial)&&row[1]===record.local&&row[2]===record.remote)){
   if(!saved||saved.state==='allocating')throw new AndroidForwardOwnershipError('Android forward allocation is unconfirmed; ownership retained at '+this.file(record));
   await this.adb(['forward','--remove',record.local]);
   const after=await this.inventory();
   if(after.some(row=>row[0]===(record.transportSerial??record.serial)&&row[1]===record.local&&row[2]===record.remote))throw Error('Android forward removal is unconfirmed; ownership retained');
  }
  // An absent or replaced tuple is no longer ours. Never remove a replacement.
  if(saved)await unlink(this.file(record));
  if(this.ownership)await this.ownership.store.put('android-forward-resources',record.id,{...record,state:'closed'});
  this.owned.delete(record.id);this.closedPorts.add(record.local);
 }
 static async restoreAbandoned(serial:string,reference:string,ownership:DeviceOwnership,ownerPid:number,adb:Adb){
  if(!processExited(ownerPid))throw new AndroidForwardOwnershipError('Android forward owner is still live');
  const saved=ScopedRecordSchema.parse(await ownership.store.get('android-forward-resources',reference));
  if(saved.id!==reference||saved.sessionId!==ownership.sessionId||saved.serial!==serial||saved.serial!==ownership.deviceId||saved.pid!==ownerPid)throw new AndroidForwardOwnershipError('Android forward session ownership differs');
  if(saved.state==='closed')return true;
  const record=RecordSchema.parse(saved),owner=new AndroidForwardOwner(serial,adb,undefined,ownership);owner.owned.set(record.id,record);
  await owner.exclusive(()=>owner.remove(record));return true;
 }
 private async inventory(){
  const text=(await this.adb(['forward','--list'])).toString().trim();
  if(!text)return[];
  const locals=new Set<string>();
  return text.split(/\r?\n/).map(line=>{
   const row=line.trim().split(/\s+/);
   if(row.length!==3||!row[1]!.includes(':')||!row[2]!.includes(':')||row[1]!.startsWith('tcp:')&&(!/^tcp:[1-9][0-9]{0,4}$/.test(row[1]!)||Number(row[1]!.slice(4))>65535))throw new AndroidForwardOwnershipError('Android forward inventory is incomplete; ownership retained');
   const key=row[0]+' '+row[1];if(locals.has(key))throw new AndroidForwardOwnershipError('Android forward inventory is ambiguous; ownership retained');locals.add(key);
   return row;
  });
 }
 private async recover(){
  for(const record of await this.records()){
   if(record.sessionId&&record.sessionId!==this.ownership?.sessionId)continue;
   let dead=false;try{process.kill(record.pid,0);}catch(error:any){dead=error.code==='ESRCH';}
   if(!dead&&record.pid!==process.pid)continue;
   if(!dead&&record.state==='owned')continue;
   // Fixed, durable port identity permits an absence check even if the ADB
   // response was lost. A matching unacknowledged route is never guessed away.
   await this.remove(record);
  }
 }
 async allocate(remote:string,timeout?:number,excludedLocal?:string):Promise<Buffer>{
  if(!/^localabstract:[A-Za-z0-9_.-]+$/.test(remote))throw Error('Unsupported Android forward endpoint');
  return this.exclusive(async()=>{
   await this.recover();
   const reservation=await reservePort();let reserved=true;
   if(reservation.local===excludedLocal){await reservation.close();throw new AndroidForwardOwnershipError('Replacement forward must use a different port; no native allocation dispatched');}
   const record:ForwardRecord={version:1,id:id('forward'),serial:this.serial,...(this.transportSerial!==this.serial?{transportSerial:this.transportSerial}:{}),pid:process.pid,sessionId:this.ownership?.sessionId,remote,local:reservation.local,state:'allocating'};
   try{
    this.owned.set(record.id,record);await this.save(record);
    if(this.ownership){if(!this.ownership.retainResource)throw Error('Android forward requires an owning session');await this.ownership.retainResource('android-forward:'+record.id,()=>this.exclusive(()=>this.remove(record)),record.id);}
    await reservation.close();reserved=false;
    // ADB cannot replace another client's route if it wins the port race.
    await this.adb(['forward','--no-rebind',record.local,remote],timeout);
    record.state='owned';await this.save(record);
    if(!(await this.inventory()).some(row=>row[0]===this.transportSerial&&row[1]===record.local&&row[2]===remote))throw Error('Android forward creation was not confirmed by native inventory');
   }catch(error){
    if(this.owned.has(record.id))try{await this.remove(record);}catch(cleanup){throw new AndroidForwardOwnershipError('Android forward startup failed and cleanup is unconfirmed; ownership retained',{cause:new AggregateError([error,cleanup])});}
    throw error;
   }finally{if(reserved)await reservation.close();}
   return Buffer.from(record.local.slice(4));
  });
 }
 async release(local:string){
  const record=[...this.owned.values()].find(record=>record.local===local);if(!record){if(this.closedPorts.has(local))return;throw Error('Android forward is not owned by this driver');}
  await this.exclusive(async()=>{await this.remove(record);});
 }
 async close(){
  if(!this.owned.size)return;
  await this.exclusive(async()=>{for(const record of [...this.owned.values()])await this.remove(record);});
 }
}
