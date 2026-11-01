import test from "node:test";
import assert from "node:assert/strict";
import { recordStep, recordingTap } from "../src/recording.ts";
import { captureNativeSelection, rebindNativeSelection, selectedNativeNode } from "../src/native-selection.ts";

const node = (nodeId, id, text, extra = {}) => ({ nodeId, id, text, enabled: true, visible: true, clickable: true, bounds: [0, 0, 100, 100], ...extra });

test("recording canvas selects a control before dispatch through XCTest's overlapping layout wrappers", () => {
  const counter = node("8:20", "vilox-counter", "Tap count: 0", { role: "button", bounds: [425, 1343, 781, 1446] });
  const wrapper = (id, children = []) => node(id, "", "", { role: "generic", bounds: [0, 0, 1206, 2622], children });
  const tree = [wrapper("8:6", [wrapper("8:7"), wrapper("8:9"), wrapper("8:10", [counter])])];
  const before = structuredClone(tree);
  const operation = recordingTap(tree, 643, 1441);
  assert.deepEqual(operation, { selector: { nodeId: "8:20" } });
  assert.deepEqual(recordStep("tap", operation, tree), {operation:'tap',params:{selector:{ id: "vilox-counter" }}});
  assert.equal(recordStep("tap", { x: 643, y: 1441 }, tree), null,
    "an already executed coordinate tap must never acquire an invented target");
  assert.deepEqual(tree, before);
});

test("recording control selection rejects ambiguous, nonportable or unrecognized targets before dispatch", () => {
  const target = node("control", "counter", "", { role: "button" });
  for (const tree of [[target, { ...target, nodeId: "overlap", id: "other" }],
    [{ ...target, children: [{ ...target, nodeId: "nested", id: "nested", role: "textbox" }] }],
    [target, { ...target, bounds: [200, 200, 300, 300] }],
    [{ ...target, id: "" }], [{ ...target, role: "generic" }], [{ ...target, role: undefined }],
    [{ ...target, role: "slider" }], [{ ...target, role: "cell" }],
    [{ ...target, unavailableFields: ["role"] }], [{ ...target, unavailableFields: ["id"] }],
    [target, node("unknown", "unavailable-value", "", { role: "generic", unavailableFields: ["id"] })],
    [{ ...target, visible: false }], [{ ...target, enabled: false }], [{ ...target, clickable: false }]])
    assert.equal(recordingTap(tree, 30, 30), null);
  for (const [x, y] of [[100, 30], [30, 100], [-1, 30], [NaN, 30], [30, Infinity]])
    assert.equal(recordingTap([target], x, y), null);
  assert.deepEqual(recordingTap([target], 0, 0), { selector: { nodeId: "control" } });
});

test("recorded keys are restricted to the author API's supported keys", () => {
  for (const key of ["Enter", "Backspace", "Escape", "Back", "Home"])
    assert.deepEqual(recordStep("key", { key }, []), {operation:'key',params:{key:key}});
  for (const key of ["", "a", "Tab", 1, null, undefined, {}])
    assert.equal(recordStep("key", { key }, []), null);
});

test("recorded movements retain exact canonical points and duration and reject every incompatible field or value", () => {
  for (const operation of ["swipe", "gesture"]) {
    for (const durationMs of [undefined, 10, 10000]) {
      const params = { from: [0, 0.5], to: [8191, 8191], ...(durationMs === undefined ? {} : { durationMs }) };
      assert.deepEqual(recordStep(operation, params, []), {operation:'swipe',params:params});
    }
    const valid = { from: [0, 1], to: [2, 3] };
    for (const patch of [{ app: "demo" }, { inputId: "old" }, { observationId: "old" }, { extra: true },
      { from: null }, { from: [] }, { from: [0] }, { from: [0, 1, 2] }, { from: [-1, 0] }, { from: [0, NaN] },
      { to: [Infinity, 0] }, { to: [8192, 0] }, { to: ["1", 0] }, { to: {} },
      { durationMs: 0 }, { durationMs: 9 }, { durationMs: 10001 },
      { durationMs: 100.5 }, { durationMs: NaN }, { durationMs: "100" }, { durationMs: null }]) {
      const params = { ...valid, ...patch }, before = structuredClone(params);
      assert.equal(recordStep(operation, params, []), null);
      assert.deepEqual(params, before, "recording must not normalize or modify the native action");
    }
  }
});

