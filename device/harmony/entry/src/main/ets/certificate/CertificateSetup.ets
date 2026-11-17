import common from '@ohos.app.ability.common';
import fs from '@ohos.file.fs';
import util from '@ohos.util';
import picker from '@ohos.file.picker';
import cryptoFramework from '@ohos.security.cryptoFramework';
import deviceInfo from '@ohos.deviceInfo';
import { BusinessError } from '@kit.BasicServicesKit';
import { cert, certificateManager, certificateManagerDialog } from '@kit.DeviceCertificateKit';

import { HarmonyCertificateMaterial as CertificateSetupRequest, HarmonyCertificateValidation as CertificateMaterialFacts,
  HarmonyCertificateTrustMatch as CertificateTrustMatch, HarmonyCertificateTrust as CertificateTrustObservation,
  HarmonyCertificateUIAction as CertificateUIAction, HarmonyCertificateRecord as CertificateSetupRecord,
  HarmonyCertificateOperation } from '../protocol/Generated';
export { HarmonyCertificateMaterial as CertificateSetupRequest, HarmonyCertificateUIAction as CertificateUIAction,
  HarmonyCertificateRecord as CertificateSetupRecord } from '../protocol/Generated';
export interface CertificateSetupAuthority { deviceId: string; preparationId: string; caSha256: string; }
interface CertificateCurrent { operationId: string; }

