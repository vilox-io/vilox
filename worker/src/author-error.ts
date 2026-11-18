import type { AuthorFailure } from "./generated/protocol.js";
export type AuthorPhase = "collect" | "registration" | "attempt";
export function errorDiagnostics(error: unknown): Pick<AuthorFailure, "message" | "stack" | "causeCode" | "diagnosticsTruncated"> {
  const message = error instanceof Error ? error.message : String(error);
  const stack = error instanceof Error ? error.stack : undefined;
  const cause = error instanceof Error ? error.cause : undefined;
  const causeCode = cause && typeof cause === "object" && "code" in cause && typeof cause.code === "string" ? cause.code : undefined;
  const diagnosticsTruncated = message.length > 4000 || (stack?.length ?? 0) > 16000 || (causeCode?.length ?? 0) > 80;
  return { message: message.slice(0, 4000), ...(stack ? { stack: stack.slice(0, 16000) } : {}),
    ...(causeCode ? { causeCode: causeCode.slice(0, 80) } : {}), ...(diagnosticsTruncated ? { diagnosticsTruncated: true } : {}) };
}
export class AuthorRuntimeError extends Error {
  readonly diagnostics: ReturnType<typeof errorDiagnostics>;
  constructor(readonly phase: AuthorPhase, readonly code: string, cause: unknown) {
    super(cause instanceof Error ? cause.message : String(cause), { cause });
    this.diagnostics = errorDiagnostics(cause);
  }
}
// Internal file/process failures must cross authored compilation unchanged.
export class WorkerInfrastructureError extends Error {
  constructor(readonly original: unknown) { super("WORKER_FAILED", { cause: original }); }
}
export async function workerIO<T>(action: () => Promise<T>): Promise<T> {
  try { return await action(); } catch (error) { throw new WorkerInfrastructureError(error); }
}
export function authorErrorEnvelope(error: AuthorRuntimeError) {
  return { error: error.code, authorError: { phase: error.phase, code: error.code, ...error.diagnostics } };
}

export class DefinitionMismatchError extends Error {
  constructor(message = "DEFINITION_MISMATCH") { super(message); }
}

export class CollectionValidationError extends Error {
  constructor(readonly code: string, detail?: string) { super(detail === undefined ? code : `${code}: ${detail}`); }
}
