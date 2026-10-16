import {randomBytes,createHash} from 'node:crypto';
import {hostname} from 'node:os';
import {localMachineIdentity} from './local-machine.js';
import {processExited} from '@vilox/device/integration';
import {DatabaseSync} from 'node:sqlite';
import {lstat,realpath} from 'node:fs/promises';
import path from 'node:path';
import {z} from 'zod';
import {parseExactJSON,validateScenario,type NetworkObservation,type Project,type Scenario} from '@vilox/wright';
import {NetworkWorker,type NetworkWorkerOptions,type ActivationReceipt} from './network.js';
import {automaticProxyAddress} from './network-address.js';
import {verifyFrozenNetworkSchema} from './network-schema.js';
import type {Store} from './store.js';

type WorkerFactory=(runId:string,options:NetworkWorkerOptions)=>NetworkWorker;
const ServiceIdentity=z.object({workerId:z.string().regex(/^network_[a-f0-9]{32}$/),admin:z.string().regex(/^127\.0\.0\.1:[1-9]\d{0,4}$/),proxy:z.string(),token:z.string().regex(/^[a-f0-9]{64}$/),ownership:z.enum(['owned','existing'])}).strict();
type ServiceIdentity=z.infer<typeof ServiceIdentity>;
const Receipt=z.object({sessionId:z.string(),ownerId:z.string(),client:z.string(),state:z.enum(['active','released']),schemaHash:z.string(),configurationRevision:z.number().int().nonnegative(),baselineHash:z.string().regex(/^[a-f0-9]{64}$/),restoredHash:z.string().regex(/^[a-f0-9]{64}$/).optional()}).strict();
const Journal=z.object({id:z.string(),ownerPid:z.number().int().positive(),ownerHost:z.string(),ownerMachineId:z.string().regex(/^[a-f0-9]{64}$/),deviceId:z.string(),ownerId:z.string(),client:z.ipv4(),token:z.string().regex(/^[a-f0-9]{64}$/),state:z.enum(['acquiring','active','released']),schemaHash:z.string(),service:ServiceIdentity,baselineHash:z.string().optional(),release:z.unknown().optional()}).strict();

async function remoteCall<T>(identity:ServiceIdentity,route:string,body?:unknown):Promise<T>{
  const response=await fetch(`http://${identity.admin}${route}`,{method:body===undefined?'GET':'POST',headers:{Authorization:`Bearer ${identity.token}`,'Content-Type':'application/json'},...(body===undefined?{}:{body:JSON.stringify(body)}),signal:AbortSignal.timeout(15000)});
  const value:any=parseExactJSON(await response.text());if(!response.ok)throw new Error(value.error??`Proxy service HTTP ${response.status}`);return value;
}

/** Infrastructure ownership has one meaning. Session release is independent
 * of process lifetime, including on an already-running persistent service. */
