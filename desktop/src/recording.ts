import type { UINode } from "./generated/protocol";
import { nativeNodes, nativeSelectorMatches, portableNativeSelector, uniqueNativeTarget, type PortableSelector } from "./native-selection.ts";

export type RecordedStep =
 | { operation: "launch" | "terminate"; params: Record<string, unknown> }
 | { operation: "key"; params: { key: string } }
 | { operation: "swipe"; params: { from: [number, number]; to: [number, number]; durationMs?: number } }
 | { operation: "tap"; params: { selector: PortableSelector } }
 | { operation: "type"; params: { selector: PortableSelector; text: string; replace: boolean } };

type NodePath = { node: UINode; parent: NodePath | null };

function contains(node: UINode, x: number, y: number): boolean {
  return node.enabled === true && node.visible === true && node.clickable === true && node.bounds.length === 4 && node.bounds.every(Number.isFinite) &&
    x >= node.bounds[0] && x < node.bounds[2] && y >= node.bounds[1] && y < node.bounds[3];
}

function coordinateTarget(nodes: UINode[], x: number, y: number): UINode | null {
  const candidates: NodePath[] = [];
  function visit(children: UINode[], parent: NodePath | null) {
    for (const node of children) {
      const path = { node, parent };
      if (contains(node, x, y)) candidates.push(path);
      visit(node.children ?? [], path);
    }
  }
  visit(nodes, null);
  const ancestor = (parent: NodePath, child: NodePath) => {
    for (let current = child.parent; current; current = current.parent) if (current === parent) return true;
    return false;
  };
  let target = candidates[0];
  if (!target) return null;
  for (const candidate of candidates.slice(1)) {
    if (ancestor(target, candidate)) target = candidate;
    else if (!ancestor(candidate, target)) return null;
  }
  // Only actual children edges prove this chain. Flat overlap, sibling branches
  // and separate roots remain ambiguous regardless of geometry or node IDs.
  return target.node;
}

const tapRoles = new Set(["button", "textbox", "checkbox", "radio", "switch", "link"]);

// Recording canvas clicks select a semantic control BEFORE native dispatch.
// Anonymous layout siblings may overlap its bounds (notably XCTest's scroll
// wrappers). They cannot identify a coordinate hit, so never reinterpret an
// already executed coordinate tap: dispatch this exact capture-local selector
// instead, and let the native provider validate its target and hit point.
export function recordingTap(nodes: UINode[], x: number, y: number): { selector: { nodeId: string } } | null {
  if (!Number.isFinite(x) || !Number.isFinite(y)) return null;
  const flat = nativeNodes(nodes);
  const targets = flat.filter((node) => tapRoles.has(node.role ?? "") &&
    !node.unavailableFields?.some((field) => ["role", "enabled", "visible", "clickable", "bounds"].includes(field)) && contains(node, x, y));
  if (targets.length !== 1) return null;
  const target = targets[0];
  if (!target.nodeId || flat.filter((node) => node.nodeId === target.nodeId).length !== 1 ||
      !portableNativeSelector(target, flat)) return null;
  return { selector: { nodeId: target.nodeId } };
}

// A missing or ambiguous target stops recording. A draft must never quietly
// choose the first list item or turn a capture-local handle into a stable ID.
export function recordStep(operation: string, params: Record<string, unknown>, nodes: UINode[]): RecordedStep | null {
  if (operation === "launch" || operation === "terminate") {
    const options = Object.fromEntries(Object.entries(params).filter(([key]) => ["app", "abilityName", "arguments"].includes(key)));
    return { operation, params: options };
  }
  if (operation === "key") return ["Enter", "Backspace", "Escape", "Back", "Home"].includes(params.key as string) ? { operation: "key", params: { key: String(params.key) } } : null;
  if (operation === "swipe" || operation === "gesture") {
    // Recording accepts only movements representable by the author API.
    // An unrepresentable action must stop recording rather than save a broken
    // draft or silently change the native action's duration or coordinates.
    const point = (value: unknown) => Array.isArray(value) && value.length === 2 &&
      value.every((n) => typeof n === "number" && Number.isFinite(n) && n >= 0 && n <= 8191);
    if (Object.keys(params).some((key) => !["from", "to", "durationMs"].includes(key)) ||
        !point(params.from) || !point(params.to) ||
        (params.durationMs !== undefined && (typeof params.durationMs !== "number" ||
          !Number.isInteger(params.durationMs) || params.durationMs < 10 || params.durationMs > 10000))) return null;
    return { operation: "swipe", params: { from: params.from as [number, number], to: params.to as [number, number], ...(params.durationMs !== undefined ? { durationMs: params.durationMs as number } : {}) } };
  }
  if (operation !== "tap" && operation !== "type") return null;
  const flat = nativeNodes(nodes);
  let targets: UINode[] = [];
  if (params.selector && typeof params.selector === "object" && !Array.isArray(params.selector)) {
    targets = flat.filter((item) => nativeSelectorMatches(item, params.selector as Record<string, unknown>));
  } else if (typeof params.x === "number" && Number.isFinite(params.x) &&
             typeof params.y === "number" && Number.isFinite(params.y)) {
    const target = coordinateTarget(nodes, params.x, params.y);
    if (target) targets = [target];
  }
  if (targets.length !== 1) return null;
  const node = targets[0];
  // An explicit portable intent remains the recorded locator. Do not replace
  // it with a different ID which only appeared in the refreshed capture.
  const authored = params.selector as Record<string, unknown> | undefined;
  const portable = authored && Object.keys(authored).every((key) => ["id", "text"].includes(key));
  const selector = portable
    ? uniqueNativeTarget(flat, authored as PortableSelector) === node ? authored : null
    : portableNativeSelector(node, flat);
  if (!selector) return null;
  if (operation === "tap") return { operation: "tap", params: { selector: selector as PortableSelector } };
  if (typeof params.text !== "string" ||
      (params.replace !== undefined && typeof params.replace !== "boolean")) return null;
  return { operation: "type", params: { selector: selector as PortableSelector, text: params.text, replace: params.replace ?? false } };
}