test("recording resolves all incoming selector fields and only freezes a unique portable target", () => {
  const nodes = [node("first", "row", "shared"), node("second", "row", "other"), node("third", "other", "shared")];
  assert.deepEqual(recordStep("tap", { selector: { nodeId: "first" } }, nodes), {operation:'tap',params:{selector:{ id: "row", text: "shared" }}});
  assert.equal(recordStep("tap", { selector: { id: "row" } }, nodes), null);
  assert.equal(recordStep("tap", { selector: { nodeId: "first", id: "other" } }, nodes), null);
  nodes[1].text = "shared";
  assert.equal(recordStep("tap", { selector: { nodeId: "first" } }, nodes), null);
  assert.equal(recordStep("tap", { selector: { nodeId: "missing" } }, nodes), null);
  assert.deepEqual(recordStep("tap", { selector: { nodeId: "third" } }, nodes), {operation:'tap',params:{selector:{ id: "other" }}});
});

test("coordinate recording selects the deepest actionable target only along real children edges", () => {
  const child = node("child", "child", "", { bounds: [20, 20, 50, 50] });
  const parent = node("parent", "parent", "", { children: [child] });
  assert.deepEqual(recordStep("tap", { x: 30, y: 30 }, [parent]), {operation:'tap',params:{selector:{ id: "child" }}});
  assert.deepEqual(recordStep("tap", { x: 70, y: 70 }, [parent]), {operation:'tap',params:{selector:{ id: "parent" }}});
  assert.equal(recordStep("tap", { x: 100, y: 30 }, [parent]), null);
  assert.equal(recordStep("tap", { x: NaN, y: 30 }, [parent]), null);
  assert.deepEqual(recordStep("tap", { x: 30, y: 30 }, [{ ...parent, bounds: [20, 20, 50, 50],
    children: [{ ...child, bounds: [0, 0, 100, 100] }] }]), {operation:'tap',params:{selector:{ id: "child" }}}, "area cannot determine the target");
  assert.deepEqual(recordStep("tap", { selector: { nodeId: "parent" }, x: 30, y: 30 }, [parent]),
    {operation:'tap',params:{selector:{ id: "parent" }}}, "explicit selectors still select their exact target");
});

test("iOS-style multi-layer ancestry records the unique counter even through noncandidate nodes and identical bounds", () => {
  const counter = node("unstructured-handle", "vilox-counter", "Tap count: 0");
  const nodes = [node("app", "", "", { children: [node("window", "", "", { children: [
    node("other", "", "", { clickable: false, children: [node("container", "", "", { children: [counter] })] }),
  ] })] })];
  const before = structuredClone(nodes);
  assert.deepEqual(recordStep("tap", { x: 50, y: 50 }, nodes), {operation:'tap',params:{selector:{ id: "vilox-counter" }}});
  assert.deepEqual(nodes, before, "recording must preserve the captured tree");
});

test("coordinate recording rejects sibling branches, separate roots and flat overlap regardless of array order or handles", () => {
  const first = node("root:child", "first", "");
  const second = node("root", "second", "");
  for (const children of [[first, second], [second, first]]) {
    assert.equal(recordStep("tap", { x: 30, y: 30 }, children), null, "flat roots cannot imply ancestry");
    assert.equal(recordStep("tap", { x: 30, y: 30 }, [node("parent", "parent", "", { children })]), null);
    assert.equal(recordStep("tap", { x: 30, y: 30 }, [node("parent", "parent", "", { children: children.map((child, index) =>
      node(`middle-${index}`, "", "", { clickable: false, children: [child] })) })]), null);
  }
  assert.equal(recordStep("tap", { x: 30, y: 30 }, [first, first]), null, "shared object references cannot join roots");
  assert.equal(recordStep("tap", { x: 30, y: 30 }, [node("parent", "parent", "", { children: [first] }), second]), null);
});

test("a deepest coordinate target without a unique portable selector stops recording without falling back to an ancestor", () => {
  const parent = (child) => node("parent", "parent", "", { children: [child] });
  assert.equal(recordStep("tap", { x: 30, y: 30 }, [parent(node("child", "", ""))]), null);
  const counter = node("counter", "vilox-counter", "Tap count: 0");
  assert.equal(recordStep("tap", { x: 30, y: 30 }, [parent(counter),
    node("duplicate", "vilox-counter", "Tap count: 0", { bounds: [200, 200, 300, 300] })]), null);
  const input = node("input", "field", "original-value");
  assert.deepEqual(recordStep("type", { x: 30, y: 30, text: "password=unaltered" }, [parent(input)]),
    {operation:'type',params:{ selector: { id: "field" }, text: "password=unaltered", replace: false }});
  assert.deepEqual(recordStep("type", { x: 30, y: 30, text: "safe-input", replace: true }, [parent(node("field", "field", ""))]),
    {operation:'type',params:{ selector: { id: "field" }, text: "safe-input", replace: true }});
});