export class ProxyService {
  readonly worker?:NetworkWorker;
  private starting?:Promise<void>;
  private identity?:ServiceIdentity;
  private sessions=new Map<string,NetworkSession>();
  private closing=false;
  private schemaHash='';
  constructor(private readonly store:Store,readonly ownerId:string,readonly project:Project,factory:WorkerFactory=(runId,options)=>new NetworkWorker(store,runId,options),accessToken?:string){
    if(project.schemaPath&&(!project.schemaSnapshot||!/^[a-f0-9]{64}$/.test(project.schemaSnapshot.hash)))throw new Error('Network capture requires a pinned compiled graph hash');
    const route=project.networkRoute;
    if(!route?.service){const token=accessToken??(route?.tokenEnv?process.env[route.tokenEnv]:undefined);this.worker=factory(ownerId,{captureArchive:false,...(route?{proxy:{host:route.host,interface:route.interface,port:route.port,allowedClients:route.allowedClients,token}}:{})});}
  }
  get id(){return this.worker?.id??this.project.networkRoute!.service!.workerId;}
  get ownership(){return this.worker?'owned' as const:'existing' as const;}
  get info(){return this.identity?{proxy:this.identity.proxy}:undefined;}
  private async registeredIdentity():Promise<ServiceIdentity>{
    const reference=this.project.networkRoute!.service!,root=await realpath(reference.storePath??this.store.root),file=path.join(root,'workspace.sqlite'),info=await lstat(file);
    if(!info.isFile()||info.isSymbolicLink())throw new Error('Existing proxy registration is not an owned workspace database');
    const db=new DatabaseSync(file,{readOnly:true});
    try{
      const application=(db.prepare('PRAGMA application_id').get() as any).application_id;if(application!==0x56494c58)throw new Error('Existing proxy registration has a different workspace identity');
      const row=db.prepare('SELECT json FROM records WHERE kind=? AND key=?').get('network-workers',reference.workerId) as {json?:string}|undefined;
      if(!row?.json)throw new Error('Existing proxy has no registered ownership record');
      const value=z.object({id:z.literal(reference.workerId),ownerMachineId:z.literal(await localMachineIdentity()),state:z.literal('running'),token:z.string().regex(/^[a-f0-9]{64}$/),info:z.object({workerId:z.literal(reference.workerId),admin:z.string(),proxy:z.string()}).passthrough()}).passthrough().parse(parseExactJSON(row.json));
      return ServiceIdentity.parse({workerId:value.id,admin:value.info.admin,proxy:value.info.proxy,token:value.token,ownership:'existing'});
    }finally{db.close();}
  }
  open():Promise<void>{
    if(this.closing)return Promise.reject(new Error('Proxy service is closing'));
    return this.starting??=(async()=>{
      if(this.project.schemaPath)await verifyFrozenNetworkSchema(this.store,this.project.schemaPath,this.project.schemaSnapshot!.hash);
      if(this.closing||this.sessions.size&&[...this.sessions.values()].every(s=>s.releaseRequested))throw new Error('Network session closed during schema verification');
      if(this.worker){const info=await this.worker.start();if(this.project.schemaPath){const loaded=await this.worker.call<{hash:string}>('/schema',{path:this.project.schemaPath});if(loaded.hash!==this.project.schemaSnapshot!.hash)throw new Error('Owned proxy loaded a different schema');}this.identity=ServiceIdentity.parse({workerId:info.workerId,admin:info.admin,proxy:info.proxy,token:this.worker.privateCapability(),ownership:'owned'});}
      else this.identity=await this.registeredIdentity();
      const health=await this.call<{workerId:string;sessionProtocol:number;ready:boolean;proxy:string;status:{schemaHash:string}}>('/health');
      if(health.workerId!==this.id||health.sessionProtocol!==2||health.ready!==true||health.proxy!==this.identity.proxy)throw new Error('Proxy service identity or session protocol differs; upgrade the registered service before binding it');
      if(this.project.schemaSnapshot&&health.status.schemaHash!==this.project.schemaSnapshot.hash)throw new Error('Existing proxy schema differs from the frozen business descriptor');
      const route=this.project.networkRoute;if(route&&Number(health.proxy.split(':').at(-1))!==route.port)throw new Error('Existing proxy listens on a different port');
      this.schemaHash=health.status.schemaHash;
    })();
  }
  private async call<T>(route:string,body?:unknown):Promise<T>{if(!this.identity)throw new Error('Proxy service identity is unavailable');return this.worker?this.worker.call<T>(route,body):remoteCall<T>(this.identity,route,body);}
  session(client:string,deviceId:string,ownerId=this.ownerId){
    if(this.closing)throw new Error('Proxy service is closing');if(this.sessions.has(client))throw new Error('The exact transport peer is already owned');
    const session=new NetworkSession(this.store,this,client,deviceId,ownerId);this.sessions.set(client,session);return session;
  }
  async acquire(session:NetworkSession){await this.open();return{identity:this.identity!,schemaHash:this.schemaHash};}
  request<T>(route:string,body:unknown){return this.call<T>(route,body);}
  returned(session:NetworkSession){if(this.sessions.get(session.client)===session)this.sessions.delete(session.client);}
  async connectionProxy(client:string){await this.open();if(this.worker)return this.worker.connectionProxy(client);const route=this.project.networkRoute!;return route.host==='auto'||route.host==='0.0.0.0'?automaticProxyAddress(route.port,route.interface,client):route.host+':'+route.port;}
  async close(){this.closing=true;if(this.sessions.size)throw new Error('NetworkSession release remains unconfirmed; infrastructure ownership is retained');if(this.worker)await this.worker.stop();}
}

