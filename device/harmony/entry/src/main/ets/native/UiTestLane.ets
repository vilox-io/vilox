import systemDateTime from '@ohos.systemDateTime';

export class UiTestLaneTimeout extends Error {
  constructor() { super('official UiTest lane deadline elapsed'); }
}

export class UiTestLease {
  private active: boolean = true;
  private finish: () => void;
  constructor(finish: () => void) { this.finish = finish; }
  release(): void {
    if (!this.active) { return; }
    this.active = false;
    this.finish();
  }
}

class LaneWaiter {
  deadline?: number;
  resolve: (lease: UiTestLease) => void;
  reject: (error: UiTestLaneTimeout) => void;
  timer?: number;
  settled: boolean = false;
  constructor(deadline: number | undefined, resolve: (lease: UiTestLease) => void, reject: (error: UiTestLaneTimeout) => void) {
    this.deadline = deadline; this.resolve = resolve; this.reject = reject;
  }
}

// One coordinator per shared official UiTest session. Execution, reads and
// cleanup own the lane exclusively. Live preview may capture only when no
// operation holds or awaits the lane.
export class UiTestLane {
  private exclusive: boolean = false;
  private preview: boolean = false;
  private waiters: Array<LaneWaiter> = [];

  private now(): number {
    return systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false);
  }

  exclusiveHeld(): boolean { return this.exclusive; }

  acquire(deadline?: number): Promise<UiTestLease> {
    if (deadline !== undefined && this.now() >= deadline) {
      return Promise.reject(new UiTestLaneTimeout());
    }
    if (!this.exclusive && !this.preview && this.waiters.length === 0) {
      this.exclusive = true;
      return Promise.resolve(this.lease());
    }
    return new Promise<UiTestLease>((resolve: (lease: UiTestLease) => void, reject: (error: UiTestLaneTimeout) => void): void => {
      const waiter = new LaneWaiter(deadline, resolve, reject);
      if (deadline !== undefined) {
        const delay = Math.max(0, deadline - this.now());
        waiter.timer = setTimeout((): void => {
          if (waiter.settled) { return; }
          waiter.settled = true;
          const index = this.waiters.indexOf(waiter);
          if (index >= 0) { this.waiters.splice(index, 1); }
          reject(new UiTestLaneTimeout());
        }, delay);
      }
      this.waiters.push(waiter);
      this.dispatch();
    });
  }

  tryPreview(): UiTestLease | undefined {
    if (this.exclusive || this.preview || this.waiters.length > 0) { return undefined; }
    this.preview = true;
    return new UiTestLease((): void => {
      this.preview = false;
      this.dispatch();
    });
  }

  private dispatch(): void {
    if (this.exclusive || this.preview) { return; }
    while (this.waiters.length > 0) {
      const waiter = this.waiters.shift() as LaneWaiter;
      if (waiter.settled) { continue; }
      if (waiter.deadline !== undefined && this.now() >= waiter.deadline) {
        waiter.settled = true;
        if (waiter.timer !== undefined) { clearTimeout(waiter.timer); }
        waiter.reject(new UiTestLaneTimeout());
        continue;
      }
      waiter.settled = true;
      if (waiter.timer !== undefined) { clearTimeout(waiter.timer); }
      this.exclusive = true;
      waiter.resolve(this.lease());
      return;
    }
  }

  private lease(): UiTestLease {
    return new UiTestLease((): void => {
      this.exclusive = false;
      this.dispatch();
    });
  }
}
