import type { Observation, UINode } from "./generated/protocol";

type Capture = Pick<Observation, "obsId" | "appContext" | "tree" | "treeComplete">;
export type PortableSelector = { id?: string; text?: string };
export type NativeSelection = {
  readonly sessionKey: string;
  readonly observationId: string;
  readonly appContext: string;
  readonly nodeId: string;
  readonly selector: PortableSelector | null;
};

export function nativeNodes(nodes: UINode[]): UINode[] {
  return nodes.flatMap((node) => [node, ...nativeNodes(node.children ?? [])]);
}

export function nativeSelectorMatches(node: UINode, selector: Record<string, unknown>): boolean {
  const entries = Object.entries(selector);
  return entries.length > 0 && entries.every(([key, value]) =>
    ["id", "text", "nodeId"].includes(key) && typeof value === "string" && !!value &&
    node[key as "id" | "text" | "nodeId"] === value,
  );
}

export function uniqueNativeTarget(nodes: UINode[], selector: PortableSelector): UINode | null {
  const predicates = Object.entries(selector);
  if (!predicates.length || predicates.some(([key, value]) =>
    !["id", "text"].includes(key) || typeof value !== "string" || !value)) return null;
  let target: UINode | null = null;
  for (const item of nodes) {
    let unknown = false, excluded = false;
    for (const [key, value] of predicates) {
      if (item.unavailableFields?.includes(key) || (key === "text" && item.sensitive !== false)) unknown = true;
      else if (item[key as "id" | "text"] !== value) { excluded = true; break; }
    }
    // A known mismatch excludes a node even if another predicate is unknown.
    // Otherwise an unknown competitor prevents claiming a unique locator.
    if (excluded) continue;
    if (unknown || target) return null;
    target = item;
  }
  return target;
}

export function portableNativeSelector(node: UINode, nodes: UINode[]): PortableSelector | null {
  const candidates: PortableSelector[] = [];
  if (node.id) candidates.push({ id: node.id });
  if (node.text && node.sensitive === false) {
    candidates.push({ text: node.text });
    if (node.id) candidates.push({ id: node.id, text: node.text });
  }
  return candidates.find((candidate) => uniqueNativeTarget(nodes, candidate) === node) ?? null;
}

// A capture-local handle can select one current node even when that node has
// no portable selector. Such a selection cannot survive another observation.
export function captureNativeSelection(sessionKey: string, observation: Capture, nodeId: string): NativeSelection | null {
  const nodes = nativeNodes(observation.tree ?? []);
  const targets = nodes.filter((node) => node.nodeId === nodeId);
  if (!sessionKey || !observation.obsId || !observation.appContext?.trim() || !nodeId || targets.length !== 1) return null;
  return { sessionKey, observationId: observation.obsId, appContext: observation.appContext, nodeId,
    selector: observation.treeComplete === true ? portableNativeSelector(targets[0], nodes) : null };
}

// Rendering and dispatch both resolve only against the exact current capture.
export function selectedNativeNode(selection: NativeSelection | null, sessionKey: string, observation: Capture | null): UINode | null {
  if (!selection || !observation || selection.sessionKey !== sessionKey || selection.observationId !== observation.obsId || selection.appContext !== observation.appContext) return null;
  const targets = nativeNodes(observation.tree ?? []).filter((node) => node.nodeId === selection.nodeId);
  if (targets.length !== 1 || (selection.selector?.text !== undefined && targets[0].sensitive !== false)) return null;
  return targets[0];
}

export function rebindNativeSelection(selection: NativeSelection | null, sessionKey: string, observation: Capture): NativeSelection | null {
  if (!selection || selection.sessionKey !== sessionKey || !observation.obsId || selection.appContext !== observation.appContext) return null;
  if (selection.observationId === observation.obsId)
    return selectedNativeNode(selection, sessionKey, observation) ? selection : null;
  const selector = selection.selector;
  if (!selector || observation.treeComplete !== true) return null;
  const target = uniqueNativeTarget(nativeNodes(observation.tree ?? []), selector);
  if (!target?.nodeId) return null;
  // Keep the selector chosen in the original capture. A missing or ambiguous
  // target is a lost selection, never a reason to try another selector.
  return { ...selection, observationId: observation.obsId, nodeId: target.nodeId };
}

// Refresh only a semantic intent. Coordinates, focus and capture-local handles
// cannot be transferred to a newer screen. The Engine still admits the input.
export function prepareNativeSelection(selection: NativeSelection, sessionKey: string, before: Observation, after: Observation): NativeSelection | null {
  const original = selectedNativeNode(selection, sessionKey, before);
  if (!original || before.obsId === after.obsId || before.treeComplete !== true || after.treeComplete !== true ||
      before.mask !== "masked" || after.mask !== "masked" || !before.afterSettled || !after.afterSettled) return null;
  for (const field of ["deviceId", "epoch", "providerInstance", "studioInstanceId", "inputStateHash", "privacyFingerprint"] as const) {
    if (typeof before[field] !== "string" || !before[field] || before[field] !== after[field]) return null;
  }
  if (!before.origin?.holdId || !before.origin.connectionHash ||
      before.origin.holdId !== after.origin?.holdId || before.origin.connectionHash !== after.origin.connectionHash) return null;
  const rebound = rebindNativeSelection(selection, sessionKey, after);
  const target = selectedNativeNode(rebound, sessionKey, after);
  if (!target) return null;
  // An unavailable flag is unknown, not the false placeholder's value. Final
  // native actionability checks remain authoritative for unknown facts.
  for (const field of ["enabled", "visible"] as const)
    if (target[field] === false && !target.unavailableFields?.includes(field)) return null;
  for (const field of ["class", "role", "sensitive"] as const) {
    if (original.unavailableFields?.includes(field) || target.unavailableFields?.includes(field) || original[field] !== target[field]) return null;
  }
  return rebound;
}
