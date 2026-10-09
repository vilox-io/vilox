import {createHash,randomBytes} from 'node:crypto';
import {digest,ProjectSchema,validateScenario,type NetworkObservation,type Project,type Scenario} from '@vela/wright';
import type {Store} from './store.js';
import {NetworkWorker,type NetworkWorkerOptions} from './network.js';
import {verifyFrozenNetworkSchema} from './network-schema.js';

interface SharedWorker {
  readonly id:string;
  readonly info?:{proxy:string};
  activate(scenario:Scenario,profileId:string,schemaPath?:string,expectedSchemaHash?:string):Promise<unknown>;
  snapshot(clientIp?:string):Promise<NetworkObservation>;
  scope(clientIp:string,scenarioId:string):Promise<unknown>;
  stop():Promise<void>;
}

interface Entry {
  readonly key:string;
  readonly identity:string;
  readonly worker:SharedWorker;
  readonly clients:Map<string,{attemptId:string;deviceId:string;close():Promise<void>}>;
  readonly scenario:Scenario;
  readonly profileId:string;
  readonly schemaPath?:string;
  readonly schemaHash?:string;
  predecessor?:Entry;
  state:'open'|'failed'|'stopping'|'cleanup-failed'|'closed';
  failure?:unknown;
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
  private readonly owners=new Set<Entry>();
  private closing=false;

  constructor(private readonly store:Store,private readonly workerFactory:WorkerFactory=(runId,options)=>new NetworkWorker(store,runId,options)){}

  reserve(input:{attemptId:string;deviceId:string;project:Project;scenario?:Scenario;token?:string}):SharedNetworkLease{
    if(this.closing)throw new Error('Shared network runtime is shutting down');
    const route=ProjectSchema.shape.networkRoute.parse(input.project.networkRoute);
    if(!route||route.host==='127.0.0.1'||!route.clientIp||!input.scenario)throw new Error('Shared network runtime requires an explicit LAN route, clientIp and immutable Scenario');
    const allowedClients=[...(route.allowedClients??[])].sort();
    if(route.tokenEnv&&(!input.token||input.token.length<32||input.token.length>512||!/^[\x21-\x7e]+$/.test(input.token)))throw new Error('Shared LAN proxy credential is unavailable or invalid');
    if(!route.tokenEnv&&input.token!==undefined)throw new Error('A shared proxy credential requires an explicit tokenEnv');
    if(!input.token&&!allowedClients.length)throw new Error('Shared LAN proxy requires an explicit credential or exact allowedClients');
    if(allowedClients.length&&!allowedClients.includes(route.clientIp))throw new Error('The scoped clientIp must belong to allowedClients');
    const scenario=structuredClone(input.scenario);validateScenario(scenario);
    const schemaPath=input.project.schemaPath,schemaHash=schemaPath?input.project.schemaSnapshot?.hash:undefined;
    if(schemaPath&&(!schemaHash||!/^[a-f0-9]{64}$/.test(schemaHash)))throw new Error('Shared network schema requires a pinned compiled graph hash');
    const clientIp=route.clientIp;
    const key=`${route.host}:${route.port}`;
    const identity=digest({
      route:{host:route.host,port:route.port,mode:route.mode,allowedClients,tokenHash:input.token===undefined?null:createHash('sha256').update(input.token).digest('hex')},
      profileId:input.project.profileId??'core',schemaHash:schemaHash??null,scenario:{rules:scenario.rules,strictHosts:scenario.strictHosts},
    });
    let entry=this.entries.get(key);
    if(entry&&['open','failed'].includes(entry.state)&&entry.identity!==identity)throw new Error(`Proxy ${key} is already serving a different Scenario, schema, profile or credential`);
    if(entry?.state==='failed')throw new Error('Shared network worker startup failed; its existing leases must complete cleanup before another operation');
    if(!entry||entry.state==='stopping'||entry.state==='cleanup-failed'){
      const predecessor=entry;
      const worker=this.workerFactory(`network_shared_${identity.slice(0,12)}_${randomBytes(6).toString('hex')}`,{proxy:{host:route.host,port:route.port,token:input.token,...(allowedClients.length?{allowedClients}:{})}});
      entry={key,identity,worker,clients:new Map(),state:'open',scenario,profileId:input.project.profileId??'core',schemaPath,schemaHash,predecessor};this.entries.set(key,entry);this.owners.add(entry);
    }
    const existing=entry.clients.get(clientIp);
    if(existing)throw new Error(`Proxy client ${clientIp} is already owned by ${existing.deviceId}; concurrent evidence cannot share one client identity`);
    const owner=entry,scenarioId=scenario.id;
    let closing=false,detached=false,complete=false,scoped=false,scopeAttempted=false,closingOperation:Promise<void>|undefined;
    let operations:Promise<unknown>=Promise.resolve();
    const serialize=<T>(operation:()=>Promise<T>):Promise<T>=>{
      const pending=operations.then(operation);operations=pending.catch(()=>{});return pending;
    };
    const open=async()=>{
      if(closing||this.closing)throw new Error('Shared network lease is already closing');
      if(schemaPath)await verifyFrozenNetworkSchema(this.store,schemaPath,schemaHash!);
      if(closing||this.closing)throw new Error('Shared network lease closed during schema verification');
      await this.startEntry(owner);
      if(closing||this.closing)throw new Error('Shared network lease closed during startup');
      if(!scoped){scopeAttempted=true;await owner.worker.scope(clientIp,scenarioId);scoped=true;}
      if(closing)throw new Error('Shared network lease closed during client scoping');
      if(!owner.worker.info)throw new Error('Shared network worker is unavailable');
      return{proxy:owner.worker.info.proxy};
    };
    const close=():Promise<void>=>{
      if(complete)return Promise.resolve();
      closing=true;
      if(closingOperation)return closingOperation;
      const pending=serialize(async()=>{
        // A rejected scope request can have reached the worker. Release must be
        // confirmed before the transport identity can be reserved by another run.
        if(detached||owner.clients.size===1){
          // Exit of the sole owned Worker supersedes scope removal, including
          // background HTTP still in flight. Mark shutdown before admitting a
          // successor; no other live client's listener is ever stopped here.
          if(!detached){detached=true;owner.clients.delete(clientIp);}await this.stopEntry(owner);scopeAttempted=false;scoped=false;
        }else{
          if(scopeAttempted){await owner.worker.scope(clientIp,'');scopeAttempted=false;scoped=false;}
          if(!detached){detached=true;owner.clients.delete(clientIp);}
          if(owner.clients.size===0)await this.stopEntry(owner);
        }
        complete=true;
      });
      closingOperation=pending;
      void pending.then(()=>{if(closingOperation===pending)closingOperation=undefined;},()=>{if(closingOperation===pending)closingOperation=undefined;});
      return pending;
    };
    owner.clients.set(clientIp,{attemptId:input.attemptId,deviceId:input.deviceId,close});
    return{workerId:owner.worker.id,clientIp,start:()=>serialize(open),snapshot:()=>serialize(async()=>{
      await open();const value=await owner.worker.snapshot(clientIp);
      if(value.clientAddress!==clientIp||value.scenarioId!==scenarioId||value.flows.some(flow=>flow.clientAddress!==clientIp||flow.scenarioId!==scenarioId)||(value.interceptionFailures??[]).some(failure=>failure.clientAddress!==clientIp||failure.scenarioId!==scenarioId))throw new Error('Shared network snapshot returned a different client or Scenario scope');
      return value;
    }),close};
  }

