import {spawn,type ChildProcess,type SpawnOptions} from 'node:child_process';
import type {DeviceLeaseStore} from './allocator.js';
import type {AndroidChannelState} from './android-channel.js';

export type NativeSpawn=(file:string,args:string[],options:SpawnOptions)=>ChildProcess;
export interface NativeProcessOwnership {sessionId:string;deviceId?:string;store:DeviceLeaseStore;retainProcess?:(reference:string,cleanup:()=>Promise<void>,parent?:'driver')=>Promise<void>}
export interface DeviceOwnership extends NativeProcessOwnership {deviceId:string;retainResource?:(name:string,cleanup:()=>Promise<void>,reference:string,parent?:'driver')=>Promise<void>;schedule?<T>(operation:()=>Promise<T>):Promise<T>;recordAndroidChannel?:(state:AndroidChannelState)=>Promise<void>}

interface NativeProcessRecord {id:string;sessionId?:string;deviceId?:string;ownerPid:number;role:string;command:string;args:string[];processGroup?:true;state:'starting'|'running'|'closed';createdAt:string;pid?:number;exitCode?:number|null;signal?:NodeJS.Signals|null;closedAt?:string}

/** Durable intent precedes spawn. Only the live ChildProcess handle may signal a child. */
export class OwnedNativeProcess {
  readonly child:ChildProcess;
  private readonly closed:Promise<void>;
  private readonly started:Promise<void>;
  private stopping?:Promise<void>;
  private constructor(file:string,args:string[],options:SpawnOptions,private ownership:NativeProcessOwnership|undefined,private record:NativeProcessRecord,spawnChild:NativeSpawn=spawn){
    this.child=spawnChild(file,args,options);
    // Capture the PID before any asynchronous work. The durable intent already
    // exists; until this PID is persisted, cold recovery must retain that intent.
    if(this.child.pid)this.record.pid=this.child.pid;
    this.started=new Promise<void>((resolve,reject)=>{this.child.once('spawn',resolve);this.child.once('error',reject);});void this.started.catch(()=>{});
    this.closed=new Promise<void>(resolve=>{this.child.once('close',()=>resolve());});
    // Spawn errors are observed even before the caller can install its listeners.
    this.child.on('error',()=>{});
  }
  private save(){return this.ownership?.store.put('native-processes',this.record.id,this.record)??Promise.resolve();}
  static async start(file:string,args:string[],options:SpawnOptions,ownership:NativeProcessOwnership|undefined,name:string,observe?:(child:ChildProcess)=>void,recordArgs=args,spawnChild:NativeSpawn=spawn){
    const record:NativeProcessRecord={id:ownership?`${ownership.sessionId}_${name}`:name,sessionId:ownership?.sessionId,deviceId:ownership?.deviceId,ownerPid:process.pid,role:name,command:file,args:recordArgs,...(options.detached&&process.platform!=='win32'?{processGroup:true as const}:{}),state:'starting',createdAt:new Date().toISOString()};
    if(ownership)await ownership.store.put('native-processes',record.id,record);
    let owned:OwnedNativeProcess|undefined,cancelled=false;
    const cleanup=async()=>{
      cancelled=true;
      if(owned)return owned.stop();
      // Registration failed or was cancelled before spawn: no native effect exists.
      record.state='closed';record.closedAt=new Date().toISOString();
      await ownership?.store.put('native-processes',record.id,record);
    };
    try{
      await ownership?.retainProcess?.(record.id,cleanup);
      if(cancelled)throw new Error('Native startup cancelled before spawn');
      owned=new OwnedNativeProcess(file,args,options,ownership,record,spawnChild);
      observe?.(owned.child);
      await owned.save();
      await owned.started;
      if(cancelled)throw new Error('Native startup cancelled during registration');
      record.state='running';await owned.save();
      if(cancelled)throw new Error('Native startup cancelled during registration');
    }catch(error){try{await cleanup();}catch(failure){throw new AggregateError([error,failure],'Native startup persistence and cleanup failed');}throw error;}
    return owned;
  }
  async wait(milliseconds:number){
    let timer:ReturnType<typeof setTimeout>|undefined;
    const done=await Promise.race([this.closed.then(()=>true),new Promise<boolean>(resolve=>{timer=setTimeout(()=>resolve(false),milliseconds);})]);
    clearTimeout(timer);return done;
  }
  stop(signal:NodeJS.Signals='SIGTERM',milliseconds=3000,killMilliseconds=2000):Promise<void>{
    if(this.record.state==='closed')return this.save();
    if(this.stopping)return this.stopping;
    const operation=(async()=>{
      const groupAlive=()=>{if(!this.record.processGroup||!this.child.pid)return false;try{process.kill(-this.child.pid,0);return true;}catch(error:any){if(error.code==='ESRCH')return false;throw error;}};
      const signalGroup=(kind:NodeJS.Signals)=>{if(this.child.pid)try{process.kill(-this.child.pid,kind);}catch(error:any){if(error.code!=='ESRCH')throw error;}};
      if(groupAlive())signalGroup(signal);
      if(this.child.exitCode===null&&this.child.signalCode===null)this.child.kill(signal);
      if(!await this.wait(milliseconds)){
        if(this.child.exitCode===null&&this.child.signalCode===null)this.child.kill('SIGKILL');
        if(!await this.wait(killMilliseconds))throw new Error(`Owned ${this.record.role} process did not confirm close`);
      }
      if(groupAlive()){
        signalGroup('SIGKILL');const deadline=Date.now()+2000;
        while(groupAlive()&&Date.now()<deadline)await new Promise(resolve=>setTimeout(resolve,10));
        if(groupAlive())throw new Error(`Owned ${this.record.role} process group did not confirm exit`);
      }
      this.record.state='closed';this.record.exitCode=this.child.exitCode;this.record.signal=this.child.signalCode;
      this.record.closedAt=new Date().toISOString();await this.save();
    })();
    this.stopping=operation;void operation.then(()=>{this.stopping=undefined;},()=>{this.stopping=undefined;});return operation;
  }
}
