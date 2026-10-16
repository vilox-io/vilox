import {mkdir,open,readFile,readdir,unlink,rename,link} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {z} from 'zod';
import {DeviceBusyError,DeviceRecoveryRequiredError} from './errors.js';
import {bytesHash,id} from './identity.js';
export interface LeaseWorkspace {file(...parts:string[]):string}

const OwnerSchema=z.object({token:z.string().regex(/^lock_[a-f0-9]{16}$/),pid:z.number().int().positive(),deviceId:z.string().min(1),workspace:z.string().min(1),sessionId:z.string().regex(/^session_[a-f0-9]{16}$/).optional()}).strict();
export type DeviceLockOwner=z.infer<typeof OwnerSchema>;
const lockRoot=()=>process.env.VILOX_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vilox','device-locks');
export function processExited(pid:number){try{process.kill(pid,0);return false;}catch(error:any){return error.code==='ESRCH';}}

// Shared by the device runtime and test host. All callers use the same machine-wide lease.
export class DeviceLock {
  private token=id('lock');private filename='';private localOwned=false;private global?:DeviceLock;private releasing?:Promise<void>;
  constructor(private options:{kind?:'device'|'mutex';globalOnly?:boolean}={}){}
  async acquire(store:LeaseWorkspace,deviceId:string,sessionId?:string){
    if(this.filename||this.localOwned||this.global)throw new Error('Device lease is already acquired by this handle');
    try{
      if(!this.options.globalOnly&&this.options.kind!=='mutex'){this.global=new DeviceLock({...this.options,globalOnly:true});await this.global.acquire(store,deviceId,sessionId);}
      await this.acquireFile(store,deviceId,sessionId);
    }catch(error){
      try{await this.releaseOwned();}catch(cleanup){throw new AggregateError([error,cleanup],`Device lease acquisition failed and owned cleanup is unconfirmed: ${String(cleanup)}`);}
      throw error;
    }
  }
  private async acquireFile(store:LeaseWorkspace,deviceId:string,sessionId?:string){
    this.filename=this.options.globalOnly||this.options.kind==='mutex'?path.join(lockRoot(),bytesHash(Buffer.from(deviceId))+'.json'):store.file('locks',bytesHash(Buffer.from(deviceId))+'.json');
    await mkdir(path.dirname(this.filename),{recursive:true,mode:0o700});
    try{
      // Publish only a complete, synced identity. A worker exiting between
      // create and write must not leave an unreadable machine-wide lease.
      const temporary=this.filename+'.'+this.token+'.acquire';
      const file=await open(temporary,'wx',0o600);
      try{
        await file.writeFile(JSON.stringify({token:this.token,pid:process.pid,deviceId,workspace:path.resolve(store.file()),sessionId}));await file.sync();
        await link(temporary,this.filename);this.localOwned=true;
      }finally{await file.close();await unlink(temporary);}
    }
    catch(error:any){
      if(error.code!=='EEXIST')throw error;
      if(this.options.kind!=='mutex'){
        let owner:DeviceLockOwner|undefined;try{owner=OwnerSchema.parse(JSON.parse(await readFile(this.filename,'utf8')));}catch{}
        if(owner&&!processExited(owner.pid))throw new DeviceBusyError('Device lease is retained by an owner that is alive or cannot be verified exited');
        throw new DeviceRecoveryRequiredError('Device lease is retained; inspect pendingRecovery before cleanup. A dead owner does not prove resource cleanup.');
      }
      const recovery=this.filename+'.recovery';let handle;
      try{handle=await open(recovery,'wx',0o600);}catch{throw new Error('Device lease recovery is already in progress');}
      try{
        const owner=OwnerSchema.parse(JSON.parse(await readFile(this.filename,'utf8')));
        if(owner.deviceId!==deviceId)throw new Error('Device lease identity differs');
        let dead=false;try{process.kill(owner.pid,0);}catch(e:any){dead=e.code==='ESRCH';}
        if(!dead)throw new Error('Device is owned by another run; release it before continuing');
        await rename(this.filename,this.filename+'.abandoned-'+this.token);
        const file=await open(this.filename,'wx',0o600);this.localOwned=true;
        try{await file.writeFile(JSON.stringify({token:this.token,pid:process.pid,deviceId,workspace:path.resolve(store.file()),sessionId}));await file.sync();}finally{await file.close();}
      }finally{await handle.close();await unlink(recovery);}
    }
  }
  /** Inventory only. A dead PID is a recovery candidate, never permission to release. */
  static async readOwner(deviceId:string):Promise<DeviceLockOwner|undefined>{
    try{const owner=OwnerSchema.parse(JSON.parse(await readFile(path.join(lockRoot(),bytesHash(Buffer.from(deviceId))+'.json'),'utf8')));if(owner.deviceId!==deviceId)throw Error('Device lease identity differs');return owner;}
    catch(error:any){if(error.code==='ENOENT')return;throw error;}
  }
  static async pending(store:LeaseWorkspace){
    let names:string[];try{names=await readdir(lockRoot());}catch(error:any){if(error.code==='ENOENT')return[];throw error;}
    const result:{id:string;deviceId?:string;ownerPid?:number;sessionId?:string;canRecover:boolean;reason:string}[]=[];
    for(const name of names.filter(name=>/^[a-f0-9]{64}\.json$/.test(name))){
      let raw:unknown;try{raw=JSON.parse(await readFile(path.join(lockRoot(),name),'utf8'));}catch(error:any){if(error.code==='ENOENT')continue;result.push({id:name,canRecover:false,reason:'Unreadable machine device lease'});continue;}
      const parsed=OwnerSchema.safeParse(raw);
      if(!parsed.success){result.push({id:name,canRecover:false,reason:'Invalid device lease; ownership cannot be verified'});continue;}
      const owner=parsed.data;if(owner.workspace!==path.resolve(store.file())||owner.deviceId.startsWith('android-forwards:')||!processExited(owner.pid))continue;
      result.push({id:owner.token,deviceId:owner.deviceId,ownerPid:owner.pid,sessionId:owner.sessionId,canRecover:true,reason:'Owner exited; owned resources require reconciliation before reuse'});
    }
    return result;
  }

