import vpnExtension from '@ohos.net.vpnExtension';
import fs from '@ohos.file.fs';
import { BusinessError } from '@ohos.base';
import bridge, { BridgeSnapshot } from 'libviloxcapture.so';
import { NativeNetworkCaptureMutationRequest, NativeNetworkCaptureStopRequest, NativeNetworkCaptureStatusRequest,
  NativeNetworkCaptureResult, NativeNetworkCaptureOwner, NativeNetworkCapturePrepareRequest, NativeNetworkCaptureApp,
  NativeNetworkCaptureOperation } from '../protocol/Generated';
import { SchemaValidator } from '../native/SchemaValidator';
import { ActorCall, ActorServer, actorCall } from './ActorTransport';
import { HarmonyCapturePrepareRequest, LocalCaptureState, canonical, captureCode, endpoint, hash,
  routingFacts, sameOwner, CaptureRegisterRequest, CaptureOpenFailureRequest } from './CaptureClient';

interface CarrierAck { version: number; accepted: boolean; owner: NativeNetworkCaptureOwner; planHash: string; mtu: number; }
interface CarrierHello { version: number; owner: NativeNetworkCaptureOwner; planHash: string; token: string; }
interface CaptureOperation { operation: NativeNetworkCaptureOperation; fingerprint: string; error: string; }
export interface CaptureActorConfig {
  plan: HarmonyCapturePrepareRequest;
  planHash: string;
  controlToken: string;
  callbackAddress: string;
  callbackPort: number;
  callbackToken: string;
}

export class CaptureActor {
  private server?: ActorServer;
  private vpn?: vpnExtension.VpnConnection;
  private validator: SchemaValidator;
  private plan: HarmonyCapturePrepareRequest;
  private planHash: string;
  private controlToken: string;
  private callbackAddress: string;
  private callbackPort: number;
  private callbackToken: string;
  private context: vpnExtension.VpnExtensionContext;
  private state: string = 'prepared';
  private permission: string = 'unknown';
  private appScopeApplied: boolean = false;
  private tunClosed: boolean = true;
  private producersRetired: boolean = true;
  private packetsFromTun: number = 0;
  private packetsToTun: number = 0;
  private error: string = '';
  private bridgeId: string = '';
  private bridgeAdmitted: boolean = false;
  private originalFdClosed: boolean = true;
  private vpnCreated: boolean = false;
  private vpnDestroyed: boolean = false;
  private destroyRequested: boolean = false;
  private stopping: boolean = false;
  private finalized: boolean = false;
  private operations: Array<CaptureOperation> = [];

  constructor(context: vpnExtension.VpnExtensionContext, schema: string, config: CaptureActorConfig) {
    this.context = context;
    this.validator = new SchemaValidator(schema);
    this.plan = config.plan;
    this.planHash = config.planHash;
    this.controlToken = config.controlToken;
    this.callbackAddress = config.callbackAddress;
    this.callbackPort = config.callbackPort;
    this.callbackToken = config.callbackToken;
  }

