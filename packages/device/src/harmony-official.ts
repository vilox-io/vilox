import {DeviceConnectionSchema,type DeviceConnection} from './connection-contract.js';
import {randomUUID} from 'node:crypto';
import {mkdtemp,readFile,rm,lstat} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {z} from 'zod';
import {processExited} from './lease.js';
import type {DeviceOwnership} from './native-process.js';
import {harmonyShell,hdc} from './harmony-transport.js';

const ArtifactRecord=z.object({id:z.string().regex(/^[A-Za-z0-9_-]+$/),sessionId:z.string(),deviceId:z.string(),ownerPid:z.number().int().positive(),state:z.enum(['open','closed']),localDirectory:z.string().optional(),connection:DeviceConnectionSchema.optional()}).strict();
type ArtifactRecord=z.infer<typeof ArtifactRecord>;
type Kind='json'|'png';
type Shell=(serial:string,args:string[],timeout?:number)=>Promise<string>;
type Receive=(serial:string,args:string[],timeout?:number)=>Promise<string>;
type MakeTempDirectory=(prefix:string)=>Promise<string>;
type Read=(file:string)=>Promise<Buffer>;
type Remove=(file:string,options:{recursive?:boolean;force?:boolean})=>Promise<void>;

export interface HarmonyArtifactCaptureDependencies {
  shell?:Shell;
  connection?:DeviceConnection;
  receive?:Receive;
  makeTempDirectory?:MakeTempDirectory;
  read?:Read;
  remove?:Remove;
  createId?:()=>string;
  temporaryRoot?:()=>string;
}

/** Owns the official UiTest artifacts for one driver session. */
export class HarmonyArtifactCapture {
  private readonly shell:Shell;
  private readonly receive:Receive;
  private readonly makeTempDirectory:MakeTempDirectory;
  private readonly read:Read;
  private readonly remove:Remove;
  private readonly remote:Record<Kind,string>;
  private readonly temporaryRoot:()=>string;
  private localDirectory?:Promise<string>;
  private localDirectorySaved=false;
  private tail:Promise<void>=Promise.resolve();
  private closing=false;
  private closePromise?:Promise<void>;
  private closed=false;
  private registered?:Promise<void>;
  private intentStarted=false;
  private readonly record:ArtifactRecord;

  constructor(private readonly serial:string,dependencies:HarmonyArtifactCaptureDependencies={},private readonly ownership?:DeviceOwnership){
    this.shell=dependencies.shell??((id,args,timeout)=>harmonyShell(id,args,timeout,dependencies.connection));
    this.receive=dependencies.receive??((id,args,timeout)=>hdc(id,args,timeout,dependencies.connection));
    this.makeTempDirectory=dependencies.makeTempDirectory??mkdtemp;
    this.read=dependencies.read??readFile;
    this.remove=dependencies.remove??rm;
    this.temporaryRoot=dependencies.temporaryRoot??os.tmpdir;
    const id=(dependencies.createId??randomUUID)();
    this.record={id,sessionId:ownership?.sessionId??'unowned',deviceId:serial,ownerPid:process.pid,state:'open',connection:dependencies.connection};
    const prefix='/data/local/tmp/vilox-'+id;
    this.remote={json:prefix+'.json',png:prefix+'.png'};
  }

  capture(kind:Kind,options:{unfiltered?:boolean}={}):Promise<Buffer>{
    if(this.closing)return Promise.reject(new Error('Harmony artifact capture is closed'));
    const operation=this.tail.then(()=>this.captureNow(kind,options));
    this.tail=operation.then(()=>undefined,()=>undefined);
    return operation;
  }

