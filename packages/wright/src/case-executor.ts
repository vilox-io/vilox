import type { ArtifactRef, CaseBundle } from './contract.js';
import { CaseContext, type CaseContextOptions, type CaseBody, type CaseExecutionResult } from './case-context.js';
import { bytesHash } from './identity.js';
import { ExecutionFault } from './runtime-fault.js';

/** The host supplies verified bundle loading/compilation. This is not a callback
 * that chooses a test, evaluates a strategy or substitutes another export. Loading
 * must not execute test work. Sandbox/module resolution belong to Runner (batch03).
 */
export interface BodyModulePort {
  load(input: { bundle: CaseBundle; file: string; artifact: ArtifactRef }, signal: AbortSignal): Promise<{ bytes: Uint8Array; exports: Readonly<Record<string, unknown>> }>;
}
export interface CaseExecutorOptions extends CaseContextOptions { bodyModule: BodyModulePort }
export class CaseExecutor {
  /** Resolve the actual frozen named export once, then use the same CaseContext,
   * source-order body, budget, ledger, Device session and finalization pipeline. */
  static async execute(options: CaseExecutorOptions): Promise<CaseExecutionResult> {
    const context = new CaseContext(options);
    return context.execute(async author => {
      if (!options.bodyModule?.load) throw new ExecutionFault('unsupported', 'A real bundle body module port is required');
      const bundle = context.bundle, binding = bundle.manifest.body;
      const file = bundle.files.find(f => f.path === binding.file && f.role === 'body')!;
      const loaded = await options.bodyModule.load({ bundle, file: binding.file, artifact: file.artifact }, author.signal);
      context.budget.remaining(Infinity);
      if (loaded.bytes.byteLength !== file.artifact.size || bytesHash(loaded.bytes) !== file.artifact.hash) throw new ExecutionFault('contract', 'Body bytes differ from the frozen bundle artifact');
      const body = loaded.exports[binding.exportName];
      if (typeof body !== 'function' || Object.prototype.toString.call(body) !== '[object AsyncFunction]') throw new ExecutionFault('contract', `Frozen body export must be an async function: ${binding.exportName}`);
      await (body as CaseBody)(author);
    });
  }
}
