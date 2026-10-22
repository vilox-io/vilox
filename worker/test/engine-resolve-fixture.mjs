import assert from "node:assert/strict";

/** Test-only Engine endpoint for existing geometry/lifecycle tests. Its small
 * fixture vocabulary is explicit (id/text/nodeId + descendant); compound and
 * regex tests supply exact scripted answers instead of a second evaluator. */
export function fixtureResolve(capture) {
  const all = [], parents = new Map();
  const visit = (nodes, lineage = []) => { for (const node of nodes ?? []) { all.push(node); parents.set(node.nodeId, lineage); visit(node.children, [...lineage, node]); } };
  visit(capture.tree);
  const select = selector => {
    if (selector.kind === "descendant") {
      const ancestors = new Set(select(selector.ancestor));
      return select(selector.locator).filter(node => parents.get(node.nodeId).some(parent => ancestors.has(parent)));
    }
    assert.ok(!selector.kind, `unscripted compound query: ${JSON.stringify(selector)}`);
    assert.ok(Object.keys(selector).every(key => ["id", "text", "nodeId"].includes(key)), `unscripted identity query: ${JSON.stringify(selector)}`);
    return all.filter(node => Object.entries(selector).every(([key, value]) => node[key] === value));
  };
  return async ({ observationId, queries }) => {
    assert.equal(observationId, capture.obsId);
    return { observationId, results: queries.map(({ queryId, selector }) => {
      const hierarchical = JSON.stringify(selector).includes('"kind":"descendant"');
      return { queryId, nodeIds: capture.treeStructure === "flat" && hierarchical ? [] : select(selector).map(node => node.nodeId),
        complete: !(capture.treeStructure === "flat" && hierarchical), unavailableReasons: capture.treeStructure === "flat" && hierarchical ? ["UI_HIERARCHY_UNAVAILABLE"] : [] };
    }) };
  };
}