  private save(){return this.ownership?.store.put('harmony-artifacts',this.record.id,this.record)??Promise.resolve();}
  private register(){
    if(!this.ownership)return Promise.resolve();
    if(!this.registered){this.intentStarted=true;const registered=(async()=>{await this.save();if(!this.ownership!.retainResource)throw Error('Harmony artifacts require a session owner');await this.ownership!.retainResource('harmony-artifacts:'+this.record.id,()=>this.close(),this.record.id);})();this.registered=registered;void registered.catch(()=>{if(this.registered===registered)this.registered=undefined;});}
    return this.registered;
  }
  private async directory(){
    if(!this.localDirectory){
      const creating=this.makeTempDirectory(path.join(this.temporaryRoot(),'vilox-harmony-session-'+this.record.id+'-')).then(directory=>{this.record.localDirectory=directory;return directory;});
      this.localDirectory=creating;
      void creating.catch(()=>{if(this.localDirectory===creating)this.localDirectory=undefined;});
    }
    const directory=await this.localDirectory;
    if(!this.localDirectorySaved){await this.save();this.localDirectorySaved=true;}
    return directory;
  }
  private static async removeRemote(serial:string,id:string,shell:Shell){
    const json='/data/local/tmp/vilox-'+id+'.json',png='/data/local/tmp/vilox-'+id+'.png';
    await shell(serial,['rm','-f',json,png]);
    const proof=await shell(serial,['sh','-c',`test ! -e '${json}' && test ! -e '${png}' && echo VILOX_ARTIFACTS_ABSENT`]);
    if(proof.trim()!=='VILOX_ARTIFACTS_ABSENT')throw Error('Harmony artifact absence is unconfirmed');
  }
  static async restoreAbandoned(serial:string,reference:string,ownership:DeviceOwnership,ownerPid:number,shell:Shell=harmonyShell){
    if(!processExited(ownerPid))throw Error('Harmony artifact owner is still live');
    const record=ArtifactRecord.parse(await ownership.store.get('harmony-artifacts',reference));
    if(record.id!==reference||record.sessionId!==ownership.sessionId||record.deviceId!==serial||serial!==ownership.deviceId||record.ownerPid!==ownerPid)throw Error('Harmony artifact ownership differs');
    if(record.state==='closed')return true;
    await this.removeRemote(serial,reference,(id,args,timeout)=>shell===harmonyShell?harmonyShell(id,args,timeout,record.connection):shell(id,args,timeout));
    if(record.localDirectory){
      const directory=path.resolve(record.localDirectory);
      if(path.dirname(directory)!==path.resolve(os.tmpdir())||!path.basename(directory).startsWith('vilox-harmony-session-'+reference+'-'))throw Error('Harmony local artifact path is outside its owned temporary directory');
      try{const info=await lstat(directory);if(!info.isDirectory()||info.isSymbolicLink())throw Error('Harmony local artifact directory identity changed');await rm(directory,{recursive:true,force:true});}catch(error:any){if(error.code!=='ENOENT')throw error;}
    }
    await ownership.store.put('harmony-artifacts',reference,{...record,state:'closed'});return true;
  }

  private async captureNow(kind:Kind,options:{unfiltered?:boolean}){
    await this.register();
    const local=path.join(await this.directory(),'capture.'+kind);
    // A failed receive must never expose bytes from an earlier observation.
    await this.remove(local,{force:true});
    const remote=this.remote[kind];
    // Official screenCap opens with O_CREAT but without O_TRUNC. A smaller
    // image must not retain the tail of the previous capture at this path.
    if(kind==='png')await this.shell(this.serial,['rm','-f',remote]);
    const command=kind==='json'?['uitest','dumpLayout',...(options.unfiltered?['-i']:[]),'-p',remote]:['uitest','screenCap','-p',remote];
    const output=await this.shell(this.serial,command,15000);
    if(/\[Fail\]|error|failed/i.test(output))throw Error('UiTest '+kind+' capture failed: '+output.slice(0,300));
    await this.receive(this.serial,['file','recv',remote,local],15000);
    const bytes=await this.read(local);
    if(kind==='png'&&(bytes.length<24||bytes.toString('hex',0,8)!=='89504e470d0a1a0a'))throw Error('Invalid Harmony screenshot');
    return bytes;
  }

  close(){
    this.closing=true;
    if(this.closed)return Promise.resolve();
    if(this.closePromise)return this.closePromise;
    const operation=this.closeNow().then(()=>{this.closed=true;});
    this.closePromise=operation;
    void operation.then(()=>{this.closePromise=undefined;},()=>{this.closePromise=undefined;});
    return operation;
  }

  private async closeNow(){
    await this.tail;
    if(this.ownership&&!this.intentStarted)return;
    const failures:unknown[]=[];
    try{if(this.ownership)await HarmonyArtifactCapture.removeRemote(this.serial,this.record.id,this.shell);else await this.shell(this.serial,['rm','-f',this.remote.json,this.remote.png]);}catch(error){failures.push(error);}
    if(this.record.localDirectory){
      try{await this.remove(this.record.localDirectory,{recursive:true,force:true});}catch(error){failures.push(error);}
    }
    if(failures.length)throw new AggregateError(failures,'Harmony artifact cleanup failed');
    this.record.state='closed';await this.save();
  }
}
