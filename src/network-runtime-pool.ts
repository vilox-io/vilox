import {createHash,randomBytes} from 'node:crypto';
import {digest,ProjectSchema,validateScenario,type NetworkObservation,type Project,type Scenario} from '@vilox/wright';
import type {Store} from './store.js';
import {NetworkWorker,type NetworkWorkerOptions} from './network.js';
import {ProxyService,NetworkSession} from './network-session.js';

interface Entry {key:string;identity:string;service:ProxyService;clients:Map<string,NetworkSession>;releaseRequests:Set<string>;state:'open'|'stopping'|'cleanup-failed'|'closed';stop?:Promise<void>;stopError?:unknown;predecessor?:Entry}
export interface SharedNetworkLease {
  readonly workerId:string;readonly clientIp:string;readonly networkSessionId:string;
  start():Promise<{proxy:string}>;snapshot():Promise<NetworkObservation>;receipt():Record<string,unknown>|undefined;close():Promise<void>;
}
type WorkerFactory=(runId:string,options:NetworkWorkerOptions)=>NetworkWorker;

/** Every consumer owns one session. Infrastructure closes only after all
 * authenticated restoration receipts; existing infrastructure is never stopped. */
export class NetworkRuntimePool {
  private readonly entries=new Map<string,Entry>();private readonly owners=new Set<Entry>();private closing=false;
  constructor(private readonly store:Store,private readonly factory:WorkerFactory=(runId,options)=>new NetworkWorker(store,runId,options)){}
  reserve(input:{attemptId:string;deviceId:string;project:Project;scenario?:Scenario;token?:string}):SharedNetworkLease{
    if(this.closing)throw new Error('Shared network runtime is shutting down');
    const route=ProjectSchema.shape.networkRoute.parse(input.project.networkRoute);if(!route?.clientIp||!input.scenario)throw new Error('Shared network session requires an exact peer and immutable Scenario');
    if(input.project.schemaPath&&(!input.project.schemaSnapshot||!/^[a-f0-9]{64}$/.test(input.project.schemaSnapshot.hash)))throw new Error('Shared network capture requires a pinned compiled graph hash');
    const scenario=structuredClone(input.scenario);validateScenario(scenario);
    const key=route.service?'existing:'+route.service.workerId:`${route.host==='auto'?'0.0.0.0':route.host}:${route.port}`;
    const {clientIp:_peer,...selected}=route,listener={...selected,...(route.allowedClients?{allowedClients:[...route.allowedClients].sort()}:{})};
    const identity=digest({listener,profile:input.project.profileId??'core',schema:input.project.schemaSnapshot?.hash??null,credential:input.token?createHash('sha256').update(input.token).digest('hex'):null});
    let entry=this.entries.get(key);
    if(entry?.state==='open'&&entry.identity!==identity)throw new Error('Proxy infrastructure binding differs from its live consumers');
    if(!entry||entry.state!=='open'){const predecessor=entry;entry={key,identity,service:new ProxyService(this.store,'network_shared_'+randomBytes(12).toString('hex'),input.project,this.factory,input.token),clients:new Map(),releaseRequests:new Set(),state:'open',predecessor};this.entries.set(key,entry);this.owners.add(entry);}
    if(entry.clients.has(route.clientIp))throw new Error('The exact proxy peer is already owned by another device operation');
    const owner=entry,session=owner.service.session(route.clientIp,input.deviceId,input.attemptId);owner.clients.set(route.clientIp,session);
    let starting:Promise<{proxy:string}>|undefined,closing:Promise<void>|undefined,closed=false;
    const begin=()=>starting??=(async()=>{if(closed||closing||this.closing)throw new Error('Network session is closing');if(owner.predecessor){if(owner.predecessor.stop)await owner.predecessor.stop;if(owner.predecessor.state!=='closed')throw owner.predecessor.stopError??new Error('Previous infrastructure cleanup remains unconfirmed');owner.predecessor=undefined;}if(closed||closing||this.closing)throw new Error('Network session closed before startup');await session.activate(scenario,input.project.profileId??'core');if(closed||closing||this.closing)throw new Error('Network session closed during client scoping');const proxy=await owner.service.connectionProxy(session.client);if(closed||closing||this.closing)throw new Error('Network session closed during address discovery');return{proxy};})();
    const start=()=>{const pending=begin();void pending.catch(()=>{if(starting===pending)starting=undefined;});return pending;};
    const close=():Promise<void>=>{if(closed)return Promise.resolve();if(closing)return closing;owner.releaseRequests.add(session.client);session.requestRelease();const pending=(async()=>{if(starting)try{await starting;}catch{}await session.close();owner.clients.delete(session.client);if(!owner.clients.size)await this.stopEntry(owner);closed=true;})();closing=pending;void pending.finally(()=>{if(closing===pending)closing=undefined;}).catch(()=>{});return pending;};
    return{workerId:owner.service.id,clientIp:session.client,networkSessionId:session.id,start,snapshot:async()=>{await start();return session.snapshot();},receipt:()=>session.receipt(),close};
  }
  private stopEntry(entry:Entry):Promise<void>{if(entry.state==='closed')return Promise.resolve();if(entry.clients.size)return Promise.reject(new Error('Live sessions retain proxy infrastructure'));if(entry.stop)return entry.stop;entry.state='stopping';const pending=(async()=>{await entry.service.close();entry.state='closed';entry.stopError=undefined;this.owners.delete(entry);if(this.entries.get(entry.key)===entry)this.entries.delete(entry.key);})().catch(error=>{entry.state='cleanup-failed';entry.stopError=error;throw error;});entry.stop=pending;void pending.finally(()=>{if(entry.stop===pending)entry.stop=undefined;}).catch(()=>{});return pending;}
  async retryCleanup(workerId:string){const entry=[...this.owners].find(e=>e.service.id===workerId);if(!entry)return false;if(entry.clients.size){if([...entry.clients.keys()].some(client=>!entry.releaseRequests.has(client)))throw new Error('Live client leases prevent shared cleanup');for(const session of entry.clients.values())await session.close();entry.clients.clear();}await this.stopEntry(entry);return true;}
  async close(){this.closing=true;for(const entry of this.owners)for(const session of entry.clients.values())session.requestRelease();const errors:unknown[]=[];for(const entry of this.owners){for(const [client,session]of entry.clients)try{await session.close();entry.clients.delete(client);}catch(error){errors.push(error);}if(!entry.clients.size)try{await this.stopEntry(entry);}catch(error){errors.push(error);}}if(errors.length)throw new AggregateError(errors,'Network session restoration remains pending');}
}
