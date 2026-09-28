/** Monotonic whole-case deadline. Expired asynchronous results cannot dispatch later steps. */
export class CaseTimeoutError extends Error {
  constructor() { super('Case deadline exceeded; unfinished work is not a passed or failed assertion'); this.name = 'CaseTimeoutError'; }
}
export class CaseBudget {
  private readonly deadline: number;
  private readonly controller = new AbortController();
  constructor(timeoutMs: number) { this.deadline = performance.now() + timeoutMs; }
  get signal() { return this.controller.signal; }
  remaining(maximum: number, minimum = 1) {
    const remaining = Math.floor(this.deadline - performance.now());
    if (this.signal.aborted || remaining < minimum) { this.controller.abort(); throw new CaseTimeoutError(); }
    return Math.min(maximum, remaining);
  }
  async run<T>(body: () => Promise<T>): Promise<T> {
    const remaining = this.remaining(Infinity);
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const result = await Promise.race([
        Promise.resolve().then(() => { this.remaining(Infinity); return body(); }),
        new Promise<never>((_, reject) => { timer = setTimeout(() => { this.controller.abort(); reject(new CaseTimeoutError()); }, remaining); }),
      ]);
      this.remaining(Infinity);
      return result;
    } finally { if (timer) clearTimeout(timer); }
  }
}
