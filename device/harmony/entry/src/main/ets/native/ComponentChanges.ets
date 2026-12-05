// UiTest has one-shot component subscriptions and no public unsubscribe API.
// Keep at most one pending subscription per kind for this SDK session. token()
// is a local wake counter, not a platform event sequence; a late callback only
// advances it and never completes an Act condition.
export class ComponentChanges {
  private pending: Array<boolean> = [false, false, false, false, false];
  private tokenValue: number = 0;
  private wake?: () => void;
  async arm(install: (kind: number) => Promise<void>): Promise<void> {
    for (let kind = 1; kind <= this.pending.length; kind++) {
      if (this.pending[kind - 1]) { continue; }
      this.pending[kind - 1] = true;
      try { await install(kind); }
      catch (error) { this.pending[kind - 1] = false; throw error as Error; }
    }
  }
  receive(kind: number): void {
    if (!Number.isInteger(kind) || kind < 1 || kind > this.pending.length || !this.pending[kind - 1]) { return; }
    this.pending[kind - 1] = false;
    this.tokenValue++;
    if (this.wake !== undefined) { this.wake(); }
  }
  token(): string { return String(this.tokenValue); }
  async wait(token: string, maximumMs: number): Promise<void> {
    if (token !== this.token() || maximumMs <= 0) { return; }
    let timer: number = -1;
    try {
      await new Promise<void>((resolve: () => void): void => {
        this.wake = resolve;
        timer = setTimeout(resolve, maximumMs);
      });
    } finally { clearTimeout(timer); this.wake = undefined; }
  }
}

// UiTest's frontend validates this integer through a signed-int conversion,
// even though its event expiry clock is wider. Use that representable maximum
// for the bounded one-shot listener, never as the action's wait deadline.
export const componentSubscriptionTimeout: number = 2147483647;
// These events do not cover every layout/foreground change. A timer merely
// schedules another fresh condition sample; silence cannot establish readiness.
export const freshConditionIntervalMs: number = 100;
