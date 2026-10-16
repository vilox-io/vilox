import {parseExactJSON} from '@vilox/wright';
import type {ChildProcess} from 'node:child_process';
import { execFile } from 'node:child_process';
import { randomBytes,createHash } from 'node:crypto';
import {isIP} from 'node:net';
import {readFile,mkdir} from 'node:fs/promises';
import {hostname} from 'node:os';
import {localMachineIdentity} from './local-machine.js';
import {z} from 'zod';
import {OwnedNativeProcess,processExited,type NativeSpawn} from '@vilox/device/integration';
import { promisify } from 'node:util';
import {networkBinary} from './native-assets.js';
import {automaticProxyAddress} from './network-address.js';
import { Store } from './store.js';
import { validateScenario } from '@vilox/wright';
import type { NetworkObservation, Scenario } from '@vilox/wright';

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
export async function macSystemProxyEnv(){
  if(process.platform!=='darwin')return {};
  try{const {stdout}=await exec('/usr/sbin/scutil',['--proxy'],{timeout:3000});return parseMacSystemProxy(stdout);}catch{return {};}
}

type WorkerInfo={proxy:string;admin:string;ca:string;workerId:string};
export interface ActivationReceipt {scenarioId:string;captureGeneration:number;scopeGeneration:number;configurationRevision:number}
export interface NetworkWorkerOptions {
  proxy?:{host:string;port:number;interface?:string;token?:string;allowedClients?:readonly string[];localClients?:boolean};
  spawn?:NativeSpawn;
  binary?:string;
  args?:string[];
  upstreamEnv?:()=>Promise<NodeJS.ProcessEnv>;
  startupTimeoutMs?:number;
  captureArchive?:boolean;
  terminateTimeoutMs?:number;
  killTimeoutMs?:number;
  maxReadyBytes?:number;
  deviceId?:string;
  onCleanupFailure?:(worker:NetworkWorker,error:unknown)=>void|Promise<void>;
  onClosed?:(worker:NetworkWorker)=>void|Promise<void>;
}
const WorkerRecord=z.object({id:z.string().regex(/^[a-zA-Z0-9_.-]+$/),ownerPid:z.number().int().positive(),ownerHost:z.string(),ownerMachineId:z.string().regex(/^[a-f0-9]{64}$/),deviceId:z.string().optional(),state:z.enum(['starting','running','closed']),token:z.string().regex(/^[a-f0-9]{64}$/),process:z.string(),info:z.object({proxy:z.string(),admin:z.string(),ca:z.string(),workerId:z.string()}).optional(),closeProof:z.string().optional()}).strict();
type WorkerRecord=z.infer<typeof WorkerRecord>;
const tokenHash=(token:string)=>createHash('sha256').update(token).digest('hex');
const workerInfo=(value:unknown,workerId:string):WorkerInfo=>{
  if(!value||typeof value!=='object'||Array.isArray(value))throw new Error('Network worker readiness must be a JSON object');
  const v=value as Record<string,unknown>;
  if(v.workerId!==workerId)throw new Error('Network worker readiness identity differs');
  const address=(key:string)=>{
    const raw=v[key],match=typeof raw==='string'?/^(\d+\.\d+\.\d+\.\d+|\[::1\]):([1-9]\d{0,4})$/.exec(raw):undefined;
    if(!match||Number(match[2])>65535||!isIP(match[1]==='[::1]'?'::1':match[1]!)||key==='admin'&&!['127.0.0.1','[::1]'].includes(match[1]!))throw new Error(`Network worker readiness has invalid ${key}`);
    return raw as string;
  };
  if(typeof v.ca!=='string'||!v.ca||v.ca.length>4096||/[\r\n\0]/.test(v.ca))throw new Error('Network worker readiness has invalid ca');
  return{proxy:address('proxy'),admin:address('admin'),ca:v.ca,workerId};
};

