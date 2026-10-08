import {createHash,randomBytes} from 'node:crypto';
import {digest,type NetworkObservation,type Project,type Scenario} from '@vela/wright';
import type {Store} from './store.js';
import {NetworkWorker,type NetworkWorkerOptions} from './network.js';

interface SharedWorker {
  readonly id:string;
  readonly info?:{proxy:string};
  activate(scenario:Scenario,profileId:string,schemaPath?:string):Promise<unknown>;
  snapshot(clientIp?:string):Promise<NetworkObservation>;
  scope(clientIp:string,scenarioId:string):Promise<unknown>;
  stop():Promise<void>;
}

interface Entry {
  readonly key:string;
  readonly identity:string;
  readonly worker:SharedWorker;
  readonly clients:Map<string,{attemptId:string;deviceId:string}>;
  refs:number;
  start?:Promise<void>;
  stop?:Promise<void>;
}

export interface SharedNetworkLease {
  readonly workerId:string;
  readonly clientIp:string;
  start():Promise<{proxy:string}>;
  snapshot():Promise<NetworkObservation>;
  close():Promise<void>;
}

type WorkerFactory=(runId:string,options:NetworkWorkerOptions)=>SharedWorker;

/** One immutable LAN scenario may serve several devices, while every consumer
 * receives only flows from its explicitly registered transport peer. */
export class NetworkRuntimePool {
  private readonly entries=new Map<string,Entry>();
  private closing=false;

  constructor(private readonly store:Store,private readonly workerFactory:WorkerFactory=(runId,options)=>new NetworkWorker(store,runId,options)){}

  reserve(input:{attemptId:string;deviceId:string;project:Project;scenario?:Scenario;token:string}):SharedNetworkLease{
    if(this.closing)throw new Error('Shared network runtime is shutting down');
    const route=input.project.networkRoute;
    if(!route||route.host==='127.0.0.1'||!route.clientIp||!input.scenario)throw new Error('Shared network runtime requires an explicit LAN route, clientIp and immutable Scenario');
    const clientIp=route.clientIp;
    const key=`${route.host}:${route.port}`;
    const identity=digest({
      route:{host:route.host,port:route.port,mode:route.mode,tokenHash:createHash('sha256').update(input.token).digest('hex')},
      profileId:input.project.profileId??'core',schemaPath:input.project.schemaPath??null,schemaSnapshot:input.project.schemaSnapshot??null,scenario:{rules:input.scenario.rules,strictHosts:input.scenario.strictHosts},
    });
    let entry=this.entries.get(key);
    if(entry&&entry.identity!==identity)throw new Error(`Proxy ${key} is already serving a different Scenario, schema, profile or credential`);
    if(!entry){
      const worker=this.workerFactory(`network_shared_${identity.slice(0,12)}_${randomBytes(6).toString('hex')}`,{proxy:{host:route.host,port:route.port,token:input.token}});
      entry={key,identity,worker,clients:new Map(),refs:0};this.entries.set(key,entry);
    }
    const existing=entry.clients.get(clientIp);
    if(existing)throw new Error(`Proxy client ${clientIp} is already owned by ${existing.deviceId}; concurrent evidence cannot share one client identity`);
    entry.clients.set(clientIp,{attemptId:input.attemptId,deviceId:input.deviceId});entry.refs++;
    let detached=false,complete=false,scoped=false,scoping:Promise<void>|undefined;
    const start=async()=>{
      if(detached)throw new Error('Shared network lease is already closing');
      if(!entry!.start){
        entry!.start=(async()=>{
          await entry!.worker.activate(input.scenario!,input.project.profileId??'core',input.project.schemaPath);
          if(!entry!.worker.info)throw new Error('Shared network worker did not publish a proxy address');
        })();
      }
      await entry.start;
      if(detached)throw new Error('Shared network lease closed during startup');
      if(!scoped){scoping??=entry.worker.scope(clientIp,input.scenario!.id).then(()=>{scoped=true;});try{await scoping;}finally{if(!scoped)scoping=undefined;}}
      if(!entry.worker.info)throw new Error('Shared network worker is unavailable');
      return{proxy:entry.worker.info.proxy};
    };
    const close=async()=>{
      if(complete)return;
      if(scoped){await entry!.worker.scope(clientIp,'');scoped=false;}
      if(!detached){
        detached=true;entry!.clients.delete(clientIp);entry!.refs--;
      }
      if(entry!.refs===0){
        const stopping=entry!.stop??entry!.worker.stop();entry!.stop=stopping;
        try{await stopping;}catch(error){if(entry!.stop===stopping)entry!.stop=undefined;throw error;}
        if(this.entries.get(key)===entry)this.entries.delete(key);
      }
      complete=true;
    };
    return{workerId:entry.worker.id,clientIp,start,snapshot:async()=>{await start();const value=await entry!.worker.snapshot(clientIp);if(value.clientAddress!==clientIp||value.scenarioId!==input.scenario!.id)throw new Error('Shared network snapshot returned a different client or Scenario scope');return value;},close};
  }

  async close(){
    this.closing=true;
    const errors:unknown[]=[];
    for(const [key,entry] of this.entries)try{const stopping=entry.stop??entry.worker.stop();entry.stop=stopping;await stopping;this.entries.delete(key);}catch(error){entry.stop=undefined;errors.push(error);}
    if(errors.length)throw new AggregateError(errors,'Shared network runtime cleanup failed');
  }
}
