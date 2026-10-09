import type {Device} from '@vela/device/protocol';
import {requireAndroidTransport,type Driver} from '@vela/device/integration';
import {stringifyExactJSON,type ArtifactStore,type NetworkObservation,type Project,type Scenario,type TrafficProvider} from '@vela/wright';
import {NetworkWorker} from './network.js';
import {NetworkRuntimePool,type SharedNetworkLease} from './network-runtime-pool.js';
import {AndroidProxyLease} from './proxy-lease.js';
import type {Store} from './store.js';
import {createHash,randomBytes} from 'node:crypto';
import {mkdir,rename,rm,writeFile} from 'node:fs/promises';

export class GoTrafficProvider implements TrafficProvider {
  private readonly worker?: NetworkWorker;
  private shared?:SharedNetworkLease;
  private started=false;
  private readonly token?:string;
  private starting?:Promise<void>;
  private closing?:Promise<void>;
  private closeRequested=false;
  private closed=false;
  private readonly archived=new Map<string,string>();
  private lease?: AndroidProxyLease;
  private tunnel?:{address:string;close():Promise<void>};
  constructor(
    private readonly store: ArtifactStore,
    private readonly attemptId: string,
    private readonly device: Device,
    private readonly driver: Driver,
    private readonly project: Project,
    private readonly scenario?: Scenario,
    private readonly sharedPool?:NetworkRuntimePool,
  ) {
    const route=project.networkRoute;
    if(!route&&device.platform!=='android')throw new Error('This platform needs an explicit App proxy route');
    if(route?.devicePort&&(route.host!=='127.0.0.1'||!driver.openTunnel))throw new Error('Device reverse routing requires an Android/Harmony loopback proxy');
    if(route?.clientIp&&(!scenario||!sharedPool))throw new Error('clientIp requires an immutable Scenario and the owning shared Network Runtime');
    const token=route?.tokenEnv?process.env[route.tokenEnv]:undefined;if(route?.tokenEnv&&(!token||token.length<32||token.length>512||!/^[\x21-\x7e]+$/.test(token)))throw new Error('Proxy credential must contain 32-512 printable ASCII characters');this.token=token;
    if(!(sharedPool&&route?.clientIp))this.worker = new NetworkWorker(store as Store, attemptId,{deviceId:device.id,...(route?{proxy:{host:route.host,port:route.port,token,allowedClients:route.allowedClients}}:{})});
  }
  start():Promise<void> {
    if(this.closeRequested)return Promise.reject(new Error('Traffic provider is closing or closed'));
    if(this.started)return Promise.resolve();
    if(this.starting)return this.starting;
    const pending=this.open();this.starting=pending;
    void pending.then(()=>{if(this.starting===pending)this.starting=undefined;},()=>{if(this.starting===pending)this.starting=undefined;});
    return pending;
  }
  private async open() {
    const protocolProfile=this.project.profileId??'core';
    const route=this.project.networkRoute,token=this.token;
    if(this.sharedPool&&route?.clientIp){
      this.shared=this.sharedPool.reserve({attemptId:this.attemptId,deviceId:this.device.id,project:this.project,scenario:this.scenario,token});
      try{
        await this.store.put('traffic-cleanup',this.attemptId,{id:this.attemptId,deviceId:this.device.id,clientIp:route.clientIp,ownerPid:process.pid,workerId:this.shared.workerId,shared:true});
        const info=await this.shared.start();
        await this.store.event(this.attemptId,'proxy_attached',{deviceId:this.device.id,clientIp:route.clientIp,mode:route.mode,address:info.proxy,authenticated:Boolean(token),allowedClients:route.allowedClients??[],authorization:token?route.allowedClients?'token-and-exact-peer':'token':'exact-peer',sharedScenario:true,verified:'listener-client-scope-and-device-lease',scope:'Only flows from the registered TCP peer enter this run evidence'});
      }catch(error){try{await this.shared.close();this.shared=undefined;}catch(cleanup){throw new AggregateError([error,cleanup],'Shared network startup failed and cleanup remains pending');}throw error;}
      this.started=true;return;
    }
    await this.store.put('traffic-cleanup',this.attemptId,{id:this.attemptId,deviceId:this.device.id,ownerPid:process.pid,workerId:this.worker!.id});
    if (this.scenario) await this.worker!.activate(this.scenario, protocolProfile, this.project.schemaPath,this.project.schemaSnapshot?.hash);
    else await this.worker!.capture(protocolProfile, this.project.schemaPath,this.project.schemaSnapshot?.hash);
    if (!this.worker!.info) throw new Error('Network worker did not publish a proxy address');
    if(this.project.networkRoute){
      const route=this.project.networkRoute;
      if(route.devicePort)this.tunnel=await this.driver.openTunnel!(route.port,route.devicePort);
      await this.store.event(this.attemptId,'proxy_attached',{deviceId:this.device.id,mode:route.mode,address:this.tunnel?.address??this.worker!.info.proxy,authenticated:Boolean(token),allowedClients:route.allowedClients??[],authorization:token?route.allowedClients?'token-and-exact-peer':'token':route.allowedClients?'exact-peer':'loopback',verified:'listener-and-owned-tunnel-only',scope:'The App must be explicitly configured to use this proxy; only captured requests are evidence'});
      this.started=true;return;
    }
    const lease = new AndroidProxyLease(this.store as Store, this.device, requireAndroidTransport(this.driver));
    this.lease = lease;
    await lease.attach(this.attemptId, this.worker!.info.proxy);this.started=true;
  }
  private async archive(name:string,value:unknown){
    if(!/^(?:flow|intercept)_[a-f0-9]{24}\.json$/.test(name))throw new Error('Scoped network artifact identity is invalid');
    const body=stringifyExactJSON(value),hash=createHash('sha256').update(body).digest('hex');if(this.archived.get(name)===hash)return;
    const directory=this.store.file('artifacts',this.attemptId,'network'),target=this.store.file('artifacts',this.attemptId,'network',name),temporary=this.store.file('artifacts',this.attemptId,'network',`.${name}.${randomBytes(6).toString('hex')}`);await mkdir(directory,{recursive:true,mode:0o700});
    try{await writeFile(temporary,body,{mode:0o600,flag:'wx'});await rename(temporary,target);this.archived.set(name,hash);}finally{await rm(temporary,{force:true}).catch(()=>{});}
  }
  private async archiveShared(value:NetworkObservation):Promise<NetworkObservation>{
    try{for(const flow of value.flows)await this.archive(`flow_${flow.id}.json`,flow);for(const failure of value.interceptionFailures??[])await this.archive(`intercept_${failure.id}.json`,failure);return value;}
    catch{return{...value,archiveError:'scoped network evidence could not be persisted',observedRequestsComplete:false};}
  }
  async snapshot() { const value=await(this.shared?this.shared.snapshot():this.worker!.snapshot());return this.shared?this.archiveShared(value):value; }
  close():Promise<void> {
    if(this.closed)return Promise.resolve();
    this.closeRequested=true;
    if(this.closing)return this.closing;
    const pending=(async()=>{if(this.starting)try{await this.starting;}catch{}await this.cleanup();this.closed=true;})();this.closing=pending;
    void pending.then(()=>{if(this.closing===pending)this.closing=undefined;},()=>{if(this.closing===pending)this.closing=undefined;});
    return pending;
  }
  private async cleanup() {
    const errors: unknown[] = [];
    if(this.tunnel)try{await this.tunnel.close();this.tunnel=undefined;}catch(error){errors.push(error);}
    if (this.lease) {
      try { await this.lease.restore();this.lease=undefined; } catch (error) { errors.push(error); }
    }
    try { if(this.shared){await this.shared.close();this.shared=undefined;}else await this.worker?.stop(); } catch (error) { errors.push(error); }
    if(!errors.length)this.started=false;
    if (errors.length) throw new AggregateError(errors, 'Traffic cleanup failed');
  }
}

/** Network routing belongs to the product composition, not to a UI Driver. */
export function networkCapabilities(device:Device){return{available:device.status==='device',mock:device.status==='device',routes:device.platform==='android'?['system-proxy','app-proxy']:['app-proxy'],reverseTunnel:device.platform!=='ios',conditions:['App traffic must use the selected proxy','HTTPS requires certificate trust in the tested App; pinned TLS is not bypassed','LAN listeners require an explicit proxy credential or exact allowedClients; a configured token is always required','A shared LAN listener requires one exact clientIp per device and filters evidence by the TCP peer','Observed traffic is not proof of App ownership']};}
