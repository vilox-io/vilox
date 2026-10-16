import {createHash} from 'node:crypto';
import {createScenario,digest,type NetworkObservation,type Project,type Scenario} from '@vilox/wright';
import {requireAndroidTransport,type DeviceSession,type Driver} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import type {Store} from './store.js';
import {NetworkWorker,type ActivationReceipt,type NetworkWorkerOptions} from './network.js';
import {ProxyService,NetworkSession} from './network-session.js';
import {verifyFrozenNetworkSchema} from './network-schema.js';
import type {SharedNetworkLease} from './network-runtime-pool.js';
import {AndroidProxyLease} from './proxy-lease.js';

type Factory=(runId:string,options:NetworkWorkerOptions)=>NetworkWorker;
interface RouteIdentity {key:string;identity:string;peer:string;token?:string}
interface Consumer {session:DeviceSession;attached:boolean;lease?:AndroidProxyLease;tunnel?:{address:string;close():Promise<void>}}
interface Entry {service:ProxyService;sessions:Map<string,NetworkSession>;captureScenario:Scenario;project:Project;devices:Map<string,Consumer>;finished:Set<string>;starting?:Promise<void>;stopping?:Promise<void>;failed?:unknown;closed:boolean}

/** One operation owns a finite batch. Only exact transport peers can share a
 * listener. Each activation commits a new evidence generation; the old native
 * requests keep their original configuration and are never waited on/replayed. */
export class BatchNetworkRuntime {
  private readonly definitions=new Map<string,{identity:string;project:Project;peers:Map<string,string>;scenarios:Map<string,Scenario>}>();
  private readonly entries=new Map<string,Entry>();
  private closing=false;
  get failed(){return [...this.entries.values()].some(entry=>entry.failed!==undefined);}
  constructor(private readonly store:Store,readonly batchId:string,private readonly factory:Factory=(runId,options)=>new NetworkWorker(store,runId,options)){}

  private route(project:Project,deviceId:string):RouteIdentity{
    const route=project.networkRoute;
    if(!route&&project.platform!=='android')throw new Error('Batch network capture on this platform requires an explicit App proxy route');
    if(route&&route.host!=='127.0.0.1'&&!route.clientIp)throw new Error('Batch LAN capture requires one exact clientIp per device');
    const token=route?.tokenEnv?process.env[route.tokenEnv]:undefined;
    if(route?.tokenEnv&&(!token||token.length<32||token.length>512||!/^[\x21-\x7e]+$/.test(token)))throw new Error('Batch proxy credential is unavailable or invalid');
    const schemaHash=project.schemaPath?project.schemaSnapshot?.hash:undefined;
    if(project.schemaPath&&(!schemaHash||!/^[a-f0-9]{64}$/.test(schemaHash)))throw new Error('Batch network capture requires a pinned compiled schema');
    const {clientIp:_clientIp,...selected}=route??{},listener={...selected,...(route?.allowedClients?{allowedClients:[...route.allowedClients].sort()}: {})};
    return{
      key:route?.service?'existing:'+route.service.workerId:route?`${route.host==='auto'?'0.0.0.0':route.host}:${route.port}`:`device:${deviceId}`,
      peer:route?.clientIp??'127.0.0.1',token,
      identity:digest({listener,credential:token?createHash('sha256').update(token).digest('hex'):null,profile:project.profileId??'core',schemaHash:schemaHash??null}),
    };
  }

  /** Validate the entire matrix before any device action or listener starts. */
  validate(project:Project,deviceId:string,scenario?:Scenario){
    const {key,identity,peer}=this.route(project,deviceId),definition=this.definitions.get(key);
    if(definition&&definition.identity!==identity)throw new Error('A batch listener cannot change its route, credential, profile or schema');
    const owner=definition?.peers.get(peer);
    if(owner&&owner!==deviceId)throw new Error('Batch devices cannot share one proxy transport peer');
    const presets=definition?.scenarios??new Map<string,Scenario>();
    if(scenario){const existing=presets.get(scenario.id);if(existing&&existing.hash!==scenario.hash)throw new Error('Prepared batch Scenario identity changed');presets.set(scenario.id,scenario);}
    if(!definition)this.definitions.set(key,{identity,project,peers:new Map([[peer,deviceId]]),scenarios:presets});else definition.peers.set(peer,deviceId);
  }

