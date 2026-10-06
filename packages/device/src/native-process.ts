import {spawn,type ChildProcess,type SpawnOptions} from 'node:child_process';
import type {DeviceLeaseStore} from './allocator.js';

export interface DeviceOwnership {sessionId:string;deviceId:string;store:DeviceLeaseStore;retainProcess?:(reference:string,cleanup:()=>Promise<void>)=>Promise<void>;retainResource?:(name:string,cleanup:()=>Promise<void>,reference:string)=>Promise<void>;schedule?<T>(operation:()=>Promise<T>):Promise<T>}

interface NativeProcessRecord {id:string;sessionId?:string;deviceId?:string;ownerPid:number;role:string;command:string;args:string[];state:'starting'|'running'|'closed';createdAt:string;pid?:number;exitCode?:number|null;signal?:NodeJS.Signals|null;closedAt?:string}

/** Durable intent precedes spawn. Only the live ChildProcess handle may signal a child. */
export class OwnedNativeProcess {
  readonly child:ChildProcess;
  private readonly closed:Promise<void>;
  private readonly started:Promise<void>;
  private stopping?:Promise<void>;
  private constructor(file:string,args:string[],options:SpawnOptions,private ownership:DeviceOwnership|undefined,private record:NativeProcessRecord){
    this.child=spawn(file,args,options);
    this.started=new Promise<void>((resolve,reject)=>{this.child.once('spawn',resolve);this.child.once('error',reject);});void this.started.catch(()=>{});
    this.closed=new Promise<void>(resolve=>{this.child.once('close',()=>resolve());});
    // Spawn errors are observed even before the caller can install its listeners.
    this.child.on('error',()=>{});
  }
  private save(){return this.ownership?.store.put('native-processes',this.record.id,this.record)??Promise.resolve();}
  static async start(file:string,args:string[],options:SpawnOptions,ownership:DeviceOwnership|undefined,name:string){
    const record:NativeProcessRecord={id:ownership?`${ownership.sessionId}_${name}`:name,sessionId:ownership?.sessionId,deviceId:ownership?.deviceId,ownerPid:process.pid,role:name,command:file,args,state:'starting',createdAt:new Date().toISOString()};
    if(ownership)await ownership.store.put('native-processes',record.id,record);
    const owned=new OwnedNativeProcess(file,args,options,ownership,record);
    try{await ownership?.retainProcess?.(record.id,()=>owned.stop());await owned.started;record.pid=owned.child.pid;record.state='running';await owned.save();}catch(error){try{await owned.stop();}catch(cleanup){throw new AggregateError([error,cleanup],'Native startup persistence and cleanup failed');}throw error;}
    return owned;
  }
  async wait(milliseconds:number){
    let timer:ReturnType<typeof setTimeout>|undefined;
    const done=await Promise.race([this.closed.then(()=>true),new Promise<boolean>(resolve=>{timer=setTimeout(()=>resolve(false),milliseconds);})]);
    clearTimeout(timer);return done;
  }
  stop(signal:NodeJS.Signals='SIGTERM',milliseconds=3000):Promise<void>{
    if(this.stopping)return this.stopping;
    const operation=(async()=>{
      if(this.child.exitCode===null&&this.child.signalCode===null)this.child.kill(signal);
      if(!await this.wait(milliseconds)){
        if(this.child.exitCode===null&&this.child.signalCode===null)this.child.kill('SIGKILL');
        if(!await this.wait(2000))throw new Error(`Owned ${this.record.role} process did not confirm close`);
      }
      this.record.state='closed';this.record.exitCode=this.child.exitCode;this.record.signal=this.child.signalCode;
      this.record.closedAt=new Date().toISOString();await this.save();
    })();
    this.stopping=operation;void operation.then(()=>{this.stopping=undefined;},()=>{this.stopping=undefined;});return operation;
  }
}