/** Network uses the same durable process owner as device native tools. */
export class NetworkWorker {
  private readonly token=randomBytes(32).toString('hex');
  readonly id:string;
  private native?:OwnedNativeProcess;
  private processCleanup?:()=>Promise<void>;
  private cleanupNotified=false;
  private starting?:Promise<WorkerInfo>;
  private stopping?:Promise<void>;
  private generation=0;
  private record?:WorkerRecord;
  info?:WorkerInfo;
  constructor(readonly store:Store,readonly runId?:string,private options:NetworkWorkerOptions={}){this.id='network_'+randomBytes(16).toString('hex');}
  /** Internal infrastructure capability; callers must never publish this value. */
  privateCapability(){return this.token;}
  start():Promise<WorkerInfo>{
    if(this.record?.state==='closed')return Promise.reject(new Error('Network workers are single-use; create a new owner for another operation'));
    if(this.stopping)return Promise.reject(new Error('Network worker shutdown is still in progress'));
    if(this.starting)return this.starting;
    if(this.native){if(this.info)return Promise.resolve(this.info);return Promise.reject(new Error('Network worker cleanup is unresolved'));}
    const generation=++this.generation,starting=this.launch(generation);this.starting=starting;
    void starting.then(()=>{if(this.starting===starting)this.starting=undefined;},()=>{if(this.starting===starting)this.starting=undefined;});return starting;
  }
  private async launch(generation:number){
    const proxy=this.options.proxy,host=proxy?.host==='auto'?'0.0.0.0':proxy?.host;
    if(proxy?.host==='auto')await automaticProxyAddress(proxy.port,proxy.interface);
    const binary=this.options.binary??networkBinary(),args=this.options.args??['--data',this.store.file('network'),...(proxy?['--proxy',`${host}:${proxy.port}`,...(proxy.allowedClients??[]).flatMap(client=>['--proxy-client',client]),...(proxy.localClients||proxy.host==='auto'&&Boolean(proxy.allowedClients?.length)?['--proxy-local-clients']:[])]:[]),...(this.runId&&this.options.captureArchive!==false?['--archive',this.store.file('artifacts',this.runId,'network')]:[])];
    const upstreamEnv=await(this.options.upstreamEnv??macSystemProxyEnv)();
    if(generation!==this.generation||this.stopping)throw new Error('Network worker startup cancelled before spawn');
    await mkdir(this.store.file('network-workers'),{recursive:true,mode:0o700});
    const record:WorkerRecord={id:this.id,ownerPid:process.pid,ownerHost:hostname(),ownerMachineId:await localMachineIdentity(),deviceId:this.options.deviceId,state:'starting',token:this.token,process:this.id+'_network'};
    this.record=record;await this.store.put('network-workers',this.id,record);
    if(generation!==this.generation||this.stopping){await this.saveClosed('cancelled-before-spawn');throw new Error('Network worker startup cancelled before spawn');}
    let ready:Promise<WorkerInfo>|undefined;
    try{
      const native=await OwnedNativeProcess.start(binary,args,{env:{...process.env,...upstreamEnv,VILOX_NETWORK_TOKEN:this.token,VILOX_PROXY_TOKEN:this.options.proxy?.token??'',VILOX_NETWORK_WORKER_ID:this.id,VILOX_NETWORK_OWNER_PID:String(process.pid),VILOX_NETWORK_LIFECYCLE:this.store.file('network-workers',this.id+'.json'),VILOX_NETWORK_PARENT_PIPE:'1'},stdio:['pipe','pipe','pipe']},{store:this.store,sessionId:this.id,deviceId:this.options.deviceId,retainProcess:async(_reference,cleanup)=>{this.processCleanup=cleanup;if(generation!==this.generation||this.stopping)await cleanup();}},'network',child=>{child.stdin?.on('error',()=>{});child.stderr?.resume();ready=this.readiness(child);void ready.catch(()=>{});},args,this.options.spawn);
      this.native=native;
      if(generation!==this.generation||this.stopping)throw new Error('Network worker startup cancelled before readiness');
      const info=await ready!;
      if(!this.options.proxy&&!/^(?:127\.0\.0\.1|\[::1\]):/.test(info.proxy))throw new Error('An external proxy address was not requested');
      if(proxy&&info.proxy!==`${host}:${proxy.port}`)throw new Error('Network worker bound a different proxy route');
      if(generation!==this.generation||this.stopping)throw new Error('Network worker startup cancelled during readiness');
      record.info=info;record.state='running';await this.store.put('network-workers',this.id,record);this.info=info;return info;
    }catch(error){
      try{if(this.native||this.processCleanup)await this.stopNative();else await this.saveClosed('native-startup-never-dispatched');}
      catch(cleanup){await this.options.onCleanupFailure?.(this,cleanup);throw new AggregateError([error,cleanup],'Network worker startup failed and cleanup is unconfirmed');}
      throw error;
    }
  }
  private readiness(child:ChildProcess):Promise<WorkerInfo>{
    return new Promise((resolve,reject)=>{
      let output='',settled=false;
      const timeout=setTimeout(()=>finish(new Error('Network worker startup timeout')),this.options.startupTimeoutMs??20000);
      const onError=(error:Error)=>finish(error),onClose=()=>finish(new Error('Network worker exited before readiness'));
      const finish=(error?:unknown,value?:WorkerInfo)=>{if(settled)return;settled=true;clearTimeout(timeout);child.stdout?.removeListener('data',onData);child.removeListener('error',onError);child.removeListener('close',onClose);error?reject(error):resolve(value!);};
      const onData=(chunk:Buffer|string)=>{output+=chunk.toString();if(Buffer.byteLength(output)>(this.options.maxReadyBytes??16*1024)){finish(new Error('Network worker readiness exceeds size limit'));return;}const end=output.indexOf('\n');if(end<0)return;try{finish(undefined,workerInfo(parseExactJSON(output.slice(0,end)),this.id));}catch(error){finish(error);}};
      child.stdout?.on('data',onData);child.once('error',onError);child.once('close',onClose);
    });
  }
  private async saveClosed(proof:string){if(this.record){this.record={...this.record,state:'closed',closeProof:proof};await this.store.put('network-workers',this.id,this.record);}}
  private async notifyClosed(){if(!this.cleanupNotified){await this.options.onClosed?.(this);this.cleanupNotified=true;}}
  private async stopNative(){
    if(this.native||this.processCleanup){
      if(this.native){this.native.child.stdin?.end();await this.native.stop('SIGTERM',this.options.terminateTimeoutMs??4000,this.options.killTimeoutMs??1000);}else await this.processCleanup!();
      await this.saveClosed('owned-child-close');await this.notifyClosed();this.native=undefined;this.processCleanup=undefined;
    }
    if(!this.native&&!this.processCleanup&&this.record?.state==='closed'&&!this.cleanupNotified){await this.saveClosed(this.record.closeProof??'owned-child-close');await this.notifyClosed();}
    this.info=undefined;
  }
  stop():Promise<void>{
    if(this.stopping)return this.stopping;
    ++this.generation;this.info=undefined;const pending=this.starting;
    const operation=(async()=>{await this.stopNative();if(pending)try{await pending;}catch{}await this.stopNative();if(this.record&&!this.native&&!this.processCleanup&&(this.record.state!=='closed'||!this.cleanupNotified)){await this.saveClosed(this.record.closeProof??'startup-never-dispatched');await this.notifyClosed();}})().catch(async error=>{await this.options.onCleanupFailure?.(this,error);throw error;});this.stopping=operation;
    void operation.then(()=>{if(this.stopping===operation)this.stopping=undefined;},()=>{if(this.stopping===operation)this.stopping=undefined;});return operation;
  }
  async call<T>(route:string,body?:unknown,signal?:AbortSignal):Promise<T>{
    if(this.stopping||!this.info)throw new Error('Network worker not started or is shutting down');
    const timeout=AbortSignal.timeout(15000);
    const res=await fetch(`http://${this.info.admin}${route}`,{method:body===undefined?'GET':'POST',headers:{Authorization:`Bearer ${this.token}`,'Content-Type':'application/json'},...(body===undefined?{}:{body:JSON.stringify(body)}),signal:signal?AbortSignal.any([timeout,signal]):timeout});
    const value:any=parseExactJSON(await res.text());if(!res.ok)throw new Error(value.error||`Network error ${res.status}`);return value;
  }
  private async configure(profileId:string,schemaPath:string|undefined,scene:{id:string;rules:Scenario['rules'];strictHosts:Scenario['strictHosts']},expectedSchemaHash?:string){
    if(expectedSchemaHash&&(!schemaPath||!/^[a-f0-9]{64}$/.test(expectedSchemaHash)))throw new Error('Pinned network schema requires its descriptor and SHA-256 graph hash');
    await this.start();
    if(schemaPath){const loaded=await this.call<{hash:string}>('/schema',{path:schemaPath});if(expectedSchemaHash&&loaded.hash!==expectedSchemaHash)throw new Error('Loaded network schema differs from the pinned compiled graph');}
    return this.call('/activate',{...scene,profileId});
  }
  activate(scenario:Scenario,profileId:string,schemaPath?:string,expectedSchemaHash?:string){validateScenario(scenario);return this.configure(profileId,schemaPath,{id:scenario.id,rules:scenario.rules,strictHosts:scenario.strictHosts},expectedSchemaHash);}
  capture(profileId:string,schemaPath?:string,expectedSchemaHash?:string){return this.configure(profileId,schemaPath,{id:this.runId??'capture',rules:[],strictHosts:[]},expectedSchemaHash);}
  async activateForClient(clientIp:string,scenario:Scenario,profileId:string){validateScenario(scenario);await this.start();return this.call<ActivationReceipt>('/activate?client='+encodeURIComponent(clientIp),{id:scenario.id,profileId,rules:scenario.rules,strictHosts:scenario.strictHosts});}
  async prepareScenarios(scenarios:readonly Scenario[],profileId:string,signal?:AbortSignal){
    await this.start();
    for(const scenario of scenarios){signal?.throwIfAborted();validateScenario(scenario);const ack=await this.call<{scenarioId:string}>('/prepare',{id:scenario.id,profileId,rules:scenario.rules,strictHosts:scenario.strictHosts},signal);if(ack.scenarioId!==scenario.id)throw new Error('Prepared Mock identity differs from its acknowledgement');}
  }
  activatePreparedForClient(clientIp:string,scenarioId:string){return this.call<ActivationReceipt>('/activate/prepared',{client:clientIp,scenarioId});}
  setRulesEnabled(rules:{ruleId:string;enabled:boolean}[],clientIp?:string){return this.call('/rules',{rules,...(clientIp?{client:clientIp}:{})});}
  history(clientIp?:string){return this.call<Pick<NetworkObservation,'flows'|'inflight'|'interceptionFailures'|'archiveError'|'captureGeneration'>&{scope:'retained-history';historyArchiveError?:string}>('/flows/history'+(clientIp?'?client='+encodeURIComponent(clientIp):''));}
  flows(clientIp?:string){return this.call<NetworkObservation&{scenarioId:string}>('/flows'+(clientIp?'?client='+encodeURIComponent(clientIp):''));}
  snapshot(clientIp?:string){return this.call<NetworkObservation&{scenarioId:string;observedRequestsComplete:boolean}>('/flows/full'+(clientIp?'?client='+encodeURIComponent(clientIp):''));}
  scope(clientIp:string,scenarioId:string){return this.call<{client:string;scenarioId:string}>('/scope',{client:clientIp,scenarioId});}
  /** Wildcard binding survives DHCP changes; the phone destination is read anew. */
  async connectionProxy(clientIp?:string){
    if(!this.info||this.stopping)throw new Error('Network worker is not running');
    const route=this.options.proxy,generation=this.generation;
    const address=route&&(route.host==='auto'||route.host==='0.0.0.0')?await automaticProxyAddress(route.port,route.interface,clientIp):this.info.proxy;
    if(!this.info||this.stopping||generation!==this.generation)throw new Error('Network worker closed during address discovery');
    return address;
  }

