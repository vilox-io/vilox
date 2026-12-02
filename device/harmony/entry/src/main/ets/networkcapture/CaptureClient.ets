import connection from '@ohos.net.connection';
import vpnExtension from '@ohos.net.vpnExtension';
import util from '@ohos.util';
import cryptoFramework from '@ohos.security.cryptoFramework';
import { BusinessError } from '@ohos.base';
import { NativeNetworkCaptureOwner, NativeNetworkCapturePrepareRequest, NativeNetworkCaptureMutationRequest,
  NativeNetworkCaptureStopRequest, NativeNetworkCaptureStatusRequest, NativeNetworkCaptureRoutingRequest,
  NativeNetworkCaptureRoutingResult, NativeNetworkCaptureResult, NativeNetworkCaptureEventsRequest,
  NativeNetworkCaptureEventsResult, NativeNetworkCaptureSourceFenceRequest, NativeNetworkCaptureSourceFenceResult,
  NativeNetworkCaptureSourceRetirementRequest, NativeNetworkCaptureApp, CaptureSystemConsent,
  NativeNetworkCaptureOperation } from '../protocol/Generated';
import { ActorServer, actorCall } from './ActorTransport';

export const VPN_BUNDLE: string = 'dev.vilox.mobile';
export const VPN_ABILITY: string = 'ViloxCaptureAbility';

export interface CaptureAuthority { deviceId: string; preparationId: string; allowedApps: Array<string>; }
export interface CaptureConsentUIHandoff {
  request: NativeNetworkCaptureMutationRequest;
  uiToken: string;
  callbackAddress: string;
  callbackPort: number;
  callbackToken: string;
}
export type CaptureConsentPresenter = (handoff: CaptureConsentUIHandoff) => Promise<void>;
export interface CaptureStatusLifetime {
  current: () => void;
  onAbandon: (listener: () => void) => () => void;
}
export interface LocalCaptureState { status: NativeNetworkCaptureResult; packetsFromTun: number; packetsToTun: number; }
export interface HarmonyCapturePrepareRequest extends NativeNetworkCapturePrepareRequest {
  platform: 'harmony';
  appIds: Array<string>;
  proxyAddress: string;
  dnsAddress: string;
  captureHostAddresses: Array<string>;
  networkId: number;
  carrierAddress: string;
  carrierToken: string;
}
export interface CaptureConsentLaunchRequest {
  request: NativeNetworkCaptureMutationRequest;
  uiToken: string;
}
export interface CaptureUIStopRequest {
  owner: NativeNetworkCaptureOwner;
  planHash: string;
  requestId: string;
  timeoutMs: number;
}

interface Endpoint { host: string; port: number; family: number; }
interface CaptureOperation { operation: NativeNetworkCaptureOperation; fingerprint: string; error: string; uiToken?: string; }
interface CaptureSession {
  request: HarmonyCapturePrepareRequest;
  planHash: string;
  controlToken: string;
  actorPort: number;
  actorReady: boolean;
  state: string;
  permission: string;
  appScopeApplied: boolean;
  tunClosed: boolean;
  producersRetired: boolean;
  systemConsent: CaptureSystemConsent;
  operations: Array<CaptureOperation>;
  packetsFromTun: number;
  packetsToTun: number;
  error: string;
  uiToken: string;
  consentLaunched: boolean;
}
interface FrozenPlan {
  owner: NativeNetworkCaptureOwner; platform: string; appIds: Array<string>; networkId: number;
  dnsAddress: string; proxyAddress: string; captureHostAddresses: Array<string>; carrierAddress: string;
  carrierTokenHash: string;
}
export interface CaptureRegisterRequest {
  owner: NativeNetworkCaptureOwner;
  planHash: string;
  controlToken: string;
  actorPort: number;
}
export interface CaptureOpenFailureRequest {
  owner: NativeNetworkCaptureOwner;
  error: string;
}
interface CaptureAccepted { ok: boolean; }

