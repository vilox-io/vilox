import type { Selector } from "./selector.js";
export type CollectAttribute = "text" | "id" | "label" | "placeholder" | "hint" | "class" | "package" | "role" | "checked" | "selected" | "enabled" | "editable";
export interface CollectField { selector?: Selector; attribute: CollectAttribute }
export interface CollectOptions<L> {
  container: L;
  /** Explicit visible boundary markers are required to prove the whole range. */
  start: L;
  end: L;
  fields: Record<string, CollectField>;
  stableKey: string;
  direction?: "up" | "down" | "left" | "right";
  maxPages?: number;
  maxItems?: number;
  timeoutMs?: number;
  artifactName?: string;
}
export type CollectValue = string | number | boolean;
export interface CollectedRow { key: string; values: Record<string, CollectValue>; observationIds: string[] }
export interface CollectResult {
  coverage: "complete" | "partial";
  reason: string;
  range: { startObserved: boolean; endObserved: boolean; direction: string };
  pages: number;
  rows: CollectedRow[];
  observationIds: string[];
}
export interface CollectPage {
  observationId: string;
  sequence: bigint;
  context: string;
  box: number[];
  start: boolean;
  end: boolean;
  rows: Array<{ key: string; values: Record<string, CollectValue> }>;
}
export interface CollectDriver {
  readPage: (signal: AbortSignal, remainingMs: number) => Promise<CollectPage>;
  swipe: (page: CollectPage, direction: "up" | "down" | "left" | "right") => Promise<unknown>;
  attach: (name: string, result: CollectResult) => Promise<unknown>;
  signal: AbortSignal;
}
export class CollectError extends Error {
  constructor(readonly code: string, readonly partial: CollectResult, cause: unknown) { super(code, { cause }); this.name = "CollectError"; }
}
function canonical(value: unknown): string {
  if (value && typeof value === "object" && !Array.isArray(value)) return JSON.stringify(Object.fromEntries(Object.entries(value).sort(([a], [b]) => a.localeCompare(b))));
  return JSON.stringify(value);
}
function readBounded<T>(signal: AbortSignal, read: () => Promise<T>): Promise<T> {
  return new Promise((resolve, reject) => {
    const aborted = () => { signal.removeEventListener("abort", aborted); reject(signal.reason); };
    if (signal.aborted) { aborted(); return; }
    signal.addEventListener("abort", aborted, { once: true });
    Promise.resolve().then(() => { if (signal.aborted) throw signal.reason; return read(); }).then(value => { signal.removeEventListener("abort", aborted); resolve(value); }, error => { signal.removeEventListener("abort", aborted); reject(error); });
  });
}
/** A bounded data walk, never a retry of a rejected/uncertain native gesture.
 * Stable keys prove identity; ordered overlap proves no interval was skipped.
 * treeComplete says nothing about the completeness of a virtualized list. */
