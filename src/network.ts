import {parseExactJSON} from '@vela/wright';
import { spawn, type ChildProcess } from 'node:child_process';
import { execFile } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import {isIP} from 'node:net';
import { promisify } from 'node:util';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Store } from './store.js';
import { validateScenario } from '@vela/wright';
import type { NetworkObservation, Scenario } from '@vela/wright';

const exec = promisify(execFile);
export function parseMacSystemProxy(raw:string, env:NodeJS.ProcessEnv=process.env):NodeJS.ProcessEnv {
  const entry=(key:string)=>new RegExp(`^\\s*${key}\\s*:\\s*(\\S+)\\s*$`,'m').exec(raw)?.[1];
  const result:NodeJS.ProcessEnv={};
  for(const [name,scheme] of [['HTTPS_PROXY','HTTPS'],['HTTP_PROXY','HTTP']] as const){
    if(env[name]||env[name.toLowerCase()]||entry(scheme+'Enable')!=='1')continue;
    const host=entry(scheme+'Proxy'),port=Number(entry(scheme+'Port'));
    if(!host||!Number.isInteger(port)||port<1||port>65535)continue;
    try{const url=new URL(`http://${host}:${port}`);if(url.hostname)result[name]=url.toString();}catch{}
  }
  if((result.HTTP_PROXY||result.HTTPS_PROXY)&&!env.NO_PROXY&&!env.no_proxy){
    const exceptions=/ExceptionsList\s*:\s*<array>\s*\{([^}]+)\}/m.exec(raw)?.[1]??'';
    const values=[...exceptions.matchAll(/^\s*\d+\s*:\s*(\S+)\s*$/gm)].map(m=>m[1]!.replace(/^\*\./,'.'));
    result.NO_PROXY=['localhost','127.0.0.1','::1',...values].join(',');
  }
  return result;
}
async function macSystemProxyEnv(){
  if(process.platform!=='darwin')return {};
  try{const {stdout}=await exec('/usr/sbin/scutil',['--proxy'],{timeout:3000});return parseMacSystemProxy(stdout);}catch{return {};}
}

type WorkerInfo={proxy:string;admin:string;ca:string};
type SpawnWorker=(binary:string,args:string[],options:Parameters<typeof spawn>[2])=>ChildProcess;
export interface NetworkWorkerOptions {
  proxy?:{host:string;port:number;token?:string};
  spawn?:SpawnWorker;
  binary?:string;
  args?:string[];
  upstreamEnv?:()=>Promise<NodeJS.ProcessEnv>;
  startupTimeoutMs?:number;
  terminateTimeoutMs?:number;
  killTimeoutMs?:number;
  maxReadyBytes?:number;
}
interface OwnedChild {
  child:ChildProcess;
  generation:number;
  closed:boolean;
  closePromise:Promise<void>;
  resolveClose:()=>void;
  shutdown?:Promise<void>;
}

const workerInfo=(value:unknown):WorkerInfo=>{
  if(!value||typeof value!=='object'||Array.isArray(value))throw new Error('Network worker readiness must be a JSON object');
  const v=value as Record<string,unknown>;
  const address=(key:string)=>{
    const raw=v[key];
    const match=typeof raw==='string'?/^(\d+\.\d+\.\d+\.\d+|\[::1\]):([1-9]\d{0,4})$/.exec(raw):undefined;
    if(!match||Number(match[2])>65535||!isIP(match[1]==='[::1]'?'::1':match[1]!)||key==='admin'&&!['127.0.0.1','[::1]'].includes(match[1]!))throw new Error(`Network worker readiness has invalid ${key}`);
    return raw as string;
  };
  const ca=v.ca;
  if(typeof ca!=='string'||!ca||ca.length>4096||/[\r\n\0]/.test(ca))throw new Error('Network worker readiness has invalid ca');
  return{proxy:address('proxy'),admin:address('admin'),ca};
};

