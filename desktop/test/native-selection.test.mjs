import test from "node:test";
import assert from "node:assert/strict";
import { captureNativeSelection, portableNativeSelector, prepareNativeSelection, rebindNativeSelection, selectedNativeNode, uniqueNativeTarget } from "../src/native-selection.ts";

const node = (nodeId, id, text = "", extra = {}) => ({
  nodeId, id, text, enabled: true, visible: true, clickable: true,
  bounds: [0, 0, 100, 100], ...extra,
});
const capture = (obsId, ...tree) => ({ obsId, appContext: "dev.vilox.demo", treeComplete: true, tree,
  deviceId: "device", epoch: "1", sessionId: "native-session", studioInstanceId: "studio", inputStateHash: "inputs",
  origin: { holdId: "hold", connectionHash: "connection" }, afterSettled: true });

test("portable locators cannot use unavailable facts or ignore unknown competing matches", () => {
  const target = node("target", "counter", "");
  assert.equal(portableNativeSelector({ ...target, id: "unavailable-value", unavailableFields: ["id"] },
    [{ ...target, id: "unavailable-value", unavailableFields: ["id"] }]), null);
  assert.equal(portableNativeSelector(target,
    [target, node("unknown", "unavailable-value", "", { unavailableFields: ["id"] })]), null);
  const titled = { ...target, text: "Public title" };
  assert.deepEqual(portableNativeSelector(titled, [titled,
    node("unknown", "unavailable-value", "Different title", { unavailableFields: ["id"] })]), { text: "Public title" });
  assert.equal(portableNativeSelector({ ...titled, unavailableFields: ["id", "text"] },
    [{ ...titled, unavailableFields: ["id", "text"] }]), null);
});

test("selection binds exactly one node in its session and capture", () => {
  const first = capture("obs-one", node("one:field", "username"));
  const selected = captureNativeSelection("session", first, "one:field");
  assert.equal(selectedNativeNode(selected, "session", first), first.tree[0]);
  assert.equal(selectedNativeNode(selected, "other-session", first), null);
  assert.equal(selectedNativeNode(selected, "session", capture("obs-two", first.tree[0])), null);
  assert.equal(captureNativeSelection("session", first, "missing"), null);
  assert.equal(captureNativeSelection("", first, "one:field"), null);
  assert.equal(captureNativeSelection("session", capture("", first.tree[0]), "one:field"), null);
  assert.equal(captureNativeSelection("session", { ...first, appContext: "" }, "one:field"), null);
  assert.equal(captureNativeSelection("session", { ...first, appContext: " " }, "one:field"), null);
  assert.equal(captureNativeSelection("session", capture("duplicate", first.tree[0], first.tree[0]), "one:field"), null);
});

test("a unique ID survives changed input text and binds only the new capture handle", () => {
  const first = capture("obs-one", node("one:field", "username", ""));
  const second = capture("obs-two", node("two:field", "username", "a"));
  const third = capture("obs-three", node("three:field", "username", "ab"));
  const initial = captureNativeSelection("session", first, "one:field");
  const rebound = rebindNativeSelection(initial, "session", second);
  assert.deepEqual(initial.selector, { id: "username" });
  assert.deepEqual(rebound.selector, initial.selector);
  assert.equal(rebound.nodeId, "two:field");
  assert.equal(selectedNativeNode(initial, "session", second), null);
  assert.equal(selectedNativeNode(rebound, "session", first), null);
  assert.equal(selectedNativeNode(rebound, "session", second), second.tree[0]);
  const next = rebindNativeSelection(rebound, "session", third);
  assert.equal(selectedNativeNode(next, "session", third).nodeId, "three:field");
  assert.equal(initial.nodeId, "one:field");
});

test("the same observation preserves only its exact unique capture binding", () => {
  const first = capture("obs-one", node("one:field", "username"));
  const selected = captureNativeSelection("session", first, "one:field");
  assert.equal(rebindNativeSelection(selected, "session", first), selected);
  assert.equal(rebindNativeSelection(selected, "session", capture("obs-one")), null);
  assert.equal(rebindNativeSelection(selected, "session", capture("obs-one", first.tree[0], first.tree[0])), null);
});

test("an ID becoming ambiguous loses selection without falling back to formerly unique text", () => {
  const first = capture("obs-one", node("one:field", "username", "original"));
  const selected = captureNativeSelection("session", first, "one:field");
  const second = capture("obs-two", node("two:field", "username", "original"), node("two:other", "username", "different"));
  assert.deepEqual(selected.selector, { id: "username" });
  assert.equal(rebindNativeSelection(selected, "session", second), null);
});

