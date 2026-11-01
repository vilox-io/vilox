import type {NativeCollectRequest} from "./generated/protocol.js";
import type { Selector } from "./selector.js";
export type CollectAttribute = "text" | "id" | "label" | "placeholder" | "hint" | "class" | "package" | "role" | "checked" | "selected" | "enabled" | "editable";
export interface CollectField { selector?: Selector; attribute: CollectAttribute }
export interface CollectOptions<L> extends Pick<NativeCollectRequest,"app"> {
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
export class CollectError extends Error {
  constructor(readonly code: string, readonly partial: CollectResult, cause: unknown) { super(code, { cause }); this.name = "CollectError"; }
}