/** Owns exactly one spawned child and never reports stopped before its close event. */
export class NetworkWorker {
  private token = randomBytes(32).toString('hex');
  private owned?:OwnedChild;
  private generation=0;
  private starting?:Promise<WorkerInfo>;
  private stopping?:Promise<void>;
  info?:WorkerInfo;
  constructor(readonly store: Store, readonly runId?:string,private options:NetworkWorkerOptions={}) {}

  start():Promise<WorkerInfo> {
    if(this.stopping)return Promise.reject(new Error('Network worker shutdown is still in progress'));
    if(this.starting)return this.starting;
    if(this.owned&&!this.owned.closed){
      if(this.info)return Promise.resolve(this.info);
      return Promise.reject(new Error('Network worker startup or cleanup is unresolved'));
    }
    const generation=++this.generation;
    const starting=this.launch(generation);
    this.starting=starting;
    void starting.then(()=>{if(this.starting===starting)this.starting=undefined;},()=>{if(this.starting===starting)this.starting=undefined;});
    return starting;
  }

  private async launch(generation:number):Promise<WorkerInfo>{
    const binary=this.options.binary??process.env.VELA_NETWORK_BINARY??path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../bin/vela-network');
    const args=this.options.args??['--data',this.store.file('network'),...(this.options.proxy?['--proxy',`${this.options.proxy.host}:${this.options.proxy.port}`]:[]),...(this.runId?['--archive',this.store.file('artifacts',this.runId,'network')]:[])];
    const upstreamEnv=await (this.options.upstreamEnv??macSystemProxyEnv)();
    if(generation!==this.generation||this.stopping)throw new Error('Network worker startup cancelled before spawn');
    const child=(this.options.spawn??spawn)(binary,args,{env:{...process.env,...upstreamEnv,VELA_NETWORK_TOKEN:this.token,VELA_PROXY_TOKEN:this.options.proxy?.token??''},stdio:['ignore','pipe','pipe']});
    let resolveClose!:()=>void;
    const owned:OwnedChild={child,generation,closed:false,closePromise:new Promise<void>(resolve=>{resolveClose=resolve;}),resolveClose:()=>resolveClose()};
    this.owned=owned;child.stderr?.resume();
    child.once('exit',()=>{
      if(this.owned===owned&&this.generation===generation)this.info=undefined;
    });
    child.once('close',()=>{
      owned.closed=true;
      if(this.owned===owned){this.owned=undefined;this.info=undefined;}
      owned.resolveClose();
    });

    try{
      const info=await this.readiness(owned);
      if(!this.options.proxy&&!/^(?:127\.0\.0\.1|\[::1\]):/.test(info.proxy))throw new Error('An external proxy address was not requested');
      if(this.options.proxy&&info.proxy!==`${this.options.proxy.host}:${this.options.proxy.port}`)throw new Error('Network worker bound a different proxy route');
      if(generation!==this.generation||this.stopping)throw new Error('Network worker startup cancelled during readiness');
      this.info=info;
      return info;
    }catch(error){
      try{await this.terminate(owned);}catch(cleanup){throw new AggregateError([error,cleanup],`Network worker startup failed and child cleanup is unconfirmed: ${String(cleanup)}`);}
      throw error;
    }
  }

  private readiness(owned:OwnedChild):Promise<WorkerInfo>{
    const child=owned.child,limit=this.options.maxReadyBytes??16*1024;
    return new Promise((resolve,reject)=>{
      let output='';let settled=false;
      const timeout=setTimeout(()=>finish(new Error('Network worker startup timeout')),this.options.startupTimeoutMs??20000);
      const finish=(error?:unknown,value?:WorkerInfo)=>{
        if(settled)return;settled=true;clearTimeout(timeout);
        child.stdout?.removeListener('data',onData);
        error?reject(error):resolve(value!);
      };
      const onData=(chunk:Buffer|string)=>{
        output+=chunk.toString();
        if(Buffer.byteLength(output)>limit){finish(new Error('Network worker readiness exceeds size limit'));return;}
        const end=output.indexOf('\n');if(end<0)return;
        try{finish(undefined,workerInfo(parseExactJSON(output.slice(0,end))));}catch(error){finish(error);}
      };
      child.stdout?.on('data',onData);
      child.once('error',error=>finish(error));
      void owned.closePromise.then(()=>finish(new Error(`Network worker exited before readiness (code ${child.exitCode}, signal ${child.signalCode})`)));
    });
  }

