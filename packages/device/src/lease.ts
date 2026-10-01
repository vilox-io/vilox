import {mkdir,open,readFile,unlink,rename} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {bytesHash,id} from './identity.js';
export interface LeaseWorkspace {file(...parts:string[]):string}

// Shared by the device runtime and test host. All callers use the same machine-wide lease.
export class DeviceLock {
  private token=id('lock');private filename='';private localOwned=false;private global?:DeviceLock;private releasing?:Promise<void>;
  constructor(private globalOnly=false){}
  async acquire(store:LeaseWorkspace,deviceId:string){
    if(this.filename||this.localOwned||this.global)throw new Error('Device lease is already acquired by this handle');
    try{
      if(!this.globalOnly){this.global=new DeviceLock(true);await this.global.acquire(store,deviceId);}
      await this.acquireFile(store,deviceId);
    }catch(error){
      try{await this.releaseOwned();}catch(cleanup){throw new AggregateError([error,cleanup],`Device lease acquisition failed and owned cleanup is unconfirmed: ${String(cleanup)}`);}
      throw error;
    }
  }
  private async acquireFile(store:LeaseWorkspace,deviceId:string){
    this.filename=this.globalOnly?path.join(process.env.MTEST_DEVICE_LOCK_ROOT??path.join(os.homedir(),'.vela','device-locks'),bytesHash(Buffer.from(deviceId))+'.json'):store.file('locks',bytesHash(Buffer.from(deviceId))+'.json');
    await mkdir(path.dirname(this.filename),{recursive:true,mode:0o700});
    try{
      const file=await open(this.filename,'wx',0o600);this.localOwned=true;
      try{await file.writeFile(JSON.stringify({token:this.token,pid:process.pid,deviceId}));}finally{await file.close();}
    }
    catch(error:any){
      if(error.code!=='EEXIST')throw error;
      const recovery=this.filename+'.recovery';let handle;
      try{handle=await open(recovery,'wx',0o600);}catch{throw new Error('Device lease recovery is already in progress');}
      try{
        const owner=JSON.parse(await readFile(this.filename,'utf8'));
        if(!Number.isSafeInteger(owner.pid)||owner.pid<=0||typeof owner.token!=='string')throw new Error('Device lease is invalid; inspect it before recovery');
        let dead=false;try{process.kill(owner.pid,0);}catch(e:any){dead=e.code==='ESRCH';}
        if(!dead)throw new Error('Device is owned by another run; release it before continuing');
        await rename(this.filename,this.filename+'.abandoned-'+this.token);
        const file=await open(this.filename,'wx',0o600);this.localOwned=true;
        try{await file.writeFile(JSON.stringify({token:this.token,pid:process.pid,deviceId,recoveredFrom:owner.token}));}finally{await file.close();}
      }finally{await handle.close();await unlink(recovery);}
    }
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
