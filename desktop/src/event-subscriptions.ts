import type { EngineEvent } from "./bridge";

export interface NativeEventBridge {
  listen: (name: string, callback: (event: { payload: unknown }) => void) => Promise<() => void>;
  invoke: (command: string, args: Record<string, unknown>) => Promise<unknown>;
}

// Bind the current workspace before any import/listener awaits. Serialize native
// commands and scope both cleanup and delivery so an obsolete workspace cannot
// stop the current stream or deliver its offline notification to the new one.
export function createNativeEventSubscriptions(load: () => Promise<NativeEventBridge>) {
  let owner = "";
  let queue = Promise.resolve();
  function enqueue(action: () => Promise<unknown>): Promise<void> {
    const job = queue.then(action).then(() => {});
    queue = job.catch(() => {});
    return job;
  }
  return async function subscribe(
    workspaceId: string,
    after: string,
    onChange: (event: EngineEvent) => void,
    onOffline: () => void,
  ): Promise<() => void> {
    const subscriptionId = crypto.randomUUID();
    owner = subscriptionId;
    const bridge = await load();
    const listeners: Array<() => void> = [];
    let disposed = false;
    const current = () => !disposed && owner === subscriptionId;
    const cleanup = () => {
      if (disposed) return;
      disposed = true;
      if (owner === subscriptionId) owner = "";
      for (const unlisten of listeners) unlisten();
      void enqueue(() => bridge.invoke("events_stop", { subscriptionId })).catch(() => {});
    };
    try {
      if (!current()) return cleanup;
      listeners.push(await bridge.listen("vilox:offline", ({ payload }) => {
        if (current() && (payload as { subscriptionId?: string })?.subscriptionId === subscriptionId) onOffline();
      }));
      if (!current()) { cleanup(); return cleanup; }
      listeners.push(await bridge.listen("vilox:change", ({ payload }) => {
        const envelope = payload as { subscriptionId?: string; event: EngineEvent };
        if (current() && envelope?.subscriptionId === subscriptionId) onChange(envelope.event);
      }));
      if (!current()) { cleanup(); return cleanup; }
      await enqueue(async () => {
        if (current()) await bridge.invoke("events_start", { workspaceId, after, subscriptionId });
      });
      if (!current()) cleanup();
      return cleanup;
    } catch (error) {
      cleanup();
      throw error;
    }
  };
}
