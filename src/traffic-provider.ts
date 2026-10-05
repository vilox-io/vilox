import type {Device} from '@vela/device/protocol';
import type {Driver} from '@vela/device/integration';
import type {ArtifactStore, Project, Scenario, TrafficProvider} from '@vela/wright';
import {NetworkWorker} from './network.js';
import {AndroidProxyLease, type ProxyTransport} from './proxy-lease.js';
import type {Store} from './store.js';

export class GoTrafficProvider implements TrafficProvider {
  private readonly worker: NetworkWorker;
  private lease?: AndroidProxyLease;
  constructor(
    private readonly store: ArtifactStore,
    private readonly attemptId: string,
    private readonly device: Device,
    private readonly driver: Driver,
    private readonly project: Project,
    private readonly scenario?: Scenario,
  ) {
    if (device.platform !== 'android') throw new Error('Network capture is currently supported only on Android');
    this.worker = new NetworkWorker(store as Store, attemptId);
  }
  async start() {
    await this.store.put('traffic-cleanup',this.attemptId,{id:this.attemptId,deviceId:this.device.id,ownerPid:process.pid,workerStopped:false});
    const protocolProfile=this.project.profileId??'core';
    if (this.scenario) await this.worker.activate(this.scenario, protocolProfile, this.project.schemaPath);
    else await this.worker.capture(protocolProfile);
    if (!this.worker.info) throw new Error('Network worker did not publish a proxy address');
    const lease = new AndroidProxyLease(this.store as Store, this.device, this.driver as unknown as ProxyTransport);
    this.lease = lease;
    await lease.attach(this.attemptId, this.worker.info.proxy);
  }
  snapshot() { return this.worker.snapshot(); }
  async close() {
    const errors: unknown[] = [];
    if (this.lease) {
      try { await this.lease.restore();this.lease=undefined; } catch (error) { errors.push(error); }
    }
    try { await this.worker.stop();await this.store.put('traffic-cleanup',this.attemptId,{id:this.attemptId,deviceId:this.device.id,ownerPid:process.pid,workerStopped:true}); } catch (error) { errors.push(error); }
    if (errors.length) throw new AggregateError(errors, 'Traffic cleanup failed');
  }
}
