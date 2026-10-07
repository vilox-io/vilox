import {mkdir,readFile,readdir,rename,unlink,writeFile} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {z} from 'zod';
import {DeviceLock} from './lease.js';
import {bytesHash,id} from './identity.js';
import {ActionRejectedError} from './errors.js';

export class AndroidForwardOwnershipError extends ActionRejectedError {}

type Adb=(args:string[],timeout?:number)=>Promise<Buffer>;
const RecordSchema=z.object({
 version:z.literal(1),id:z.string().regex(/^forward_[a-f0-9]{16}$/),serial:z.string().min(1),
 pid:z.number().int().positive(),remote:z.string().regex(/^localabstract:[A-Za-z0-9_.-]+$/),
 state:z.enum(['allocating','owned']),local:z.string().regex(/^tcp:[1-9][0-9]{0,4}$/).optional(),
}).strict().refine(value=>value.state!=='owned'||value.local!==undefined);
type ForwardRecord=z.infer<typeof RecordSchema>;

/** Durable ownership for AndroidDriver's helper/CDP forwards, separate from device effects. */
export class AndroidForwardOwner {
 private owned=new Map<string,ForwardRecord>();
 private directory:string;
 constructor(private serial:string,private adb:Adb,root=path.join(process.env.VELA_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),'android-forwards')){
  this.directory=path.join(root,bytesHash(Buffer.from(serial)));
 }
 private file(record:ForwardRecord){return path.join(this.directory,record.id+'.json');}
 private async save(record:ForwardRecord){
  await mkdir(this.directory,{recursive:true,mode:0o700});
  const file=this.file(record),temporary=file+'.'+id('write')+'.tmp';
  await writeFile(temporary,JSON.stringify(record),{mode:0o600});await rename(temporary,file);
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
  if(!record.local)throw new AndroidForwardOwnershipError('Android forward allocation result is unknown; inspect durable ownership and adb forward --list before explicit recovery');
  const saved=RecordSchema.parse(JSON.parse(await readFile(this.file(record),'utf8')));
  if(saved.id!==record.id||saved.pid!==record.pid||saved.serial!==record.serial||saved.remote!==record.remote||saved.local!==undefined&&saved.local!==record.local)throw new AndroidForwardOwnershipError('Android forward durable ownership changed; cleanup blocked');
  const rows=(await this.adb(['forward','--list'])).toString().split('\n').map(line=>line.trim().split(/\s+/));
  if(rows.some(row=>row[0]===this.serial&&row[1]===record.local&&row[2]===record.remote)){
   await this.adb(['forward','--remove',record.local]);
   const after=(await this.adb(['forward','--list'])).toString().split('\n').map(line=>line.trim().split(/\s+/));
   if(after.some(row=>row[0]===this.serial&&row[1]===record.local&&row[2]===record.remote))throw Error('Android forward removal is unconfirmed; ownership retained');
  }
  // An absent or replaced tuple is no longer ours. Never remove a replacement.
  await unlink(this.file(record));this.owned.delete(record.id);
 }
 private async recover(){
  for(const record of await this.records()){
   let dead=false;try{process.kill(record.pid,0);}catch(error:any){dead=error.code==='ESRCH';}
   if(!dead){if(record.pid===process.pid&&record.state==='allocating')throw new AndroidForwardOwnershipError('This Android forward owner has an unconfirmed allocation; explicit recovery is required');continue;}
   if(record.state==='allocating')throw new AndroidForwardOwnershipError('Exited Android forward owner has an unconfirmed allocation; inspect '+this.file(record)+' and adb forward --list before explicit recovery');
   await this.remove(record);
  }
 }
 async allocate(remote:string,timeout?:number):Promise<Buffer>{
  if(!/^localabstract:[A-Za-z0-9_.-]+$/.test(remote))throw Error('Unsupported Android forward endpoint');
  return this.exclusive(async()=>{
   await this.recover();
   const record:ForwardRecord={version:1,id:id('forward'),serial:this.serial,pid:process.pid,remote,state:'allocating'};
   await this.save(record);
   this.owned.set(record.id,record);
   // Persist intent before ADB. A crash before recording its chosen port must
   // block recovery, rather than guess which mapping a different client owns.
   let output:Buffer,port:string;
   try{
    output=await this.adb(['forward','tcp:0',remote],timeout);port=output.toString().trim();
    if(!/^[1-9][0-9]{0,4}$/.test(port)||Number(port)>65535)throw Error('Invalid Android forward port; durable allocation remains unconfirmed');
   }catch(error){
    // This record is ours: recover() ran under the same exclusive lock, so a live
    // process can have no legitimate in-flight allocation here. A transient adb
    // failure left no durable port, so drop the unconfirmed record instead of
    // letting it wedge every future allocate() at recover()'s allocating guard.
    // The dead-owner case is untouched — it is a different pid, blocked at :62.
    this.owned.delete(record.id);
    await unlink(this.file(record)).catch(()=>{});
    throw error;
   }
   record.local='tcp:'+port;record.state='owned';
   try{await this.save(record);}catch(error){
    try{await this.remove(record);}catch(cleanup){throw new AggregateError([error,cleanup],'Android forward persistence failed and cleanup is unconfirmed');}
    throw error;
   }
   return output;
  });
 }
 async release(local:string){
  const record=[...this.owned.values()].find(record=>record.local===local);if(!record)throw Error('Android forward is not owned by this driver');
  await this.exclusive(async()=>{await this.remove(record);});
 }
 async close(){
  if(!this.owned.size)return;
  await this.exclusive(async()=>{for(const record of [...this.owned.values()])await this.remove(record);});
 }
}