export class CertificateSetupError extends Error {
  reason: string;
  constructor(reason: string) { super(reason); this.reason = reason; }
}
function fail(reason: string): void { throw new CertificateSetupError(reason); }
function now(): string { return new Date().toISOString(); }
function hashBytes(bytes: Uint8Array): string {
  const md = cryptoFramework.createMd('SHA256');
  md.updateSync({ data: bytes });
  return Array.from(md.digestSync().data).map((value: number): string => value.toString(16).padStart(2, '0')).join('');
}
function sameBytes(left: Uint8Array, right: Uint8Array): boolean {
  return left.length === right.length && left.every((value: number, index: number): boolean => value === right[index]);
}
function sameRequest(left: CertificateSetupRequest, right: CertificateSetupRequest): boolean {
  return left.operationId === right.operationId && left.deviceId === right.deviceId &&
    left.preparationId === right.preparationId && left.networkSessionId === right.networkSessionId && left.caSha256 === right.caSha256 && left.caDer === right.caDer;
}
function utf8(value: string): Uint8Array { return new util.TextEncoder().encodeInto(value); }
function certificateTime(): string {
  const date = new Date();
  return String(date.getUTCFullYear()) + [date.getUTCMonth() + 1, date.getUTCDate(), date.getUTCHours(), date.getUTCMinutes(), date.getUTCSeconds()]
    .map((value: number): string => String(value).padStart(2, '0')).join('') + 'Z';
}
function sdkCode(error: Error): number | undefined {
  const value = (error as BusinessError).code;
  return typeof value === 'number' ? value : undefined;
}
function fingerprint(value: string): string {
  const normalized = value.trim().replace(/:/g, '').toLowerCase();
  if (!/^[0-9a-f]{64}$/.test(normalized)) { fail('HARMONY_CERTIFICATE_FINGERPRINT_INVALID'); }
  return normalized;
}
function incomingDER(request: CertificateSetupRequest): Uint8Array {
  if (typeof request.operationId !== 'string' || !request.operationId || request.operationId.length > 200 ||
      typeof request.deviceId !== 'string' || !request.deviceId || typeof request.preparationId !== 'string' || !request.preparationId ||
      typeof request.networkSessionId !== 'string' || !request.networkSessionId || typeof request.caDer !== 'string' || typeof request.caSha256 !== 'string' ||
      !/^[0-9a-f]{64}$/.test(request.caSha256) || !request.caDer || request.caDer.length > 12000) {
    fail('HARMONY_CERTIFICATE_REQUEST_INVALID');
  }
  const base64 = new util.Base64Helper();
  const bytes = base64.decodeSync(request.caDer);
  if (base64.encodeToStringSync(bytes) !== request.caDer || bytes.length === 0 || bytes.length > 8196 || hashBytes(bytes) !== request.caSha256) {
    fail('HARMONY_CERTIFICATE_DER_HASH_MISMATCH');
  }
  return bytes;
}
function pem(der: Uint8Array): string {
  const encoded = new util.Base64Helper().encodeToStringSync(der);
  const lines: Array<string> = [];
  for (let offset = 0; offset < encoded.length; offset += 64) { lines.push(encoded.slice(offset, offset + 64)); }
  return '-----BEGIN CERTIFICATE-----\n' + lines.join('\n') + '\n-----END CERTIFICATE-----\n';
}
// Certificate-manager output may carry an encoded PEM or DER certificate.
// Select the declared encoding from its literal armor, not a parse-error retry.
async function storedDER(bytes: Uint8Array): Promise<Uint8Array> {
  const header = utf8('-----BEGIN CERTIFICATE-----');
  const armored = bytes.length >= header.length && header.every((value: number, index: number): boolean => bytes[index] === value);
  const parsed = await cert.createX509Cert({ data: bytes, encodingFormat: armored ? cert.EncodingFormat.FORMAT_PEM : cert.EncodingFormat.FORMAT_DER });
  const encoded = await parsed.getEncoded();
  if (encoded.encodingFormat !== cert.EncodingFormat.FORMAT_DER) { fail('HARMONY_CERTIFICATE_STORE_ENCODING_UNCONFIRMED'); }
  return encoded.data;
}
async function validateRoot(request: CertificateSetupRequest): Promise<CertificateMaterialFacts> {
  const der = incomingDER(request);
  const parsed = await cert.createX509Cert({ data: der, encodingFormat: cert.EncodingFormat.FORMAT_DER });
  const encoded = await parsed.getEncoded();
  // checkCA verifies keyCertSign and cA. Its documented -2 result is a CA
  // without a path-length limit; getBasicConstraints only exposes pathLen.
  const caPathLength = parsed.getExtensionsObject().checkCA();
  if (encoded.encodingFormat !== cert.EncodingFormat.FORMAT_DER || !sameBytes(encoded.data, der) ||
      !(caPathLength === -2 || Number.isInteger(caPathLength) && caPathLength >= 0) ||
      !sameBytes(parsed.getIssuerName().data, parsed.getSubjectName().data)) { fail('HARMONY_CERTIFICATE_SELF_SIGNED_ROOT_REQUIRED'); }
  parsed.checkValidityWithDate(certificateTime());
  await parsed.verify(parsed.getPublicKey());
  return { derBytes: der.length, selfSignedCA: true, checkedAt: now(), notBefore: parsed.getNotBeforeTime(), notAfter: parsed.getNotAfterTime() };
}