  /** No disk PID is signalled. Shutdown uses the original private bearer and worker identity. */
  static async restoreAbandoned(store:Store,id:string,ownerPid:number,deviceId?:string){
    let raw:unknown;try{raw=await store.get('network-workers',id);}catch(error:any){if(error.code==='ENOENT')return true;throw error;}
    const record=WorkerRecord.parse(raw);
    if(record.id!==id||record.ownerPid!==ownerPid||record.ownerMachineId!==await localMachineIdentity()||record.deviceId!==deviceId||!processExited(ownerPid)||record.process!==id+'_network')throw new Error('Network recovery ownership differs or owner is still live');
    if(record.state==='closed')return true;
    let rawNative:unknown;try{rawNative=await store.get('native-processes',record.process);}catch(error:any){if(error.code==='ENOENT'){await store.put('network-workers',id,{...record,state:'closed',closeProof:'no-native-spawn-intent'});return true;}throw error;}
    const native=z.object({id:z.literal(record.process),sessionId:z.literal(id),deviceId:z.string().optional(),ownerPid:z.literal(ownerPid),state:z.enum(['starting','running','closed']),pid:z.number().int().positive().optional()}).passthrough().parse(rawNative);
    if(native.deviceId!==deviceId)throw new Error('Network native ownership differs');
    const finish=async(proof:string)=>{await store.put('native-processes',record.process,{...native,state:'closed',closedAt:new Date().toISOString(),closeProof:proof});await store.put('network-workers',id,{...record,state:'closed',closeProof:proof});return true;};
    if(native.state==='closed')return finish('native-close-record');
    if(native.pid&&processExited(native.pid))return finish('recorded-child-exited');
    const receiptSchema=z.object({workerId:z.literal(id),ownerPid:z.literal(ownerPid),pid:z.number().int().positive(),tokenHash:z.literal(tokenHash(record.token)),state:z.enum(['starting','running','closed']),admin:z.string().optional(),proxy:z.string().optional()}).strict();
    let receipt:z.infer<typeof receiptSchema>;
    try{receipt=receiptSchema.parse(parseExactJSON(await readFile(store.file('network-workers',id+'.json'),'utf8')));}catch(error:any){if(error.code==='ENOENT')return false;throw error;}
    if(native.pid&&native.pid!==receipt.pid)throw new Error('Network child receipt PID differs');
    if(processExited(receipt.pid))return finish('authenticated-child-receipt-and-exit');
    if(receipt.state!=='closed'&&receipt.admin){
      const info=workerInfo({proxy:receipt.proxy,admin:receipt.admin,ca:'recovery',workerId:id},id);
      try{const res=await fetch(`http://${info.admin}/shutdown`,{method:'POST',headers:{Authorization:`Bearer ${record.token}`},signal:AbortSignal.timeout(2000)});if(!res.ok||(await res.json() as {workerId?:string}).workerId!==id)return false;}catch{return false;}
    }
    const deadline=Date.now()+5000;
    while(!processExited(receipt.pid)){if(Date.now()>=deadline)return false;await new Promise(resolve=>setTimeout(resolve,50));}
    return finish('authenticated-shutdown-and-child-exit');
  }
}
