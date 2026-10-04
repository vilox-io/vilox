/** Monotonic whole-case deadline. Expired asynchronous results cannot dispatch later steps. */
export class CaseTimeoutError extends Error {
  constructor() { super('Case deadline exceeded; unfinished work is not a passed or failed assertion'); this.name = 'CaseTimeoutError'; }
}
export class CaseCancelledError extends Error {
  constructor(message = 'Case cancelled; no new business work is admitted') { super(message); this.name = 'CaseCancelledError'; }
}
export class CaseBudget {
  private readonly deadline: number;
  private readonly controller = new AbortController();
  constructor(timeoutMs: number, signal?: AbortSignal) {
    if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 1) throw Error('An explicit positive case budget is required');
    this.deadline = performance.now() + timeoutMs;
    if (signal) {
      const cancel = () => this.cancel(new CaseCancelledError(String(signal.reason ?? 'Case cancelled')));
      if (signal.aborted) cancel(); else signal.addEventListener('abort', cancel, { once: true, signal: this.controller.signal });
    }
  }
  get signal() { return this.controller.signal; }
  get deadlineAt() { return this.deadline; }
  cancel(reason: Error = new CaseCancelledError()) { if (!this.signal.aborted) this.controller.abort(reason); }
  remaining(maximum: number, minimum = 1) {
    const remaining = Math.floor(this.deadline - performance.now());
    if (this.signal.aborted) throw this.signal.reason instanceof Error ? this.signal.reason : new CaseCancelledError();
    if (remaining < minimum) { this.cancel(new CaseTimeoutError()); throw new CaseTimeoutError(); }
    return Math.min(maximum, remaining);
  }
  async run<T>(body: () => Promise<T>): Promise<T> {
    const remaining = this.remaining(Infinity);
    let timer: ReturnType<typeof setTimeout> | undefined;
    let onAbort: (() => void) | undefined;
    try {
      const result = await Promise.race([
        Promise.resolve().then(() => { this.remaining(Infinity); return body(); }),
        new Promise<never>((_, reject) => {
          onAbort = () => reject(this.signal.reason);
          this.signal.addEventListener('abort', onAbort, { once: true });
          timer = setTimeout(() => this.cancel(new CaseTimeoutError()), remaining);
        }),
      ]);
      this.remaining(Infinity);
      return result;
    } finally { if (timer) clearTimeout(timer); if (onAbort) this.signal.removeEventListener('abort', onAbort); }
  }
}
