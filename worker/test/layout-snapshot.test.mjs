import assert from "node:assert/strict";
import test from "node:test";
import { buildLayoutSnapshot, ratioSnapshot } from "../dist/layout-snapshot.js";

// 这里只核对坐标归一化、跨密度 logical 一致、跨视口 ratio 一致，以及 ignoreSelectors。
// 快照默认是诊断证据。层级变化不能单独写成产品门禁。

function node(id, text, bounds, children, extra = {}) {
  return { nodeId: id, id, text, enabled: true, visible: true, bounds, ...(children ? { children } : {}), ...extra };
}

function observation(logicalWidth, logicalHeight, density) {
  const box = (left, top, right, bottom) => [left * density, top * density, right * density, bottom * density];
  return {
    projection: "tree",
    treeStructure: "hierarchical",
    treeComplete: true,
    viewport: {
      physicalSize: [logicalWidth * density, logicalHeight * density],
      logicalSize: [logicalWidth, logicalHeight],
      transform: [density, 0, 0, density, 0, 0],
      orientation: "portrait",
      theme: "light",
    },
    tree: [node("screen", "", box(0, 0, logicalWidth, logicalHeight), [
      node("header", "标题", box(36, 40, 324, 96), [
        node("badge", "新", box(288, 48, 316, 80)),
      ]),
      node("card", "卡片", box(36, 160, 324, 400), undefined, { role: "button", typeName: "Card" }),
    ])],
  };
}

function proportional(logicalWidth, logicalHeight) {
  const box = (left, top, right, bottom) => [left * logicalWidth, top * logicalHeight, right * logicalWidth, bottom * logicalHeight];
  return {
    projection: "tree",
    viewport: {
      physicalSize: [logicalWidth, logicalHeight],
      logicalSize: [logicalWidth, logicalHeight],
      transform: [1, 0, 0, 1, 0, 0],
    },
    tree: [node("screen", "", box(0, 0, 1, 1), [
      node("header", "标题", box(0.1, 0.05, 0.9, 0.12), [
        node("badge", "新", box(0.8, 0.06, 0.88, 0.1)),
      ]),
      node("card", "卡片", box(0.1, 0.2, 0.9, 0.5)),
    ])],
  };
}

function roundNode(value, digits = 6) {
  const scale = 10 ** digits;
  const round = (item) => Math.round(item * scale) / scale;
  return { ...value, bounds: value.bounds.map(round), ...(value.children ? { children: value.children.map(child => roundNode(child, digits)) } : {}) };
}

test("logical snapshots match across physical densities", () => {
  const low = buildLayoutSnapshot(observation(360, 800, 2));
  const high = buildLayoutSnapshot(observation(360, 800, 3));
  assert.equal(low.coordinateSpace, "logical");
  assert.deepEqual(low, high);
  assert.equal(low.root.id, "screen");
  assert.deepEqual(low.root.bounds, [0, 0, 360, 800]);
  assert.equal(low.root.children.find(child => child.id === "card").type, "Card");
  const shallow = buildLayoutSnapshot(observation(360, 800, 2), { maxDepth: 0 });
  assert.equal(shallow.root.children, undefined);
});

test("ratio snapshots match across different logical viewports", () => {
  const wide = ratioSnapshot(proportional(411, 914));
  const narrow = buildLayoutSnapshot(proportional(360, 800), { coordinateSpace: "ratio" });
  assert.deepEqual(roundNode(wide.root), roundNode(narrow.root));
  assert.deepEqual(roundNode(wide.root).bounds, [0, 0, 1, 1]);
  assert.deepEqual(roundNode(wide.root.children[1]).bounds, [0.1, 0.2, 0.9, 0.5]);
});

test("ignoreSelectors skip a matched subtree", () => {
  const byID = buildLayoutSnapshot(observation(360, 800, 2), { ignoreSelectors: [{ id: "header" }] });
  const byText = buildLayoutSnapshot(observation(360, 800, 2), { ignoreSelectors: [{ text: "标题" }] });
  assert.deepEqual(byID.root.children.map(child => child.id), ["card"]);
  assert.deepEqual(byText.root.children.map(child => child.id), ["card"]);
  const card = buildLayoutSnapshot(observation(360, 800, 2), { root: { id: "card" } });
  assert.equal(card.root.id, "card");
  assert.equal(card.root.children, undefined);
});
