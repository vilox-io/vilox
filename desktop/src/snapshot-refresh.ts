export const STUDIO_COLLECTIONS = ["runs", "drafts", "versions", "sessions"] as const;
export type StudioCollection = typeof STUDIO_COLLECTIONS[number];
export type SnapshotJob = { kind: "snapshot"; collections: StudioCollection[] } |
  { kind: "page"; collection: StudioCollection; cursor: string };

// Other events still check the small revision vector. The server reads bodies
// only for collections that actually changed, including unknown future events.
export function snapshotCollectionsForEvent(kind: unknown): StudioCollection[] {
  return kind === "device.control_changed" || kind === "device.presence_changed" ||
    kind === "discovery_candidate.updated" ? [] : [...STUDIO_COLLECTIONS];
}
export interface SnapshotRefreshCoordinator {
  request: (collections?: StudioCollection[]) => Promise<boolean>;
  invalidate: (collections: StudioCollection[]) => void;
  page: (collection: StudioCollection, cursor: string) => Promise<boolean>;
  dispose: () => void;
}
export function createSnapshotRefreshCoordinator<T>({ current, read, publish, failed }: {
  current: () => boolean;
  read: (job: SnapshotJob) => Promise<T>;
  publish: (snapshot: T, job: SnapshotJob) => boolean;
  failed: (error: unknown, job: SnapshotJob) => Promise<void> | void;
}): SnapshotRefreshCoordinator {
  type Waiter = (value: boolean) => void;
  type Batch = { collections: Set<StudioCollection>; ready: boolean; waiters: Waiter[] };
  let pending: Batch | undefined, running = false, scheduled = false, disposed = false;
  const pages = new Map<StudioCollection, { cursor: string; waiters: Waiter[] }>();
  let previousKind: SnapshotJob["kind"] | undefined;
  let inFlightPage: { collection: StudioCollection; cursor: string; waiters: Waiter[] } | undefined;
  let eventTimer: ReturnType<typeof setTimeout> | undefined;
  const active = () => !disposed && current();
  function clearEventTimer() { clearTimeout(eventTimer); eventTimer = undefined; }
  function abandonPending() {
    clearEventTimer(); const batch = pending; pending = undefined;
    for (const resolve of batch?.waiters ?? []) resolve(false);
    for (const page of pages.values()) for (const resolve of page.waiters) resolve(false);
    pages.clear();
  }
  async function drain() {
    if (running) return;
    running = true;
    try {
      while (active()) {
        let job: SnapshotJob, waiters: Waiter[];
        // Alternate ready snapshot/page work; an endless SSE stream cannot
        // starve an explicit page request, even while another debounce is pending.
        if (pages.size && (!pending?.ready || previousKind === "snapshot")) {
          const [collection, page] = pages.entries().next().value!; pages.delete(collection);
          job = { kind: "page", collection, cursor: page.cursor }; waiters = page.waiters;
          inFlightPage = { collection, cursor: page.cursor, waiters };
        } else if (pending?.ready) {
          const batch = pending; pending = undefined;
          job = { kind: "snapshot", collections: [...batch.collections] }; waiters = batch.waiters;
        } else break;
        previousKind = job.kind;
        let published = false;
        try {
          const value = await read(job);
          // Serial publication checks the actual collection revision/cursor;
          // an event alone does not prove that any history collection changed.
          if (active()) published = publish(value, job);
        } catch (error) {
          if (active()) { try { await failed(error, job); } catch { /* Keep later explicit readbacks reachable. */ } }
        } finally { for (const resolve of waiters) resolve(published && active()); inFlightPage = undefined; }
      }
    } finally { running = false; if (!active()) abandonPending(); }
  }
  function scheduleDrain() {
    if (!running && !scheduled) { scheduled = true; queueMicrotask(() => { scheduled = false; void drain(); }); }
  }
  function enqueue(collections: StudioCollection[], immediate: boolean, waiter?: Waiter) {
    if (!active()) { waiter?.(false); return; }
    pending ??= { collections: new Set(), ready: false, waiters: [] };
    for (const collection of collections) pending.collections.add(collection);
    pending.ready ||= immediate;
    if (waiter) pending.waiters.push(waiter);
    if (pending.ready) { clearEventTimer(); scheduleDrain(); }
    else if (eventTimer === undefined) eventTimer = setTimeout(() => {
      eventTimer = undefined; if (pending) pending.ready = true; scheduleDrain();
    }, 80);
  }
  return {
    request: (collections = [...STUDIO_COLLECTIONS]) => new Promise(resolve => enqueue(collections, true, resolve)),
    invalidate: collections => enqueue(collections, false),
    page: (collection, cursor) => new Promise(resolve => {
      if (!active()) { resolve(false); return; }
      if (inFlightPage?.collection === collection && inFlightPage.cursor === cursor) { inFlightPage.waiters.push(resolve); return; }
      const queued = pages.get(collection);
      if (queued && queued.cursor !== cursor) { resolve(false); return; }
      if (queued) queued.waiters.push(resolve); else pages.set(collection, { cursor, waiters: [resolve] });
      if (pending) { pending.ready = true; clearEventTimer(); }
      scheduleDrain();
    }),
    dispose() { disposed = true; abandonPending(); },
  };
}