export class CaptureReadAbandoned extends Error {
  constructor() { super('HARMONY_CAPTURE_READ_ABANDONED'); }
}
export function captureCode(error: Object | null | undefined, fallback: string): string {
  if (typeof error !== 'object' || error === null) { return fallback; }
  const message = (error as Error).message;
  return typeof message === 'string' && /^(?:HARMONY_CAPTURE|NETWORK_CAPTURE)_[A-Z0-9_]+$/.test(message) ? message : fallback;
}
export function endpoint(address: string): Endpoint {
  const match = /^(?:\[([0-9A-Fa-f:]+)\]|([0-9.]+)):([0-9]+)$/.exec(address);
  if (!match) { throw new Error('HARMONY_CAPTURE_LITERAL_ENDPOINT_REQUIRED'); }
  const port = Number(match[3]);
  if (!Number.isInteger(port) || port < 1 || port > 65535) { throw new Error('HARMONY_CAPTURE_ENDPOINT_PORT_INVALID'); }
  return { host: match[1] || match[2], port: port, family: match[1] ? 2 : 1 };
}
export function canonical(value: Object): string {
  if (value === null || typeof value !== 'object') { return JSON.stringify(value); }
  if (Array.isArray(value)) { return '[' + (value as Array<Object>).map((item: Object): string => canonical(item)).join(',') + ']'; }
  const object = value as Record<string, Object>;
  return '{' + Object.keys(object).sort().map((key: string): string => JSON.stringify(key) + ':' + canonical(object[key])).join(',') + '}';
}
export function hash(value: string): string {
  const md = cryptoFramework.createMd('SHA256');
  md.updateSync({ data: new util.TextEncoder().encodeInto(value) });
  return Array.from(md.digestSync().data).map((item: number): string => item.toString(16).padStart(2, '0')).join('');
}
export function sameOwner(a: NativeNetworkCaptureOwner, b: NativeNetworkCaptureOwner): boolean {
  return a.deviceId === b.deviceId && a.preparationId === b.preparationId && a.networkSessionId === b.networkSessionId &&
    a.routeId === b.routeId && a.captureId === b.captureId && a.generation === b.generation;
}
export function capturePlanHash(request: NativeNetworkCapturePrepareRequest): string {
  const plan = request as HarmonyCapturePrepareRequest;
  const frozen: FrozenPlan = { owner: plan.owner, platform: plan.platform, appIds: plan.appIds,
    networkId: plan.networkId, dnsAddress: plan.dnsAddress, proxyAddress: plan.proxyAddress,
    captureHostAddresses: plan.captureHostAddresses.slice(), carrierAddress: plan.carrierAddress,
    carrierTokenHash: hash(plan.carrierToken) };
  return hash(canonical(frozen));
}
function literalCaptureHost(address: string): void {
  const ipv4 = /^(?:0|[1-9][0-9]{0,2})(?:\.(?:0|[1-9][0-9]{0,2})){3}$/.exec(address);
  if (ipv4 !== null && address.split('.').every((part: string): boolean => Number(part) <= 255) &&
      address !== '0.0.0.0' && !address.startsWith('127.')) { return; }
  if (address.indexOf(':') >= 0 && address === address.trim() && address !== '::' && address !== '::1' &&
      /^[0-9A-Fa-f:]+$/.test(address)) { return; }
  throw new Error('HARMONY_CAPTURE_LITERAL_HOST_REQUIRED');
}
function publicApiFailure(method: string, error: Object | null | undefined): number | undefined {
  const code = typeof error === 'object' && error !== null ? (error as BusinessError).code : undefined;
  const sdkCode = typeof code === 'number' && Number.isSafeInteger(code) ? code : undefined;
  console.error('VILOX_CAPTURE_PUBLIC_API_FAILED method=' + method + (sdkCode === undefined ? '' : ' sdkCode=' + String(sdkCode)));
  return sdkCode;
}

export async function routingFacts(): Promise<NativeNetworkCaptureRoutingResult> {
  const network = await connection.getDefaultNet();
  if (network.netId <= 0) { throw new Error('HARMONY_CAPTURE_NETWORK_UNAVAILABLE'); }
  const caps = await connection.getNetCapabilities(network);
  if (caps.bearerTypes.indexOf(connection.NetBearType.BEARER_VPN) >= 0) { throw new Error('HARMONY_CAPTURE_UNDERLYING_NETWORK_IS_VPN'); }
  const properties = await connection.getConnectionProperties(network);
  const dns = properties.dnses.find((address: connection.NetAddress): boolean => address.address.length > 0);
  if (!dns) { throw new Error('HARMONY_CAPTURE_DNS_UNAVAILABLE'); }
  return { platform: 'harmony', deviceId: '', preparationId: '', networkId: network.netId,
    dnsAddress: (dns.address.indexOf(':') >= 0 ? '[' + dns.address + ']' : dns.address) + ':53', permission: 'unknown' };
}