test("coordinate recording keeps half-open boundaries and rejects missing, nonfinite or invalid geometry", () => {
  const target = node("target", "target", "");
  for (const [x, y] of [[0, 0], [99.9, 99.9]])
    assert.deepEqual(recordStep("tap", { x, y }, [target]), {operation:'tap',params:{selector:{ id: "target" }}});
  for (const [x, y] of [[100, 0], [0, 100], [-1, 0], [0, -1], [NaN, 30], [30, NaN], [Infinity, 30], [30, -Infinity], ["30", 30]])
    assert.equal(recordStep("tap", { x, y }, [target]), null);
  for (const bounds of [[0, 0, NaN, 100], [0, 0, 100, Infinity], [0, 0, 100], [0, 0, 0, 100], [100, 0, 0, 100]])
    assert.equal(recordStep("tap", { x: 30, y: 30 }, [{ ...target, bounds }]), null);
  for (const extra of [{ enabled: false }, { visible: false }, { visible: undefined }, { clickable: false }])
    assert.equal(recordStep("tap", { x: 30, y: 30 }, [{ ...target, ...extra }]), null);
  assert.equal(recordStep("tap", { x: 30, y: 30 }, []), null);
  for (const selector of [{ nodeId: "target", id: "missing" }, { nodeId: "target", text: "missing" },
    { nodeId: "target", unknown: "target" }, { nodeId: "target", id: "" }, {}])
    assert.equal(recordStep("tap", { selector, x: 30, y: 30 }, [target]), null, "invalid selectors must not fall back to coordinates");
});

test("recorded typing explicitly retains original values, append and fill", () => {
  const field = node("capture-field", "username", "");
  const params = { selector: { nodeId: field.nodeId }, text: "a" };
  assert.deepEqual(recordStep("type", params, [field]), {operation:'type',params:{ selector: { id: "username" }, text: "a", replace: false }});
  assert.deepEqual(recordStep("type", { ...params, text: "", replace: true }, [field]), {operation:'type',params:{ selector: { id: "username" }, text: "", replace: true }});
  assert.equal(recordStep("type", { ...params, replace: "false" }, [field]), null);
  assert.deepEqual(recordStep("type", { ...params, text: "Token=original" }, [field]), {operation:'type',params:{ selector: { id: "username" }, text: "Token=original", replace: false }});
  assert.deepEqual(recordStep("tap", params, [{ ...field, id: "", text: "original" }]), {operation:'tap',params:{selector:{ text: "original" }}});
});

test("continuous recorded typing uses each current capture while preserving every append and replacement", () => {
  const observations = [
    { treeComplete: true, obsId: "one", appContext: "dev.vilox.demo", tree: [node("one:field", "username", "")] },
    { treeComplete: true, obsId: "two", appContext: "dev.vilox.demo", tree: [node("two:field", "username", "a")] },
    { treeComplete: true, obsId: "three", appContext: "dev.vilox.demo", tree: [node("three:field", "username", "ab")] },
  ];
  let selected = captureNativeSelection("session", observations[0], "one:field");
  const steps = [];
  for (const [index, input] of [{ text: "a" }, { text: "b", replace: false }, { text: "", replace: true }].entries()) {
    const observation = observations[index];
    selected = rebindNativeSelection(selected, "session", observation);
    const target = selectedNativeNode(selected, "session", observation);
    assert.equal(target.nodeId, observation.tree[0].nodeId);
    const params = { selector: { nodeId: target.nodeId }, ...input };
    steps.push(recordStep("type", params, observation.tree));
    if (index > 0)
      assert.equal(recordStep("type", { ...params, selector: { nodeId: observations[index - 1].tree[0].nodeId } }, observation.tree), null);
  }
  assert.deepEqual(steps, [{operation:'type',params:{ selector: { id: "username" }, text: "a", replace: false }},{operation:'type',params:{ selector: { id: "username" }, text: "b", replace: false }},{operation:'type',params:{ selector: { id: "username" }, text: "", replace: true }}]);
});

test("a fixed text intent is recorded unchanged even when the fresh target gains a unique ID", () => {
  const field = node("fresh:field", "new-id", "original text");
  assert.deepEqual(recordStep("tap", { selector: { text: "original text" } }, [field]), {operation:'tap',params:{selector:{ text: "original text" }}});
  assert.deepEqual(recordStep("type", { selector: { text: "original text" }, text: "submitted", replace: true }, [field]),
    {operation:'type',params:{ selector: { text: "original text" }, text: "submitted", replace: true }});
  assert.equal(recordStep("tap", { selector: { id: "new-id" } },
    [field, node("unknown", "", "", { unavailableFields: ["id"] })]), null);
});
