import type {Device} from '@vela/device/protocol';
import type {Driver} from '@vela/device/integration';
import type {ArtifactStore, Project, Scenario, TrafficProvider} from '@vela/wright';
import {NetworkWorker} from './network.js';
import {AndroidProxyLease, type ProxyTransport} from './proxy-lease.js';
import type {Store} from './store.js';

export class GoTrafficProvider implements TrafficProvider {
  private readonly worker: NetworkWorker;
  private lease?: AndroidProxyLease;
  private tunnel?:{address:string;close():Promise<void>};
  constructor(
    private readonly store: ArtifactStore,
    private readonly attemptId: string,
    private readonly device: Device,
    private readonly driver: Driver,
    private readonly project: Project,
    private readonly scenario?: Scenario,
  ) {
    const route=project.networkRoute;
    if(!route&&device.platform!=='android')throw new Error('This platform needs an explicit App proxy route');
    if(route?.devicePort&&(route.host!=='127.0.0.1'||!driver.openTunnel))throw new Error('Device reverse routing requires an Android/Harmony loopback proxy');
    const token=route?.tokenEnv?process.env[route.tokenEnv]:undefined;if(route?.tokenEnv&&(!token||token.length<32||token.length>512||!/^[\x21-\x7e]+$/.test(token)))throw new Error('Proxy credential must contain 32-512 printable ASCII characters');
    this.worker = new NetworkWorker(store as Store, attemptId,{...(route?{proxy:{host:route.host,port:route.port,token}}:{})});
  }
  async start() {
    await this.store.put('traffic-cleanup',this.attemptId,{id:this.attemptId,deviceId:this.device.id,ownerPid:process.pid,workerStopped:false});
    const protocolProfile=this.project.profileId??'core';
    if (this.scenario) await this.worker.activate(this.scenario, protocolProfile, this.project.schemaPath);
    else await this.worker.capture(protocolProfile);
    if (!this.worker.info) throw new Error('Network worker did not publish a proxy address');
    if(this.project.networkRoute){
      const route=this.project.networkRoute;
      if(route.devicePort)this.tunnel=await this.driver.openTunnel!(route.port,route.devicePort);
      await this.store.event(this.attemptId,'proxy_attached',{deviceId:this.device.id,mode:route.mode,address:this.tunnel?.address??this.worker.info.proxy,authenticated:Boolean(route.tokenEnv),verified:'listener-and-owned-tunnel-only',scope:'The App must be explicitly configured to use this proxy; only captured requests are evidence'});
      return;
    }
    const lease = new AndroidProxyLease(this.store as Store, this.device, this.driver as unknown as ProxyTransport);
    this.lease = lease;
    await lease.attach(this.attemptId, this.worker.info.proxy);
  }
  snapshot() { return this.worker.snapshot(); }
  async close() {
    const errors: unknown[] = [];
    if(this.tunnel)try{await this.tunnel.close();this.tunnel=undefined;}catch(error){errors.push(error);}
    if (this.lease) {
      try { await this.lease.restore();this.lease=undefined; } catch (error) { errors.push(error); }
    }
    try { await this.worker.stop();await this.store.put('traffic-cleanup',this.attemptId,{id:this.attemptId,deviceId:this.device.id,ownerPid:process.pid,workerStopped:true}); } catch (error) { errors.push(error); }
    if (errors.length) throw new AggregateError(errors, 'Traffic cleanup failed');
  }
}

/** Network routing belongs to the product composition, not to a UI Driver. */
export function networkCapabilities(device:Device){return{available:device.status==='device',mock:device.status==='device',routes:device.platform==='android'?['system-proxy','app-proxy']:['app-proxy'],reverseTunnel:device.platform!=='ios',conditions:['App traffic must use the selected proxy','HTTPS requires certificate trust in the tested App; pinned TLS is not bypassed','LAN listeners require explicit credentials','Observed traffic is not proof of App ownership']};}