function emptyResult(owner: NativeNetworkCaptureOwner, state: string): NativeNetworkCaptureResult {
  return { protocolVersion: '2.0.0', platform: 'harmony', deviceId: owner.deviceId, preparationId: owner.preparationId,
    networkSessionId: owner.networkSessionId, routeId: owner.routeId, captureId: owner.captureId, generation: owner.generation,
    state: state, actualApps: [], tunClosed: state === 'closed', producersRetired: state === 'closed',
    eventHighWatermark: '0', appScopeApplied: false, permission: 'unknown' };
}
function result(record: CaptureSession, requestId?: string): NativeNetworkCaptureResult {
  const owner = record.request.owner;
  const value: NativeNetworkCaptureResult = {
    protocolVersion: '2.0.0', platform: 'harmony', deviceId: owner.deviceId, preparationId: owner.preparationId,
    networkSessionId: owner.networkSessionId, routeId: owner.routeId, captureId: owner.captureId, generation: owner.generation,
    state: record.state, planHash: record.planHash,
    actualApps: record.request.appIds.map((id: string): NativeNetworkCaptureApp => { return { appId: id }; }),
    proxyAddress: record.request.proxyAddress, dnsAddress: record.request.dnsAddress, networkId: record.request.networkId,
    captureHostAddresses: record.request.captureHostAddresses.slice(), carrierAddress: record.request.carrierAddress,
    permission: record.permission, tunClosed: record.tunClosed, producersRetired: record.producersRetired,
    appScopeApplied: record.appScopeApplied, eventHighWatermark: '0', systemConsent: record.systemConsent
  };
  if (record.error) { value.error = record.error; }
  if (requestId) {
    const entry = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === requestId);
    if (entry) { value.operation = entry.operation; if (entry.error) { value.error = entry.error; } }
  }
  return value;
}
function applyResult(record: CaptureSession, value: NativeNetworkCaptureResult): void {
  record.state = value.state;
  record.permission = value.permission;
  record.appScopeApplied = value.appScopeApplied;
  record.tunClosed = value.tunClosed;
  record.producersRetired = value.producersRetired;
  record.error = value.error ?? '';
}
function operation(record: CaptureSession, requestId: string): CaptureOperation | undefined {
  return record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === requestId);
}
function admit(record: CaptureSession, requestId: string, kind: string, request: Object): CaptureOperation | undefined {
  const fingerprint = hash(canonical(request));
  const prior = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === requestId);
  if (prior) {
    if (prior.fingerprint !== fingerprint || prior.operation.kind !== kind) { throw new Error('NETWORK_CAPTURE_REQUEST_ID_REUSED'); }
    return undefined;
  }
  const entry: CaptureOperation = { operation: { requestId: requestId, kind: kind, state: 'running' }, fingerprint: fingerprint, error: '' };
  record.operations.push(entry);
  return entry;
}
function closeRecord(record: CaptureSession, requestId: string): void {
  record.state = 'closed';
  record.permission = 'unknown';
  record.appScopeApplied = false;
  record.tunClosed = true;
  record.producersRetired = true;
  record.actorReady = false;
  record.actorPort = 0;
  record.error = '';
  for (const entry of record.operations) {
    if (entry.operation.state === 'running') {
      entry.operation.state = entry.operation.requestId === requestId || entry.operation.kind === 'stop' ? 'completed' : 'failed';
      if (entry.operation.state === 'failed') { entry.error = record.error || 'HARMONY_CAPTURE_STOPPED'; }
    }
  }
}

export async function captureCallback(handoff: CaptureConsentUIHandoff, method: string, request: Object): Promise<Object> {
  if (handoff.callbackAddress !== '127.0.0.1' || !Number.isInteger(handoff.callbackPort) ||
      handoff.callbackPort <= 0 || handoff.callbackPort > 65535 ||
      typeof handoff.callbackToken !== 'string' || handoff.callbackToken.length === 0) {
    throw new Error('HARMONY_CAPTURE_UI_HANDOFF_INVALID');
  }
  return await actorCall(handoff.callbackPort, { token: handoff.callbackToken, method: method, request: request });
}

