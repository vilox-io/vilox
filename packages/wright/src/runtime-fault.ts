import type { ExecutionDiagnostic } from './contract.js';

/** Internal classifications, never inferred from an author's Error.name. */
export class ExecutionFault extends Error {
  constructor(readonly classification: Exclude<ExecutionDiagnostic['classification'], 'unscoped_assertion'>, message: string) {
    super(message); this.name = 'ExecutionFault';
  }
}
