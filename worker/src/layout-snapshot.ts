import type { Observation, UINode } from "./generated/protocol.js";
import type { Selector } from "./selector.js";

// 逻辑布局快照是结构诊断证据，也可由调用方显式交给 expect.layout 做可选结构断言。
// 默认不是严格树回归：View 改 Compose 会改变层级而画面不变，整树相等不能单独当回归失败。

export interface LayoutSnapshotOptions {
  root?: Selector;
  coordinateSpace?: "logical" | "ratio";
  ignoreSelectors?: Selector[];
  includeText?: boolean;
  maxDepth?: number;
}

export interface LayoutSnapshotNode {
  role?: string;
  type?: string;
  id?: string;
  text?: string;
  visible?: boolean;
  bounds: [number, number, number, number];
  children?: LayoutSnapshotNode[];
}

export interface LayoutSnapshotDocument {
  schemaVersion: 1;
  coordinateSpace: "logical" | "ratio";
  viewport: { logicalWidth: number; logicalHeight: number };
  root: LayoutSnapshotNode;
}

interface Geometry {
  logicalWidth: number;
  logicalHeight: number;
  scaleX: number;
  scaleY: number;
}

interface SimpleSelector {
  id?: string;
  text?: string;
}

// ignoreSelectors 和 root 只支持 { id: "..." } 与 { text: "..." } 的字符串精确匹配。
// 命中节点时跳过该节点及其整棵子树。带 kind 或其它字段的选择器会抛出 LAYOUT_SNAPSHOT_SELECTOR_UNSUPPORTED。
function simpleSelector(selector: Selector): SimpleSelector {
  if (selector === null || typeof selector !== "object" || Array.isArray(selector)) throw new Error("LAYOUT_SNAPSHOT_SELECTOR_UNSUPPORTED");
  const record = selector as Record<string, unknown>;
  if ("kind" in record) throw new Error("LAYOUT_SNAPSHOT_SELECTOR_UNSUPPORTED");
  const keys = Object.keys(record);
  if (keys.length === 0 || keys.some(key => key !== "id" && key !== "text")) throw new Error("LAYOUT_SNAPSHOT_SELECTOR_UNSUPPORTED");
  const { id, text } = record;
  if ((id !== undefined && typeof id !== "string") || (text !== undefined && typeof text !== "string")) {
    throw new Error("LAYOUT_SNAPSHOT_SELECTOR_UNSUPPORTED");
  }
  return { ...(typeof id === "string" ? { id } : {}), ...(typeof text === "string" ? { text } : {}) };
}

function matches(node: UINode, selector: SimpleSelector): boolean {
  if (selector.id !== undefined && node.id !== selector.id) return false;
  if (selector.text !== undefined && node.text !== selector.text) return false;
  return true;
}

function pair(value: unknown): [number, number] | undefined {
  if (!Array.isArray(value) || value.length < 2) return undefined;
  const width = Number(value[0]);
  const height = Number(value[1]);
  if (!Number.isFinite(width) || !Number.isFinite(height) || width <= 0 || height <= 0) return undefined;
  return [width, height];
}

function geometryOf(viewport: Record<string, unknown>): Geometry {
  const physical = pair(viewport.physicalSize);
  const logical = pair(viewport.logicalSize);
  const transform = Array.isArray(viewport.transform) ? viewport.transform : undefined;
  let scaleX = 0;
  let scaleY = 0;
  if (transform && transform.length >= 4) {
    const rawX = Number(transform[0]);
    const rawY = Number(transform[3]);
    if (rawX > 0 && rawY > 0 && Number.isFinite(rawX) && Number.isFinite(rawY)) {
      scaleX = rawX;
      scaleY = rawY;
    }
  }
  let logicalWidth = logical?.[0] ?? 0;
  let logicalHeight = logical?.[1] ?? 0;
  if ((scaleX <= 0 || scaleY <= 0) && physical && logicalWidth > 0 && logicalHeight > 0) {
    scaleX = physical[0] / logicalWidth;
    scaleY = physical[1] / logicalHeight;
  }
  if (scaleX <= 0 || scaleY <= 0) {
    scaleX = 1;
    scaleY = 1;
  }
  if (logicalWidth <= 0 || logicalHeight <= 0) {
    if (!physical) throw new Error("LAYOUT_SNAPSHOT_VIEWPORT_INVALID");
    logicalWidth = physical[0] / scaleX;
    logicalHeight = physical[1] / scaleY;
  }
  if (!(logicalWidth > 0) || !(logicalHeight > 0)) throw new Error("LAYOUT_SNAPSHOT_VIEWPORT_INVALID");
  return { logicalWidth, logicalHeight, scaleX, scaleY };
}