export class CaptureClient {
  private config: CaptureAuthority;
  private presentConsent?: CaptureConsentPresenter;
  private active?: CaptureSession;
  private preparing: boolean = false;
  private callbackServer?: ActorServer;
  private callbackToken: string = '';
  private callbackPort: number = 0;
  private callbackStarting?: Promise<void>;
  private settleListeners: Array<() => void> = [];

  constructor(config: CaptureAuthority, presentConsent?: CaptureConsentPresenter) {
    this.config = config;
    this.presentConsent = presentConsent;
  }

  private notifySettled(): void {
    for (const listener of this.settleListeners.slice()) { listener(); }
  }

  private isSettled(record: CaptureSession, requestId: string): boolean {
    if (record.state === 'closed' || record.state === 'failed') { return true; }
    const entry = operation(record, requestId);
    return !entry || entry.operation.state !== 'running';
  }

  private waitForSettlement(record: CaptureSession, requestId: string, lifetime?: CaptureStatusLifetime): Promise<void> {
    if (this.isSettled(record, requestId)) { return Promise.resolve(); }
    return new Promise<void>((resolve, reject) => {
      let settled: boolean = false;
      let release: () => void = (): void => {};
      const listener = (): void => { if (this.isSettled(record, requestId)) { finish(); } };
      const finish = (failure?: Error): void => {
        if (settled) { return; }
        settled = true;
        this.settleListeners = this.settleListeners.filter((item: () => void): boolean => item !== listener);
        release();
        if (failure) { reject(failure); } else { resolve(); }
      };
      this.settleListeners.push(listener);
      if (lifetime) {
        release = lifetime.onAbandon((): void => { finish(new CaptureReadAbandoned() as Error); });
        if (settled) { release(); }
      }
    });
  }

  async routing(request: NativeNetworkCaptureRoutingRequest): Promise<NativeNetworkCaptureRoutingResult> {
    if (request.deviceId !== this.config.deviceId || request.preparationId !== this.config.preparationId) {
      throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH');
    }
    const facts = await routingFacts();
    facts.deviceId = request.deviceId;
    facts.preparationId = request.preparationId;
    return facts;
  }

  async prepare(input: NativeNetworkCapturePrepareRequest): Promise<NativeNetworkCaptureResult> {
    if (this.preparing) { throw new Error('HARMONY_CAPTURE_PREPARE_BUSY'); }
    this.preparing = true;
    try {
    if (input.owner.deviceId !== this.config.deviceId || input.owner.preparationId !== this.config.preparationId) {
      throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH');
    }
    if (input.platform !== 'harmony' || input.networkId === undefined || !input.carrierAddress || !input.carrierToken ||
        !input.proxyAddress || !input.dnsAddress || !input.appIds || input.appIds.length === 0 || input.appIds.length > 256 ||
        new Set(input.appIds).size !== input.appIds.length ||
        input.appIds.some((id: string): boolean => id === VPN_BUNDLE || this.config.allowedApps.indexOf(id) < 0) ||
        input.captureHostAddresses === undefined || input.captureHostAddresses.length > 64 ||
        new Set(input.captureHostAddresses).size !== input.captureHostAddresses.length) {
      throw new Error('HARMONY_CAPTURE_SCOPE_NOT_AUTHORIZED');
    }
    const request = input as HarmonyCapturePrepareRequest;
    endpoint(request.proxyAddress); endpoint(request.dnsAddress); endpoint(request.carrierAddress);
    request.captureHostAddresses.forEach(literalCaptureHost);
    if (this.active && sameOwner(this.active.request.owner, request.owner)) {
      const original = JSON.parse(JSON.stringify(this.active.request)) as NativeNetworkCapturePrepareRequest;
      original.requestId = request.requestId;
      if (canonical(original) !== canonical(request)) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
      const entry = admit(this.active, request.requestId, 'prepare', request);
      if (entry) { entry.operation.state = 'completed'; }
      return result(this.active, request.requestId);
    }
    if (this.active && this.active.state !== 'closed' && this.active.state !== 'failed') {
      throw new Error('HARMONY_CAPTURE_PREVIOUS_OWNER_ACTIVE');
    }
    const actual = await routingFacts();
    if (actual.networkId !== request.networkId || actual.dnsAddress !== request.dnsAddress) {
      throw new Error('HARMONY_CAPTURE_ROUTING_CHANGED');
    }
    await this.ensureCallbackServer();
    this.active = {
      request: request, planHash: capturePlanHash(request), controlToken: util.generateRandomUUID(true) + util.generateRandomUUID(true),
      actorPort: 0, actorReady: false, state: 'prepared', permission: 'unknown',
      appScopeApplied: false, tunClosed: true, producersRetired: true,
      systemConsent: { state: 'not_requested' }, operations: [], packetsFromTun: 0, packetsToTun: 0, error: '',
      uiToken: '', consentLaunched: false
    };
    const entry = admit(this.active, request.requestId, 'prepare', request)!;
    entry.operation.state = 'completed';
    return result(this.active, request.requestId);
    } finally { this.preparing = false; }
  }

