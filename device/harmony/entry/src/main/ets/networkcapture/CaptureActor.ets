import vpnExtension from '@ohos.net.vpnExtension';
import fs from '@ohos.file.fs';
import { BusinessError } from '@ohos.base';
import bridge, { BridgeSnapshot } from 'libviloxcapture.so';
import { NativeNetworkCaptureMutationRequest, NativeNetworkCaptureStopRequest, NativeNetworkCaptureStatusRequest,
  NativeNetworkCaptureResult, NativeNetworkCaptureOwner, NativeNetworkCapturePrepareRequest } from '../protocol/Generated';
import { SchemaValidator } from '../native/SchemaValidator';
import { CaptureJournal, CaptureJournalFailure, CaptureRecord, CaptureOperation, LocalCaptureState, admit, result, sameOwner, canonical, endpoint, captureCode } from './Journal';
import { ActorServer } from './ActorTransport';
import { routingFacts, VPN_ABILITY, VPN_BUNDLE } from './CaptureClient';

interface CarrierAck { version: number; accepted: boolean; owner: NativeNetworkCaptureOwner; planHash: string; mtu: number; }
interface CarrierHello { version: number; owner: NativeNetworkCaptureOwner; planHash: string; token: string; }
export class CaptureActor {
  private server?: ActorServer;
  private vpn?: vpnExtension.VpnConnection;
  private validator: SchemaValidator;
  private record: CaptureRecord;
  private finishing?: Promise<void>;
  private destructionObserved: boolean = false;
  private cleanup?: Promise<void>;
  private bridgeAdmitted: boolean = false;
  private startFence?: Promise<void>;
  private releaseStart?: () => void;
  private destroyRequested: boolean = false;
  private journal: CaptureJournal;
  private context: vpnExtension.VpnExtensionContext;
  constructor(journal: CaptureJournal, context: vpnExtension.VpnExtensionContext, schema: string) {
    this.journal = journal;
    this.record = journal.read();
    if (this.record.actorRetired || this.record.controlPort > 0) { throw new Error('HARMONY_CAPTURE_EXTENSION_ADMISSION_INVALID'); }
    this.validator = new SchemaValidator(schema);
    this.context = context;
    this.journal.claimActor(this.record);
  }
  private async update(action: () => void): Promise<void> {
    if (this.destroyRequested) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYING'); }
    await this.journal.transact(() => {
      if (this.destroyRequested) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYING'); }
      const latest = this.journal.read();
      if (!sameOwner(latest.request.owner, this.record.request.owner) || latest.planHash !== this.record.planHash ||
          latest.actorInstance !== this.record.actorInstance) { throw new Error('HARMONY_CAPTURE_EXTENSION_OWNER_MISMATCH'); }
      if (latest.events.length !== this.record.events.length) {
        // Before control-port publication the runner may admit the original
        // Stop. Take its current operations/state/events while retaining only
        // actual resources observed by this exact actor instance.
        latest.tunClosed = this.record.tunClosed; latest.vpnDestroyed = this.record.vpnDestroyed;
        latest.originalFdClosed = this.record.originalFdClosed; latest.bridgeId = this.record.bridgeId;
        latest.packetsFromTun = this.record.packetsFromTun; latest.packetsToTun = this.record.packetsToTun;
        latest.appScopeApplied = this.record.appScopeApplied; latest.producersRetired = this.record.producersRetired;
        latest.actorRetired = this.record.actorRetired; latest.permission = this.record.permission;
        this.record = latest;
      }
      this.journal.owned(this.record, action);
    });
  }
  async open(): Promise<void> {
    let opening: Promise<number> | undefined;
    await this.update(() => {
      const owner = this.record.request.owner;
      if (this.journal.fenced(owner.captureId, owner.generation, this.record.planHash)) { throw new Error('HARMONY_CAPTURE_START_CANCELLED'); }
      this.server = new ActorServer(this.record.actorToken, (method: string, request: Object): Promise<Object> => this.handle(method, request));
      this.record.vpnDestroyed = false;
      this.journal.event(this.record, 'vpn_connection_dispatched');
      this.vpn = vpnExtension.createVpnConnection(this.context);
      opening = this.server.start();
    });
    const port = await opening!;
    if (this.destroyRequested) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYING'); }
    let cancelling: boolean = false;
    await this.update(() => {
      if (this.record.controlPort > 0) { throw new Error('HARMONY_CAPTURE_EXTENSION_OWNER_MISMATCH'); }
      this.record.controlPort = port;
      this.record.actorRetired = false; this.record.producersRetired = false; this.record.permission = 'granted';
      const owner = this.record.request.owner;
      cancelling = this.record.state === 'stopping' || this.record.state === 'unresolved' ||
        this.journal.fenced(owner.captureId, owner.generation, this.record.planHash);
      if (!cancelling) {
        this.record.state = 'prepared';
        for (const entry of this.record.operations) {
          if (entry.operation.kind === 'consent' && entry.operation.state === 'running') { entry.operation.state = 'completed'; }
        }
      }
      this.journal.event(this.record, 'system_vpn_consent_observed');
    });
    if (cancelling) { this.retire(); }
  }
  cancelOpening(): void { this.destroyRequested = true; }
  private require(owner: NativeNetworkCaptureOwner): void {
    if (!sameOwner(owner, this.record.request.owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
  }
  private requireStarting(): void {
    const owner = this.record.request.owner;
    if (this.record.state !== 'starting' || this.destroyRequested || this.journal.fenced(owner.captureId, owner.generation, this.record.planHash)) {
      throw new Error('HARMONY_CAPTURE_START_CANCELLED');
    }
  }
  private mutation(request: NativeNetworkCaptureMutationRequest | NativeNetworkCaptureStopRequest, kind: string): CaptureOperation | undefined {
    this.require(request.owner);
    if (request.planHash !== this.record.planHash) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
    if (kind === 'stop') {
      const originalStop = this.record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
      if (originalStop && originalStop.operation.requestId !== request.requestId) { throw new Error('NETWORK_CAPTURE_STOP_ALREADY_ADMITTED'); }
    }
    const operation = admit(this.record, request.requestId, kind, request);
    if (operation) { this.journal.event(this.record, kind + '_admitted'); }
    return operation;
  }
  private async handle(method: string, input: Object): Promise<Object> {
    const schema = method === 'prepare' ? 'NativeNetworkCapturePrepareRequest' : method === 'stop' ? 'NativeNetworkCaptureStopRequest' : method === 'status' || method === 'summary' ? 'NativeNetworkCaptureStatusRequest' : 'NativeNetworkCaptureMutationRequest';
    if (['prepare', 'consent', 'start', 'stop', 'status', 'summary'].indexOf(method) < 0) { throw new Error('HARMONY_CAPTURE_ACTOR_METHOD_INVALID'); }
    this.validator.validate(schema, input);
    const request = input as NativeNetworkCaptureMutationRequest;
    this.require(request.owner);
    if (method === 'status' || method === 'summary') {
      if (this.bridgeAdmitted) {
        const snapshot = bridge.snapshot(this.record.bridgeId); this.observe(snapshot);
        if (this.record.state === 'active' && !snapshot.active) { this.record.state = 'retiring'; this.record.appScopeApplied = false; }
      }
      if (method === 'status') { return result(this.record, request.requestId); }
      const summary: LocalCaptureState = { status: result(this.record, request.requestId),
        packetsFromTun: this.record.packetsFromTun, packetsToTun: this.record.packetsToTun };
      return summary;
    }
    try {
      if (method === 'prepare') {
        const repeated = input as NativeNetworkCapturePrepareRequest;
        const original = JSON.parse(JSON.stringify(this.record.request)) as NativeNetworkCapturePrepareRequest;
        original.requestId = repeated.requestId;
        if (canonical(original) !== canonical(repeated)) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
        await this.update(() => {
          const operation = admit(this.record, repeated.requestId, 'prepare', repeated);
          if (operation) { operation.operation.state = 'completed'; this.journal.event(this.record, 'prepare_observed'); }
        });
        return result(this.record, repeated.requestId);
      }
      if (method === 'start') { return await this.start(request); }
      if (method === 'stop') { return await this.stop(input as NativeNetworkCaptureStopRequest); }
      await this.update(() => {
        const operation = this.mutation(request, 'consent');
        if (operation) { operation.operation.state = 'completed'; this.journal.event(this.record, 'consent_observed'); }
      });
      return result(this.record, request.requestId);
    } catch (error) {
      if (error instanceof CaptureJournalFailure) {
        this.record.state = 'unresolved'; this.record.appScopeApplied = false;
        this.record.producersRetired = false; this.record.error = 'HARMONY_CAPTURE_JOURNAL_UNCONFIRMED'; this.retire();
      }
      throw error as Error;
    }
  }
  private async start(request: NativeNetworkCaptureMutationRequest): Promise<NativeNetworkCaptureResult> {
    let starting: boolean = false;
    await this.update(() => {
      const operation = this.mutation(request, 'start');
      if (!operation) { return; }
      const owner = this.record.request.owner;
      const fenced = this.journal.fenced(owner.captureId, owner.generation, this.record.planHash);
      if (this.record.state !== 'prepared' || this.record.permission !== 'granted' || this.finishing || this.destroyRequested || fenced) {
        operation.operation.state = 'failed'; operation.error = fenced ? 'HARMONY_CAPTURE_START_CANCELLED' : 'HARMONY_CAPTURE_START_STATE_INVALID';
        this.journal.event(this.record, 'start_rejected'); return;
      }
      this.record.state = 'starting'; this.journal.event(this.record, 'starting');
      this.startFence = new Promise<void>((resolve) => { this.releaseStart = resolve; }); starting = true;
    });
    if (!starting) { return result(this.record, request.requestId); }
    try {
      const actual = await routingFacts();
      if (actual.networkId !== this.record.request.networkId || actual.dnsAddress !== this.record.request.dnsAddress) {
        throw new Error('HARMONY_CAPTURE_ROUTING_CHANGED');
      }
      // This completes before the native bridge creates its first socket.
      let protecting: Promise<void> | undefined;
      await this.update(() => {
        this.requireStarting();
        protecting = this.vpn!.protectProcessNet();
      });
      await protecting!;
      let creation: Promise<number> | undefined;
      await this.update(() => {
        this.requireStarting();
        this.record.vpnDestroyed = false; this.record.tunClosed = false;
        this.journal.event(this.record, 'vpn_create_dispatched');
        const routes: Array<vpnExtension.RouteInfo> = [
          { interface: '', destination: { address: { address: '0.0.0.0', family: 1 }, prefixLength: 0 },
            gateway: { address: '0.0.0.0', family: 1 }, hasGateway: false, isDefaultRoute: true },
          { interface: '', destination: { address: { address: '::', family: 2 }, prefixLength: 0 },
            gateway: { address: '::', family: 2 }, hasGateway: false, isDefaultRoute: true }
        ];
        for (const address of this.record.request.captureHostAddresses) {
          const family = address.indexOf(':') >= 0 ? 2 : 1;
          routes.push({ interface: '', destination: { address: { address: address, family: family }, prefixLength: family === 1 ? 32 : 128 },
            gateway: { address: family === 1 ? '0.0.0.0' : '::', family: family }, hasGateway: false, isDefaultRoute: false });
        }
        creation = this.vpn!.create({
          addresses: [ { address: { address: '192.0.2.1', family: 1 }, prefixLength: 32 },
            { address: { address: '2001:db8::1', family: 2 }, prefixLength: 128 } ],
          routes: routes,
          dnsAddresses: ['192.0.2.2', '2001:db8::2'], mtu: 1500, isIPv4Accepted: true, isIPv6Accepted: true,
          isBlocking: false, trustedApplications: this.record.request.appIds.slice()
        });
      });
      let tun: number;
      try { tun = await creation!; }
      catch (error) {
        const code = typeof error === 'object' && error !== null ? (error as BusinessError).code : undefined;
        if (code === 2203001 || code === 2203002) {
          this.record.vpnDestroyed = true; this.record.tunClosed = true;
          throw new Error(code === 2203002 ? 'HARMONY_CAPTURE_OTHER_VPN_ACTIVE' : 'HARMONY_CAPTURE_VPN_CREATION_DENIED');
        }
        throw new Error('HARMONY_CAPTURE_VPN_CREATION_UNCONFIRMED');
      }
      this.record.originalFdClosed = false;
      const carrier = endpoint(this.record.request.carrierAddress!);
      this.record.bridgeId = this.record.request.owner.captureId + ':' + this.record.request.owner.generation;
      let opening: Promise<BridgeSnapshot> | undefined;
      try {
        await this.update(() => {
          this.requireStarting();
          const hello: CarrierHello = { version: 1, owner: this.record.request.owner, planHash: this.record.planHash,
            token: this.record.request.carrierToken! };
          opening = bridge.start(tun, { bridgeId: this.record.bridgeId, host: carrier.host, port: carrier.port,
            networkId: this.record.request.networkId!, handshake: JSON.stringify(hello) });
          this.bridgeAdmitted = true;
        });
      } finally {
        fs.closeSync(tun); this.record.originalFdClosed = true;
      }
      const snapshot = await opening!;
      this.observe(snapshot);
      if (!snapshot.acknowledged || snapshot.error) { throw new Error(snapshot.error || 'HARMONY_CAPTURE_HANDSHAKE_UNCONFIRMED'); }
      const ack = JSON.parse(snapshot.ack) as CarrierAck;
      if (Object.keys(ack).sort().join(',') !== 'accepted,mtu,owner,planHash,version' || ack.version !== 1 || ack.accepted !== true ||
          ack.mtu !== 1500 || ack.planHash !== this.record.planHash || canonical(ack.owner) !== canonical(this.record.request.owner)) {
        throw new Error('HARMONY_CAPTURE_ACK_OWNER_MISMATCH');
      }
      await this.update(() => {
        this.requireStarting();
        bridge.activate(this.record.bridgeId);
        this.record.appScopeApplied = true; this.record.state = 'active';
        this.record.operations.find((entry: CaptureOperation): boolean => entry.operation.requestId === request.requestId)!.operation.state = 'completed';
        this.journal.event(this.record, 'active');
      });
      bridge.wait(this.record.bridgeId, -1).then(async (retired: BridgeSnapshot) => {
        if (this.record.actorRetired) { return; }
        this.observe(retired);
        if (!this.finishing && !this.destroyRequested) {
          if (retired.error) { this.record.error = retired.error; }
          try { await this.update(() => { if (!this.record.actorRetired) { this.journal.event(this.record, 'packet_producer_exited'); } }); }
          finally { await this.finish(); }
        }
      }).catch(async (error: Error) => {
        if (this.record.actorRetired || this.destroyRequested) { return; }
        await this.update(() => {
          if (this.record.actorRetired || this.destroyRequested) { return; }
          this.record.state = 'unresolved'; this.record.error = 'HARMONY_CAPTURE_BRIDGE_RETIREMENT_UNCONFIRMED';
          this.record.appScopeApplied = false; this.record.producersRetired = false; this.journal.event(this.record, 'bridge_retirement_unconfirmed');
        });
      }).catch((error: Error) => { console.error('VILOX_CAPTURE_BRIDGE_JOURNAL_UNCONFIRMED'); });
    } catch (error) {
      try {
        await this.update(() => {
          const operation = this.record.operations.find((entry: CaptureOperation): boolean => entry.operation.requestId === request.requestId)!;
          operation.operation.state = 'failed'; operation.error = captureCode(error as Error, 'HARMONY_CAPTURE_START_FAILED');
          this.record.error = operation.error; this.record.appScopeApplied = false;
          if (this.record.state !== 'stopping') { this.record.state = 'failed'; }
          this.journal.event(this.record, 'start_failed');
        });
      } finally { this.retire(); }
    } finally {
      if (this.releaseStart) { this.releaseStart(); }
    }
    return result(this.record, request.requestId);
  }
  private observe(snapshot: BridgeSnapshot): void {
    this.record.tunClosed = snapshot.tunClosed && this.record.originalFdClosed;
    this.record.packetsFromTun = snapshot.packetsFromTun; this.record.packetsToTun = snapshot.packetsToTun;
    if (snapshot.error) { this.record.error = snapshot.error; }
  }
  private async stop(request: NativeNetworkCaptureStopRequest): Promise<NativeNetworkCaptureResult> {
    let stopping: boolean = false;
    await this.update(() => {
      const operation = this.mutation(request, 'stop');
      if (!operation) { return; }
      this.record.state = 'stopping'; this.record.appScopeApplied = false; this.journal.event(this.record, 'stopping');
      try { this.journal.stopFence(this.record); }
      catch (error) {
        this.record.error = 'HARMONY_CAPTURE_GENERATION_FENCE_UNCONFIRMED';
        this.journal.event(this.record, 'generation_fence_unconfirmed');
      }
      stopping = true;
    });
    if (!stopping) { return result(this.record, request.requestId); }
    if (this.bridgeAdmitted) {
      const snapshot = await bridge.stop(this.record.bridgeId, request.timeoutMs);
      await this.update(() => { this.observe(snapshot); this.journal.event(this.record, 'bridge_stop_observed'); });
      if (snapshot.producersRetired) { this.retire(); }
    } else { this.retire(); }
    return result(this.record, request.requestId);
  }
  async openFailed(): Promise<void> {
    try {
      await this.update(() => {
        this.record.state = 'unresolved'; this.record.error = 'HARMONY_CAPTURE_EXTENSION_OPEN_UNCONFIRMED';
        this.record.appScopeApplied = false; this.record.producersRetired = false;
        this.journal.event(this.record, 'extension_open_unconfirmed');
      });
    } finally { this.retire(); }
  }
  private async stopOwnedExtension(): Promise<void> {
    let stopping: Promise<void> | undefined;
    await this.update(() => { stopping = vpnExtension.stopVpnExtensionAbility({ bundleName: VPN_BUNDLE, abilityName: VPN_ABILITY }); });
    await stopping!;
  }
  private async finish(): Promise<void> {
    if (!this.finishing) { this.finishing = this.finishResources(); }
    return this.finishing;
  }
  private retire(): void {
    this.finish().catch((error: Error) => { console.error('VILOX_CAPTURE_RETIREMENT_JOURNAL_UNCONFIRMED'); });
  }
  private async finishResources(): Promise<void> {
    try {
      await this.resources();
      await this.update(() => {
        // Withdraw routing under the original owner lock before closing the
        // server. The Runner can now observe the original journal directly.
        if (this.server) { this.server.fence(); }
        this.record.controlPort = 0; this.record.appScopeApplied = false;
        this.journal.event(this.record, 'control_admission_fenced');
      });
      if (this.server) { await this.server.close(); }
      if (this.bridgeAdmitted) { bridge.release(this.record.bridgeId); this.bridgeAdmitted = false; }
      await this.update(() => {
        const stop = this.record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
        // Facts are durable before any SDK call can terminate this runtime.
        // An abnormal source exit without its original Stop/fence stays unknown.
        if (stop && this.record.tunClosed && this.record.originalFdClosed) {
          this.record.actorResources = { owner: this.record.request.owner, planHash: this.record.planHash,
            actorInstance: this.record.actorInstance, stopRequestId: stop.operation.requestId,
            fenceSha256: this.journal.fenceSha256(this.record), bridgeId: this.record.bridgeId,
            bridgeDisposition: this.record.bridgeId === '' ? 'never_started' : 'joined',
            originalFdClosed: true, tunClosed: true, carrierClosed: true, startSettled: true, controlClosed: true };
        }
        this.journal.event(this.record, 'actor_resources_retired');
      });
      if (!this.record.vpnDestroyed) {
        if (!this.vpn) { throw new Error('HARMONY_CAPTURE_VPN_CONNECTION_UNCONFIRMED'); }
        let destroying: Promise<void> | undefined;
        await this.update(() => { destroying = this.vpn!.destroy(); });
        await destroying!;
        // destroy() can trigger onDestroy and unload us before this Promise's
        // continuation. Only the synchronous callback writes the final proof.
        if (this.destroyRequested) { return; }
        await this.update(() => { this.record.vpnDestroyed = true; this.journal.event(this.record, 'vpn_destroyed'); });
      }
      if (!this.destroyRequested) { await this.stopOwnedExtension(); }
    } catch (error) {
      if (this.destroyRequested) { return; }
      await this.update(() => {
        this.record.state = 'unresolved'; this.record.error = captureCode(error as Error, 'HARMONY_CAPTURE_RETIREMENT_UNCONFIRMED');
        this.record.producersRetired = false; this.journal.event(this.record, 'retirement_unconfirmed');
      });
    }
  }
  destroyed(): void {
    if (this.destructionObserved) { return; }
    this.destructionObserved = true; this.destroyRequested = true;
    this.journal.transactSync(() => {
      const latest = this.journal.read();
      if (!sameOwner(latest.request.owner, this.record.request.owner) || latest.planHash !== this.record.planHash ||
          latest.actorInstance !== this.record.actorInstance) { throw new Error('HARMONY_CAPTURE_EXTENSION_OWNER_MISMATCH'); }
      const proof = latest.actorResources;
      const stop = latest.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
      const admission = latest.admission;
      const complete = proof !== undefined && sameOwner(proof.owner, latest.request.owner) && proof.planHash === latest.planHash &&
        proof.actorInstance === latest.actorInstance && stop !== undefined && stop.operation.state === 'running' &&
        latest.state === 'stopping' && proof.stopRequestId === stop.operation.requestId &&
        this.journal.fenced(latest.request.owner.captureId, latest.request.owner.generation, latest.planHash) &&
        proof.fenceSha256 === this.journal.fenceSha256(latest) && proof.bridgeId === latest.bridgeId &&
        (proof.bridgeDisposition === 'joined' || proof.bridgeDisposition === 'never_started' && latest.bridgeId === '') &&
        proof.originalFdClosed && proof.tunClosed && proof.carrierClosed && proof.startSettled && proof.controlClosed &&
        latest.originalFdClosed && latest.tunClosed && latest.controlPort === 0 &&
        admission !== undefined && admission.state === 'admitted' && admission.actorInstance === latest.actorInstance &&
        admission.generation === latest.request.owner.generation && admission.planHash === latest.planHash;
      latest.controlPort = 0; latest.appScopeApplied = false;
      if (complete) {
        // This is the actual OS destruction callback, not an SDK intent or a
        // Promise that the platform is required to await after callback return.
        latest.vpnDestroyed = true; latest.actorRetired = true; latest.producersRetired = true;
        latest.permission = 'unknown'; latest.state = 'closed'; admission!.state = 'admitted_producers_drained';
        for (const entry of latest.operations) {
          if (entry.operation.state === 'running') {
            entry.operation.state = entry.operation.kind === 'stop' ? 'completed' : 'failed';
            if (entry.operation.state === 'failed') { entry.error = latest.error || 'HARMONY_CAPTURE_EXTENSION_DESTROYED'; }
          }
        }
      } else {
        latest.state = 'unresolved'; latest.producersRetired = false;
        latest.error = 'HARMONY_CAPTURE_EXTENSION_RESOURCES_UNRETIRED';
      }
      this.journal.event(latest, complete ? 'extension_destroyed' : 'extension_destroy_unconfirmed');
      this.record = latest;
    });
  }
  private async resources(): Promise<void> {
    if (!this.cleanup) { this.cleanup = this.closePacketResources(); }
    return this.cleanup;
  }
  private async closePacketResources(): Promise<void> {
    if (this.bridgeAdmitted) { await bridge.stop(this.record.bridgeId, 0); }
    // A late create result must close its original FD before retirement.
    if (this.startFence) { await this.startFence; }
    if (this.bridgeAdmitted) {
      const snapshot = await bridge.stop(this.record.bridgeId, -1); this.observe(snapshot);
      if (!snapshot.producersRetired || !snapshot.carrierClosed || !snapshot.tunClosed) { throw new Error('HARMONY_CAPTURE_BRIDGE_CLOSURE_UNCONFIRMED'); }
    } else if (this.record.bridgeId !== '') {
      // A bridge ID assigned before failed admission is not a joined producer.
      throw new Error('HARMONY_CAPTURE_BRIDGE_ADMISSION_UNCONFIRMED');
    }
    if (!this.record.originalFdClosed) { throw new Error('HARMONY_CAPTURE_ORIGINAL_FD_UNCLOSED'); }
    if (!this.bridgeAdmitted) { this.record.tunClosed = true; }
  }
}
