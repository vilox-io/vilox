import util from '@ohos.util';
import { JournalProof } from '../protocol/Generated';
import { nativeSDKCode } from './NativeReadError';

export enum JournalChecksumStage {
  WireFields = 'wire_fields',
  SortEntries = 'sort_entries',
  HashText = 'hash_text',
  Encode = 'encode',
  CreateMD = 'create_md',
  UpdateMD = 'update_md',
  DigestMD = 'digest_md',
  HexDigest = 'hex_digest'
}
export enum JournalWireField {
  Version = 'version',
  JournalInstance = 'journal_instance',
  ProviderInstance = 'provider_instance',
  FenceEpoch = 'fence_epoch',
  FenceSequence = 'fence_sequence',
  Complete = 'complete',
  AtomicFence = 'atomic_fence',
  UniquePath = 'unique_path',
  EntryCount = 'entry_count',
  InputID = 'entry_input_id',
  PayloadHash = 'entry_payload_hash',
  Epoch = 'entry_epoch',
  EntryProviderInstance = 'entry_provider_instance',
  EntryJournalInstance = 'entry_journal_instance',
  Sequence = 'entry_sequence',
  Outcome = 'entry_outcome',
  Source = 'entry_source',
  TerminalBasis = 'entry_terminal_basis',
  Partial = 'entry_partial',
  ActiveContact = 'entry_active_contact',
  At = 'entry_at'
}
export enum JournalWireStep {
  Read = 'read',
  CreateEncoder = 'create_encoder',
  Encode = 'encode',
  ReadLength = 'read_length',
  Append = 'append'
}
export enum JournalWireType {
  Unread = 'unread',
  Undefined = 'undefined',
  Null = 'null',
  String = 'string',
  Number = 'number',
  Boolean = 'boolean',
  Object = 'object',
  Function = 'function',
  Symbol = 'symbol',
  BigInt = 'bigint',
  Uint8Array = 'uint8array'
}
export interface JournalWireDiagnostic {
  field: JournalWireField;
  step: JournalWireStep;
  valueType: JournalWireType;
  encodedType: JournalWireType;
}
function wireType(value: Object): JournalWireType {
  if (value === null) { return JournalWireType.Null; }
  switch (typeof value) {
    case 'undefined': return JournalWireType.Undefined;
    case 'string': return JournalWireType.String;
    case 'number': return JournalWireType.Number;
    case 'boolean': return JournalWireType.Boolean;
    case 'function': return JournalWireType.Function;
    case 'symbol': return JournalWireType.Symbol;
    case 'bigint': return JournalWireType.BigInt;
    default: return value instanceof Uint8Array ? JournalWireType.Uint8Array : JournalWireType.Object;
  }
}
export class JournalChecksumFailure extends Error {
  readonly stage: JournalChecksumStage;
  readonly sdkCode?: number;
  readonly wire?: JournalWireDiagnostic;
  constructor(stage: JournalChecksumStage, cause: Object, wire?: JournalWireDiagnostic) {
    super('native journal checksum failed');
    this.stage = stage;
    this.sdkCode = nativeSDKCode(cause);
    this.wire = wire;
  }
}

export function journalChecksum(proof: JournalProof, hash: (text: string) => string): string {
  let stage: JournalChecksumStage = JournalChecksumStage.WireFields;
  let diagnostic: JournalWireDiagnostic | undefined;
  try {
    let wire = '';
    const field = (name: JournalWireField, read: () => string): void => {
      // The accessor runs only after its fixed tag is selected: a throwing
      // property read must not be attributed to the preceding field.
      diagnostic = { field: name, step: JournalWireStep.Read, valueType: JournalWireType.Unread, encodedType: JournalWireType.Unread };
      const value = read();
      diagnostic.valueType = wireType(value);
      if (typeof value !== 'string') { throw new Error('journal checksum string field unavailable'); }
      // Optional receipt fields are empty while an input is in flight. The
      // canonical UTF-8 frame for an empty string is exactly "0:"; it needs no
      // SDK allocation (encodeInto may return no array for empty input).
      if (value.length === 0) { wire += '0:'; return; }
      diagnostic.step = JournalWireStep.CreateEncoder;
      const encoder = new util.TextEncoder();
      diagnostic.step = JournalWireStep.Encode;
      const encoded = encoder.encodeInto(value);
      diagnostic.encodedType = wireType(encoded);
      diagnostic.step = JournalWireStep.ReadLength;
      if (!(encoded instanceof Uint8Array)) { throw new Error('journal checksum encoded bytes unavailable'); }
      const length = encoded.length;
      diagnostic.step = JournalWireStep.Append;
      wire += String(length) + ':' + value;
    };
    field(JournalWireField.Version, () => 'vilox-journal-v1');
    field(JournalWireField.JournalInstance, () => proof.journalInstanceId);
    field(JournalWireField.ProviderInstance, () => proof.providerInstance);
    field(JournalWireField.FenceEpoch, () => proof.fenceEpoch);
    field(JournalWireField.FenceSequence, () => proof.fenceSeq);
    field(JournalWireField.Complete, () => String(proof.complete));
    field(JournalWireField.AtomicFence, () => String(proof.atomicFence));
    field(JournalWireField.UniquePath, () => String(proof.uniquePath));
    field(JournalWireField.EntryCount, () => String(proof.entries.length));
    stage = JournalChecksumStage.SortEntries;
    diagnostic = undefined;
    const entries = proof.entries.slice().sort((a, b) => a.inputId < b.inputId ? -1 : a.inputId > b.inputId ? 1 : 0);
    stage = JournalChecksumStage.WireFields;
    for (const entry of entries) {
      field(JournalWireField.InputID, () => entry.inputId);
      field(JournalWireField.PayloadHash, () => entry.payloadHash);
      field(JournalWireField.Epoch, () => entry.epoch);
      field(JournalWireField.EntryProviderInstance, () => entry.providerInstance);
      field(JournalWireField.EntryJournalInstance, () => entry.journalInstanceId || '');
      field(JournalWireField.Sequence, () => entry.seq || '');
      field(JournalWireField.Outcome, () => entry.outcome);
      field(JournalWireField.Source, () => entry.source);
      field(JournalWireField.TerminalBasis, () => entry.terminalBasis || '');
      field(JournalWireField.Partial, () => String(entry.partial === true));
      field(JournalWireField.ActiveContact, () => String(entry.activeContact === true));
      field(JournalWireField.At, () => entry.at);
    }
    stage = JournalChecksumStage.HashText;
    diagnostic = undefined;
    return hash(wire);
  } catch (error) {
    if (error instanceof JournalChecksumFailure) { throw error; }
    throw new JournalChecksumFailure(stage, error, diagnostic);
  }
}
