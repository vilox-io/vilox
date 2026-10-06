import {randomUUID} from 'node:crypto';
import {mkdtemp,readFile,rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {harmonyShell,hdc} from './harmony-transport.js';

type Kind='json'|'png';
type Shell=(serial:string,args:string[],timeout?:number)=>Promise<string>;
type Receive=(serial:string,args:string[],timeout?:number)=>Promise<string>;
type MakeTempDirectory=(prefix:string)=>Promise<string>;
type Read=(file:string)=>Promise<Buffer>;
type Remove=(file:string,options:{recursive?:boolean;force?:boolean})=>Promise<void>;

export interface HarmonyArtifactCaptureDependencies {
  shell?:Shell;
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
  private tail:Promise<void>=Promise.resolve();
  private closing=false;
  private closePromise?:Promise<void>;

  constructor(private readonly serial:string,dependencies:HarmonyArtifactCaptureDependencies={}){
    this.shell=dependencies.shell??harmonyShell;
    this.receive=dependencies.receive??hdc;
    this.makeTempDirectory=dependencies.makeTempDirectory??mkdtemp;
    this.read=dependencies.read??readFile;
    this.remove=dependencies.remove??rm;
    this.temporaryRoot=dependencies.temporaryRoot??os.tmpdir;
    const prefix='/data/local/tmp/vela-'+(dependencies.createId??randomUUID)();
    this.remote={json:prefix+'.json',png:prefix+'.png'};
  }

  capture(kind:Kind,options:{unfiltered?:boolean}={}):Promise<Buffer>{
    if(this.closing)return Promise.reject(new Error('Harmony artifact capture is closed'));
    const operation=this.tail.then(()=>this.captureNow(kind,options));
    this.tail=operation.then(()=>undefined,()=>undefined);
    return operation;
  }

  private directory(){
    return this.localDirectory??=this.makeTempDirectory(path.join(this.temporaryRoot(),'vela-harmony-session-'));
  }

  private async captureNow(kind:Kind,options:{unfiltered?:boolean}){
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
    return this.closePromise??=this.closeNow();
  }

  private async closeNow(){
    await this.tail;
    const failures:unknown[]=[];
    try{await this.shell(this.serial,['rm','-f',this.remote.json,this.remote.png]);}catch(error){failures.push(error);}
    if(this.localDirectory){
      try{await this.remove(await this.localDirectory,{recursive:true,force:true});}catch(error){failures.push(error);}
    }
    if(failures.length)throw new AggregateError(failures,'Harmony artifact cleanup failed');
  }
}