function boundsOf(node: UINode, geometry: Geometry, space: "logical" | "ratio"): [number, number, number, number] {
  if (!Array.isArray(node.bounds) || node.bounds.length !== 4) throw new Error("LAYOUT_SNAPSHOT_BOUNDS_INVALID");
  const [left, top, right, bottom] = node.bounds.map(value => Number(value));
  if (![left, top, right, bottom].every(Number.isFinite) || right < left || bottom < top) throw new Error("LAYOUT_SNAPSHOT_BOUNDS_INVALID");
  const logical: [number, number, number, number] = [left / geometry.scaleX, top / geometry.scaleY, right / geometry.scaleX, bottom / geometry.scaleY];
  if (space === "logical") return logical;
  return [
    logical[0] / geometry.logicalWidth,
    logical[1] / geometry.logicalHeight,
    logical[2] / geometry.logicalWidth,
    logical[3] / geometry.logicalHeight,
  ];
}

function collect(nodes: UINode[], selector: SimpleSelector, found: UINode[]): void {
  for (const node of nodes) {
    if (!node || typeof node !== "object") throw new Error("LAYOUT_SNAPSHOT_TREE_INVALID");
    if (matches(node, selector)) found.push(node);
    if (node.children !== undefined && !Array.isArray(node.children)) throw new Error("LAYOUT_SNAPSHOT_TREE_INVALID");
    collect(node.children ?? [], selector, found);
  }
}

export function buildLayoutSnapshot(observation: Observation, options: LayoutSnapshotOptions = {}): LayoutSnapshotDocument {
  const space = options.coordinateSpace ?? "logical";
  if (space !== "logical" && space !== "ratio") throw new Error("LAYOUT_SNAPSHOT_COORDINATE_SPACE_INVALID");
  if (options.maxDepth !== undefined && (!Number.isInteger(options.maxDepth) || options.maxDepth < 0)) throw new Error("LAYOUT_SNAPSHOT_MAX_DEPTH_INVALID");
  if (!observation?.viewport || typeof observation.viewport !== "object" || !Array.isArray(observation.tree)) throw new Error("LAYOUT_SNAPSHOT_TREE_INVALID");
  const geometry = geometryOf(observation.viewport);
  const includeText = options.includeText !== false;
  const ignored = (options.ignoreSelectors ?? []).map(simpleSelector);
  const roots = options.root ? (() => {
    const found: UINode[] = [];
    collect(observation.tree ?? [], simpleSelector(options.root), found);
    if (found.length === 0) throw new Error("LAYOUT_SNAPSHOT_ROOT_NOT_FOUND");
    if (found.length > 1) throw new Error("LAYOUT_SNAPSHOT_ROOT_AMBIGUOUS");
    return found;
  })() : observation.tree ?? [];
  const convert = (node: UINode, depth: number): LayoutSnapshotNode | undefined => {
    if (ignored.some(selector => matches(node, selector))) return undefined;
    if (node.children !== undefined && !Array.isArray(node.children)) throw new Error("LAYOUT_SNAPSHOT_TREE_INVALID");
    const snapshot: LayoutSnapshotNode = { bounds: boundsOf(node, geometry, space) };
    if (node.id) snapshot.id = node.id;
    if (node.role) snapshot.role = node.role;
    const typeName = node.typeName || node.class;
    if (typeName) snapshot.type = typeName;
    if (typeof node.visible === "boolean") snapshot.visible = node.visible;
    if (includeText && !node.unavailableFields?.includes("text") && node.text) snapshot.text = node.text;
    if (options.maxDepth === undefined || depth < options.maxDepth) {
      const children = (node.children ?? []).flatMap(child => {
        const converted = convert(child, depth + 1);
        return converted ? [converted] : [];
      });
      if (children.length > 0) snapshot.children = children;
    }
    return snapshot;
  };
  const converted = roots.flatMap(node => {
    const item = convert(node, 0);
    return item ? [item] : [];
  });
  if (converted.length === 0) throw new Error("LAYOUT_SNAPSHOT_EMPTY");
  const root = converted.length === 1 ? converted[0] : {
    bounds: (space === "ratio" ? [0, 0, 1, 1] : [0, 0, geometry.logicalWidth, geometry.logicalHeight]) as [number, number, number, number],
    children: converted,
  };
  return { schemaVersion: 1, coordinateSpace: space, viewport: { logicalWidth: geometry.logicalWidth, logicalHeight: geometry.logicalHeight }, root };
}

export function ratioSnapshot(observation: Observation, options: Omit<LayoutSnapshotOptions, "coordinateSpace"> = {}): LayoutSnapshotDocument {
  return buildLayoutSnapshot(observation, { ...options, coordinateSpace: "ratio" });
}