  async consent(request: NativeNetworkCaptureMutationRequest): Promise<NativeNetworkCaptureResult> {
    const record = this.selected(request.owner);
    if (request.planHash !== record.planHash) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
    const entry = admit(record, request.requestId, 'consent', request);
    if (!entry) { return result(record, request.requestId); }
    if (record.state !== 'prepared') {
      entry.operation.state = 'failed';
      entry.error = 'HARMONY_CAPTURE_CONSENT_STATE_INVALID';
      this.notifySettled();
      throw new Error(entry.error);
    }
    if (!this.presentConsent) {
      entry.operation.state = 'failed';
      entry.error = 'HARMONY_CAPTURE_CONSENT_UI_UNAVAILABLE';
      this.notifySettled();
      throw new Error(entry.error);
    }
    entry.uiToken = util.generateRandomUUID(true);
    record.uiToken = entry.uiToken;
    record.consentLaunched = false;
    record.state = 'consent_required';
    record.systemConsent = { state: 'pending', requestId: request.requestId };
    try {
      await this.ensureCallbackServer();
      const handoff: CaptureConsentUIHandoff = { request: request, uiToken: record.uiToken,
        callbackAddress: '127.0.0.1', callbackPort: this.callbackPort, callbackToken: this.callbackToken };
      await this.presentConsent(handoff);
    } catch (error) {
      entry.operation.state = 'failed';
      entry.error = 'HARMONY_CAPTURE_CONSENT_UI_FAILED';
      record.state = 'failed';
      record.error = entry.error;
      this.notifySettled();
      throw error as Error;
    }
    return result(record, request.requestId);
  }

  async mutation(kind: string, request: NativeNetworkCaptureMutationRequest | NativeNetworkCaptureStopRequest): Promise<NativeNetworkCaptureResult> {
    if (kind === 'stop') { return await this.captureStop(request as NativeNetworkCaptureStopRequest); }
    if (kind !== 'start') { throw new Error('NETWORK_CAPTURE_METHOD_UNSUPPORTED'); }
    const record = this.selected(request.owner);
    if (request.planHash !== record.planHash) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
    const entry = admit(record, request.requestId, kind, request);
    if (!entry) { return result(record, request.requestId); }
    if (record.state !== 'prepared' || !record.actorReady) {
      entry.operation.state = 'failed';
      entry.error = 'HARMONY_CAPTURE_START_STATE_INVALID';
      this.notifySettled();
      throw new Error(entry.error);
    }
    try {
      const value = await this.remote(record, 'start', request) as NativeNetworkCaptureResult;
      applyResult(record, value);
      const remoteEntry = value.operation === undefined ? undefined : operation(record, value.operation.requestId);
      if (remoteEntry) { remoteEntry.operation = value.operation!; }
      else { entry.operation.state = 'completed'; }
      record.error = value.error ?? '';
      this.notifySettled();
      return result(record, request.requestId);
    } catch (error) {
      entry.operation.state = 'failed';
      entry.error = captureCode(error as Error, 'HARMONY_CAPTURE_START_FAILED');
      record.state = 'failed';
      record.error = entry.error;
      this.notifySettled();
      throw error as Error;
    }
  }