export class NetworkSession {
  readonly id='network_session_'+randomBytes(12).toString('hex');
  private readonly token=randomBytes(32).toString('hex');
  private journal?:z.infer<typeof Journal>;
  private starting?:Promise<void>;
  private releasing?:Promise<void>;
  private closingRequested=false;
  get releaseRequested(){return this.closingRequested;}
  requestRelease(){this.closingRequested=true;}
  private active?:ActivationReceipt;
  private presets=new Map<string,string>();
  constructor(private readonly store:Store,private readonly service:ProxyService,readonly client:string,readonly deviceId:string,readonly ownerId:string){}
  get workerId(){return this.service.id;}
  private input(){if(!this.journal)throw new Error('Network session has no acquisition journal');return{sessionId:this.id,ownerId:this.ownerId,client:this.client,token:this.token,schemaHash:this.journal.schemaHash,workerId:this.workerId};}
  start():Promise<void>{
    if(this.closingRequested||this.releasing||this.journal?.state==='released')return Promise.reject(new Error('Network session is releasing or released'));
    const pending=this.starting??=(async()=>{
      const {identity,schemaHash}=await this.service.acquire(this);if(this.closingRequested)throw new Error('Network session closed before acquisition');
      this.journal=Journal.parse({id:this.id,ownerPid:process.pid,ownerHost:hostname(),ownerMachineId:await localMachineIdentity(),deviceId:this.deviceId,ownerId:this.ownerId,client:this.client,token:this.token,state:'acquiring',schemaHash,service:identity});
      await this.store.put('network-sessions',this.id,this.journal);
      const receipt=Receipt.parse(await this.service.request('/sessions/acquire',this.input()));this.verifyReceipt(receipt,'active');
      this.journal={...this.journal,state:'active',baselineHash:receipt.baselineHash};await this.store.put('network-sessions',this.id,this.journal);
    })();void pending.catch(()=>{if(this.starting===pending)this.starting=undefined;});return pending;
  }
  private verifyReceipt(receipt:z.infer<typeof Receipt>,state:'active'|'released'){
    if(receipt.sessionId!==this.id||receipt.ownerId!==this.ownerId||receipt.client!==this.client||receipt.schemaHash!==this.journal?.schemaHash||receipt.state!==state||state==='released'&&receipt.restoredHash!==receipt.baselineHash||this.journal?.baselineHash&&receipt.baselineHash!==this.journal.baselineHash)throw new Error('Network session receipt differs from its exact ownership or restoration proof');
  }
  async prepare(scenarios:readonly Scenario[],profileId:string,signal?:AbortSignal){
    await this.start();for(const scenario of scenarios){signal?.throwIfAborted();validateScenario(scenario);const old=this.presets.get(scenario.id);if(old){if(old!==scenario.hash)throw new Error('Private Scenario identity changed');continue;}
      const ack=await this.service.request<{scenarioId:string}>('/sessions/prepare',{...this.input(),scene:{id:scenario.id,profileId,rules:scenario.rules,strictHosts:scenario.strictHosts}});if(ack.scenarioId!==scenario.id)throw new Error('Private Scenario preparation acknowledgement differs');this.presets.set(scenario.id,scenario.hash);}
  }
  async activate(scenario:Scenario,profileId:string){await this.prepare([scenario],profileId);const ack=await this.service.request<ActivationReceipt>('/sessions/activate',{...this.input(),scenarioId:scenario.id});if(ack.scenarioId!==scenario.id||![ack.captureGeneration,ack.scopeGeneration,ack.configurationRevision].every(n=>Number.isSafeInteger(n)&&n>=0))throw new Error('Mock activation receipt is invalid');this.active=ack;return ack;}
  receipt(){return this.active?{sessionId:this.id,workerId:this.workerId,ownership:this.service.ownership,client:this.client,...this.active}:undefined;}
  async snapshot():Promise<NetworkObservation>{
    await this.start();if(!this.active)throw new Error('Network evidence requires an acknowledged activation window');
    const flows:NetworkObservation['flows']=[];let offset=0,result:(NetworkObservation&{sessionId:string;snapshotId:string;evidenceRevision?:number;totalFlows:number;nextOffset:number;pageComplete:boolean})|undefined;
    try{do{
      const page=await this.service.request<NonNullable<typeof result>>('/sessions/snapshot',{...this.input(),full:true,offset,limit:200,snapshotId:result?.snapshotId});
      const ack=this.active;if(page.sessionId!==this.id||page.clientAddress!==this.client||page.scenarioId!==ack.scenarioId||page.captureGeneration!==ack.captureGeneration||page.scopeGeneration!==ack.scopeGeneration||page.flows.some(f=>f.clientAddress!==this.client||f.scenarioId!==ack.scenarioId||f.captureGeneration!==ack.captureGeneration||f.scopeGeneration!==ack.scopeGeneration)||result&&(page.totalFlows!==result.totalFlows||page.snapshotId!==result.snapshotId||page.evidenceRevision!==result.evidenceRevision))throw new Error('Evidence page differs from the acknowledged window or changed during reading');
      if(!Number.isSafeInteger(page.nextOffset)||page.nextOffset!==offset+page.flows.length||page.nextOffset>page.totalFlows||!page.pageComplete&&!page.flows.length)throw new Error('Evidence pagination receipt is invalid');flows.push(...page.flows);result=page;offset=page.nextOffset;
    }while(!result.pageComplete);
    return{...result,flows};
    }finally{if(result)await this.service.request('/sessions/snapshot/end',{...this.input(),snapshotId:result.snapshotId});}
  }
  async close(){
    this.closingRequested=true;
    if(this.journal?.state==='released')return;
    if(this.releasing)return this.releasing;
    const pending=(async()=>{if(this.starting)try{await this.starting;}catch{}if(!this.journal){this.service.returned(this);return;}
      const release=Receipt.parse(await this.service.request('/sessions/release',this.input()));this.verifyReceipt(release,'released');this.journal={...this.journal,state:'released',release};await this.store.put('network-sessions',this.id,this.journal);this.service.returned(this);
    })();this.releasing=pending;void pending.finally(()=>{if(this.releasing===pending)this.releasing=undefined;}).catch(()=>{});return pending;
  }
  static async ownsInfrastructure(store:Store,id:string){return Journal.parse(await store.get('network-sessions',id)).service.ownership==='owned';}
  static async restoreAbandoned(store:Store,id:string,ownerPid:number,deviceId:string){
    const record=Journal.parse(await store.get('network-sessions',id));if(record.id!==id||record.ownerPid!==ownerPid||record.ownerMachineId!==await localMachineIdentity()||record.deviceId!==deviceId||!processExited(ownerPid))throw new Error('Network session recovery ownership differs or owner is still live');
    if(record.state==='released'){const proof=Receipt.parse(record.release);if(proof.sessionId!==id||proof.ownerId!==record.ownerId||proof.client!==record.client||proof.schemaHash!==record.schemaHash||proof.state!=='released'||proof.restoredHash!==proof.baselineHash||record.baselineHash&&proof.baselineHash!==record.baselineHash)throw new Error('Network release proof differs');return true;}
    const health=await remoteCall<{workerId:string;sessionProtocol:number}>(record.service,'/health');if(health.workerId!==record.service.workerId||health.sessionProtocol!==2)return false;
    const release=Receipt.parse(await remoteCall(record.service,'/sessions/release',{sessionId:id,ownerId:record.ownerId,client:record.client,token:record.token,schemaHash:record.schemaHash,workerId:record.service.workerId}));
    if(release.sessionId!==id||release.ownerId!==record.ownerId||release.client!==record.client||release.schemaHash!==record.schemaHash||release.state!=='released'||release.restoredHash!==release.baselineHash||record.baselineHash&&release.baselineHash!==record.baselineHash)return false;
    await store.put('network-sessions',id,{...record,state:'released',release});return true;
  }
}