  /** Serialize recovery; retain exclusion unless the caller explicitly confirms every resource clean. */
  static async recoverResources<T>(store:LeaseWorkspace,deviceId:string,cleanup:(owner:DeviceLockOwner,release:()=>Promise<void>)=>Promise<T>):Promise<T>{
    const file=path.join(lockRoot(),bytesHash(Buffer.from(deviceId))+'.json'),recovery=file+'.recovery';
    const handle=await open(recovery,'wx',0o600).catch(()=>{throw new Error('Device recovery is already in progress or an interrupted recovery requires inspection');});
    try{
      await handle.writeFile(JSON.stringify({pid:process.pid,deviceId}));await handle.sync();
      const owner=OwnerSchema.parse(JSON.parse(await readFile(file,'utf8')));
      if(owner.deviceId!==deviceId||owner.workspace!==path.resolve(store.file()))throw new Error('Device lease belongs to a different device or workspace');
      if(!processExited(owner.pid))throw new Error('Device lease owner is alive or cannot be verified dead');
      const release=async()=>{
        const saved=OwnerSchema.parse(JSON.parse(await readFile(file,'utf8')));
        if(saved.token!==owner.token)throw new Error('Device recovery ownership changed');
        const local=store.file('locks',bytesHash(Buffer.from(deviceId))+'.json');
        try{
          const mirror=OwnerSchema.parse(JSON.parse(await readFile(local,'utf8')));
          if(mirror.pid!==owner.pid||mirror.workspace!==owner.workspace||mirror.deviceId!==deviceId||mirror.sessionId!==owner.sessionId)throw new Error('Workspace device lease differs from the machine owner');
          await unlink(local);
        }catch(error:any){if(error.code!=='ENOENT')throw error;}
        await unlink(file);
      };
      return await cleanup(owner,release);
    }finally{await handle.close();await unlink(recovery);}
  }

  async release(){
    if(this.releasing)return this.releasing;
    this.releasing=this.releaseOwned();
    try{await this.releasing;}finally{this.releasing=undefined;}
  }
  private async releaseOwned(){
    if(this.localOwned){
      const value=JSON.parse(await readFile(this.filename,'utf8'));
      if(value.token!==this.token)throw new Error('Device lease ownership changed');
      await unlink(this.filename);this.localOwned=false;this.filename='';
    }else this.filename='';
    if(this.global){await this.global.release();this.global=undefined;}
  }
}
