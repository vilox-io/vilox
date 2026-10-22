import fs from '@ohos.file.fs';
import { journalChecksum, JournalChecksumFailure, JournalChecksumStage, JournalWireDiagnostic } from './JournalDigest';
import { FenceFile, compareEpoch } from './FenceFile';
import { BusinessError } from '@ohos.base';
import util from '@ohos.util';
import crypto from '@ohos.security.cryptoFramework';
import { NativeCommand, Receipt, JournalProof } from '../protocol/Generated';

interface Frame { seq: string; previous: string; body: string; hash: string; }
interface Transition { kind: string; journalInstance: string; epoch: string; inputId?: string; wireHash?: string; receipt?: Receipt; }
export enum JournalReadStage { Lock = 'JOURNAL_LOCK', EpochSync = 'JOURNAL_EPOCH_SYNC', Entries = 'JOURNAL_ENTRIES', Checksum = 'JOURNAL_CHECKSUM' }
export class JournalReadFailure extends Error {
  readonly stage: JournalReadStage;
  readonly checksumStage?: JournalChecksumStage;
  readonly checksumWire?: JournalWireDiagnostic;
  readonly sdkCode?: number;
  constructor(stage: JournalReadStage, cause?: Object) {
    super('native journal proof failed'); this.stage = stage;
    if (stage === JournalReadStage.Checksum && cause instanceof JournalChecksumFailure) {
      this.checksumStage = cause.stage;
      this.checksumWire = cause.wire;
      this.sdkCode = cause.sdkCode;
    }
  }
}
export function sha256(text: string): string {
  let stage: JournalChecksumStage = JournalChecksumStage.CreateMD;
  try {
    const md = crypto.createMd('SHA256');
    stage = JournalChecksumStage.Encode;
    const data = new util.TextEncoder().encodeInto(text);
    stage = JournalChecksumStage.UpdateMD;
    md.updateSync({ data: data });
    stage = JournalChecksumStage.DigestMD;
    const result = md.digestSync().data;
    stage = JournalChecksumStage.HexDigest;
    let hex = '';
    for (const byte of result) { hex += byte.toString(16).padStart(2, '0'); }
    return hex;
  } catch (error) { throw new JournalChecksumFailure(stage, error); }
}
export class Journal {
  readonly providerInstance: string = util.generateRandomUUID(true);
  journalInstance: string = '';
  private currentEpoch: string = '1';
  private fenceFile: FenceFile;
  private seq: number = 0;
  private lastHash: string = '';
  private broken: boolean = false;
  private entries: Map<string, Receipt> = new Map();
  private wireHashes: Map<string, string> = new Map();
  // Retain the file handle and its kernel lock for this journal's full lifetime.
  // Event-loop serialization alone cannot exclude a second test process.
  private ownerLock: fs.File;
  private path: string;
  readonly controller: string;
  constructor(directory: string, controller: string) {
    this.controller = controller;
    this.fenceFile = new FenceFile(directory);
    const lock = fs.openSync(directory + '/vilox-native-journal.lock', fs.OpenMode.CREATE | fs.OpenMode.READ_WRITE);
    try { lock.tryLock(true); } catch (error) { fs.closeSync(lock); throw new Error('native journal already has an owner'); }
    this.ownerLock = lock;
    this.path = directory + '/vilox-native-journal.jsonl';
    let exists = false;
    try { fs.statSync(this.path); exists = true; } catch (e) { if ((e as BusinessError).code !== 13900002) { throw new Error('journal I/O failure; admission stays disabled'); } }
    if (exists) {
      const text = fs.readTextSync(this.path);
      if (text.length > 64 * 1024 * 1024 || !text.endsWith('\n')) { throw new Error('journal integrity unknown'); }
      for (const line of text.trimEnd().split('\n')) {
        const frame = JSON.parse(line) as Frame;
        if (frame.seq !== String(this.seq + 1) || frame.previous !== this.lastHash || sha256(frame.previous + '\n' + frame.seq + '\n' + frame.body) !== frame.hash) { throw new Error('journal chain corrupt'); }
        this.seq++;
        this.lastHash = frame.hash;
        const transition = JSON.parse(frame.body) as Transition;
        if (this.journalInstance !== '' && this.journalInstance !== transition.journalInstance) { throw new Error('journal identity changed'); }
        this.journalInstance = transition.journalInstance;
        this.currentEpoch = transition.epoch;
        if (transition.inputId && transition.receipt) { this.entries.set(transition.inputId, transition.receipt); }
        if (transition.inputId && transition.wireHash) { this.wireHashes.set(transition.inputId, transition.wireHash); }
      }
    } else {
      this.journalInstance = util.generateRandomUUID(true);
      const initial: Transition = { kind: 'init', journalInstance: this.journalInstance, epoch: this.currentEpoch };
      this.append(initial);
    }
    this.fenceFile.locked(() => {
      if (!this.fenceFile.existsUnlocked()) { this.fenceFile.writeUnlocked(this.currentEpoch); }
      this.syncFenceUnlocked();
    });
  }
  get epoch(): string {
    return this.fenceFile.locked(() => { this.syncFenceUnlocked(); return this.currentEpoch; });
  }
  private syncFenceUnlocked(): void {
    const actual = this.fenceFile.readUnlocked();
    const order = compareEpoch(actual, this.currentEpoch);
    if (order < 0) { this.broken = true; throw new Error('fence rollback'); }
    if (order > 0) {
      this.append({ kind: 'fence', journalInstance: this.journalInstance, epoch: actual });
      this.currentEpoch = actual;
    }
  }
  private append(transition: Transition): void {
    if (this.broken) { throw new Error('journal writes disabled'); }
    const body = JSON.stringify(transition);
    const hash = sha256(this.lastHash + '\n' + String(this.seq + 1) + '\n' + body);
    const frame: Frame = { seq: String(this.seq + 1), previous: this.lastHash, body: body, hash: hash };
    const data = new util.TextEncoder().encodeInto(JSON.stringify(frame) + '\n');
    const file = fs.openSync(this.path, fs.OpenMode.CREATE | fs.OpenMode.APPEND | fs.OpenMode.READ_WRITE);
    try {
      let offset = 0;
      while (offset < data.byteLength) { const part = data.slice(offset); const n = fs.writeSync(file.fd, part.buffer); if (n <= 0) { throw new Error('journal short write'); } offset += n; }
      fs.fsyncSync(file.fd);
    } catch (e) { this.broken = true; throw new Error('journal I/O failure; admission stays disabled'); }
    finally {
      try { fs.closeSync(file); }
      catch (error) { this.broken = true; throw new Error('journal close unconfirmed; admission stays disabled'); }
    }
    this.seq++;
    this.lastHash = hash;
  }
  private rejected(c: NativeCommand, reason: string): Receipt {
    return { inputId: c.inputId, payloadHash: c.payloadHash, epoch: c.epoch, providerInstance: this.providerInstance, journalInstanceId: this.journalInstance, outcome: 'rejected_before_effect', source: 'device_journal', terminalBasis: reason, at: new Date().toISOString() };
  }
  // All synchronous persistence finishes before the event loop can accept a fence. Native Promise waits are outside.
  admit(c: NativeCommand, raw: string): Receipt {
    return this.fenceFile.locked(() => {
      this.syncFenceUnlocked();
      if (this.broken) { throw new Error('journal not trustworthy'); }
      const prior = this.entries.get(c.inputId);
      if (prior) { if (prior.payloadHash !== c.payloadHash || this.wireHashes.get(c.inputId) !== sha256(raw)) { throw new Error('INPUT_ID_CONFLICT'); } return prior; }
      if (c.controllerBinding !== this.controller || c.epoch !== this.currentEpoch || c.providerInstance !== this.providerInstance || c.journalInstanceId !== this.journalInstance) { return this.rejected(c, 'identity_or_epoch_rejected'); }
      if (this.entries.size >= 10000) { return this.rejected(c, 'journal_capacity'); }
      // A previous provider's unknown receipt remains in the full proof. Only
      // Engine's independent producer-closure gate can authorize a new owner.
      for (const receipt of this.entries.values()) {
        if (receipt.outcome !== 'in_flight') { continue; }
        const owner = receipt.providerInstance;
        if (typeof owner !== 'string' || !/^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$/.test(owner) || owner.toLowerCase() === this.providerInstance.toLowerCase()) { return this.rejected(c, 'native_lane_busy'); }
      }
      const receipt: Receipt = { inputId: c.inputId, payloadHash: c.payloadHash, epoch: c.epoch, providerInstance: this.providerInstance, journalInstanceId: this.journalInstance, outcome: 'in_flight', source: 'device_journal', seq: String(this.seq + 1), at: new Date().toISOString() };
      const transition: Transition = { kind: 'admitted', journalInstance: this.journalInstance, epoch: this.currentEpoch, inputId: c.inputId, receipt: receipt, wireHash: sha256(raw) };
      this.append(transition);
      this.entries.set(c.inputId, receipt);
      this.wireHashes.set(c.inputId, sha256(raw));
      return receipt;
    });
  }
  contains(id: string): boolean { return this.entries.has(id); }
  dispatch(input: Receipt, epoch: string, activeContact: boolean, action: () => Promise<void>): Promise<void> {
    // Promise creation launches the native call under the lock. Completion is
    // awaited by the caller after release, so local Stop cannot deadlock it.
    return this.fenceFile.locked(() => {
      this.syncFenceUnlocked();
      if (this.broken || epoch !== this.currentEpoch) { throw new Error('fence advanced before native step'); }
      this.progressUnlocked(input, activeContact);
      return action();
    });
  }
  progress(input: Receipt, activeContact: boolean): void {
    this.fenceFile.locked(() => { this.syncFenceUnlocked(); this.progressUnlocked(input, activeContact); });
  }
  private progressUnlocked(input: Receipt, activeContact: boolean): void {
    const prior = this.transitionRow(input);
    const result: Receipt = { inputId: prior.inputId, payloadHash: prior.payloadHash, epoch: prior.epoch, providerInstance: prior.providerInstance, journalInstanceId: prior.journalInstanceId, outcome: 'in_flight', source: 'device_journal', seq: String(this.seq + 1), at: new Date().toISOString(), activeContact: activeContact };
    this.append({ kind: 'progress', journalInstance: this.journalInstance, epoch: this.currentEpoch, inputId: result.inputId, receipt: result });
    this.entries.set(result.inputId, result);
  }
  finish(input: Receipt, outcome: string, basis: string): Receipt {
    return this.fenceFile.locked(() => {
      this.syncFenceUnlocked();
      const prior = this.transitionRow(input);
      if (['native_settled_ok', 'native_settled_error', 'rejected_before_effect'].indexOf(outcome) < 0) { throw new Error('input transition conflict'); }
      const result: Receipt = { inputId: prior.inputId, payloadHash: prior.payloadHash, epoch: prior.epoch, providerInstance: prior.providerInstance, journalInstanceId: prior.journalInstanceId, outcome: outcome, source: 'device_journal', terminalBasis: basis, seq: String(this.seq + 1), at: new Date().toISOString(), activeContact: false };
      const transition: Transition = { kind: 'finished', journalInstance: this.journalInstance, epoch: this.currentEpoch, inputId: result.inputId, receipt: result };
      this.append(transition);
      this.entries.set(result.inputId, result);
      return result;
    });
  }
  private transitionRow(input: Receipt): Receipt {
    const prior = this.entries.get(input.inputId);
    if (!prior || prior.outcome !== 'in_flight' || prior.payloadHash !== input.payloadHash ||
      prior.providerInstance !== this.providerInstance || prior.journalInstanceId !== this.journalInstance ||
      prior.providerInstance !== input.providerInstance || prior.journalInstanceId !== input.journalInstanceId || prior.epoch !== input.epoch) { throw new Error('input transition conflict'); }
    return prior;
  }
  fence(next: string): JournalProof {
    return this.fenceFile.locked(() => {
      this.syncFenceUnlocked();
      if (compareEpoch(next, this.currentEpoch) < 0) { throw new Error('epoch rollback'); }
      if (next !== this.currentEpoch) { this.fenceFile.writeUnlocked(next); this.syncFenceUnlocked(); }
      return this.proofUnlocked();
    });
  }
  proof(): JournalProof {
    let failure: JournalReadFailure | undefined;
    try {
      return this.fenceFile.locked(() => {
        try { this.syncFenceUnlocked(); return this.proofUnlocked(); }
        catch (error) {
          failure = error instanceof JournalReadFailure ? error : new JournalReadFailure(JournalReadStage.EpochSync);
          throw failure;
        }
      });
    } catch (error) {
      // A lock's finally may replace a callback failure. Only the exact
      // callback error keeps its stage; unlock/close failures belong to Lock.
      if (failure !== undefined && error === failure) { throw failure; }
      throw new JournalReadFailure(JournalReadStage.Lock);
    }
  }
  private proofUnlocked(): JournalProof {
    const entries: Array<Receipt> = [];
    try { for (const receipt of this.entries.values()) { entries.push(receipt); } }
    catch (error) { throw new JournalReadFailure(JournalReadStage.Entries); }
    const result: JournalProof = { journalInstanceId: this.journalInstance, providerInstance: this.providerInstance, fenceEpoch: this.currentEpoch, fenceSeq: String(this.seq), complete: !this.broken, atomicFence: true, uniquePath: true, entries: entries, checksum: '' };
    try { result.checksum = journalChecksum(result, sha256); }
    catch (error) { throw new JournalReadFailure(JournalReadStage.Checksum, error); }
    return result;
  }
}
