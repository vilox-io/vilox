import connection from '@ohos.net.connection';
import vpnExtension from '@ohos.net.vpnExtension';
import util from '@ohos.util';
import { BusinessError } from '@ohos.base';
import { NativeNetworkCaptureOwner, NativeNetworkCapturePrepareRequest, NativeNetworkCaptureMutationRequest,
  NativeNetworkCaptureStopRequest, NativeNetworkCaptureStatusRequest, NativeNetworkCaptureRoutingRequest,
  NativeNetworkCaptureRoutingResult, NativeNetworkCaptureResult, NativeNetworkCaptureEventsRequest,
  NativeNetworkCaptureEventsResult, NativeNetworkCaptureSourceFenceRequest, NativeNetworkCaptureSourceFenceResult,
  NativeNetworkCaptureSourceRetirementRequest } from '../protocol/Generated';
import { CaptureJournal, CaptureRecord, CaptureOperation, CaptureStatusLifetime, CaptureRecoveryFacts, LocalCaptureState, HarmonyCapturePrepareRequest, admit, result, sameOwner, canonical, hash, endpoint, unadmittedWithoutStop, sourceFenceForHostStop } from './Journal';
import { actorCall } from './ActorTransport';

export const VPN_BUNDLE: string = 'dev.vilox.mobile';
export const VPN_ABILITY: string = 'ViloxCaptureAbility';
export interface CaptureConsentUIHandoff { request: NativeNetworkCaptureMutationRequest; uiToken: string; }
export type CaptureConsentPresenter = (handoff: CaptureConsentUIHandoff) => Promise<void>;
export interface CaptureAuthority { deviceId: string; preparationId: string; allowedApps: Array<string>; }
function publicApiFailure(method: string, error: Object | null | undefined): number | undefined {
  const code = typeof error === 'object' && error !== null ? (error as BusinessError).code : undefined;
  const sdkCode = typeof code === 'number' && Number.isSafeInteger(code) ? code : undefined;
  console.error('VILOX_CAPTURE_PUBLIC_API_FAILED method=' + method + (sdkCode === undefined ? '' : ' sdkCode=' + String(sdkCode)));
  return sdkCode;
}
interface FrozenPlan {
  owner: NativeNetworkCaptureOwner; platform: string; appIds: Array<string>; networkId: number;
  dnsAddress: string; proxyAddress: string; captureHostAddresses: Array<string>; carrierAddress: string; carrierTokenHash: string;
}
function literalCaptureHost(address: string): void {
  const ipv4 = /^(?:0|[1-9][0-9]{0,2})(?:\.(?:0|[1-9][0-9]{0,2})){3}$/.exec(address);
  if (ipv4 !== null && address.split('.').every((part: string): boolean => Number(part) <= 255) &&
      address !== '0.0.0.0' && !address.startsWith('127.')) { return; }
  if (address.indexOf(':') >= 0 && address === address.trim() && address !== '::' && address !== '::1' &&
      /^[0-9A-Fa-f:]+$/.test(address)) { return; }
  throw new Error('HARMONY_CAPTURE_LITERAL_HOST_REQUIRED');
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
export class CaptureClient {
  private journal: CaptureJournal;
  private preparing: boolean = false;
  private config: CaptureAuthority;
  private presentConsent?: CaptureConsentPresenter;
  constructor(config: CaptureAuthority, directory: string, presentConsent?: CaptureConsentPresenter) {
    this.presentConsent = presentConsent; this.config = config; this.journal = new CaptureJournal(directory);
  }
  private consentDiagnostic(request: NativeNetworkCaptureMutationRequest, phase: string, sdkCode?: number): void {
    // Correlate the original public dispatch without logging the carrier or
    // actor tokens. A resolved SDK call is not an observed Extension admission.
    console.info('VILOX_CAPTURE_CONSENT ' + JSON.stringify({ phase: phase, requestId: request.requestId,
      owner: request.owner, planHash: request.planHash, sdkCode: sdkCode,
      vpnSyscap: phase === 'sdk_invoking' ? canIUse('SystemCapability.Communication.NetManager.Vpn') : undefined,
      abilitySyscap: phase === 'sdk_invoking' ? canIUse('SystemCapability.Ability.AbilityRuntime.Core') : undefined }));
  }
  private owner(owner: NativeNetworkCaptureOwner): void {
    if (owner.deviceId !== this.config.deviceId || owner.preparationId !== this.config.preparationId) {
      throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH');
    }
  }
  async routing(request: NativeNetworkCaptureRoutingRequest): Promise<NativeNetworkCaptureRoutingResult> {
    if (request.deviceId !== this.config.deviceId || request.preparationId !== this.config.preparationId) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    const facts = await routingFacts(); facts.deviceId = request.deviceId; facts.preparationId = request.preparationId;
    return facts;
  }
  async prepare(input: NativeNetworkCapturePrepareRequest): Promise<NativeNetworkCaptureResult> {
    this.owner(input.owner);
    if (this.preparing) { throw new Error('HARMONY_CAPTURE_PREPARE_BUSY'); }
    this.preparing = true;
    try {
      if (input.platform !== 'harmony' || input.networkId === undefined || !input.carrierAddress || !input.carrierToken ||
          !input.proxyAddress || !input.dnsAddress || !input.appIds ||
          input.appIds.length === 0 || input.appIds.length > 256 || new Set(input.appIds).size !== input.appIds.length ||
          input.appIds.some((id: string): boolean => id === VPN_BUNDLE || this.config.allowedApps.indexOf(id) < 0) ||
          input.captureHostAddresses === undefined || input.captureHostAddresses.length > 64 ||
          new Set(input.captureHostAddresses).size !== input.captureHostAddresses.length) {
        throw new Error('HARMONY_CAPTURE_SCOPE_NOT_AUTHORIZED');
      }
      const request = input as HarmonyCapturePrepareRequest;
      endpoint(request.proxyAddress); endpoint(request.dnsAddress); endpoint(request.carrierAddress);
      request.captureHostAddresses.forEach(literalCaptureHost);
      if (this.journal.exists()) {
        const previous = this.journal.read();
        if (sameOwner(previous.request.owner, request.owner)) {
          if (canonical(previous.request) !== canonical(request)) {
            // requestId is deliberately excluded below; a new request may
            // observe the same plan but must never replace its frozen fields.
            const original = JSON.parse(JSON.stringify(previous.request)) as NativeNetworkCapturePrepareRequest;
            original.requestId = request.requestId;
            if (canonical(original) !== canonical(request)) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
          }
          let current = previous;
          let relay: boolean = false;
          await this.journal.transact(() => {
            current = this.selected(request.owner);
            if (current.state === 'closed') {
              const prior = current.operations.find((entry: CaptureOperation): boolean => entry.operation.requestId === request.requestId);
              if (!prior) { throw new Error('HARMONY_CAPTURE_RETIRED'); }
              admit(current, request.requestId, 'prepare', request); return;
            }
            relay = current.controlPort > 0 && !current.actorRetired;
            if (!relay) {
              const operation = admit(current, request.requestId, 'prepare', request);
              if (operation) { operation.operation.state = 'completed'; this.journal.event(current, 'prepare_observed'); }
            }
          });
          if (relay) { return await this.remote('prepare', request, current) as NativeNetworkCaptureResult; }
          return result(current, request.requestId);
        }
        if (previous.state !== 'closed' || !previous.tunClosed || !previous.producersRetired || !previous.actorRetired) {
          throw new Error('HARMONY_CAPTURE_PREVIOUS_OWNER_UNRETIRED');
        }
      }
      const actual = await routingFacts();
      if (actual.networkId !== request.networkId || actual.dnsAddress !== request.dnsAddress) { throw new Error('HARMONY_CAPTURE_ROUTING_CHANGED'); }
      const frozen: FrozenPlan = { owner: request.owner, platform: 'harmony', appIds: request.appIds,
        networkId: request.networkId, dnsAddress: request.dnsAddress, proxyAddress: request.proxyAddress,
        captureHostAddresses: request.captureHostAddresses.slice(),
        carrierAddress: request.carrierAddress, carrierTokenHash: hash(request.carrierToken) };
      const planHash = hash(canonical(frozen));
      const record: CaptureRecord = { version: 1, request: request, planHash: planHash,
        actorToken: util.generateRandomUUID(true) + util.generateRandomUUID(true), actorInstance: '',
        admission: { version: 1, generation: request.owner.generation, planHash: planHash, state: 'never_admitted', actorInstance: '' },
        systemConsent: { state: 'not_requested' }, controlPort: 0,
        state: 'prepared', permission: 'unknown', tunClosed: true, producersRetired: true, appScopeApplied: false,
        actorRetired: true, vpnDestroyed: true, bridgeId: '', originalFdClosed: true, packetsFromTun: 0, packetsToTun: 0,
        operations: [], events: [], error: '' };
      const operation = admit(record, request.requestId, 'prepare', request)!;
      operation.operation.state = 'completed'; await this.journal.install(record); return result(record, request.requestId);
    } finally { this.preparing = false; }
  }
  private selected(owner: NativeNetworkCaptureOwner): CaptureRecord {
    this.owner(owner);
    const current = this.journal.read();
    if (!sameOwner(owner, current.request.owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    return current;
  }
  private observationOwner(owner: NativeNetworkCaptureOwner): void {
    if (owner.deviceId !== this.config.deviceId) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
  }
  // Reads retain the journal's exact original owner after the UI preparation
  // changes. Mutation admission still requires this.owner's preparation match.
  private observed(owner: NativeNetworkCaptureOwner): CaptureRecord {
    this.observationOwner(owner);
    const record = this.journal.observed(owner);
    if (!record) { throw new Error('NETWORK_CAPTURE_OWNER_UNKNOWN'); }
    if (!sameOwner(owner, record.request.owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    return record;
  }
  private recoveryRecord(request: NativeNetworkCaptureSourceFenceRequest | NativeNetworkCaptureSourceRetirementRequest): CaptureRecord {
    // Only these explicit recovery mutations use a current controller distinct
    // from the immutable original capture preparation. Ordinary mutation
    // admission continues to require this.owner's exact preparation.
    if (request.owner.deviceId !== this.config.deviceId || request.controllerPreparationId !== this.config.preparationId) {
      throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH');
    }
    if (!this.journal.exists()) { throw new Error('NETWORK_CAPTURE_OWNER_UNKNOWN'); }
    const record = this.journal.read();
    if (!sameOwner(record.request.owner, request.owner)) { throw new Error('NETWORK_CAPTURE_OWNER_MISMATCH'); }
    if (record.planHash !== request.planHash) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
    return record;
  }
  async sourceFence(request: NativeNetworkCaptureSourceFenceRequest): Promise<NativeNetworkCaptureSourceFenceResult> {
    let record = this.recoveryRecord(request);
    let fenceSha256: string = '';
    await this.journal.transact(() => {
      record = this.recoveryRecord(request);
      const stop = record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
      const hostOnlyStop = !stop && request.stopRequestId !== undefined;
      if (stop?.operation.requestId !== request.stopRequestId && (!hostOnlyStop || !unadmittedWithoutStop(record))) {
        throw new Error('NETWORK_CAPTURE_STOP_IDENTITY_MISMATCH');
      }
      const operation = admit(record, request.requestId, 'source_fence', request);
      fenceSha256 = this.journal.sourceFence(record, request.requestId);
      if (operation) {
        if (hostOnlyStop) {
          for (const entry of record.operations) {
            if (entry.operation.kind === 'consent' && entry.operation.state === 'running') {
              entry.operation.state = 'failed';
              entry.error = 'HARMONY_CAPTURE_CONSENT_ADMISSION_CANCELLED';
            }
          }
        }
        operation.operation.state = 'completed';
        const facts: CaptureRecoveryFacts = { requestId: request.requestId, owner: request.owner, stopRequestId: request.stopRequestId,
          controllerPreparationId: request.controllerPreparationId, fenceSha256: fenceSha256 };
        this.journal.event(record, 'source_generation_fenced', undefined, facts);
      }
    });
    const operation = record.operations.find((entry: CaptureOperation): boolean => entry.operation.requestId === request.requestId)!;
    return { protocolVersion: '2.0.0', owner: record.request.owner, planHash: record.planHash, stopRequestId: request.stopRequestId,
      controllerPreparationId: request.controllerPreparationId, operation: operation.operation, fenceSha256: fenceSha256,
      eventHighWatermark: String(record.events.length), systemConsent: record.systemConsent ? record.systemConsent : { state: 'unknown' } };
  }
  async retireSource(request: NativeNetworkCaptureSourceRetirementRequest): Promise<NativeNetworkCaptureResult> {
    const proof = request.sourceTermination;
    if (proof.requestId !== request.requestId || proof.preparationId === request.controllerPreparationId) {
      throw new Error('NETWORK_CAPTURE_SOURCE_TERMINATION_IDENTITY_MISMATCH');
    }
    let record = this.recoveryRecord(request);
    await this.journal.transact(() => {
      record = this.recoveryRecord(request);
      const stop = record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
      if (stop?.operation.requestId !== request.stopRequestId && (stop || request.stopRequestId === undefined ||
          !sourceFenceForHostStop(record, request.stopRequestId, proof.fenceSha256))) {
        throw new Error('NETWORK_CAPTURE_STOP_IDENTITY_MISMATCH');
      }
      if (this.journal.fenceSha256(record) !== proof.fenceSha256) {
        throw new Error('HARMONY_CAPTURE_GENERATION_FENCE_CHANGED');
      }
      if (record.sourceRetirement && record.sourceRetirement.sourceTermination.requestId !== request.requestId) {
        throw new Error('NETWORK_CAPTURE_SOURCE_RETIREMENT_ALREADY_ADMITTED');
      }
      const operation = admit(record, request.requestId, 'source_retirement', request);
      if (!operation) { return; }
      // These refs originate in the Host's owned-source termination/exit
      // operation. Preserve them without inventing an Extension callback or
      // interpreting the separate platform readback as an OS disconnect.
      record.sourceRetirement = { controllerPreparationId: request.controllerPreparationId,
        stopRequestId: request.stopRequestId, sourceTermination: proof };
      record.controlPort = 0; record.actorRetired = true; record.producersRetired = true;
      record.tunClosed = true; record.originalFdClosed = true; record.appScopeApplied = false;
      record.state = 'closed'; record.error = ''; operation.operation.state = 'completed';
      const facts: CaptureRecoveryFacts = { requestId: request.requestId, owner: request.owner, stopRequestId: request.stopRequestId,
        controllerPreparationId: request.controllerPreparationId, fenceSha256: proof.fenceSha256, sourceTermination: proof };
      this.journal.event(record, 'source_terminated_and_generation_fenced', undefined, facts);
    });
    return result(record, request.requestId);
  }
  private async remote(method: string, request: Object, record: CaptureRecord): Promise<Object> {
    if (record.controlPort <= 0 || record.actorRetired) { throw new Error('HARMONY_CAPTURE_ACTOR_UNAVAILABLE'); }
    return actorCall(record.controlPort, { token: record.actorToken, method: method, request: request });
  }
  async consent(request: NativeNetworkCaptureMutationRequest): Promise<NativeNetworkCaptureResult> {
    let record = this.selected(request.owner);
    let relay: boolean = false;
    let presentation: Promise<void> | undefined;
    await this.journal.transact(() => {
      record = this.selected(request.owner);
      if (request.planHash !== record.planHash) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
      relay = record.controlPort > 0 && !record.actorRetired;
      if (relay) { return; }
      const prior = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === request.requestId);
      if (prior) { admit(record, request.requestId, 'consent', request); return; }
      if (record.operations.some((item: CaptureOperation): boolean => item.operation.kind === 'consent' && item.operation.state === 'running')) {
        throw new Error('HARMONY_CAPTURE_CONSENT_PENDING');
      }
      if (record.state !== 'prepared') { throw new Error('HARMONY_CAPTURE_CONSENT_STATE_INVALID'); }
      const admission = record.admission;
      if (!admission || admission.version !== 1 || admission.generation !== request.owner.generation || admission.planHash !== record.planHash ||
          admission.state !== 'never_admitted' || admission.actorInstance !== '') { throw new Error('HARMONY_CAPTURE_ADMISSION_UNCONFIRMED'); }
      if (!this.presentConsent) { throw new Error('HARMONY_CAPTURE_CONSENT_UI_UNAVAILABLE'); }
      const entry = admit(record, request.requestId, 'consent', request)!;
      entry.consentDispatch = { phase: 'awaiting_ui', uiToken: util.generateRandomUUID(true) };
      record.state = 'consent_required';
      this.journal.event(record, 'consent_awaiting_ui');
      // This launch is owned by the admitted request and Stop lock. Its Promise
      // is not foreground proof and never grants permission or invokes VPN.
      try { presentation = this.presentConsent({ request: request, uiToken: entry.consentDispatch.uiToken }); }
      catch (error) { presentation = Promise.reject(error); }
    });
    if (relay) { return await this.remote('consent', request, record) as NativeNetworkCaptureResult; }
    if (presentation) {
      presentation.catch(async (error: Error) => {
        const sdkCode = publicApiFailure('consentUI.startAbility', error);
        await this.journal.transact(() => {
          const latest = this.selected(request.owner);
          const entry = latest.operations.find((item: CaptureOperation): boolean => item.operation.requestId === request.requestId);
          if (!entry || entry.operation.state !== 'running' || entry.consentDispatch?.phase !== 'awaiting_ui' ||
              latest.operations.some((item: CaptureOperation): boolean => item.operation.kind === 'stop') ||
              this.journal.fenced(request.owner.captureId, request.owner.generation, request.planHash)) { return; }
          entry.operation.state = 'failed'; entry.error = 'HARMONY_CAPTURE_CONSENT_UI_UNCONFIRMED';
          latest.state = 'unresolved'; latest.error = entry.error;
          this.journal.event(latest, 'consent_ui_unconfirmed', sdkCode);
        });
      }).catch(() => { console.error('VILOX_CAPTURE_CONSENT_UI_JOURNAL_UNCONFIRMED'); });
    }
    return result(this.selected(request.owner), request.requestId);
  }
  consentUIReady(record: CaptureRecord, handoff: CaptureConsentUIHandoff): boolean {
    const request = handoff.request;
    this.owner(request.owner);
    const entry = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === request.requestId);
    return sameOwner(record.request.owner, request.owner) && request.planHash === record.planHash &&
      request.protocolVersion === '2.0.0' && record.state === 'consent_required' && record.controlPort === 0 && record.actorInstance === '' &&
      !record.operations.some((item: CaptureOperation): boolean => item.operation.kind === 'stop') &&
      !this.journal.fenced(request.owner.captureId, request.owner.generation, request.planHash) &&
      entry !== undefined && entry.operation.kind === 'consent' && entry.operation.state === 'running' &&
      entry.fingerprint === hash(canonical(request)) && entry.consentDispatch?.phase === 'awaiting_ui' &&
      entry.consentDispatch.uiToken === handoff.uiToken && handoff.uiToken.length > 0;
  }
  async consentFromUI(handoff: CaptureConsentUIHandoff, visible: () => boolean): Promise<NativeNetworkCaptureResult> {
    const request = handoff.request;
    let dispatched: Promise<void> | undefined;
    await this.journal.transact(() => {
      const record = this.selected(request.owner);
      if (!visible() || !this.consentUIReady(record, handoff)) { throw new Error('HARMONY_CAPTURE_CONSENT_UI_NOT_ADMITTED'); }
      const admission = record.admission;
      if (!admission || admission.version !== 1 || admission.generation !== request.owner.generation || admission.planHash !== record.planHash ||
          admission.state !== 'never_admitted' || admission.actorInstance !== '') { throw new Error('HARMONY_CAPTURE_ADMISSION_UNCONFIRMED'); }
      const entry = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === request.requestId)!;
      // Persist the one dispatch claim before calling the SDK. Missing private
      // state, including an older pending operation, never grants a claim.
      entry.consentDispatch!.phase = 'sdk_dispatched';
      record.actorRetired = false; record.producersRetired = false;
      record.systemConsent = { state: 'pending', requestId: request.requestId };
      this.journal.event(record, 'consent_dispatched');
      // Admit the public dispatch under the same lock as the Stop fence.
      // Its asynchronous result never holds the lock or the caller's read.
      try {
        this.consentDiagnostic(request, 'sdk_invoking');
        dispatched = vpnExtension.startVpnExtensionAbility({ bundleName: VPN_BUNDLE, abilityName: VPN_ABILITY,
          parameters: { captureId: request.owner.captureId, generation: request.owner.generation, planHash: record.planHash } });
        this.consentDiagnostic(request, 'sdk_returned_promise');
      } catch (error) {
        this.consentDiagnostic(request, 'sdk_threw'); dispatched = Promise.reject(error);
      }
    });
    if (!dispatched) { throw new Error('HARMONY_CAPTURE_CONSENT_DISPATCH_UNCONFIRMED'); }
    dispatched.then(() => {
      this.consentDiagnostic(request, 'sdk_resolved');
    }, async (error: Error) => {
      const sdkCode = publicApiFailure('startVpnExtensionAbility', error);
      this.consentDiagnostic(request, 'sdk_rejected', sdkCode);
      await this.journal.transact(() => {
        const latest = this.selected(request.owner);
        // A real onCreate observed before the dispatch reply is stronger than
        // that reply's transport failure. The live actor owns subsequent writes.
        if (latest.controlPort > 0 || latest.actorInstance !== '' || latest.actorRetired) { return; }
        const entry = latest.operations.find((item: CaptureOperation): boolean => item.operation.requestId === request.requestId);
        if (!entry || entry.consentDispatch?.phase !== 'sdk_dispatched' ||
            entry.consentDispatch.uiToken !== handoff.uiToken || entry.operation.state !== 'running') { return; }
        entry.operation.state = 'failed'; entry.error = 'HARMONY_CAPTURE_CONSENT_DISPATCH_UNCONFIRMED';
        latest.state = 'unresolved'; latest.error = entry.error;
        if (latest.systemConsent) { latest.systemConsent.state = 'unknown'; }
        this.journal.event(latest, 'consent_dispatch_unconfirmed', sdkCode);
      });
    }).catch((error: Error) => {
      this.consentDiagnostic(request, 'rejection_journal_unconfirmed');
      console.error('VILOX_CAPTURE_CONSENT_JOURNAL_UNCONFIRMED');
    });
    return result(this.selected(request.owner), request.requestId);
  }
  async mutation(kind: string, request: NativeNetworkCaptureMutationRequest | NativeNetworkCaptureStopRequest): Promise<NativeNetworkCaptureResult> {
    let record = this.selected(request.owner);
    let relay: boolean = false;
    let stopExtension: boolean = false;
    await this.journal.transact(() => {
      record = this.selected(request.owner);
      if (request.planHash !== record.planHash) { throw new Error('NETWORK_CAPTURE_FROZEN_PLAN_MISMATCH'); }
      relay = record.controlPort > 0 && !record.actorRetired;
      if (relay) { return; }
      if (kind !== 'stop') { throw new Error('HARMONY_CAPTURE_CONSENT_REQUIRED'); }
      const originalStop = record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
      if (originalStop && originalStop.operation.requestId !== request.requestId) { throw new Error('NETWORK_CAPTURE_STOP_ALREADY_ADMITTED'); }
      const operation = admit(record, request.requestId, kind, request);
      if (!operation) { return; }
      if (this.journal.closeAdmission(record)) { return; }
      record.state = 'stopping'; this.journal.event(record, 'stopping');
      this.journal.stopFence(record);
      // An admitted actor observes the durable Stop before publishing its
      // control port and performs its own exact cleanup. Do not race it with
      // a second ability-wide Stop from the runner.
      stopExtension = record.actorInstance === '';
    });
    if (relay) { return await this.remote(kind, request, record) as NativeNetworkCaptureResult; }
    if (stopExtension) {
      try {
        let stopping: Promise<void> | undefined;
        await this.journal.transact(() => {
          this.journal.owned(record, () => { stopping = vpnExtension.stopVpnExtensionAbility({ bundleName: VPN_BUNDLE, abilityName: VPN_ABILITY }); });
        });
        await stopping!;
      }
      catch (error) {
        const sdkCode = publicApiFailure('stopVpnExtensionAbility', error as Error);
        await this.journal.transact(() => {
          const latest = this.selected(request.owner);
          if (latest.controlPort > 0 || latest.actorInstance !== '' || latest.actorRetired) { return; }
          latest.error = 'HARMONY_CAPTURE_EXTENSION_RETIREMENT_UNCONFIRMED'; this.journal.event(latest, 'stop_unconfirmed', sdkCode);
        });
      }
    }
    return result(this.selected(request.owner), request.requestId);
  }
  async status(request: NativeNetworkCaptureStatusRequest, lifetime?: CaptureStatusLifetime): Promise<NativeNetworkCaptureResult> {
    this.observationOwner(request.owner);
    if (request.waitForSettlement && (!request.requestId || !lifetime)) { throw new Error('NETWORK_CAPTURE_STATUS_LIFETIME_REQUIRED'); }
    if (!this.journal.observed(request.owner)) { return this.unknown(request.owner); }
    const record = request.waitForSettlement ? await this.journal.waitForOperation(request.owner, request.requestId!, lifetime!) : this.observed(request.owner);
    if (lifetime) { lifetime.current(); }
    if (!record) { return this.unknown(request.owner); }
    // Settlement is observed by the Runner's file watcher, never by a handler
    // that the retiring actor must join before its destruction callback.
    if (request.waitForSettlement) { return result(record, request.requestId); }
    if (record.controlPort > 0 && !record.actorRetired) {
      try { return await this.remote('status', request, record) as NativeNetworkCaptureResult; }
      catch (error) {
        const value = result(record, request.requestId); value.state = 'unresolved'; value.producersRetired = false;
        value.appScopeApplied = false;
        value.error = 'HARMONY_CAPTURE_ACTOR_LIVENESS_UNCONFIRMED'; return value;
      }
    }
    return result(record, request.requestId);
  }
  async localState(owner: NativeNetworkCaptureOwner): Promise<LocalCaptureState> {
    const record = this.selected(owner);
    const request: NativeNetworkCaptureStatusRequest = { protocolVersion: '2.0.0', owner: owner };
    if (record.controlPort > 0 && !record.actorRetired) { return await this.remote('summary', request, record) as LocalCaptureState; }
    return { status: result(record), packetsFromTun: record.packetsFromTun, packetsToTun: record.packetsToTun };
  }
  private unknown(owner: NativeNetworkCaptureOwner): NativeNetworkCaptureResult {
    return { protocolVersion: '2.0.0', platform: 'harmony', deviceId: owner.deviceId, preparationId: owner.preparationId,
      networkSessionId: owner.networkSessionId, routeId: owner.routeId, captureId: owner.captureId, generation: owner.generation,
      state: 'unknown', actualApps: [], permission: 'unknown', tunClosed: false, producersRetired: false,
      appScopeApplied: false, eventHighWatermark: '0' };
  }
  async events(request: NativeNetworkCaptureEventsRequest): Promise<NativeNetworkCaptureEventsResult> {
    const record = this.observed(request.owner);
    const after = Number(request.after);
    if (!Number.isSafeInteger(after) || after < 0 || after > record.events.length) { throw new Error('NETWORK_CAPTURE_CURSOR_INVALID'); }
    const events = record.events.slice(after, after + request.limit);
    return { protocolVersion: '2.0.0', owner: request.owner, eventHighWatermark: String(record.events.length), events: events,
      nextAfter: events.length > 0 ? events[events.length - 1].sequence : request.after };
  }
}