  private entry(key:string,project:Project,deviceId:string){
    let entry=this.entries.get(key);
    if(!entry){
      const route=project.networkRoute,{token}=this.route(project,deviceId);
      const service=new ProxyService(this.store,this.batchId,project,this.factory),sessions=new Map<string,NetworkSession>();
      for(const [peer,id] of this.definitions.get(key)!.peers)sessions.set(id,service.session(peer,id,this.batchId));
      entry={service,sessions,captureScenario:createScenario(project.id,'Batch capture',[],[],[]),project,devices:new Map(),finished:new Set(),closed:false};this.entries.set(key,entry);
    }
    return entry;
  }
  private startEntry(entry:Entry,key:string,signal?:AbortSignal){
    entry.starting??=(async()=>{
      if(entry.project.schemaPath)await verifyFrozenNetworkSchema(this.store,entry.project.schemaPath,entry.project.schemaSnapshot!.hash);
      signal?.throwIfAborted();if(this.closing)throw new Error('Batch network closed before preparation');
      await entry.service.open();
      for(const session of entry.sessions.values())await session.prepare([...this.definitions.get(key)!.scenarios.values(),entry.captureScenario],entry.project.profileId??'core',signal);
    })().catch(error=>{entry.failed=error;throw error;});
    return entry.starting;
  }
  async prepare(signal?:AbortSignal){
    const outcomes=await Promise.allSettled([...this.definitions].map(([key,definition])=>this.startEntry(this.entry(key,definition.project,definition.peers.values().next().value!),key,signal)));
    const errors=outcomes.filter((o):o is PromiseRejectedResult=>o.status==='rejected').map(o=>o.reason);
    if(errors.length)throw new AggregateError(errors,'Batch Mock library preparation failed: '+errors.map(String).join('; '));
  }