  async status(request: NativeNetworkCaptureStatusRequest, lifetime?: CaptureStatusLifetime): Promise<NativeNetworkCaptureResult> {
    const record = this.observation(request.owner);
    if (!record) { return emptyResult(request.owner, 'closed'); }
    if (lifetime) { lifetime.current(); }
    if (record.state === 'closed') { return result(record, request.requestId); }
    if (request.waitForSettlement && request.requestId) {
      await this.waitForSettlement(record, request.requestId, lifetime);
      if (lifetime) { lifetime.current(); }
      return result(record, request.requestId);
    }
    if (record.actorReady) {
      try {
        const statusRequest: NativeNetworkCaptureStatusRequest = { protocolVersion: '2.0.0', owner: record.request.owner };
        const value = await this.remote(record, 'status', statusRequest) as NativeNetworkCaptureResult;
        applyResult(record, value);
        if (record.state === 'closed') { closeRecord(record, request.requestId ?? ''); this.notifySettled(); }
      } catch (error) {
        record.error = captureCode(error as Error, 'HARMONY_CAPTURE_EXTENSION_UNAVAILABLE');
        record.state = 'failed';
        record.appScopeApplied = false;
        this.notifySettled();
      }
    }
    if (lifetime) { lifetime.current(); }
    return result(record, request.requestId);
  }

  async localState(owner: NativeNetworkCaptureOwner): Promise<LocalCaptureState> {
    const record = this.observation(owner);
    if (!record || record.state === 'closed') {
      return { status: emptyResult(owner, 'closed'), packetsFromTun: 0, packetsToTun: 0 };
    }
    if (record.actorReady) {
      try {
        const request: NativeNetworkCaptureStatusRequest = { protocolVersion: '2.0.0', owner: owner };
        const value = await this.remote(record, 'summary', request) as LocalCaptureState;
        applyResult(record, value.status);
        record.packetsFromTun = value.packetsFromTun;
        record.packetsToTun = value.packetsToTun;
        return value;
      } catch (error) {
        record.error = captureCode(error as Error, 'HARMONY_CAPTURE_EXTENSION_UNAVAILABLE');
        record.state = 'failed';
        record.appScopeApplied = false;
        this.notifySettled();
      }
    }
    return { status: result(record), packetsFromTun: record.packetsFromTun, packetsToTun: record.packetsToTun };
  }

  async events(request: NativeNetworkCaptureEventsRequest): Promise<NativeNetworkCaptureEventsResult> {
    return { protocolVersion: '2.0.0', owner: request.owner, eventHighWatermark: '0', events: [], nextAfter: request.after };
  }

  async sourceFence(request: NativeNetworkCaptureSourceFenceRequest): Promise<NativeNetworkCaptureSourceFenceResult> {
    if (request.owner.deviceId !== this.config.deviceId) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    const record = this.active && sameOwner(this.active.request.owner, request.owner) ? this.active : undefined;
    return { protocolVersion: '2.0.0', owner: request.owner, planHash: request.planHash,
      stopRequestId: request.stopRequestId, controllerPreparationId: request.controllerPreparationId,
      operation: { requestId: request.requestId, kind: 'source_fence', state: 'completed' },
      fenceSha256: hash(canonical(request)), eventHighWatermark: '0',
      systemConsent: record ? record.systemConsent : { state: 'unknown' } };
  }

  async retireSource(request: NativeNetworkCaptureSourceRetirementRequest): Promise<NativeNetworkCaptureResult> {
    if (request.owner.deviceId !== this.config.deviceId) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    const record = this.observation(request.owner);
    const value = emptyResult(request.owner, 'closed');
    value.planHash = request.planHash;
    value.operation = { requestId: request.requestId, kind: 'source_retirement', state: 'completed' };
    value.systemConsent = record ? record.systemConsent : { state: 'unknown' };
    return value;
  }