export function certificateActionPending(record: CertificateSetupRecord): boolean {
  return record.actions.some((action: CertificateUIAction): boolean => action.state === 'dispatched' || action.state === 'unknown');
}
export function certificateInstallAwaitingTrust(record: CertificateSetupRecord): boolean {
  return ['enabled', 'disabled', 'absent'].indexOf(record.trust.state) < 0 &&
    record.actions.some((action: CertificateUIAction): boolean => action.kind === 'manager' && action.state === 'opened' &&
      action.uri !== undefined && action.uri.length > 0);
}
export class CertificateSetup {
  private files: string;
  constructor(files: string) { this.files = files; }
  private path(operationId: string): string { return this.files + '/vilox-certificate-' + hashBytes(utf8(operationId)) + '.json'; }
  private pointer(): string { return this.files + '/vilox-certificate-current.json'; }
  private transact(action: () => void): void {
    const lock = fs.openSync(this.files + '/vilox-certificate.lock', fs.OpenMode.CREATE | fs.OpenMode.READ_WRITE);
    let owned = false;
    try { lock.tryLock(true); owned = true; action(); }
    finally { try { if (owned) { lock.unlock(); } } finally { fs.closeSync(lock); } }
  }
  private write(destination: string, value: Object): void {
    const temporary = this.files + '/.vilox-certificate-' + util.generateRandomUUID(true);
    const bytes = utf8(JSON.stringify(value));
    const file = fs.openSync(temporary, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
    try {
      let position = 0;
      while (position < bytes.length) {
        const count = fs.writeSync(file.fd, bytes.slice(position).buffer);
        if (count <= 0) { fail('HARMONY_CERTIFICATE_JOURNAL_SHORT_WRITE'); }
        position += count;
      }
      fs.fsyncSync(file.fd);
    } finally { fs.closeSync(file); }
    fs.renameSync(temporary, destination);
    const directory = fs.openSync(this.files, fs.OpenMode.READ_ONLY | fs.OpenMode.DIR);
    try { fs.fsyncSync(directory.fd); } finally { fs.closeSync(directory); }
  }
  private read(operationId: string): CertificateSetupRecord {
    const record = JSON.parse(fs.readTextSync(this.path(operationId))) as CertificateSetupRecord;
    if (record.version !== 1 || record.request.operationId !== operationId) { fail('HARMONY_CERTIFICATE_JOURNAL_IDENTITY_CHANGED'); }
    return record;
  }
  operation(operationId: string): HarmonyCertificateOperation {
    const record = this.read(operationId);
    const selected = this.current();
    return { operationId: operationId, currentOperationId: selected ? selected.request.operationId : '', record: record };
  }
  current(): CertificateSetupRecord | undefined {
    if (!fs.accessSync(this.pointer())) { return undefined; }
    const value = JSON.parse(fs.readTextSync(this.pointer())) as CertificateCurrent;
    return this.read(value.operationId);
  }
  private update(request: CertificateSetupRequest, change: (record: CertificateSetupRecord) => void): CertificateSetupRecord {
    let result: CertificateSetupRecord | undefined;
    this.transact(() => {
      const record = this.read(request.operationId);
      if (!sameRequest(record.request, request)) { fail('HARMONY_CERTIFICATE_OPERATION_CHANGED'); }
      change(record); record.updatedAt = now(); this.write(this.path(request.operationId), record); result = record;
    });
    if (!result) { fail('HARMONY_CERTIFICATE_JOURNAL_WRITE_UNCONFIRMED'); }
    return result as CertificateSetupRecord;
  }
  // The caller MUST have authenticated the current Host/native route and read
  // authority from its pinned local configuration, never from the incoming Want.
  async receive(request: CertificateSetupRequest, authority: CertificateSetupAuthority, current: () => void): Promise<CertificateSetupRecord> {
    current();
    incomingDER(request);
    if (request.deviceId !== authority.deviceId || request.preparationId !== authority.preparationId || request.caSha256 !== authority.caSha256) {
      fail('HARMONY_CERTIFICATE_HOST_AUTHORITY_MISMATCH');
    }
    if (fs.accessSync(this.path(request.operationId))) {
      const original = this.read(request.operationId);
      if (!sameRequest(original.request, request)) { fail('HARMONY_CERTIFICATE_OPERATION_ID_REUSED'); }
      return original;
    }
    const material = await validateRoot(request);
    current();
    let result: CertificateSetupRecord | undefined;
    this.transact(() => {
      if (fs.accessSync(this.path(request.operationId))) {
        const original = this.read(request.operationId);
        if (!sameRequest(original.request, request)) { fail('HARMONY_CERTIFICATE_OPERATION_ID_REUSED'); }
        result = original; return;
      }
      const active = this.current();
      const record: CertificateSetupRecord = { version: 1, request: request, material: material,
        trust: { state: 'not_queried', scope: 'current_user', observedAt: '', matches: [] }, querySequence: 0, actions: [], updatedAt: now() };
      this.write(this.path(request.operationId), record);
      // Passive material can be queried independently; it cannot take the UI
      // pointer from an original operation whose system action is unresolved.
      if (!active || !certificateActionPending(active)) {
        this.write(this.pointer(), { operationId: request.operationId } as CertificateCurrent);
      }
      result = record;
    });
    if (!result) { fail('HARMONY_CERTIFICATE_JOURNAL_WRITE_UNCONFIRMED'); }
    AppStorage.setOrCreate('viloxCertificateRevision', util.generateRandomUUID(true));
    return result as CertificateSetupRecord;
  }
  async query(request: CertificateSetupRequest): Promise<CertificateSetupRecord> {
    let sequence = 0;
    this.update(request, (record: CertificateSetupRecord): void => { record.querySequence++; sequence = record.querySequence; });
    let observation: CertificateTrustObservation = { state: 'unknown', scope: 'current_user', observedAt: now(), matches: [] };
    try {
      if (!canIUse('SystemCapability.Security.CertificateManager')) {
        observation.state = 'unsupported'; observation.error = 'HARMONY_CERTIFICATE_MANAGER_UNSUPPORTED';
      } else {
        const listing = await certificateManager.getAllUserTrustedCertificates(certificateManager.CertScope.CURRENT_USER);
        if (listing === undefined) { throw new CertificateSetupError('HARMONY_CERTIFICATE_STORE_LIST_UNCONFIRMED'); }
        const matches: Array<CertificateTrustMatch> = [];
        {
          const entries = listing.certList;
          if (entries === undefined) { throw new CertificateSetupError('HARMONY_CERTIFICATE_STORE_LIST_UNCONFIRMED'); }
          for (const item of entries) {
            const detail = await certificateManager.getUserTrustedCertificate(item.uri);
            const info = detail.certInfo;
            if (!info || info.uri !== item.uri) { throw new CertificateSetupError('HARMONY_CERTIFICATE_STORE_DETAIL_UNCONFIRMED'); }
            const nativeHash = fingerprint(info.fingerprintSha256);
            if (nativeHash === request.caSha256) {
              const der = await storedDER(info.cert);
              const derHash = hashBytes(der);
              if (derHash !== nativeHash) { fail('HARMONY_CERTIFICATE_STORE_FINGERPRINT_MISMATCH'); }
              if (!sameBytes(der, incomingDER(request))) { fail('HARMONY_CERTIFICATE_STORE_DER_MISMATCH'); }
              matches.push({ uri: info.uri, enabled: info.state, systemCaDer: new util.Base64Helper().encodeToStringSync(der), derSha256: derHash, fingerprintSha256: nativeHash, subjectName: info.subjectName });
            }
          }
        }
        observation = { state: matches.some((match: CertificateTrustMatch): boolean => match.enabled) ? 'enabled' : matches.length > 0 ? 'disabled' : 'absent',
          scope: 'current_user', observedAt: now(), matches: matches };
      }
    } catch (error) {
      const code = sdkCode(error as Error);
      observation = { state: code === 201 ? 'permission_denied' : code === 801 ? 'unsupported' : 'unknown', scope: 'current_user', observedAt: now(), matches: [], sdkCode: code,
        error: error instanceof CertificateSetupError ? (error as CertificateSetupError).reason : 'HARMONY_CERTIFICATE_STORE_QUERY_UNCONFIRMED' };
    }
    return this.update(request, (record: CertificateSetupRecord): void => {
      // A slower old query cannot replace a newer foreground observation.
      if (record.querySequence !== sequence) { return; }
      record.trust = observation;
      if (['enabled', 'disabled', 'absent'].indexOf(observation.state) >= 0) { record.lastCompleteTrust = observation; }
    });
  }
  private async begin(request: CertificateSetupRequest, kind: 'export' | 'manager', foreground: () => boolean): Promise<CertificateUIAction> {
    if (!foreground()) { fail('HARMONY_CERTIFICATE_FOREGROUND_REQUIRED'); }
    const observed = await this.query(request);
    if (observed.trust.state === 'enabled') { fail('HARMONY_CERTIFICATE_ALREADY_ENABLED'); }
    if (!foreground()) { fail('HARMONY_CERTIFICATE_FOREGROUND_REQUIRED'); }
    const action: CertificateUIAction = { actionId: util.generateRandomUUID(true), kind: kind, stage: kind === 'export' ? 'file_dialog' : 'manager_page', state: 'dispatched', admittedAt: now() };
    this.update(request, (record: CertificateSetupRecord): void => {
      const selected = this.current();
      if (!selected || selected.request.operationId !== request.operationId) { fail('HARMONY_CERTIFICATE_OPERATION_NOT_CURRENT'); }
      if (certificateActionPending(record)) { fail('HARMONY_CERTIFICATE_ORIGINAL_UI_UNCONFIRMED'); }
      if (kind === 'manager' && certificateInstallAwaitingTrust(record)) { fail('HARMONY_CERTIFICATE_INSTALL_TRUST_UNCONFIRMED'); }
      record.actions.push(action);
    });
    return action;
  }
  private finish(request: CertificateSetupRequest, action: CertificateUIAction): CertificateSetupRecord {
    return this.update(request, (record: CertificateSetupRecord): void => {
      const index = record.actions.findIndex((item: CertificateUIAction): boolean => item.actionId === action.actionId);
      if (index < 0 || record.actions[index].kind !== action.kind || record.actions[index].state !== 'dispatched') { fail('HARMONY_CERTIFICATE_UI_OWNER_CHANGED'); }
      action.observedAt = now(); record.actions[index] = action;
    });
  }
  private uiError(action: CertificateUIAction, error: Error, operationError: string): void {
    const code = sdkCode(error); action.sdkCode = code;
    action.state = code === 801 || code === 29700004 ? 'unsupported' : code === 201 ? 'permission_denied' :
      code === 29700005 ? 'blocked' : action.kind === 'manager' && code === 29700002 ? 'cancelled' : 'unknown';
    action.error = error instanceof CertificateSetupError ? (error as CertificateSetupError).reason : operationError;
  }
  async exportFile(context: common.UIAbilityContext, request: CertificateSetupRequest, foreground: () => boolean): Promise<CertificateSetupRecord> {
    const action = await this.begin(request, 'export', foreground);
    if (!canIUse('SystemCapability.FileManagement.UserFileService')) {
      action.state = 'unsupported'; action.error = 'HARMONY_CERTIFICATE_FILE_PICKER_UNSUPPORTED';
      return this.finish(request, action);
    }
    let exportError = 'HARMONY_CERTIFICATE_EXPORT_FILE_DIALOG_UNCONFIRMED';
    try {
      const document = new picker.DocumentViewPicker(context);
      const uris = await document.save({ newFileNames: ['Vilox Capture CA.crt'] });
      if (uris.length === 0) { action.state = 'cancelled'; }
      else {
        if (uris.length !== 1 || !uris[0]) { fail('HARMONY_CERTIFICATE_EXPORT_URI_UNCONFIRMED'); }
        action.uri = uris[0]; action.stage = 'file_write';
        this.update(request, (record: CertificateSetupRecord): void => {
          const selected = record.actions.find((item: CertificateUIAction): boolean => item.actionId === action.actionId);
          if (!selected || selected.state !== 'dispatched') { throw new CertificateSetupError('HARMONY_CERTIFICATE_UI_OWNER_CHANGED'); }
          selected.uri = action.uri; selected.stage = 'file_write';
        });
        const body = pem(incomingDER(request));
        const bytes = utf8(body);
        exportError = 'HARMONY_CERTIFICATE_EXPORT_FILE_WRITE_UNCONFIRMED';
        const file = fs.openSync(action.uri, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
        try {
          let offset = 0;
          while (offset < bytes.length) {
            const count = fs.writeSync(file.fd, bytes.slice(offset).buffer);
            if (count <= 0) { fail('HARMONY_CERTIFICATE_EXPORT_SHORT_WRITE'); }
            offset += count;
          }
          exportError = 'HARMONY_CERTIFICATE_EXPORT_FILE_SYNC_UNCONFIRMED';
          fs.fsyncSync(file.fd);
          exportError = 'HARMONY_CERTIFICATE_EXPORT_READBACK_UNCONFIRMED';
          // Picker results are public URIs. Read through the same supported FD,
          // including one extra byte to reject a longer, nonmatching file.
          const actual = new Uint8Array(bytes.length + 1);
          let read = 0;
          while (read < actual.length) {
            const chunk = new Uint8Array(actual.length - read);
            if (fs.lseek(file.fd, read, fs.WhenceType.SEEK_SET) !== read) { fail('HARMONY_CERTIFICATE_EXPORT_READBACK_UNCONFIRMED'); }
            const count = fs.readSync(file.fd, chunk.buffer, { offset: 0, length: chunk.length });
            if (count === 0) { break; }
            actual.set(chunk.subarray(0, count), read);
            read += count;
          }
          if (read !== bytes.length || !sameBytes(actual.subarray(0, read), bytes)) { fail('HARMONY_CERTIFICATE_EXPORT_READBACK_UNCONFIRMED'); }
        } finally {
          try { fs.closeSync(file); }
          catch (error) { exportError = 'HARMONY_CERTIFICATE_EXPORT_FILE_CLOSE_UNCONFIRMED'; throw error as Error; }
        }
        action.state = 'saved'; action.fileSha256 = hashBytes(bytes);
      }
    } catch (error) { this.uiError(action, error as Error, exportError); }
    // Persistence errors are not UI errors and never trigger a second finish.
    return this.finish(request, action);
  }
  async openManager(context: common.UIAbilityContext, request: CertificateSetupRequest, foreground: () => boolean): Promise<CertificateSetupRecord> {
    // The direct CA dialog is documented for PC/2in1. Other device forms use
    // the system file-install page, with a separately settled exact export.
    const direct = deviceInfo.deviceType === '2in1';
    if (!direct) {
      let record = this.read(request.operationId);
      if (!record.actions.some((action: CertificateUIAction): boolean => action.kind === 'export' && action.state === 'saved')) {
        record = await this.exportFile(context, request, foreground);
        if (!record.actions.some((action: CertificateUIAction): boolean => action.kind === 'export' && action.state === 'saved')) {
          return record;
        }
      }
    }
    // begin rechecks foreground/current ownership after a file picker returns;
    // an unconfirmed or cancelled export never opens another system page.
    const action = await this.begin(request, 'manager', foreground);
    if (!canIUse('SystemCapability.Security.CertificateManagerDialog')) {
      action.state = 'unsupported'; action.error = 'HARMONY_CERTIFICATE_SYSTEM_MANAGER_UNSUPPORTED';
      return this.finish(request, action);
    }
    try {
      if (direct) {
        const uri = await certificateManagerDialog.openInstallCertificateDialog(context,
          certificateManagerDialog.CertificateType.CA_CERT, certificateManagerDialog.CertificateScope.CURRENT_USER, incomingDER(request));
        if (typeof uri !== 'string' || uri.length === 0) { fail('HARMONY_CERTIFICATE_INSTALL_URI_UNCONFIRMED'); }
        // The returned URI is not an independent read of the enabled root.
        action.uri = uri;
      } else {
        await certificateManagerDialog.openCertificateManagerDialog(context,
          certificateManagerDialog.CertificateDialogPageType.PAGE_INSTALL_CERTIFICATE);
      }
      action.state = 'opened';
    } catch (error) { this.uiError(action, error as Error, 'HARMONY_CERTIFICATE_SYSTEM_UI_UNCONFIRMED'); }
    return this.finish(request, action);
  }
}

// EntryAbility can read the actual store without an XCTest/UiTest process.
// No install/file/save/dialog action is triggered by a lifecycle callback.
export async function refreshCurrentCertificateSetup(files: string): Promise<void> {
  const setup = new CertificateSetup(files);
  const record = setup.current();
  if (record) { await setup.query(record.request); }
  AppStorage.setOrCreate('viloxCertificateRevision', util.generateRandomUUID(true));
}
