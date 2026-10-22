import type { Observation, UINode } from "./generated/protocol.js";

export type ActionabilityObservation = Pick<Observation,
  "obsId" | "captureSeq" | "deviceId" | "appContext" | "epoch" |
  "providerInstance" | "studioInstanceId" | "inputStateHash" | "privacyFingerprint" | "origin" | "afterSettled" | "viewport" | "treeStructure">;
export type ActionabilityTarget = Pick<UINode,
  "nodeId" | "bounds" | "enabled" | "visible" | "sensitive"> & Partial<Pick<UINode,
  "id" | "text" | "label" | "placeholder" | "hint" | "selected" | "editable" | "scrollable" | "role" | "class" | "package" | "clickable" | "checked" | "focused" | "inputProtection">>;

export interface ActionabilityOptions<O extends ActionabilityObservation> {
  /** This callback reads only. Its completion never grants permission to send an input. */
  observe: (signal: AbortSignal) => Promise<O>;
  /** Only an Engine-confirmed changing capture may resume this read wait. */
  isCaptureChanged?: (error: unknown) => boolean;
  /** Fixed, ordered slots from this observation; missing targets use undefined. Ambiguity throws. */
  resolve: (observation: O) => readonly (ActionabilityTarget | undefined)[] | Promise<readonly (ActionabilityTarget | undefined)[]>;
  targetCount: number;
  signal: AbortSignal;
  timeoutMs?: number;
  intervalMs?: number;
}

/** Internal read preparation shared by element actions and scroll surfaces.
 * A signature describes only facts obtained from this actual capture. */
export interface StableObservationOptions<O extends ActionabilityObservation> {
  observe: (signal: AbortSignal) => Promise<O>;
  isCaptureChanged?: (error: unknown) => boolean;
  signature: (observation: O, viewport: number[]) => string | undefined | Promise<string | undefined>;
  signal: AbortSignal;
  timeoutMs?: number;
  intervalMs?: number;
}

export class ActionabilityError extends Error {
  constructor(readonly code: string) {
    super(code);
    this.name = code === "ACTIONABILITY_ABORTED" ? "AbortError" : "ActionabilityError";
  }
}
const failure = (code: string) => new ActionabilityError(code);
const identityFields = ["treeStructure", "deviceId", "appContext", "epoch", "providerInstance", "studioInstanceId", "inputStateHash", "privacyFingerprint"] as const;
const targetFields = ["id", "text", "label", "placeholder", "hint", "selected", "editable", "scrollable", "role", "class", "package", "sensitive", "enabled", "clickable", "visible", "checked", "focused", "inputProtection"] as const;

function sequence(value: unknown): bigint {
  if (typeof value !== "string" || !/^[1-9][0-9]{0,19}$/.test(value)) throw failure("ACTIONABILITY_OBSERVATION_INVALID");
  const result = BigInt(value);
  if (result > 18446744073709551615n) throw failure("ACTIONABILITY_OBSERVATION_INVALID");
  return result;
}
function canonical(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(canonical);
  if (value && typeof value === "object") return Object.fromEntries(Object.entries(value).sort(([a], [b]) => a.localeCompare(b)).map(([key, child]) => [key, canonical(child)]));
  return value;
}
function observationIdentity(observation: ActionabilityObservation): { key: string; size: number[]; seq: bigint } {
  if (!observation || typeof observation.obsId !== "string" || !observation.obsId || typeof observation.afterSettled !== "boolean" ||
      identityFields.some(field => typeof observation[field] !== "string" || !observation[field]) ||
      !["hierarchical", "flat"].includes(observation.treeStructure) ||
      typeof observation.origin?.holdId !== "string" || !observation.origin.holdId ||
      typeof observation.origin.connectionHash !== "string" || !/^[a-f0-9]{64}$/.test(observation.origin.connectionHash))
    throw failure("ACTIONABILITY_OBSERVATION_INVALID");
  const size = observation.viewport?.physicalSize;
  if (!Array.isArray(size) || size.length !== 2 || size.some(value => typeof value !== "number" || !Number.isFinite(value) || value <= 0))
    throw failure("ACTIONABILITY_OBSERVATION_INVALID");
  return { key: JSON.stringify([identityFields.map(field => observation[field]), observation.origin.holdId, observation.origin.connectionHash, canonical(observation.viewport)]), size, seq: sequence(observation.captureSeq) };
}
async function targetSignature<O extends ActionabilityObservation>(options: ActionabilityOptions<O>, observation: O, size: number[]): Promise<string | undefined> {
  const targets = await options.resolve(observation);
  if (!Array.isArray(targets) || targets.length !== options.targetCount) throw failure("ACTIONABILITY_RESOLUTION_INVALID");
  const states: unknown[] = [];
  let ready = true;
  for (const target of targets) {
    if (!target) { ready = false; states.push(null); continue; }
    const bounds = target.bounds;
    if (typeof target.nodeId !== "string" || !target.nodeId || typeof target.enabled !== "boolean" || typeof target.sensitive !== "boolean" ||
        !Array.isArray(bounds) || bounds.length !== 4 || bounds.some(value => typeof value !== "number" || !Number.isFinite(value)) ||
        bounds[0] < 0 || bounds[1] < 0 || bounds[2] < bounds[0] || bounds[3] < bounds[1] || bounds[2] > size[0] || bounds[3] > size[1])
      throw failure("ACTIONABILITY_TARGET_INVALID");
    if (target.visible !== true || !target.enabled || bounds[2] <= bounds[0] || bounds[3] <= bounds[1]) ready = false;
    // nodeId belongs to one native capture. Compare target facts, then return
    // the last capture's actual nodeId for native-owned final validation.
    states.push([targetFields.map(field => target[field]), [...bounds]]);
  }
  return ready ? JSON.stringify(states) : undefined;
}