  reserve(input:{attemptId:string;device:Device;driver:Driver;session:DeviceSession;project:Project;scenario?:Scenario}):SharedNetworkLease{
    if(this.closing)throw new Error('Batch network runtime is closing');
    const {attemptId,device,driver,session,project}=input;
    if(session.device.id!==device.id||session.driver!==driver)throw new Error('Batch network Driver differs from the owning device session');
    this.validate(project,device.id,input.scenario);
    const {key,peer}=this.route(project,device.id),route=project.networkRoute,entry=this.entry(key,project,device.id);
    const owner=entry;
    let consumer=entry.devices.get(device.id);
    if(consumer&&consumer.session!==session)throw new Error('Batch device session ownership changed');
    if(!consumer){consumer={session,attached:false};entry.devices.set(device.id,consumer);}
    const client=consumer,scenario=input.scenario??entry.captureScenario,networkSession=entry.sessions.get(device.id)!;
    let receipt:ActivationReceipt|undefined,starting:Promise<{proxy:string}>|undefined,closed=false,registered=false;
    const start=():Promise<{proxy:string}>=>{
      if(closed||this.closing)return Promise.reject(new Error('Batch attempt network lease is closed'));
      if(starting)return starting;
      starting=(async()=>{
        if(project.schemaPath)await verifyFrozenNetworkSchema(this.store,project.schemaPath,project.schemaSnapshot!.hash);
        if(owner.failed)throw owner.failed;
        const cleanupId=`${this.batchId}_${digest(device.id).slice(0,32)}`;
        if(!client.attached&&!registered){
          await this.store.put('traffic-cleanup',cleanupId,{id:cleanupId,deviceId:device.id,ownerPid:process.pid,workerId:owner.service.id,networkSessionId:networkSession.id,...(route?.clientIp?{shared:true,clientIp:peer}:{})});
          await session.addCleanup('network:'+cleanupId,()=>this.releaseDevice(key,device.id),cleanupId);registered=true;
        }
        await this.startEntry(owner,key);
        if(this.closing||closed)throw new Error('Batch attempt closed during network startup');
        const began=performance.now();
        await this.store.event(attemptId,'mock_activation_requested',{batchId:this.batchId,workerId:owner.service.id,deviceId:device.id,clientIp:peer,scenarioId:scenario.id,scenarioHash:scenario.hash});
        const ack=await networkSession.activate(scenario,project.profileId??'core');
        if(ack.scenarioId!==scenario.id||![ack.captureGeneration,ack.scopeGeneration,ack.configurationRevision].every(value=>Number.isSafeInteger(value)&&value>=0))throw new Error('Mock activation did not return a valid configuration receipt');
        receipt=ack;
        let address=await owner.service.connectionProxy(peer);
        if(!client.attached){
          if(!route){client.lease=new AndroidProxyLease(this.store,device,requireAndroidTransport(driver));await client.lease.attach(this.batchId,address);}
          else if(route.devicePort){if(!driver.openTunnel)throw new Error('Batch device has no reverse tunnel capability');client.tunnel=await driver.openTunnel(route.port,route.devicePort);}
          client.attached=true;
        }else if(client.lease)await client.lease.verify();
        address=client.tunnel?.address??address;
        await this.store.event(attemptId,'mock_activated',{batchId:this.batchId,workerId:owner.service.id,deviceId:device.id,clientIp:peer,scenarioHash:scenario.hash,...ack,durationMs:performance.now()-began});
        return{proxy:address};
      })().catch(error=>{owner.failed=error;throw error;});
      return starting;
    };
    return{workerId:owner.service.id,clientIp:peer,networkSessionId:networkSession.id,receipt:()=>networkSession.receipt(),start,snapshot:async()=>{
      await start();
      const value=await networkSession.snapshot(),ack=receipt!;
      const belongs=(flow:NonNullable<NetworkObservation['flows']>[number])=>flow.clientAddress===peer&&flow.scenarioId===scenario.id&&flow.captureGeneration===ack.captureGeneration&&flow.scopeGeneration===ack.scopeGeneration;
      if(value.clientAddress!==peer||value.scenarioId!==scenario.id||value.captureGeneration!==ack.captureGeneration||value.scopeGeneration!==ack.scopeGeneration||value.flows.some(flow=>!belongs(flow))||(value.interceptionFailures??[]).some(f=>f.clientAddress!==peer||f.scenarioId!==scenario.id||f.captureGeneration!==ack.captureGeneration||f.scopeGeneration!==ack.scopeGeneration))throw new Error('Batch network evidence differs from the acknowledged device and attempt window');
      return value;
    },close:async()=>{closed=true;if(starting)try{await starting;}catch{}}};
  }

  private async releaseDevice(key:string,deviceId:string){
    const entry=this.entries.get(key),client=entry?.devices.get(deviceId);
    if(!entry||!client)return;
    if(client.tunnel){await client.tunnel.close();client.tunnel=undefined;}
    if(client.lease){await client.lease.restore();client.lease=undefined;}
    await entry.sessions.get(deviceId)!.close();entry.sessions.delete(deviceId);
    // A slower platform may still be acquiring/preparing its Driver. Its
    // preflight reservation also owns the listener across an idle interval.
    const future=[...this.definitions.get(key)!.peers.values()].some(id=>id!==deviceId&&!entry.finished.has(id));
    if(entry.devices.size===1&&!future){await this.stop(entry);}
    entry.finished.add(deviceId);
    entry.devices.delete(deviceId);
  }
  private stop(entry:Entry):Promise<void>{
    if(entry.closed)return Promise.resolve();
    if(entry.stopping)return entry.stopping;
    const pending=(async()=>{for(const [deviceId,session]of entry.sessions){await session.close();entry.sessions.delete(deviceId);}
      await entry.service.close();if(entry.starting)try{await entry.starting;}catch{}entry.closed=true;})();
    entry.stopping=pending;void pending.finally(()=>{if(entry.stopping===pending)entry.stopping=undefined;}).catch(()=>{});return pending;
  }
  async close(){
    this.closing=true;
    const errors:unknown[]=[];
    for(const entry of this.entries.values()){
      if(entry.devices.size){errors.push(new Error('Batch native work or device cleanup remains owned; retry the retained device session'));continue;}
      try{await this.stop(entry);}catch(error){errors.push(error);}
    }
    if(errors.length)throw new AggregateError(errors,'Batch network cleanup remains pending');
  }
}