test("text-only selection must stay unique and cannot switch to a newly available ID", () => {
  const first = capture("obs-one", node("one:field", "", "unique"));
  const selected = captureNativeSelection("session", first, "one:field");
  assert.deepEqual(selected.selector, { text: "unique" });
  const second = capture("obs-two", node("two:field", "new-id", "unique"), node("two:other", "", "unique"));
  assert.equal(rebindNativeSelection(selected, "session", second), null);
  assert.equal(rebindNativeSelection(selected, "session", capture("obs-two", node("two:field", "new-id", "changed"))), null);
});

test("missing targets cannot rebind by reused nodeId, tree index or geometry", () => {
  const first = capture("obs-one", node("one:field", "username", "original"));
  const selected = captureNativeSelection("session", first, "one:field");
  assert.equal(rebindNativeSelection(selected, "session", capture("obs-two", node("one:field", "other", "original"))), null);
  assert.equal(rebindNativeSelection(selected, "session", capture("obs-two")), null);
});

test("original text supplies a portable selection and a unique ID remains preferred", () => {
  const protectedField = node("one:password", "", "secret", { });
  const first = capture("obs-one", protectedField);
  const selected = captureNativeSelection("session", first, protectedField.nodeId);
  assert.deepEqual(selected.selector, { text: "secret" });
  assert.equal(selectedNativeNode(selected, "session", first), protectedField);
  assert.equal(rebindNativeSelection(selected, "session", capture("obs-two", node("two:password", "", "secret", { }))).nodeId, "two:password");
  const withID = capture("obs-one", { ...protectedField, id: "password" });
  const identified = captureNativeSelection("session", withID, protectedField.nodeId);
  const next = capture("obs-two", node("two:password", "password", "", { }));
  assert.deepEqual(identified.selector, { id: "password" });
  assert.equal(selectedNativeNode(rebindNativeSelection(identified, "session", next), "session", next), next.tree[0]);
});

test("a text selector with the same original value survives capture refresh", () => {
  const first = capture("obs-one", node("one:field", "", "text"));
  const selected = captureNativeSelection("session", first, "one:field");
  const second = capture("obs-two", node("two:field", "", "text", { }));
  assert.equal(rebindNativeSelection(selected, "session", second).nodeId, "two:field");
});

test("session changes cannot adopt a selection even if every capture and target field matches", () => {
  const first = capture("obs-one", node("one:field", "username"));
  const selected = captureNativeSelection("session", first, "one:field");
  assert.equal(rebindNativeSelection(selected, "new-session", first), null);
  assert.equal(rebindNativeSelection(selected, "new-session", capture("obs-two", node("two:field", "username"))), null);
  assert.equal(selectedNativeNode(null, "session", first), null);
  assert.equal(rebindNativeSelection(null, "session", first), null);
});

test("an App switch cannot adopt another App's same ID or even the same observation ID", () => {
  const first = capture("obs-one", node("one:field", "username"));
  const selected = captureNativeSelection("session", first, "one:field");
  assert.equal(selected.appContext, "dev.vilox.demo");
  const other = { ...capture("obs-two", node("two:field", "username")), appContext: "other.app" };
  assert.equal(rebindNativeSelection(selected, "session", other), null);
  assert.equal(selectedNativeNode(selected, "session", other), null);
  const sameCaptureID = { ...first, appContext: "other.app" };
  assert.equal(rebindNativeSelection(selected, "session", sameCaptureID), null);
  assert.equal(selectedNativeNode(selected, "session", sameCaptureID), null);
  assert.equal(rebindNativeSelection(selected, "session", { ...first, appContext: "" }), null);
});

test("refresh keeps the original selector and rejects unknown competitors and incomplete trees", () => {
  const before = capture("before", node("before:field", "username"));
  const intent = captureNativeSelection("session", before, "before:field");
  const after = capture("after", node("after:field", "username"));
  assert.deepEqual(prepareNativeSelection(intent, "session", before, after).selector, { id: "username" });
  for (const changed of [
    { ...after, treeComplete: false },
    { ...after, tree: [...after.tree, node("unknown", "", "", { unavailableFields: ["id"] })] },
    { ...after, tree: [node("after:field", "username", "", { unavailableFields: ["id"] })] },
  ]) {
    assert.equal(rebindNativeSelection(intent, "session", changed), null);
    assert.equal(prepareNativeSelection(intent, "session", before, changed), null);
  }
  assert.equal(captureNativeSelection("session", { ...before, treeComplete: false }, "before:field").selector, null);
});