function abortReason(signal: AbortSignal): Error {
  return signal.reason instanceof ActionabilityError ? signal.reason : failure("ACTIONABILITY_ABORTED");
}
function readWithinBudget<T>(signal: AbortSignal, read: () => Promise<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) { reject(abortReason(signal)); return; }
    const aborted = () => { signal.removeEventListener("abort", aborted); reject(abortReason(signal)); };
    signal.addEventListener("abort", aborted, { once: true });
    Promise.resolve().then(() => {
      if (signal.aborted) throw abortReason(signal);
      return read();
    }).then(value => { signal.removeEventListener("abort", aborted); resolve(value); }, error => { signal.removeEventListener("abort", aborted); reject(error); });
  });
}
function pause(signal: AbortSignal, milliseconds: number): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) { reject(abortReason(signal)); return; }
    const aborted = () => { clearTimeout(timer); signal.removeEventListener("abort", aborted); reject(abortReason(signal)); };
    const timer = setTimeout(() => { signal.removeEventListener("abort", aborted); resolve(); }, milliseconds);
    signal.addEventListener("abort", aborted, { once: true });
  });
}

/** Two distinct captures agree on all selected targets. This is read-only
 * preparation, not native settlement, an input retry, or a new control lane.
 * A callback ignoring cancellation may remain in the caller's inflight drain;
 * this function never issues another read or an input after cancellation. */
export async function waitForActionability<O extends ActionabilityObservation>(options: ActionabilityOptions<O>): Promise<O> {
  if (!Number.isInteger(options.targetCount) || options.targetCount < 1 || options.targetCount > 8 || typeof options.resolve !== "function")
    throw failure("ACTIONABILITY_OPTIONS_INVALID");
  return waitForStableObservation({ ...options, signature: (observation, size) => targetSignature(options, observation, size) });
}

export async function waitForStableObservation<O extends ActionabilityObservation>(options: StableObservationOptions<O>): Promise<O> {
  const timeoutMs = options.timeoutMs ?? 10000, intervalMs = options.intervalMs ?? 100;
  if (!Number.isInteger(timeoutMs) || timeoutMs < 1 || timeoutMs > 120000 || !Number.isInteger(intervalMs) || intervalMs < 16 || intervalMs > 1000 ||
      typeof options.observe !== "function" || typeof options.signature !== "function" || !options.signal || typeof options.signal.addEventListener !== "function" || typeof options.signal.removeEventListener !== "function")
    throw failure("ACTIONABILITY_OPTIONS_INVALID");
  if (options.signal.aborted) throw failure("ACTIONABILITY_ABORTED");
  const deadline = performance.now() + timeoutMs, budget = new AbortController();
  const aborted = () => budget.abort(failure("ACTIONABILITY_ABORTED"));
  options.signal.addEventListener("abort", aborted, { once: true });
  const timer = setTimeout(() => budget.abort(failure("ACTIONABILITY_TIMEOUT")), timeoutMs);
  let origin: string | undefined, lastSequence: bigint | undefined, lastSignature: string | undefined, candidate: string | undefined;
  let lastSettled = false;
  const observations = new Map<string, bigint>();
  const checkBudget = () => {
    if (budget.signal.aborted) throw abortReason(budget.signal);
    if (performance.now() >= deadline) throw failure("ACTIONABILITY_TIMEOUT");
  };
  try {
    for (;;) {
      checkBudget();
      let observation: O;
      try {
        observation = await readWithinBudget(budget.signal, () => { checkBudget(); return options.observe(budget.signal); });
      } catch (error) {
        checkBudget();
        if (!options.isCaptureChanged?.(error)) throw error;
        // A discarded capture proves no target facts. Require two new stable
        // captures after it, under the same identity and original deadline.
        candidate = undefined;
        await pause(budget.signal, intervalMs);
        continue;
      }
      checkBudget();
      const identity = observationIdentity(observation);
      if (origin !== undefined && identity.key !== origin) throw failure("ACTIONABILITY_IDENTITY_CHANGED");
      if (origin === undefined && observation.afterSettled) origin = identity.key;
      if (origin !== undefined) {
        const signature = observation.afterSettled ? await readWithinBudget(budget.signal, async () => options.signature(observation, identity.size)) : undefined;
        checkBudget();
        const seen = observations.get(observation.obsId);
        if (seen !== undefined && seen !== identity.seq) throw failure("ACTIONABILITY_CAPTURE_CONFLICT");
        if (lastSequence !== undefined && identity.seq < lastSequence) throw failure("ACTIONABILITY_CAPTURE_REGRESSED");
        observations.set(observation.obsId, identity.seq);
        if (lastSequence !== undefined && identity.seq === lastSequence) {
          if (observation.afterSettled && lastSettled && signature !== lastSignature) throw failure("ACTIONABILITY_CAPTURE_CONFLICT");
          if (!observation.afterSettled) candidate = undefined;
        } else {
          lastSequence = identity.seq;
          lastSignature = signature;
          if (observation.afterSettled && signature !== undefined && signature === candidate) { checkBudget(); return observation; }
          candidate = observation.afterSettled ? signature : undefined;
        }
        lastSettled = observation.afterSettled;
      }
      checkBudget();
      // The deadline timer interrupts this cadence. Shortening the last pause
      // to the remaining budget would create an extra near-deadline sample.
      await pause(budget.signal, intervalMs);
    }
  } finally {
    clearTimeout(timer);
    options.signal.removeEventListener("abort", aborted);
  }
}