  private selected(owner: NativeNetworkCaptureOwner): CaptureSession {
    if (owner.deviceId !== this.config.deviceId || owner.preparationId !== this.config.preparationId) {
      throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH');
    }
    if (!this.active) { throw new Error('NETWORK_CAPTURE_OWNER_UNKNOWN'); }
    if (!sameOwner(this.active.request.owner, owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    return this.active;
  }

  private observation(owner: NativeNetworkCaptureOwner): CaptureSession | undefined {
    if (owner.deviceId !== this.config.deviceId) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    return this.active && sameOwner(this.active.request.owner, owner) ? this.active : undefined;
  }

  private async remote(record: CaptureSession, method: string, request: Object): Promise<Object> {
    if (!record.actorReady || record.actorPort <= 0) { throw new Error('HARMONY_CAPTURE_EXTENSION_NOT_READY'); }
    return actorCall(record.actorPort, { token: record.controlToken, method: method, request: request });
  }

  private async captureStop(request: NativeNetworkCaptureStopRequest): Promise<NativeNetworkCaptureResult> {
    const record = this.observation(request.owner);
    if (!record) { return emptyResult(request.owner, 'closed'); }
    if (request.planHash !== record.planHash) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
    const entry = admit(record, request.requestId, 'stop', request);
    if (!entry) { return result(record, request.requestId); }
    record.state = 'stopping';
    record.appScopeApplied = false;
    let remoteFailure = '';
    let remoteClosed = false;
    if (record.actorReady) {
      try {
        const value = await this.remote(record, 'stop', request) as NativeNetworkCaptureResult;
        applyResult(record, value);
        remoteClosed = record.state === 'closed' && record.tunClosed && record.producersRetired;
        if (!remoteClosed) { remoteFailure = value.error || 'HARMONY_CAPTURE_STOP_FAILED'; }
        record.state = 'stopping';
      } catch (error) {
        remoteFailure = captureCode(error as Error, 'HARMONY_CAPTURE_STOP_FAILED');
      }
    }
    if (this.active !== record || !sameOwner(record.request.owner, request.owner)) {
      entry.operation.state = 'failed';
      entry.error = 'HARMONY_CAPTURE_STOP_SUPERSEDED';
      record.state = 'failed';
      record.error = entry.error;
      this.notifySettled();
      throw new Error(entry.error);
    }
    let extensionStopped = false;
    try {
      await vpnExtension.stopVpnExtensionAbility({ bundleName: VPN_BUNDLE, abilityName: VPN_ABILITY });
      extensionStopped = true;
    } catch (error) {
      const code = publicApiFailure('stopVpnExtensionAbility', error);
      extensionStopped = code === 16000001;
    }
    const failure = remoteFailure || (!extensionStopped ?
      'HARMONY_CAPTURE_EXTENSION_STOP_FAILED' : '');
    if (failure || record.actorReady && !remoteClosed) {
      entry.operation.state = 'failed';
      entry.error = failure || 'HARMONY_CAPTURE_STOP_FAILED';
      record.state = 'failed';
      record.error = entry.error;
      this.notifySettled();
      throw new Error(entry.error);
    }
    entry.operation.state = 'completed';
    closeRecord(record, request.requestId);
    this.notifySettled();
    return result(record, request.requestId);
  }

  private async ensureCallbackServer(): Promise<void> {
    if (this.callbackServer) { return; }
    if (this.callbackStarting) { await this.callbackStarting; return; }
    this.callbackToken = util.generateRandomUUID(true) + util.generateRandomUUID(true);
    const server = new ActorServer(this.callbackToken, (method: string, request: Object): Promise<Object> =>
      this.handleCallback(method, request));
    this.callbackStarting = server.start().then((port: number): void => {
      this.callbackServer = server;
      this.callbackPort = port;
    });
    try { await this.callbackStarting; }
    finally { this.callbackStarting = undefined; }
  }

  private async handleCallback(method: string, input: Object): Promise<Object> {
    if (method === 'register') {
      const request = input as CaptureRegisterRequest;
      const record = this.active;
      if (!record || !sameOwner(record.request.owner, request.owner) || record.planHash !== request.planHash ||
          record.controlToken !== request.controlToken || !Number.isInteger(request.actorPort) || request.actorPort <= 0) {
        throw new Error('HARMONY_CAPTURE_EXTENSION_OWNER_MISMATCH');
      }
      if (record.state !== 'consent_required' && record.state !== 'prepared') {
        throw new Error('HARMONY_CAPTURE_EXTENSION_STATE_INVALID');
      }
      record.actorPort = request.actorPort;
      record.actorReady = true;
      record.permission = 'granted';
      record.state = 'prepared';
      const consentRequestId = record.systemConsent.requestId;
      record.systemConsent = { state: 'observed', requestId: consentRequestId };
      if (consentRequestId) {
        const entry = operation(record, consentRequestId);
        if (entry && entry.operation.state === 'running') {
          entry.operation.state = 'completed';
          this.notifySettled();
        }
      }
      return result(record);
    }
    if (method === 'state') {
      const value = input as NativeNetworkCaptureResult;
      const record = this.active;
      const owner: NativeNetworkCaptureOwner = {
        deviceId: value.deviceId, preparationId: value.preparationId, networkSessionId: value.networkSessionId,
        routeId: value.routeId, captureId: value.captureId, generation: value.generation
      };
      if (!record || !sameOwner(record.request.owner, owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
      applyResult(record, value);
      if (record.state === 'closed') { closeRecord(record, ''); }
      this.notifySettled();
      return result(record);
    }
    if (method === 'open-failed') {
      const request = input as CaptureOpenFailureRequest;
      const record = this.active;
      if (!record) {
        const accepted: CaptureAccepted = { ok: true };
        return accepted;
      }
      if (!sameOwner(record.request.owner, request.owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
      const consentRequestId = record.systemConsent.requestId;
      if (consentRequestId) {
        const entry = operation(record, consentRequestId);
        if (entry && entry.operation.state === 'running') {
          entry.operation.state = 'failed';
          entry.error = request.error;
        }
      }
      record.state = 'failed';
      record.error = request.error;
      record.systemConsent = { state: 'failed', requestId: consentRequestId };
      this.notifySettled();
      return result(record);
    }
    if (method === 'consent-launch') {
      return await this.consentLaunch(input as CaptureConsentLaunchRequest);
    }
    if (method === 'ui-state') {
      return await this.localState((input as NativeNetworkCaptureStatusRequest).owner);
    }
    if (method === 'ui-stop') {
      const request = input as CaptureUIStopRequest;
      return await this.captureStop({ protocolVersion: '2.0.0', owner: request.owner, planHash: request.planHash,
        requestId: request.requestId, timeoutMs: request.timeoutMs });
    }
    throw new Error('HARMONY_CAPTURE_CALLBACK_METHOD_INVALID');
  }

  private async consentLaunch(request: CaptureConsentLaunchRequest): Promise<NativeNetworkCaptureResult> {
    const record = this.selected(request.request.owner);
    if (request.request.planHash !== record.planHash || request.uiToken !== record.uiToken ||
        request.request.requestId !== record.systemConsent.requestId) {
      throw new Error('HARMONY_CAPTURE_CONSENT_UI_NOT_ADMITTED');
    }
    if (record.state !== 'consent_required') {
      throw new Error('HARMONY_CAPTURE_CONSENT_STATE_INVALID');
    }
    if (record.consentLaunched) { return result(record, request.request.requestId); }
    record.consentLaunched = true;
    try {
      await vpnExtension.startVpnExtensionAbility({ bundleName: VPN_BUNDLE, abilityName: VPN_ABILITY,
        parameters: {
          viloxCapturePlan: JSON.stringify(record.request),
          viloxCapturePlanHash: record.planHash,
          viloxCaptureControlToken: record.controlToken,
          viloxCaptureCallbackAddress: '127.0.0.1',
          viloxCaptureCallbackPort: this.callbackPort,
          viloxCaptureCallbackToken: this.callbackToken
        } });
    } catch (error) {
      const entry = operation(record, request.request.requestId);
      if (entry && entry.operation.state === 'running') {
        entry.operation.state = 'failed';
        entry.error = 'HARMONY_CAPTURE_EXTENSION_START_FAILED';
      }
      record.state = 'failed';
      record.error = 'HARMONY_CAPTURE_EXTENSION_START_FAILED';
      record.systemConsent = { state: 'failed', requestId: request.request.requestId };
      this.notifySettled();
      publicApiFailure('startVpnExtensionAbility', error);
      throw new Error(record.error);
    }
    return result(record, request.request.requestId);
  }
}