export async function collectPages<L>(options: CollectOptions<L>, driver: CollectDriver): Promise<CollectResult> {
  const maxPages = options.maxPages ?? 20, maxItems = options.maxItems ?? 1000, timeoutMs = options.timeoutMs ?? 30000, direction = options.direction ?? "up";
  if (!options.container || !options.start || !options.end || !options.fields || typeof options.fields !== "object" || Array.isArray(options.fields) ||
      Object.keys(options.fields).length < 1 || Object.keys(options.fields).length > 32 || !Object.hasOwn(options.fields, options.stableKey) ||
      !Number.isInteger(maxPages) || maxPages < 1 || maxPages > 100 || !Number.isInteger(maxItems) || maxItems < 1 || maxItems > 10000 ||
      !Number.isInteger(timeoutMs) || timeoutMs < 1 || timeoutMs > 120000 || !["up", "down", "left", "right"].includes(direction))
    throw new Error("COLLECT_OPTIONS_INVALID");
  const attributes = new Set(["text", "id", "label", "placeholder", "hint", "class", "package", "role", "checked", "selected", "enabled", "editable"]);
  if (Object.entries(options.fields).some(([name, field]) => !name || !field || !attributes.has(field.attribute))) throw new Error("COLLECT_OPTIONS_INVALID");
  const equalKeys = (a: string[], b: string[]) => a.length === b.length && a.every((key, index) => key === b[index]);
  const result: CollectResult = { coverage: "partial", reason: "start_unconfirmed", range: { startObserved: false, endObserved: false, direction }, pages: 0, rows: [], observationIds: [] };
  const deadline = performance.now() + timeoutMs, budget = new AbortController();
  const abort = () => budget.abort(new Error("COLLECT_ABORTED"));
  driver.signal.addEventListener("abort", abort, { once: true });
  if (driver.signal.aborted) abort();
  const timer = setTimeout(() => budget.abort(new Error("COLLECT_TIMEOUT")), timeoutMs);
  let previous: CollectPage | undefined, context: string | undefined;
  const byKey = new Map<string, CollectedRow>();
  const finish = async (reason: string, complete = false): Promise<CollectResult> => {
    result.reason = reason; result.coverage = complete ? "complete" : "partial";
    if (options.artifactName) await driver.attach(options.artifactName, structuredClone(result));
    return result;
  };
  try {
    for (;;) {
      const remaining = Math.floor(deadline - performance.now());
      if (remaining < 1) return await finish("timeout");
      const page = await readBounded(budget.signal, () => driver.readPage(budget.signal, remaining));
      if (context !== undefined && page.context !== context) return await finish("context_changed");
      context ??= page.context;
      if (previous && (page.sequence <= previous.sequence || page.observationId === previous.observationId)) return await finish("capture_not_advanced");
      result.pages++; result.observationIds.push(page.observationId);
      const keys = page.rows.map(row => row.key);
      if (keys.some(key => typeof key !== "string" || !key) || new Set(keys).size !== keys.length) return await finish("stable_key_not_unique");
      for (const row of page.rows) {
        const old = byKey.get(row.key);
        if (old && canonical(old.values) !== canonical(row.values)) return await finish("stable_key_conflict");
      }
      const backward = direction === "down" || direction === "right";
      if (!previous) {
        result.range.startObserved = page.start;
        if (!page.start) return await finish("start_unconfirmed");
      } else {
        const before = previous.rows.map(row => row.key);
        let overlap = Math.min(before.length, keys.length);
        while (overlap > 0 && (backward ? !equalKeys(keys.slice(-overlap), before.slice(0, overlap)) : !equalKeys(before.slice(-overlap), keys.slice(0, overlap)))) overlap--;
        if (overlap === 0) return await finish("ordered_overlap_unconfirmed");
        const added = backward ? keys.slice(0, -overlap) : keys.slice(overlap);
        if (added.some(key => byKey.has(key))) return await finish("order_conflict");
        if (!added.length && !page.end) return await finish("no_progress");
      }
      const added: CollectedRow[] = [];
      for (const row of page.rows) {
        const old = byKey.get(row.key);
        if (old) { old.observationIds.push(page.observationId); continue; }
        if (byKey.size >= maxItems) { if (backward) result.rows.unshift(...added); else result.rows.push(...added); return await finish("max_items"); }
        const stored = { key: row.key, values: { ...row.values }, observationIds: [page.observationId] };
        byKey.set(row.key, stored); added.push(stored);
      }
      if (backward) result.rows.unshift(...added); else result.rows.push(...added);
      result.range.endObserved = page.end;
      if (page.end) return await finish("boundaries_and_overlap_confirmed", true);
      if (result.pages >= maxPages) return await finish("max_pages");
      if (budget.signal.aborted || performance.now() >= deadline) return await finish("timeout");
      // No bounded race around mutation: await its actual settlement. An
      // unknown/rejected input is thrown once with partial data, never replayed.
      await driver.swipe(page, direction);
      previous = page;
    }
  } catch (error) {
    const code = error && typeof error === "object" && "code" in error && typeof error.code === "string" ? error.code : error instanceof Error ? error.message : "COLLECT_FAILED";
    if (["COLLECT_TIMEOUT", "ACTIONABILITY_TIMEOUT"].includes(code)) return await finish("timeout");
    result.reason = code === "COLLECT_ABORTED" || code === "ACTIONABILITY_ABORTED" ? "aborted" : "interrupted";
    throw new CollectError(/^[A-Z][A-Z0-9_]{1,79}$/.test(code) ? code : "COLLECT_FAILED", structuredClone(result), error);
  } finally { clearTimeout(timer); driver.signal.removeEventListener("abort", abort); }
}