  private async predecessorClosed(entry:Entry){
    const predecessor=entry.predecessor;
    if(!predecessor)return;
    const closed=()=>predecessor.state==='closed';
    if(closed()){entry.predecessor=undefined;return;}
    if(predecessor.stop)await predecessor.stop;
    if(!closed())throw predecessor.failure??new Error('Preceding shared network cleanup remains pending');
    entry.predecessor=undefined;
  }

  private startEntry(entry:Entry):Promise<void>{
    if(entry.state!=='open')return Promise.reject(entry.failure??new Error('Shared network owner is closing'));
    if(entry.start)return entry.start;
    let dispatched=false;
    const pending=(async()=>{
      await this.predecessorClosed(entry);
      if(entry.state!=='open'||this.closing)throw new Error('Shared network owner closed before startup');
      dispatched=true;
      await entry.worker.activate(entry.scenario,entry.profileId,entry.schemaPath,entry.schemaHash);
      if(!entry.worker.info)throw new Error('Shared network worker did not publish a proxy address');
    })();
    entry.start=pending;
    void pending.catch(error=>{if(dispatched){entry.state='failed';entry.failure=error;}else if(entry.start===pending)entry.start=undefined;});
    return pending;
  }

  private stopEntry(entry:Entry):Promise<void>{
    if(entry.state==='closed')return Promise.resolve();
    if(entry.clients.size) return Promise.reject(new Error('Live client leases prevent shared network shutdown'));
    if(entry.stop)return entry.stop;
    entry.state='stopping';
    const pending=(async()=>{
      await this.predecessorClosed(entry);
      await entry.worker.stop();
      entry.state='closed';entry.failure=undefined;this.owners.delete(entry);
      if(this.entries.get(entry.key)===entry)this.entries.delete(entry.key);
    })();
    entry.stop=pending;
    void pending.catch(error=>{entry.state='cleanup-failed';entry.failure=error;if(entry.stop===pending)entry.stop=undefined;});
    return pending;
  }

  async retryCleanup(workerId:string):Promise<boolean>{
    const entry=[...this.owners].find(owner=>owner.worker.id===workerId);
    if(!entry)return false;
    await this.stopEntry(entry);
    return true;
  }

  async close(){
    this.closing=true;
    const errors:unknown[]=[];
    for(const entry of [...this.owners]){
      if(entry.clients.size){const outcomes=await Promise.allSettled([...entry.clients.values()].map(client=>client.close()));for(const result of outcomes)if(result.status==='rejected')errors.push(result.reason);}
      else try{await this.stopEntry(entry);}catch(error){errors.push(error);}
    }
    if(errors.length)throw new AggregateError(errors,'Shared network runtime cleanup failed');
  }
}
