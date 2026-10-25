import { Ajv2020 } from "ajv/dist/2020.js";
import { createHash } from "node:crypto";
import schema from "./generated/schema.json" with { type: "json" };
import type { AttemptResolveParams, AttemptResolveResult, Selector, TextMatch } from "./generated/protocol.js";
export type { Selector, TextMatch } from "./generated/protocol.js";

// The canonical schema validates AST shape only. RE2 compilation and all native
// matching stay in Engine; in particular no author pattern is run by JavaScript.
const selectorShape = new Ajv2020({ strict: false, validateFormats: false }).compile({
  $defs: schema.$defs,
  $ref: "#/$defs/Selector",
});
export function validateSelectorShape(value: unknown): asserts value is Selector {
  if (!selectorShape(value)) throw new SelectorError("FLOW_SELECTOR_SHAPE_INVALID");
}
export interface FlowSelectorSource {
  source: string;
  sourceHash: string;
  selectors: Selector[];
  assetPaths: string[];
}
const collectedFlows = new WeakMap<object, Map<string, FlowSelectorSource>>();
/** This private SDK ledger is populated only after a whole Flow parses. It is
 * compiler output from this collection, not project config or author metadata. */
export function recordFlowSelectors(owner: object, source: string, selectors: readonly Selector[]): void {
  let sources = collectedFlows.get(owner);
  if (!sources) collectedFlows.set(owner, sources = new Map());
  const sourceHash = createHash("sha256").update(source).digest("hex");
  sources.set(sourceHash, { source, sourceHash, selectors: structuredClone([...selectors]), assetPaths: sources.get(sourceHash)?.assetPaths ?? [] });
}
export function bindFlowAsset(owner: object, path: string, source: string): void {
  const sourceHash = createHash("sha256").update(source).digest("hex");
  const parsed = collectedFlows.get(owner)?.get(sourceHash);
  if (!parsed || parsed.source !== source) throw new SelectorError("FLOW_SELECTOR_DECLARATION_INVALID");
  if (!parsed.assetPaths.includes(path)) parsed.assetPaths.push(path);
}
export function flowSelectorSources(owner: object): FlowSelectorSource[] {
  return structuredClone([...(collectedFlows.get(owner)?.values() ?? [])]);
}

/** Native matching belongs to Engine; these functions only construct its AST. */
export function immutableSelector(selector: Selector): Selector {
  const copy = structuredClone(selector);
  const freeze = (value: unknown): void => {
    if (!value || typeof value !== "object") return;
    for (const item of Object.values(value)) freeze(item);
    Object.freeze(value);
  };
  freeze(copy);
  return copy;
}
export function textMatch(value: string | RegExp, options: { exact?: boolean } = {}): TextMatch {
  if (typeof value === "string") return options.exact === false ? { mode: "contains", value } : value;
  if (!(value instanceof RegExp) || /[^ims]/.test(value.flags)) throw new SelectorError("SELECTOR_REGEX_FLAGS_UNSUPPORTED");
  return { mode: "regex", pattern: value.source, ...(value.flags ? { flags: value.flags } : {}) };
}
export function descendant(ancestor: Selector, locator: Selector): Selector {
  return { kind: "descendant", ancestor, locator };
}
export class SelectorError extends Error {
  constructor(readonly code: string, readonly unavailableReasons: readonly string[] = []) {
    super(code);
    this.name = "SelectorError";
  }
}
export type CaptureNode = Record<string, unknown> & { children?: CaptureNode[] };
export interface SelectorCapture {
  obsId: string;
  treeStructure: "hierarchical" | "flat";
  tree?: CaptureNode[];
}
export type Resolve = (params: AttemptResolveParams) => Promise<AttemptResolveResult>;

/** Identity lookup only: never interpret an author selector in JavaScript. */
export function capturePaths(capture: SelectorCapture): Map<string, CaptureNode[]> {
  if (capture.treeStructure !== "hierarchical" && capture.treeStructure !== "flat") throw new SelectorError("NATIVE_TREE_STRUCTURE_INVALID");
  if (!Array.isArray(capture.tree)) throw new SelectorError("SELECTOR_CAPTURE_INVALID");
  const paths = new Map<string, CaptureNode[]>();
  const visit = (nodes: CaptureNode[], ancestors: CaptureNode[], depth: number): void => {
    if (depth > 64 || !Array.isArray(nodes)) throw new SelectorError("SELECTOR_CAPTURE_INVALID");
    for (const node of nodes) {
      if (!node || typeof node !== "object" || typeof node.nodeId !== "string" || !node.nodeId || paths.has(node.nodeId) || paths.size >= 10000 ||
          (node.children !== undefined && !Array.isArray(node.children)) || (capture.treeStructure === "flat" && node.children?.length))
        throw new SelectorError("SELECTOR_CAPTURE_INVALID");
      const path = [...ancestors, node];
      paths.set(node.nodeId, path);
      visit(node.children ?? [], path, depth + 1);
    }
  };
  visit(capture.tree, [], 0);
  return paths;
}

/** Batches stay bound to this one capture. Engine checks CurrentObservation
 * before/after each batch; a later failure invalidates the whole read. */
export async function resolveNodes(resolve: Resolve, capture: SelectorCapture, selectors: readonly Selector[], signal?: AbortSignal): Promise<CaptureNode[][]> {
  if (!capture.obsId) throw new SelectorError("LOCATOR_OBSERVATION_IDENTITY_REQUIRED");
  const paths = capturePaths(capture), output: CaptureNode[][] = [];
  for (let offset = 0; offset < selectors.length; offset += 8) {
    if (signal?.aborted) throw signal.reason;
    const queries = selectors.slice(offset, offset + 8).map((selector, index) => ({ queryId: `q${offset + index}`, selector }));
    const result = await resolve({ observationId: capture.obsId, queries });
    if (signal?.aborted) throw signal.reason;
    if (!result || result.observationId !== capture.obsId || !Array.isArray(result.results) || result.results.length !== queries.length)
      throw new SelectorError("SELECTOR_RESOLUTION_INVALID");
    const answers = new Map(result.results.map(answer => [answer.queryId, answer]));
    if (answers.size !== queries.length || result.results.some(answer => !queries.some(query => query.queryId === answer.queryId)))
      throw new SelectorError("SELECTOR_RESOLUTION_INVALID");
    for (const query of queries) {
      const answer = answers.get(query.queryId)!;
      if (!Array.isArray(answer.nodeIds) || new Set(answer.nodeIds).size !== answer.nodeIds.length || typeof answer.complete !== "boolean" ||
          !Array.isArray(answer.unavailableReasons) || answer.unavailableReasons.some(reason => typeof reason !== "string"))
        throw new SelectorError("SELECTOR_RESOLUTION_INVALID");
      if (!answer.complete) throw new SelectorError(answer.unavailableReasons.includes("UI_HIERARCHY_UNAVAILABLE") ? "UI_HIERARCHY_UNAVAILABLE" : "SELECTOR_RESOLUTION_UNVERIFIED", answer.unavailableReasons);
      output.push(answer.nodeIds.map(id => {
        const path = paths.get(id);
        if (!path) throw new SelectorError("SELECTOR_RESOLUTION_CAPTURE_MISMATCH");
        return path.at(-1)!;
      }));
    }
  }
  return output;
}