  private terminate(owned:OwnedChild):Promise<void>{
    if(owned.shutdown)return owned.shutdown;
    const shutdown=(async()=>{
      if(owned.closed)return;
      try{owned.child.kill('SIGTERM');}catch{}
      if(await this.waitClosed(owned,this.options.terminateTimeoutMs??4000))return;
      try{owned.child.kill('SIGKILL');}catch{}
      if(await this.waitClosed(owned,this.options.killTimeoutMs??1000))return;
      throw new Error('Network worker child did not confirm termination after SIGTERM and SIGKILL');
    })();
    owned.shutdown=shutdown;
    void shutdown.then(()=>{if(owned.shutdown===shutdown)owned.shutdown=undefined;},()=>{if(owned.shutdown===shutdown)owned.shutdown=undefined;});
    return shutdown;
  }

  private async waitClosed(owned:OwnedChild,milliseconds:number){
    if(owned.closed)return true;
    let timer:ReturnType<typeof setTimeout>|undefined;
    const timed=new Promise<boolean>(resolve=>{timer=setTimeout(()=>resolve(false),milliseconds);});
    const closed=owned.closePromise.then(()=>true);
    const result=await Promise.race([closed,timed]);if(timer)clearTimeout(timer);return result;
  }

  stop():Promise<void>{
    if(this.stopping)return this.stopping;
    const pending=this.starting,owned=this.owned;
    this.generation++;this.info=undefined;
    const stopping=this.stopOwned(owned,pending);
    this.stopping=stopping;
    void stopping.then(()=>{if(this.stopping===stopping)this.stopping=undefined;},()=>{if(this.stopping===stopping)this.stopping=undefined;});
    return stopping;
  }

  private async stopOwned(owned:OwnedChild|undefined,pending:Promise<WorkerInfo>|undefined){
    if(owned)await this.terminate(owned);
    else if(pending){try{await pending;}catch{}const appeared=this.owned;if(appeared)await this.terminate(appeared);}
    if(this.owned&&!this.owned.closed)throw new Error('Network worker child remains owned after shutdown');
    this.info=undefined;
  }

  async call<T>(route:string, body?:unknown):Promise<T> {
    if(this.stopping||!this.info) throw new Error('Network worker not started or is shutting down');
    const res=await fetch(`http://${this.info.admin}${route}`,{method:body===undefined?'GET':'POST',headers:{Authorization:`Bearer ${this.token}`,'Content-Type':'application/json'},...(body===undefined?{}:{body:JSON.stringify(body)}),signal:AbortSignal.timeout(15000)});
    const value:any=parseExactJSON(await res.text());if(!res.ok)throw new Error(value.error || `Network error ${res.status}`);return value;
  }
  async activate(scenario:Scenario,profileId:string,schemaPath?:string) {
    validateScenario(scenario);await this.start();
    if(schemaPath)await this.call('/schema',{path:schemaPath});
    return this.call('/activate',{id:scenario.id,profileId,rules:scenario.rules,strictHosts:scenario.strictHosts});
  }
  async capture(profileId:string) {
    await this.start();
    return this.call('/activate',{id:this.runId??'capture',profileId,rules:[],strictHosts:[]});
  }
  flows(){return this.call<NetworkObservation&{scenarioId:string}>('/flows');}
  snapshot(){return this.call<NetworkObservation&{scenarioId:string;observedRequestsComplete:boolean}>('/flows/full');}
}
