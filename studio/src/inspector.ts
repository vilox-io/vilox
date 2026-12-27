import type { UINode } from "./generated/protocol";
import { nativeNodes, nativeMatches, type PortableSelector } from "./native-selection.ts";

type InspectionTree = { tree?: UINode[]; treeComplete?: boolean };

export function selectorSuggestions(observation: InspectionTree, node: UINode) {
  const selectors: PortableSelector[] = [];
  if (node.id && !node.unavailableFields?.includes("id")) selectors.push({ id: node.id });
  if (node.text && node.inputProtection !== "protected" && !node.unavailableFields?.includes("text")) {
    selectors.push({ text: node.text });
    if (node.id && !node.unavailableFields?.includes("id")) selectors.push({ id: node.id, text: node.text });
  }
  const nodes = nativeNodes(observation.tree ?? []);
  return selectors.map(selector => {
    return { selector, ...nativeMatches(nodes, selector, node, observation.treeComplete),
      source: `context.ui.locator(${JSON.stringify(selector)})` };
  });
}

export function inspectableBounds(node: UINode): boolean {
  return node.bounds.length === 4 && node.bounds.every(Number.isFinite) &&
    node.bounds[2] > node.bounds[0] && node.bounds[3] > node.bounds[1];
}
