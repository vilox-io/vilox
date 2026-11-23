import fs, { WatchEvent } from '@ohos.file.fs';
import util from '@ohos.util';
import cryptoFramework from '@ohos.security.cryptoFramework';
import { NativeNetworkCapturePrepareRequest, NativeNetworkCaptureOwner, NativeNetworkCaptureOperation,
  NativeNetworkCaptureEvent, NativeNetworkCaptureResult, NativeNetworkCaptureApp, CaptureSystemConsent,
  CaptureSourceTerminationProof } from '../protocol/Generated';

export interface CaptureConsentDispatch { phase: 'awaiting_ui' | 'sdk_dispatched'; uiToken: string; }
export interface CaptureOperation {
  operation: NativeNetworkCaptureOperation;
  fingerprint: string;
  error: string;
  consentDispatch?: CaptureConsentDispatch;
}
export interface CaptureActorResources {
  owner: NativeNetworkCaptureOwner; planHash: string; actorInstance: string; stopRequestId: string; fenceSha256: string;
  bridgeId: string; bridgeDisposition: 'joined' | 'never_started'; originalFdClosed: boolean;
  tunClosed: boolean; carrierClosed: boolean; startSettled: boolean; controlClosed: boolean;
}
// The common wire request has platform-conditional fields. Only the validated
// Harmony branch may enter this journal and its VPN actor.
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
export interface CaptureRecord {
  version: number;
  request: HarmonyCapturePrepareRequest;
  planHash: string;
  actorToken: string;
  actorInstance: string;
  admission?: CaptureAdmission;
  sourceRetirement?: CaptureSourceRetirement;
  actorResources?: CaptureActorResources;
  systemConsent?: CaptureSystemConsent;
  controlPort: number;
  state: string;
  permission: string;
  tunClosed: boolean;
  producersRetired: boolean;
  appScopeApplied: boolean;
  actorRetired: boolean;
  vpnDestroyed: boolean;
  bridgeId: string;
  originalFdClosed: boolean;
  packetsFromTun: number;
  packetsToTun: number;
  operations: Array<CaptureOperation>;
  events: Array<NativeNetworkCaptureEvent>;
  error: string;
}
export interface CaptureAdmission {
  version: number; generation: string; planHash: string; state: string; actorInstance: string;
}
export interface CaptureSourceRetirement {
  controllerPreparationId: string; stopRequestId?: string; sourceTermination: CaptureSourceTerminationProof;
}
export interface CaptureRecoveryFacts {
  requestId: string; owner: NativeNetworkCaptureOwner; stopRequestId?: string;
  controllerPreparationId: string; fenceSha256: string; sourceTermination?: CaptureSourceTerminationProof;
}
interface GenerationFenceIdentity {
  captureId: string; generation: string; planHash: string;
}
interface GenerationFence {
  version: number; owner: NativeNetworkCaptureOwner; planHash: string; stopRequestId?: string; sourceFenceRequestId?: string;
}
export interface Endpoint { host: string; port: number; family: number; }
export interface LocalCaptureState { status: NativeNetworkCaptureResult; packetsFromTun: number; packetsToTun: number; }
interface CaptureStateFacts {
  event: string; platform: string; state: string; planHash: string; appIds: Array<string>; networkId?: number;
  appScopeApplied: boolean; tunClosed: boolean; producersRetired: boolean; error: string; sdkCode?: number; admissionFenced?: boolean; admissionState?: string; systemConsent?: CaptureSystemConsent;
  requestId?: string; owner?: NativeNetworkCaptureOwner; stopRequestId?: string;
  controllerPreparationId?: string; fenceSha256?: string; sourceTermination?: CaptureSourceTerminationProof;
}
interface CaptureStateEvent { kind: string; at: string; facts: CaptureStateFacts; }
export interface CaptureStatusLifetime {
  current: () => void;
  onAbandon: (listener: () => void) => () => void;
}
export class CaptureReadAbandoned extends Error {
  constructor() { super('HARMONY_CAPTURE_READ_ABANDONED'); }
}
export class CaptureJournalFailure extends Error {
  constructor() { super('HARMONY_CAPTURE_JOURNAL_FAILED'); }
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
export function unadmittedWithoutStop(record: CaptureRecord): boolean {
  const admission = record.admission;
  return (record.state === 'prepared' || record.state === 'consent_required') &&
    admission !== undefined && admission.version === 1 && admission.generation === record.request.owner.generation &&
    admission.planHash === record.planHash && admission.state === 'never_admitted' && admission.actorInstance === '' &&
    record.systemConsent?.state === 'not_requested' && record.systemConsent.requestId === undefined &&
    record.actorInstance === '' && record.actorRetired && record.vpnDestroyed && record.controlPort === 0 &&
    record.tunClosed && record.originalFdClosed && record.producersRetired && !record.appScopeApplied &&
    record.bridgeId === '' && record.actorResources === undefined && record.packetsFromTun === 0 && record.packetsToTun === 0 &&
    !record.operations.some((entry: CaptureOperation): boolean => entry.operation.kind === 'stop' ||
      entry.consentDispatch?.phase === 'sdk_dispatched');
}
export function sourceFenceForHostStop(record: CaptureRecord, stopRequestId: string, fenceSha256: string): boolean {
  return record.events.some((event: NativeNetworkCaptureEvent): boolean => {
    const facts = (JSON.parse(event.eventJson) as CaptureStateEvent).facts;
    return facts.event === 'source_generation_fenced' && facts.admissionState === 'never_admitted' &&
      facts.systemConsent?.state === 'not_requested' && facts.planHash === record.planHash && facts.owner !== undefined &&
      sameOwner(facts.owner, record.request.owner) && facts.stopRequestId === stopRequestId && facts.fenceSha256 === fenceSha256 &&
      event.sha256 === hash(event.eventJson) && record.operations.some((entry: CaptureOperation): boolean =>
        entry.operation.kind === 'source_fence' && entry.operation.requestId === facts.requestId && entry.operation.state === 'completed');
  });
}
export class CaptureJournal {
  private directory: string;
  private locked: boolean = false;
  constructor(directory: string) { this.directory = directory; }
  // Admission, Stop fencing and every journal write share one synchronous
  // cross-process lock. No SDK promise is awaited while holding it.
  async transact(action: () => void): Promise<void> {
    const file = fs.openSync(this.directory + '/vilox-network-capture.lock', fs.OpenMode.CREATE | fs.OpenMode.READ_WRITE);
    let locked: boolean = false;
    try { await file.lock(true); locked = true; this.locked = true; action(); }
    finally { this.locked = false; try { if (locked) { file.unlock(); } } finally { fs.closeSync(file); } }
  }
  // A void Extension onDestroy cannot outlive an asynchronous lock. A busy
  // owner or failed fsync remains unknown; never spin or schedule a retry.
  transactSync(action: () => void): void {
    if (this.locked) { throw new Error('HARMONY_CAPTURE_JOURNAL_LOCK_BUSY'); }
    const file = fs.openSync(this.directory + '/vilox-network-capture.lock', fs.OpenMode.CREATE | fs.OpenMode.READ_WRITE);
    let locked: boolean = false;
    try { file.tryLock(true); locked = true; this.locked = true; action(); }
    finally { this.locked = false; try { if (locked) { file.unlock(); } } finally { fs.closeSync(file); } }
  }
  private exclusive(action: () => void): void {
    if (!this.locked) { throw new Error('HARMONY_CAPTURE_JOURNAL_LOCK_REQUIRED'); }
    action();
  }
  private path(): string { return this.directory + '/vilox-network-capture.json'; }
  exists(): boolean { return fs.accessSync(this.path()); }
  read(): CaptureRecord {
    const value = JSON.parse(fs.readTextSync(this.path())) as CaptureRecord;
    if (value.version !== 1) { throw new Error('HARMONY_CAPTURE_JOURNAL_VERSION_INVALID'); }
    return value;
  }
  private archivePath(owner: NativeNetworkCaptureOwner): string {
    return this.directory + '/vilox-capture-record-' + hash(canonical(owner)) + '.json';
  }
  observed(owner: NativeNetworkCaptureOwner): CaptureRecord | undefined {
    if (this.exists()) {
      const current = this.read();
      if (sameOwner(current.request.owner, owner)) { return current; }
    }
    const path = this.archivePath(owner);
    if (!fs.accessSync(path)) { return undefined; }
    const archived = JSON.parse(fs.readTextSync(path)) as CaptureRecord;
    if (archived.version !== 1 || !sameOwner(archived.request.owner, owner) || archived.state !== 'closed' || !archived.producersRetired) {
      throw new Error('HARMONY_CAPTURE_ARCHIVE_INVALID');
    }
    return archived;
  }
  waitForOperation(owner: NativeNetworkCaptureOwner, requestId: string, lifetime: CaptureStatusLifetime): Promise<CaptureRecord | undefined> {
    const original = this.observed(owner);
    const operation = original?.operations.find((item: CaptureOperation): boolean => item.operation.requestId === requestId);
    return new Promise<CaptureRecord | undefined>((resolve, reject) => {
      let last = original;
      let settled: boolean = false;
      let watcher: fs.Watcher | undefined;
      let releaseRead: () => void = (): void => {};
      const finish = (record?: CaptureRecord, failure?: Error): void => {
        if (settled) { return; }
        settled = true;
        try { if (watcher) { watcher.stop(); } }
        catch (error) { failure = new Error('HARMONY_CAPTURE_OPERATION_OBSERVER_CLOSE_UNCONFIRMED'); }
        releaseRead();
        if (failure) { reject(failure); } else { resolve(record); }
      };
      const inspect = (): void => {
        if (settled) { return; }
        try {
          lifetime.current();
          const record = this.observed(owner);
          if (!record) { finish(last); return; }
          if (!sameOwner(record.request.owner, owner)) { finish(last); return; }
          last = record;
          const entry = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === requestId);
          // Wait only for this exact original operation while its normal owner
          // is still progressing. Failures/retirement/unknown IDs are facts,
          // not instructions to keep a read pending or to replay an effect.
          if (original && operation && entry && record.planHash === original.planHash &&
              (operation.operation.kind !== 'stop' || record.actorInstance === original.actorInstance) &&
              entry.fingerprint === operation.fingerprint &&
              entry.operation.kind === operation.operation.kind && entry.operation.state === 'running' &&
              entry.error === '' && record.error === '' && !record.sourceRetirement) {
            if (entry.operation.kind === 'consent' && record.state === 'consent_required' &&
                !record.operations.some((item: CaptureOperation): boolean => item.operation.kind === 'stop') &&
                !this.fenced(owner.captureId, owner.generation, record.planHash)) { return; }
            if (entry.operation.kind === 'stop' && (record.state === 'stopping' || record.state === 'retiring')) { return; }
          }
          finish(record);
        } catch (error) { finish(undefined, error as Error); }
      };
      try {
        // Atomic rename replaces the journal inode. Subscribe to its directory
        // before inspecting, then bind that observer to the read connection.
        watcher = fs.createWatcher(this.directory, 0x80, (event: WatchEvent): void => {
          if (event.fileName.endsWith('/vilox-network-capture.json') || event.fileName === 'vilox-network-capture.json') { inspect(); }
        });
        watcher.start();
        const release = lifetime.onAbandon((): void => { finish(undefined, new CaptureReadAbandoned() as Error); });
        releaseRead = release;
        if (settled) { release(); } else { inspect(); }
      } catch (error) { finish(undefined, error as Error); }
    });
  }
  private requireCurrent(record: CaptureRecord): void {
    const current = this.read();
    if (!sameOwner(current.request.owner, record.request.owner) || current.planHash !== record.planHash ||
        current.actorInstance !== record.actorInstance || current.events.length !== record.events.length) {
      throw new Error('HARMONY_CAPTURE_JOURNAL_OWNER_CHANGED');
    }
  }
  owned(record: CaptureRecord, action: () => void): void {
    this.exclusive(() => { this.requireCurrent(record); action(); });
  }
  claimActor(record: CaptureRecord): void {
    this.owned(record, () => {
      if (record.actorInstance !== '') { throw new Error('HARMONY_CAPTURE_EXTENSION_ADMISSION_INVALID'); }
      const admission = record.admission;
      if (!admission || admission.version !== 1 || admission.generation !== record.request.owner.generation ||
          admission.planHash !== record.planHash || admission.state !== 'never_admitted' || admission.actorInstance !== '') {
        throw new Error('HARMONY_CAPTURE_ADMISSION_UNCONFIRMED');
      }
      record.actorInstance = util.generateRandomUUID(true);
      admission.state = 'admitted'; admission.actorInstance = record.actorInstance;
      record.permission = 'granted';
      if (record.systemConsent) { record.systemConsent.state = 'observed'; }
      this.appendEvent(record, 'extension_actor_admitted');
    });
  }
  private fencePath(captureId: string, generation: string, planHash: string): string {
    const identity: GenerationFenceIdentity = { captureId: captureId, generation: generation, planHash: planHash };
    return this.directory + '/vilox-capture-fence-' + hash(canonical(identity)) + '.json';
  }
  fenced(captureId: string, generation: string, planHash: string): boolean {
    const path = this.fencePath(captureId, generation, planHash);
    if (!fs.accessSync(path)) { return false; }
    const fence = JSON.parse(fs.readTextSync(path)) as GenerationFence;
    const stopIdentity = typeof fence.stopRequestId === 'string' && fence.stopRequestId.length > 0 && fence.sourceFenceRequestId === undefined;
    const sourceIdentity = typeof fence.sourceFenceRequestId === 'string' && fence.sourceFenceRequestId.length > 0 && fence.stopRequestId === undefined;
    if (fence.version !== 1 || fence.owner.captureId !== captureId || fence.owner.generation !== generation || fence.planHash !== planHash || !stopIdentity && !sourceIdentity) {
      throw new Error('HARMONY_CAPTURE_GENERATION_FENCE_INVALID');
    }
    return true;
  }
  private retainFence(record: CaptureRecord, sourceFenceRequestId?: string): void {
    const owner = record.request.owner;
    const stop = record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
    const path = this.fencePath(owner.captureId, owner.generation, record.planHash);
    if (this.fenced(owner.captureId, owner.generation, record.planHash)) {
      // A later genuine Stop must not replace a generation cancellation that
      // was already durably bound to its independent source_fence request.
      this.fenceSha256(record);
      return;
    }
    const value: GenerationFence = { version: 1, owner: owner, planHash: record.planHash };
    if (stop) { value.stopRequestId = stop.operation.requestId; }
    else if (sourceFenceRequestId) { value.sourceFenceRequestId = sourceFenceRequestId; }
    else { throw new Error('NETWORK_CAPTURE_STOP_NOT_ADMITTED'); }
    this.writeValue(path, value);
  }
  fenceSha256(record: CaptureRecord): string {
    const stop = record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
    const owner = record.request.owner;
    const path = this.fencePath(owner.captureId, owner.generation, record.planHash);
    if (!this.fenced(owner.captureId, owner.generation, record.planHash)) { throw new Error('HARMONY_CAPTURE_GENERATION_FENCE_UNCONFIRMED'); }
    const persisted = JSON.parse(fs.readTextSync(path)) as GenerationFence;
    const expected: GenerationFence = { version: 1, owner: owner, planHash: record.planHash };
    if (persisted.stopRequestId !== undefined) {
      if (!stop || persisted.stopRequestId !== stop.operation.requestId) { throw new Error('HARMONY_CAPTURE_GENERATION_FENCE_CHANGED'); }
      expected.stopRequestId = persisted.stopRequestId;
    } else { expected.sourceFenceRequestId = persisted.sourceFenceRequestId; }
    if (canonical(persisted) !== canonical(expected)) { throw new Error('HARMONY_CAPTURE_GENERATION_FENCE_CHANGED'); }
    return hash(canonical(persisted));
  }
  sourceFence(record: CaptureRecord, requestId: string): string {
    let digest: string = '';
    this.owned(record, () => {
      this.retainFence(record, requestId);
      if (!record.operations.some((entry: CaptureOperation): boolean => entry.operation.kind === 'stop')) {
        const owner = record.request.owner;
        const fence = JSON.parse(fs.readTextSync(this.fencePath(owner.captureId, owner.generation, record.planHash))) as GenerationFence;
        if (fence.sourceFenceRequestId !== requestId) { throw new Error('HARMONY_CAPTURE_GENERATION_FENCE_CHANGED'); }
      }
      // Read the fsynced tombstone back under the same admission lock. The
      // receipt describes this exact persisted generation, not a Host ref.
      digest = this.fenceSha256(record);
    });
    return digest;
  }
  stopFence(record: CaptureRecord): void {
    this.owned(record, () => {
      if (!record.operations.some((entry: CaptureOperation): boolean => entry.operation.kind === 'stop')) { throw new Error('NETWORK_CAPTURE_STOP_NOT_ADMITTED'); }
      const owner = record.request.owner;
      const retained = this.fenced(owner.captureId, owner.generation, record.planHash);
      this.retainFence(record);
      if (!retained) { this.appendEvent(record, 'generation_fenced'); }
    });
  }
  closeAdmission(record: CaptureRecord): boolean {
    let closed: boolean = false;
    this.owned(record, () => {
      const admission = record.admission;
      if (!admission || admission.version !== 1 || admission.generation !== record.request.owner.generation || admission.planHash !== record.planHash) { return; }
      const unadmitted = admission.state === 'never_admitted' && admission.actorInstance === '' && record.actorInstance === '';
      const drained = admission.state === 'admitted_producers_drained' && admission.actorInstance !== '' &&
        admission.actorInstance === record.actorInstance && record.actorRetired && record.producersRetired;
      if (!unadmitted && !drained) { return; }
      const stop = record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
      if (!stop || record.controlPort !== 0 || !record.tunClosed || !record.originalFdClosed || !record.vpnDestroyed ||
          unadmitted && record.bridgeId !== '') { throw new Error('HARMONY_CAPTURE_ADMISSION_PROOF_INVALID'); }
      // This one atomic journal replacement persists the original Stop and
      // terminal admission together. Want admission also rejects its Stop.
      // install retains a separate tombstone before this journal can be reused.
      if (unadmitted) { admission.state = 'fenced_before_admission'; }
      record.actorRetired = true; record.producersRetired = true; record.appScopeApplied = false;
      record.state = 'closed'; record.error = ''; stop.operation.state = 'completed';
      for (const entry of record.operations) {
        if (entry.operation.kind === 'consent' && entry.operation.state === 'running') {
          entry.operation.state = 'failed'; entry.error = 'HARMONY_CAPTURE_CONSENT_ADMISSION_CANCELLED';
        }
      }
      this.appendEvent(record, unadmitted ? 'unadmitted_generation_retired' : 'drained_generation_retired'); closed = true;
    });
    return closed;
  }
  async admitWant(captureId: string, generation: string, planHash: string, action: () => void): Promise<boolean> {
    let admitted: boolean = false;
    await this.transact(() => {
      // A retired generation is denied independently from the active journal.
      if (this.fenced(captureId, generation, planHash)) { return; }
      const record = this.read();
      if (record.request.owner.captureId !== captureId || record.request.owner.generation !== generation || record.planHash !== planHash) { throw new Error('HARMONY_CAPTURE_EXTENSION_OWNER_MISMATCH'); }
      if (record.operations.some((entry: CaptureOperation): boolean => entry.operation.kind === 'stop')) { this.retainFence(record); return; }
      if (record.state !== 'consent_required' || record.actorRetired || record.controlPort > 0 || record.actorInstance !== '') { return; }
      const consent = record.systemConsent;
      if (consent?.state !== 'pending' || !record.operations.some((entry: CaptureOperation): boolean =>
          entry.operation.requestId === consent.requestId && entry.operation.kind === 'consent' &&
          entry.operation.state === 'running' && entry.consentDispatch?.phase === 'sdk_dispatched')) { return; }
      action(); admitted = true;
    });
    return admitted;
  }
  async install(record: CaptureRecord): Promise<void> {
    await this.transact(() => {
      if (this.exists()) {
        const previous = this.read();
        if (previous.state !== 'closed' || !previous.actorRetired || !previous.producersRetired || !previous.tunClosed) { throw new Error('HARMONY_CAPTURE_PREVIOUS_OWNER_UNRETIRED'); }
        // Persist the old generation before replacing the one active journal.
        this.retainFence(previous);
        const archive = this.archivePath(previous.request.owner);
        if (fs.accessSync(archive)) {
          const retained = JSON.parse(fs.readTextSync(archive)) as CaptureRecord;
          if (canonical(retained) !== canonical(previous)) { throw new Error('HARMONY_CAPTURE_ARCHIVE_CHANGED'); }
        } else { this.writeValue(archive, previous); }
      }
      this.appendEvent(record, 'prepared');
    });
  }
  private writeValue(destination: string, value: Object): void {
    const path = this.directory + '/.vilox-capture-' + util.generateRandomUUID(true);
    const bytes = new util.TextEncoder().encodeInto(JSON.stringify(value));
    const file = fs.openSync(path, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
    try {
      let position = 0;
      while (position < bytes.length) {
        const count = fs.writeSync(file.fd, bytes.slice(position).buffer);
        if (count <= 0) { throw new Error('HARMONY_CAPTURE_JOURNAL_SHORT_WRITE'); }
        position += count;
      }
      fs.fsyncSync(file.fd);
    } finally { fs.closeSync(file); }
    fs.renameSync(path, destination);
    const directory = fs.openSync(this.directory, fs.OpenMode.READ_ONLY | fs.OpenMode.DIR);
    try { fs.fsyncSync(directory.fd); } finally { fs.closeSync(directory); }
  }
  event(record: CaptureRecord, kind: string, sdkCode?: number, recovery?: CaptureRecoveryFacts): void {
    try { this.owned(record, () => { this.appendEvent(record, kind, sdkCode, recovery); }); }
    catch (error) { throw new CaptureJournalFailure(); }
  }
  private appendEvent(record: CaptureRecord, kind: string, sdkCode?: number, recovery?: CaptureRecoveryFacts): void {
    const event: CaptureStateEvent = { kind: 'capture_state', at: new Date().toISOString(), facts: {
      event: kind, platform: 'harmony', state: record.state, planHash: record.planHash,
      appIds: record.request.appIds, networkId: record.request.networkId, appScopeApplied: record.appScopeApplied,
      tunClosed: record.tunClosed, producersRetired: record.producersRetired, error: record.error
    } };
    if (sdkCode !== undefined) { event.facts.sdkCode = sdkCode; }
    if (record.admission) { event.facts.admissionState = record.admission.state; }
    if (record.systemConsent) { event.facts.systemConsent = record.systemConsent; }
    if (recovery) {
      event.facts.requestId = recovery.requestId; event.facts.owner = recovery.owner;
      event.facts.stopRequestId = recovery.stopRequestId; event.facts.controllerPreparationId = recovery.controllerPreparationId;
      event.facts.fenceSha256 = recovery.fenceSha256;
      event.facts.systemConsent = record.systemConsent ? record.systemConsent : { state: 'unknown' };
      if (recovery.sourceTermination) { event.facts.sourceTermination = recovery.sourceTermination; }
    }
    const owner = record.request.owner;
    if ((record.admission && record.admission.state === 'fenced_before_admission') || this.fenced(owner.captureId, owner.generation, record.planHash)) { event.facts.admissionFenced = true; }
    const eventJson = JSON.stringify(event);
    record.events.push({ sequence: String(record.events.length + 1), eventJson: eventJson, sha256: hash(eventJson) });
    this.writeValue(this.path(), record);
  }
}
export function result(record: CaptureRecord, requestId?: string): NativeNetworkCaptureResult {
  const owner = record.request.owner;
  const value: NativeNetworkCaptureResult = {
    protocolVersion: '2.0.0', platform: 'harmony', deviceId: owner.deviceId, preparationId: owner.preparationId,
    networkSessionId: owner.networkSessionId, routeId: owner.routeId, captureId: owner.captureId, generation: owner.generation,
    state: record.state, planHash: record.planHash, actualApps: record.request.appIds.map((id: string): NativeNetworkCaptureApp => { return { appId: id }; }),
    proxyAddress: record.request.proxyAddress, dnsAddress: record.request.dnsAddress, networkId: record.request.networkId,
    captureHostAddresses: record.request.captureHostAddresses.slice(),
    carrierAddress: record.request.carrierAddress, permission: record.permission, tunClosed: record.tunClosed,
    producersRetired: record.producersRetired, appScopeApplied: record.appScopeApplied, eventHighWatermark: String(record.events.length),
    systemConsent: record.systemConsent ? record.systemConsent : { state: 'unknown' }
  };
  if (record.state === 'closed') {
    const admission = record.admission;
    const stop = record.operations.find((entry: CaptureOperation): boolean => entry.operation.kind === 'stop');
    const retirement = record.sourceRetirement;
    if (retirement) {
      const proof = retirement.sourceTermination;
      const operation = record.operations.find((entry: CaptureOperation): boolean => entry.operation.requestId === proof.requestId);
      const stopMatches = stop?.operation.requestId === retirement.stopRequestId || (!stop && retirement.stopRequestId !== undefined &&
        sourceFenceForHostStop(record, retirement.stopRequestId, proof.fenceSha256));
      if (!stopMatches || !operation ||
          operation.operation.kind !== 'source_retirement' || operation.operation.state !== 'completed' ||
          retirement.controllerPreparationId === proof.preparationId || !record.actorRetired || !record.tunClosed || !record.producersRetired) {
        throw new Error('HARMONY_CAPTURE_ADMISSION_UNCONFIRMED');
      }
      value.admissionProof = { generation: owner.generation, planHash: record.planHash, stopRequestId: retirement.stopRequestId,
        basis: 'source_terminated_and_generation_fenced', sourceTermination: proof };
    } else {
      if (!admission || admission.version !== 1 || admission.generation !== owner.generation || admission.planHash !== record.planHash ||
        (admission.state !== 'fenced_before_admission' && admission.state !== 'admitted_producers_drained') ||
        !stop || stop.operation.state !== 'completed' || !record.actorRetired || !record.tunClosed || !record.producersRetired) {
        throw new Error('HARMONY_CAPTURE_ADMISSION_UNCONFIRMED');
      }
      value.admissionProof = { generation: owner.generation, planHash: record.planHash,
        stopRequestId: stop.operation.requestId, basis: admission.state };
    }
  }
  if (record.error) { value.error = record.error; }
  if (requestId) {
    const entry = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === requestId);
    if (entry) { value.operation = entry.operation; if (entry.error) { value.error = entry.error; } }
  }
  return value;
}
export function admit(record: CaptureRecord, requestId: string, kind: string, request: Object): CaptureOperation | undefined {
  const fingerprint = hash(canonical(request));
  const prior = record.operations.find((item: CaptureOperation): boolean => item.operation.requestId === requestId);
  if (prior) {
    if (prior.fingerprint !== fingerprint || prior.operation.kind !== kind) { throw new Error('NETWORK_CAPTURE_REQUEST_ID_REUSED'); }
    return undefined;
  }
  const operation: CaptureOperation = { operation: { requestId: requestId, kind: kind, state: 'running' }, fingerprint: fingerprint, error: '' };
  record.operations.push(operation);
  return operation;
}