test("semantic preparation rejects changed source, input history or native target semantics", () => {
  const before = capture("before", node("before:field", "username"));
  const intent = captureNativeSelection("session", before, "before:field");
  const after = capture("after", node("after:field", "username"));
  for (const field of ["deviceId", "epoch", "sessionId", "studioInstanceId", "inputStateHash", "appContext"])
    assert.equal(prepareNativeSelection(intent, "session", before, { ...after, [field]: "changed" }), null, field);
  for (const patch of [{ origin: { ...after.origin, holdId: "other" } }, { origin: { ...after.origin, connectionHash: "other" } },
    { origin: undefined }, { afterSettled: false },
    { tree: [node("after:field", "username", "", { inputProtection: "protected" })] },
    { tree: [node("after:field", "username", "", { role: "changed" })] }])
    assert.equal(prepareNativeSelection(intent, "session", before, { ...after, ...patch }), null);
  assert.equal(prepareNativeSelection(intent, "session", before, before), null);
  assert.equal(prepareNativeSelection(intent, "different-session", before, after), null);
});

test("preparation refuses known disabled or hidden targets without treating unavailable placeholders as facts", () => {
  const before = capture("before", node("before:field", "username"));
  const intent = captureNativeSelection("session", before, "before:field");
  for (const field of ["enabled", "visible"]) {
    const after = capture("after", node("after:field", "username", "", { [field]: false }));
    assert.equal(prepareNativeSelection(intent, "session", before, after), null);
    const unavailable = { ...after, tree: [{ ...after.tree[0], unavailableFields: [field] }] };
    assert.ok(prepareNativeSelection(intent, "session", before, unavailable));
  }
});

test("portable uniqueness covers all descendants rather than only adjacent siblings", () => {
  const one = node("one:child", "row", "first");
  const first = capture("obs-one", node("one:parent", "parent", "", { children: [one] }), node("one:other", "row", "second"));
  const selected = captureNativeSelection("session", first, one.nodeId);
  assert.deepEqual(selected.selector, { text: "first" });
  const second = capture("obs-two", node("two:parent", "parent", "", { children: [node("two:child", "row", "first")] }), node("two:other", "elsewhere", "first"));
  assert.equal(rebindNativeSelection(selected, "session", second), null);
});


test("combined portable predicates exclude proven mismatches but reject unknown competitors", () => {
  const target = node("target", "row", "selected");
  const selector = { id: "row", text: "selected" };
  assert.equal(uniqueNativeTarget([target,
    node("different-text", "", "different", { unavailableFields: ["id"] })], selector), target);
  assert.equal(uniqueNativeTarget([target,
    node("different-id", "other", "", { unavailableFields: ["text"] })], selector), target);
  assert.equal(uniqueNativeTarget([target,
    node("unknown-id", "", "selected", { unavailableFields: ["id"] })], selector), null);
  assert.equal(uniqueNativeTarget([target,
    node("unknown-text", "row", "", { unavailableFields: ["text"] })], selector), null);
});

test("semantic preparation compares optional input protection directly and preserves class/role uncertainty", () => {
  for (const inputProtection of [undefined, "unknown", "public", "protected"]) {
    const before = capture("before", node("before:field", "username", "", { inputProtection, class: "Input", role: "textField" }));
    const intent = captureNativeSelection("session", before, "before:field");
    const after = capture("after", node("after:field", "username", "", { inputProtection, class: "Input", role: "textField" }));
    assert.ok(prepareNativeSelection(intent, "session", before, after));
    for (const changedProtection of [undefined, "unknown", "public", "protected"])
      if (changedProtection !== inputProtection)
        assert.equal(prepareNativeSelection(intent, "session", before,
          { ...after, tree: [{ ...after.tree[0], inputProtection: changedProtection }] }), null);
    for (const field of ["class", "role"]) {
      assert.equal(prepareNativeSelection(intent, "session", before,
        { ...after, tree: [{ ...after.tree[0], unavailableFields: [field] }] }), null);
      assert.equal(prepareNativeSelection(intent, "session",
        { ...before, tree: [{ ...before.tree[0], unavailableFields: [field] }] }, after), null);
    }
  }
});
