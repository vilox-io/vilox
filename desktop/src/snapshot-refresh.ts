export type SnapshotView = "full" | "live";

// These events change only facts returned by the live snapshot. All other
// events require the complete workspace view, including kinds added later.
export function snapshotViewForEvent(kind: unknown): SnapshotView {
  return kind === "device.control_changed" || kind === "device.presence_changed" ||
    kind === "discovery_candidate.updated" ? "live" : "full";
}

export interface SnapshotRefreshCoordinator {
  request: (view?: SnapshotView) => Promise<boolean>;
  invalidate: (view: SnapshotView) => void;
  dispose: () => void;
}

export function createSnapshotRefreshCoordinator<T>({ current, read, publish, failed }: {
  current: () => boolean;
  read: (view: SnapshotView) => Promise<T>;
  publish: (snapshot: T, view: SnapshotView) => boolean;
  failed: (error: unknown, view: SnapshotView) => Promise<void> | void;
}): SnapshotRefreshCoordinator {
  type Batch = { view: SnapshotView; ready: boolean; waiters: Array<(value: boolean) => void> };
  let pending: Batch | undefined;
  let running = false;
  let scheduled = false;
  let disposed = false;
  let eventTimer: ReturnType<typeof setTimeout> | undefined;
  const active = () => !disposed && current();
  function clearEventTimer() {
    clearTimeout(eventTimer);
    eventTimer = undefined;
  }
  function abandonPending() {
    clearEventTimer();
    const batch = pending;
    pending = undefined;
    for (const resolve of batch?.waiters ?? []) resolve(false);
  }
  async function drain() {
    if (running) return;
    running = true;
    try {
      while (pending?.ready && active()) {
        // Once a read starts, new callers belong to the next actual read.
        // An in-flight response cannot be assumed to include a later event.
        const batch = pending;
        pending = undefined;
        let published = false;
        try {
          const snapshot = await read(batch.view);
          if (active()) published = publish(snapshot, batch.view);
        } catch (error) {
          if (active()) {
            try { await failed(error, batch.view); }
            catch { /* A failed error renderer must not strand later refreshes. */ }
          }
        } finally {
          for (const resolve of batch.waiters) resolve(published && active());
        }
      }
    } finally {
      running = false;
      if (!active()) abandonPending();
    }
  }
  function scheduleDrain() {
    if (!running && !scheduled) {
      scheduled = true;
      queueMicrotask(() => { scheduled = false; void drain(); });
    }
  }
  function enqueue(view: SnapshotView, immediate: boolean, waiter?: (value: boolean) => void) {
    if (!active()) { waiter?.(false); return; }
    if (pending) {
      if (view === "full") pending.view = "full";
      pending.ready ||= immediate;
      if (waiter) pending.waiters.push(waiter);
    } else pending = { view, ready: immediate, waiters: waiter ? [waiter] : [] };
    if (pending?.ready) {
      // Startup and operation readbacks do not wait for an event window.
      // Their read also covers all invalidations that arrived before it began.
      clearEventTimer();
      scheduleDrain();
    } else if (eventTimer === undefined) {
      // Retain the existing bounded cross-turn SSE coalescing window. New
      // invalidations do not extend it or reuse an already in-flight result.
      eventTimer = setTimeout(() => {
        eventTimer = undefined;
        if (pending) pending.ready = true;
        scheduleDrain();
      }, 80);
    }
  }
  return {
    request: (view = "full") => new Promise<boolean>((resolve) => enqueue(view, true, resolve)),
    invalidate: (view) => enqueue(view, false),
    dispose() { disposed = true; abandonPending(); },
  };
}
