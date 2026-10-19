import util from '@ohos.util';
import { JournalProof } from '../protocol/Generated';
export function journalChecksum(proof: JournalProof, hash: (text: string) => string): string {
  let wire = '';
  const field = (value: string): void => { wire += String(new util.TextEncoder().encodeInto(value).length) + ':' + value; };
  field('vilox-journal-v1'); field(proof.journalInstanceId); field(proof.providerInstance); field(proof.fenceEpoch); field(proof.fenceSeq);
  field(String(proof.complete)); field(String(proof.atomicFence)); field(String(proof.uniquePath)); field(String(proof.entries.length));
  const entries = proof.entries.slice().sort((a, b) => a.inputId < b.inputId ? -1 : a.inputId > b.inputId ? 1 : 0);
  for (const entry of entries) {
    field(entry.inputId); field(entry.payloadHash); field(entry.epoch); field(entry.providerInstance); field(entry.journalInstanceId || '');
    field(entry.seq || ''); field(entry.outcome); field(entry.source); field(entry.terminalBasis || '');
    field(String(entry.partial === true)); field(String(entry.activeContact === true)); field(entry.at);
  }
  return hash(wire);
}