  async open(): Promise<void> {
    if (this.destroyRequested) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYED'); }
    this.server = new ActorServer(this.controlToken,
      (method: string, request: Object): Promise<Object> => this.handle(method, request));
    let port: number;
    try {
      port = await this.server.start();
      if (this.destroyRequested) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYED'); }
      this.vpn = vpnExtension.createVpnConnection(this.context);
      if (this.destroyRequested) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYED'); }
      const register: CaptureRegisterRequest = {
        owner: this.plan.owner, planHash: this.planHash, controlToken: this.controlToken, actorPort: port
      };
      const call: ActorCall = { token: this.callbackToken, method: 'register', request: register };
      await actorCall(this.callbackPort, call);
      if (this.destroyRequested) { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYED'); }
      this.permission = 'granted';
      this.state = 'prepared';
    } catch (error) {
      const failure = captureCode(error as Error, 'HARMONY_CAPTURE_EXTENSION_OPEN_FAILED');
      await this.closeFailed(failure).catch((): void => {});
      throw new Error(failure);
    }
  }

  async reportOpenFailure(error: string): Promise<void> {
    if (this.callbackPort <= 0) { return; }
    const request: CaptureOpenFailureRequest = { owner: this.plan.owner, error: error };
    const call: ActorCall = { token: this.callbackToken, method: 'open-failed', request: request };
    await actorCall(this.callbackPort, call);
  }

  private require(owner: NativeNetworkCaptureOwner): void {
    if (!sameOwner(owner, this.plan.owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
  }

  private operation(requestId: string): CaptureOperation | undefined {
    return this.operations.find((entry: CaptureOperation): boolean => entry.operation.requestId === requestId);
  }

  private admit(requestId: string, kind: string, request: Object): CaptureOperation | undefined {
    const fingerprint = hash(canonical(request));
    const prior = this.operation(requestId);
    if (prior) {
      if (prior.fingerprint !== fingerprint || prior.operation.kind !== kind) {
        throw new Error('NETWORK_CAPTURE_REQUEST_ID_REUSED');
      }
      return undefined;
    }
    const entry: CaptureOperation = { operation: { requestId: requestId, kind: kind, state: 'running' }, fingerprint: fingerprint, error: '' };
    this.operations.push(entry);
    return entry;
  }

  private result(requestId?: string): NativeNetworkCaptureResult {
    const owner = this.plan.owner;
    const value: NativeNetworkCaptureResult = {
      protocolVersion: '2.0.0', platform: 'harmony', deviceId: owner.deviceId, preparationId: owner.preparationId,
      networkSessionId: owner.networkSessionId, routeId: owner.routeId, captureId: owner.captureId, generation: owner.generation,
      state: this.state, planHash: this.planHash,
      actualApps: this.plan.appIds.map((id: string): NativeNetworkCaptureApp => { return { appId: id }; }),
      proxyAddress: this.plan.proxyAddress, dnsAddress: this.plan.dnsAddress, networkId: this.plan.networkId,
      captureHostAddresses: this.plan.captureHostAddresses.slice(), carrierAddress: this.plan.carrierAddress,
      permission: this.permission, tunClosed: this.tunClosed, producersRetired: this.producersRetired,
      appScopeApplied: this.appScopeApplied, eventHighWatermark: '0', systemConsent: { state: 'observed' }
    };
    if (this.error) { value.error = this.error; }
    if (requestId) {
      const entry = this.operation(requestId);
      if (entry) { value.operation = entry.operation; if (entry.error) { value.error = entry.error; } }
    }
    return value;
  }

  private observe(snapshot: BridgeSnapshot): void {
    this.tunClosed = snapshot.tunClosed && this.originalFdClosed;
    this.producersRetired = snapshot.producersRetired;
    this.packetsFromTun = snapshot.packetsFromTun;
    this.packetsToTun = snapshot.packetsToTun;
    if (snapshot.error) { this.error = snapshot.error; }
  }

  private async refresh(): Promise<void> {
    if (!this.bridgeAdmitted) { return; }
    try {
      const snapshot = bridge.snapshot(this.bridgeId);
      this.observe(snapshot);
      if (this.state === 'active' && !snapshot.active) {
        this.state = snapshot.error ? 'failed' : 'closed';
        this.appScopeApplied = false;
      }
    } catch (error) {
      this.state = 'failed';
      this.error = captureCode(error as Error, 'HARMONY_CAPTURE_BRIDGE_UNAVAILABLE');
      this.appScopeApplied = false;
    }
  }

  private async handle(method: string, input: Object): Promise<Object> {
    if (['prepare', 'consent', 'start', 'stop', 'status', 'summary'].indexOf(method) < 0) {
      throw new Error('HARMONY_CAPTURE_ACTOR_METHOD_INVALID');
    }
    const schema = method === 'prepare' ? 'NativeNetworkCapturePrepareRequest' :
      method === 'stop' ? 'NativeNetworkCaptureStopRequest' :
      method === 'status' || method === 'summary' ? 'NativeNetworkCaptureStatusRequest' : 'NativeNetworkCaptureMutationRequest';
    this.validator.validate(schema, input);
    const request = input as NativeNetworkCaptureMutationRequest;
    this.require(request.owner);
    if (method === 'status' || method === 'summary') {
      await this.refresh();
      if (method === 'status') { return this.result(request.requestId); }
      const summary: LocalCaptureState = { status: this.result(request.requestId),
        packetsFromTun: this.packetsFromTun, packetsToTun: this.packetsToTun };
      return summary;
    }
    if (this.destroyRequested && method !== 'stop') { throw new Error('HARMONY_CAPTURE_EXTENSION_DESTROYED'); }
    if (method === 'prepare') {
      const repeated = input as NativeNetworkCapturePrepareRequest;
      const original = JSON.parse(JSON.stringify(this.plan)) as NativeNetworkCapturePrepareRequest;
      original.requestId = repeated.requestId;
      if (canonical(original) !== canonical(repeated)) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
      const entry = this.admit(repeated.requestId, 'prepare', repeated);
      if (entry) { entry.operation.state = 'completed'; }
      return this.result(repeated.requestId);
    }
    if (method === 'start') { return await this.start(request); }
    if (method === 'stop') { return await this.stop(input as NativeNetworkCaptureStopRequest); }
    const entry = this.admit(request.requestId, 'consent', request);
    if (entry) { entry.operation.state = 'completed'; }
    return this.result(request.requestId);
  }

  private async start(request: NativeNetworkCaptureMutationRequest): Promise<NativeNetworkCaptureResult> {
    const operation = this.admit(request.requestId, 'start', request);
    if (!operation) { return this.result(request.requestId); }
    if (this.state !== 'prepared' || this.permission !== 'granted' || this.stopping || this.destroyRequested) {
      operation.operation.state = 'failed';
      operation.error = 'HARMONY_CAPTURE_START_STATE_INVALID';
      this.error = operation.error;
      throw new Error(operation.error);
    }
    this.state = 'starting';
    this.appScopeApplied = false;
    try {
      const actual = await routingFacts();
      if (actual.networkId !== this.plan.networkId || actual.dnsAddress !== this.plan.dnsAddress) {
        throw new Error('HARMONY_CAPTURE_ROUTING_CHANGED');
      }
      if (!this.vpn) { throw new Error('HARMONY_CAPTURE_VPN_CONNECTION_UNAVAILABLE'); }
      await this.vpn.protectProcessNet();
      const routes: Array<vpnExtension.RouteInfo> = [
        { interface: '', destination: { address: { address: '0.0.0.0', family: 1 }, prefixLength: 0 },
          gateway: { address: '0.0.0.0', family: 1 }, hasGateway: false, isDefaultRoute: true },
        { interface: '', destination: { address: { address: '::', family: 2 }, prefixLength: 0 },
          gateway: { address: '::', family: 2 }, hasGateway: false, isDefaultRoute: true }
      ];
      for (const address of this.plan.captureHostAddresses) {
        const family = address.indexOf(':') >= 0 ? 2 : 1;
        routes.push({ interface: '', destination: { address: { address: address, family: family }, prefixLength: family === 1 ? 32 : 128 },
          gateway: { address: family === 1 ? '0.0.0.0' : '::', family: family }, hasGateway: false, isDefaultRoute: false });
      }
      let tun: number;
      try {
        tun = await this.vpn.create({
          addresses: [ { address: { address: '192.0.2.1', family: 1 }, prefixLength: 32 },
            { address: { address: '2001:db8::1', family: 2 }, prefixLength: 128 } ],
          routes: routes,
          dnsAddresses: ['192.0.2.2', '2001:db8::2'], mtu: 1500, isIPv4Accepted: true, isIPv6Accepted: true,
          isBlocking: false, trustedApplications: this.plan.appIds.slice()
        });
      } catch (error) {
        const code = typeof error === 'object' && error !== null ? (error as BusinessError).code : undefined;
        throw new Error(code === 2203002 ? 'HARMONY_CAPTURE_OTHER_VPN_ACTIVE' :
          code === 2203001 ? 'HARMONY_CAPTURE_VPN_CREATION_DENIED' : 'HARMONY_CAPTURE_VPN_CREATION_FAILED');
      }
      this.vpnCreated = true;
      this.tunClosed = false;
      this.originalFdClosed = false;
      const carrier = endpoint(this.plan.carrierAddress);
      this.bridgeId = this.plan.owner.captureId + ':' + this.plan.owner.generation;
      let opening: Promise<BridgeSnapshot> | undefined;
      try {
        const hello: CarrierHello = { version: 1, owner: this.plan.owner, planHash: this.planHash, token: this.plan.carrierToken };
        opening = bridge.start(tun, { bridgeId: this.bridgeId, host: carrier.host, port: carrier.port,
          networkId: this.plan.networkId, handshake: JSON.stringify(hello) });
        this.bridgeAdmitted = true;
      } finally {
        fs.closeSync(tun);
        this.originalFdClosed = true;
        this.tunClosed = true;
      }
      const snapshot = await opening!;
      this.observe(snapshot);
      if (!snapshot.acknowledged || snapshot.error) {
        throw new Error(snapshot.error || 'HARMONY_CAPTURE_HANDSHAKE_FAILED');
      }
      const ack = JSON.parse(snapshot.ack) as CarrierAck;
      if (Object.keys(ack).sort().join(',') !== 'accepted,mtu,owner,planHash,version' || ack.version !== 1 ||
          ack.accepted !== true || ack.mtu !== 1500 || ack.planHash !== this.planHash ||
          canonical(ack.owner) !== canonical(this.plan.owner)) {
        throw new Error('HARMONY_CAPTURE_ACK_OWNER_MISMATCH');
      }
      bridge.activate(this.bridgeId);
      this.state = 'active';
      this.appScopeApplied = true;
      this.tunClosed = false;
      this.producersRetired = false;
      operation.operation.state = 'completed';
      this.watchBridge();
      return this.result(request.requestId);
    } catch (error) {
      operation.operation.state = 'failed';
      operation.error = captureCode(error as Error, 'HARMONY_CAPTURE_START_FAILED');
      this.state = 'failed';
      this.error = operation.error;
      this.appScopeApplied = false;
      this.scheduleFinalize('failed', 0);
      throw new Error(operation.error);
    }
  }

  private watchBridge(): void {
    bridge.wait(this.bridgeId, -1).then((snapshot: BridgeSnapshot): void => {
      this.captureEnded(snapshot, '').catch((error: Error): void => {
        console.error('VILOX_CAPTURE_BRIDGE_END_FAILED ' + captureCode(error, 'HARMONY_CAPTURE_BRIDGE_END_FAILED'));
      });
    }).catch((error: Error): void => {
      this.captureEnded(undefined, captureCode(error, 'HARMONY_CAPTURE_BRIDGE_FAILED')).catch((failure: Error): void => {
        console.error('VILOX_CAPTURE_BRIDGE_END_FAILED ' + captureCode(failure, 'HARMONY_CAPTURE_BRIDGE_END_FAILED'));
      });
    });
  }

  private async captureEnded(snapshot: BridgeSnapshot | undefined, failure: string): Promise<void> {
    if (this.stopping || this.destroyRequested || this.finalized) { return; }
    this.stopping = true;
    if (snapshot !== undefined) { this.observe(snapshot); }
    if (failure) { this.error = failure; }
    this.state = snapshot?.error || failure ? 'failed' : 'closed';
    this.appScopeApplied = false;
    await this.finalizeAll(this.state, -1);
  }

  private async stop(request: NativeNetworkCaptureStopRequest): Promise<NativeNetworkCaptureResult> {
    const operation = this.admit(request.requestId, 'stop', request);
    if (!operation) { return this.result(request.requestId); }
    this.stopping = true;
    this.state = 'stopping';
    this.appScopeApplied = false;
    const failure = await this.stopBridge(request.timeoutMs);
    if (failure) {
      operation.operation.state = 'failed';
      operation.error = failure;
      this.state = 'failed';
      this.error = failure;
      this.scheduleFinalize('failed', 0);
      throw new Error(failure);
    }
    operation.operation.state = 'completed';
    this.state = 'closed';
    this.permission = 'unknown';
    this.scheduleFinalize('closed', 0);
    return this.result(request.requestId);
  }

  private async stopBridge(timeoutMs: number): Promise<string> {
    if (!this.bridgeAdmitted) {
      this.tunClosed = this.originalFdClosed;
      this.producersRetired = true;
      return '';
    }
    try {
      const snapshot = await bridge.stop(this.bridgeId, timeoutMs);
      this.observe(snapshot);
      if (!snapshot.producersRetired) {
        this.producersRetired = false;
        return snapshot.error || 'HARMONY_CAPTURE_BRIDGE_STOP_FAILED';
      }
      bridge.release(this.bridgeId);
      this.bridgeAdmitted = false;
      this.tunClosed = snapshot.tunClosed && this.originalFdClosed;
      this.producersRetired = true;
      return snapshot.error;
    } catch (error) {
      this.producersRetired = false;
      return captureCode(error as Error, 'HARMONY_CAPTURE_BRIDGE_STOP_FAILED');
    }
  }

  private scheduleFinalize(state: string, timeoutMs: number): void {
    if (this.server) {
      this.server.afterNextReply(async (): Promise<void> => { await this.finalizeAll(state, timeoutMs); });
      return;
    }
    this.finalizeAll(state, timeoutMs).catch((error: Error): void => {
      console.error('VILOX_CAPTURE_FINALIZE_FAILED ' + captureCode(error, 'HARMONY_CAPTURE_FINALIZE_FAILED'));
    });
  }

  private async finalizeAll(state: string, timeoutMs: number): Promise<void> {
    if (this.finalized) { return; }
    this.finalized = true;
    const bridgeFailure = await this.stopBridge(timeoutMs);
    if (bridgeFailure) {
      this.error = bridgeFailure;
      state = 'failed';
    }
    this.state = state;
    this.appScopeApplied = false;
    this.permission = 'unknown';
    if (!this.vpnDestroyed && this.vpnCreated && this.vpn) {
      try {
        await this.vpn.destroy();
        this.vpnDestroyed = true;
        this.tunClosed = true;
      } catch (error) {
        this.state = 'failed';
        this.error = captureCode(error as Error, 'HARMONY_CAPTURE_VPN_DESTROY_FAILED');
        this.tunClosed = false;
      }
    }
    await this.publishState();
    if (this.server) {
      const server = this.server;
      this.server = undefined;
      await server.close();
    }
  }

  private async publishState(): Promise<void> {
    if (this.callbackPort <= 0) { return; }
    try {
      await actorCall(this.callbackPort, { token: this.callbackToken, method: 'state', request: this.result() });
    } catch (error) {
      console.error('VILOX_CAPTURE_STATE_CALLBACK_FAILED ' + captureCode(error, 'HARMONY_CAPTURE_STATE_CALLBACK_FAILED'));
    }
  }

  async closeFailed(error: string): Promise<void> {
    this.destroyRequested = true;
    this.stopping = true;
    this.state = 'failed';
    this.error = error;
    await this.finalizeAll('failed', 0);
  }

  destroyed(): void {
    if (this.destroyRequested && this.finalized) { return; }
    this.destroyRequested = true;
    this.stopping = true;
    const state = this.state === 'failed' ? 'failed' : 'closed';
    this.finalizeAll(state, 0).catch((error: Error): void => {
      console.error('VILOX_CAPTURE_DESTROY_CLEANUP_FAILED ' + captureCode(error, 'HARMONY_CAPTURE_DESTROY_CLEANUP_FAILED'));
    });
  }
}
