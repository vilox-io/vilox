import test from "node:test";
import { fixtureResolve } from "./engine-resolve-fixture.mjs";
import assert from "node:assert/strict";
import { Locator, OpError, installRuntime } from "../dist/index.js";

let nodeSequence = 0;
const node = (id, bounds, children = [], extra = {}) => ({ nodeId: `${id}-${++nodeSequence}`, id, bounds, visible: true, enabled: true, children, ...extra });
let captures = 0;
const observation = (tree, extra = {}) => ({ obsId: `obs-${++captures}`, treeStructure: "hierarchical", captureSeq: String(captures),
  deviceId: "device", appContext: "dev.vilox.demo", epoch: "1", providerInstance: "native", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, privacyFingerprint: "b".repeat(64),
  inputStateHash: "settled-inputs", afterSettled: true, keyboardVisible: false,
  viewport: { physicalSize: [400, 800] }, tree, ...extra });
function contextFor(ui) {
  let latest;
  const observed = Object.getOwnPropertyDescriptor(ui, "observe").value;
  let read = observed;
  Object.defineProperty(ui, "observe", { get: () => async () => { latest = await read(); return latest; }, set: value => { read = value; }, configurable: true });
  ui.resolve = params => fixtureResolve(latest)(params);
  const controller = new AbortController();
  const state = { mode: "attempt", execution: { phase: "body", index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] }, root: "/isolated", tests: [], assets: {}, currentFile: "", signal: controller.signal, fenced: false, frozen: true };
  installRuntime(state);
  return { signal: controller.signal, ui, controller, state };
}

test("bounded scrolling uses the selected pane and exact observation; unknown gestures stop", async () => {
  let reads = 0;
  const gestures = [];
  const context = contextFor({
    observe: async () => ({ ...observation([
      node("left", [0, 100, 190, 500], gestures.length ? [node("end", [0, 300, 190, 350])] : [], { scrollable: true }),
      node("right", [210, 100, 400, 500], [node("end", [210, 300, 400, 350])]),
    ]), obsId: `obs-${++reads}` }),
    swipe: async params => { gestures.push(params); },
  });
  const left = new Locator(context, { id: "left" });
  await left.locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.deepEqual(gestures, [{ from: [95, 420], to: [95, 180], observationId: "obs-2" }]);
  reads = 0;
  gestures.length = 0;
  context.ui.swipe = async () => { throw new Error("INPUT_UNCERTAIN"); };
  await assert.rejects(left.locator({ id: "end" }).scrollIntoViewIfNeeded(), /INPUT_UNCERTAIN/);
  assert.equal(reads, 2, "uncertain input was followed by another observation or dispatch");
});

test("scroll waits through confirmed changing captures after one settled swipe without replaying it", async () => {
  let reads = 0, afterSwipeReads = 0;
  const gestures = [];
  const context = contextFor({
    observe: async () => {
      reads++;
      if (gestures.length && ++afterSwipeReads <= 2) throw new OpError("OBSERVATION_CAPTURE_CHANGED");
      return observation([node("pane", [0, 100, 190, 500], gestures.length ? [node("end", [0, 300, 190, 350])] : [], { scrollable: true })]);
    },
    swipe: async params => { gestures.push(params); },
  });
  await new Locator(context, { id: "pane" }).locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.equal(reads, 6, "success did not require two new stable captures after invalidation");
  for (const failure of [new Error("OBSERVATION_CAPTURE_CHANGED"), new OpError("OBSERVATION_CAPTURE_CONSISTENCY_FAILED")]) {
    context.ui.observe = async () => { throw failure; };
    await assert.rejects(new Locator(context, { id: "end" }).scrollIntoViewIfNeeded(), error => error === failure);
  }
  assert.equal(gestures.length, 1, "untyped change or real conflict dispatched a gesture");
});

test("bounds cannot manufacture native visibility or bypass viewport and ancestor clipping", async () => {
  let gestures = 0;
  const context = contextFor({ observe: async () => observation([]), swipe: async () => { gestures++; } });
  const locator = new Locator(context, { id: "end" });
  for (const tree of [
    [node("end", [0, 800, 100, 900])],
    [node("end", [0, 200, 100, 300], [], { visible: false })],
    [node("end", [0, 200, 100, 300], [], { visible: undefined })],
    [node("parent", [0, 0, 400, 100], [node("end", [0, 200, 100, 300])])],
    [node("parent", [0, 0, 0, 0], [node("end", [0, 200, 100, 300])], { visible: false })],
  ]) {
    context.ui.observe = async () => observation([node("root", [0, 0, 400, 800], tree)]);
    await assert.rejects(locator.scrollIntoViewIfNeeded({ maxSwipes: 0, timeoutMs: 40 }), /LOCATOR_SCROLL_TIMEOUT/);
  }
  assert.equal(gestures, 0);
  context.ui.observe = async () => observation([node("end", [0, 0, 10, 10]), node("end", [20, 0, 30, 10])]);
  await assert.rejects(locator.scrollIntoViewIfNeeded(), /LOCATOR_AMBIGUOUS/);
});

test("flat native captures retain global scrolling but cannot establish pane membership", async () => {
  let reads = 0;
  const gestures = [];
  const context = contextFor({
    observe: async () => { reads++; return observation([
      node("surface", [0, 0, 400, 800], [], { scrollable: true }),
      node("left", [0, 100, 190, 500]), node("right", [210, 100, 400, 500]),
      node("other", [210, 300, 400, 350], [], { text: "Repeated" }),
      ...(gestures.length ? [node("wanted", [0, 300, 190, 350], [], { text: "Repeated" })] : []),
    ], { treeStructure: "flat" }); },
    swipe: async params => { gestures.push(params); },
  });
  const left = new Locator(context, { id: "left" });
  await assert.rejects(left.locator({ text: "Repeated" }).count(), /UI_HIERARCHY_UNAVAILABLE/);
  await assert.rejects(left.locator({ text: "Repeated" }).scrollIntoViewIfNeeded(), /UI_HIERARCHY_UNAVAILABLE/);
  await assert.rejects(new Locator(context, { id: "wanted" }).scrollIntoViewIfNeeded({ container: left }), /UI_HIERARCHY_UNAVAILABLE/);
  assert.equal(gestures.length, 0, "flat geometry was used to infer subtree membership");
  await new Locator(context, { id: "wanted" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [200, 640]);
  assert.deepEqual(gestures[0].to, [200, 160]);
  assert.equal(await new Locator(context, { id: "wanted" }).count(), 1);
});

test("an empty hierarchical container never adopts a completely overlapping sibling", async () => {
  let inputs = 0;
  const context = contextFor({
    observe: async () => observation([node("root", [0, 0, 400, 800], [
      node("empty-pane", [0, 0, 400, 800]), node("outside", [0, 0, 400, 800], [], { text: "Outside" }),
    ])]),
    swipe: async () => { inputs++; }, tap: async () => { inputs++; },
  });
  const scoped = new Locator(context, { id: "empty-pane" }).locator({ id: "outside" });
  context.timeouts = { actionabilityMs: 40 };
  assert.equal(await scoped.count(), 0);
  assert.equal(await scoped.textContent(), undefined);
  await assert.rejects(scoped.click(), /ACTIONABILITY_TIMEOUT/);
  await assert.rejects(scoped.scrollIntoViewIfNeeded({ maxSwipes: 0, timeoutMs: 40 }), /LOCATOR_SCROLL_TIMEOUT/);
  assert.equal(inputs, 0);
});

test("native child visibility is independent of a structural ancestor's hit visibility", async () => {
  let inputs = 0;
  const context = contextFor({
    observe: async () => observation([node("pane", [0, 0, 100, 100], [node("child", [50, 50, 150, 150])], { visible: false })]),
    swipe: async () => { inputs++; },
  });
  const child = new Locator(context, { id: "pane" }).locator({ id: "child" });
  assert.equal(await child.count(), 1, "geometry or ancestor visibility changed descendant identity");
  await child.scrollIntoViewIfNeeded({ maxSwipes: 0 });
  await new Locator(context, { id: "child" }).scrollIntoViewIfNeeded({ maxSwipes: 0 });
  assert.equal(inputs, 0);
});

test("a native structural wrapper does not prevent scrolling its visible pane", async () => {
  const gestures = [];
  const context = contextFor({
    observe: async () => observation([node("wrapper", [0, 0, 400, 800], [
      node("pane", [0, 100, 200, 500], gestures.length ? [node("end", [0, 300, 190, 350])] : [], { scrollable: true }),
    ], { visible: false })]),
    swipe: async params => { gestures.push(params); },
  });
  await new Locator(context, { id: "pane" }).locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [100, 420]);
  assert.deepEqual(gestures[0].to, [100, 180]);
  for (const extra of [{ enabled: false }, { bounds: [0, 0, 400, 100] }]) {
    context.ui.observe = async () => observation([node("wrapper", [0, 0, 400, 800], [
      node("pane", [0, 100, 200, 500], [node("end", [0, 300, 190, 350])]),
    ], { visible: false, ...extra })]);
    await assert.rejects(new Locator(context, { id: "pane" }).locator({ id: "end" }).scrollIntoViewIfNeeded({ timeoutMs: 40 }), /LOCATOR_SCROLL_(TIMEOUT|CONTAINER_UNAVAILABLE)/);
  }
  assert.equal(gestures.length, 1, "disabled or clipped ancestors admitted another gesture");
});

test("a zero-area structural ancestor cannot produce drag coordinates", async () => {
  let inputs = 0;
  const context = contextFor({
    observe: async () => observation([node("wrapper", [0, 0, 0, 0], [
      node("source", [0, 100, 100, 200], [], { sensitive: false }),
      node("target", [200, 100, 300, 200], [], { sensitive: false }),
    ], { visible: false })]),
    drag: async () => { inputs++; },
  });
  await assert.rejects(new Locator(context, { id: "source" }).dragTo(new Locator(context, { id: "target" }), { timeoutMs: 1000 }), /LOCATOR_CAPTURE_GEOMETRY_REQUIRED/);
  assert.equal(inputs, 0);
});

test("missing structure is rejected rather than guessed from children", async () => {
  let inputs = 0;
  const context = contextFor({
    observe: async () => observation([node("pane", [0, 0, 100, 100], [node("child", [0, 0, 50, 50])])], { treeStructure: undefined }),
    swipe: async () => { inputs++; },
  });
  const child = new Locator(context, { id: "pane" }).locator({ id: "child" });
  await assert.rejects(child.count(), /NATIVE_TREE_STRUCTURE_INVALID/);
  await assert.rejects(child.scrollIntoViewIfNeeded(), /ACTIONABILITY_OBSERVATION_INVALID/);
  assert.equal(inputs, 0);
});

test("scroll waits for real subtree geometry and keyboard to stabilize, ignoring unrelated text", async () => {
  captures = 0;
  let reads = 0;
  const gestures = [];
  const context = contextFor({
    observe: async () => {
      reads++;
      const bottom = reads === 1 ? 500 : 600;
      return observation([node("surface", [0, 100, 200, bottom], [
        node("clock", [0, 100, 100, 120], [], { text: `clock ${reads}` }),
        ...(gestures.length ? [node("end", [0, 300, 190, 350])] : []),
      ], { scrollable: true })], { keyboardVisible: reads !== 1, inputStateHash: gestures.length ? "after-swipe" : "settled-inputs" });
    },
    swipe: async params => { gestures.push(params); },
  });
  await new Locator(context, { id: "surface" }).locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.deepEqual(gestures, [{ from: [100, 500], to: [100, 200], observationId: "obs-3" }]);
  assert.equal(reads, 5, "each new gesture has its own post-input stable capture pair");
});

test("scope ancestors clip the scroll surface while a sibling cannot satisfy its target", async () => {
  const gestures = [];
  const context = contextFor({
    observe: async () => observation([node("outer", [0, 0, 100, 100], [
      node("pane", [0, 0, 200, 200], gestures.length ? [node("end", [0, 30, 80, 60])] : [node("row", [0, 0, 80, 20])], { scrollable: true }),
      node("sibling", [0, 0, 100, 100], [node("end", [0, 10, 80, 20])]),
    ])]),
    swipe: async params => { gestures.push(params); },
  });
  await new Locator(context, { id: "outer" }).locator({ id: "pane" }).locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [50, 80]);
  assert.deepEqual(gestures[0].to, [50, 20]);
});

test("missing keyboard state and absent native roots cannot become a synthetic ready surface", async () => {
  for (const shape of ["keyboard", "roots", "visibility"]) {
    let inputs = 0;
    const context = contextFor({
      observe: async () => observation(shape === "roots" ? [] : [node("root", [0, 0, 400, 800], [],
        shape === "visibility" ? { visible: undefined } : {})], shape === "keyboard" ? { keyboardVisible: undefined } : {}),
      swipe: async () => { inputs++; },
    });
    await assert.rejects(new Locator(context, { id: "end" }).scrollIntoViewIfNeeded({ timeoutMs: 40 }), /LOCATOR_SCROLL_TIMEOUT/);
    assert.equal(inputs, 0);
  }
});

test("one scroll deadline includes a slow observation and abort stops the whole owned operation", async () => {
  let release;
  const pending = new Promise(resolve => { release = resolve; });
  let reads = 0, inputs = 0;
  const context = contextFor({ observe: async () => { reads++; return pending; }, swipe: async () => { inputs++; } });
  await assert.rejects(new Locator(context, { id: "end" }).scrollIntoViewIfNeeded({ timeoutMs: 25 }), /LOCATOR_SCROLL_TIMEOUT/);
  assert.equal(reads, 1);
  release(observation([node("root", [0, 0, 400, 800])]));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(inputs, 0);

  let sampled;
  const first = new Promise(resolve => { sampled = resolve; });
  const active = contextFor({
    observe: async () => { sampled(); return observation([node("root", [0, 0, 400, 800])]); },
    swipe: async () => { inputs++; },
  });
  const scroll = new Locator(active, { id: "end" }).scrollIntoViewIfNeeded();
  await first;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(active.state.execution.pending.size, 1, "scroll preparation escaped the author drain");
  active.controller.abort();
  await assert.rejects(scroll, error => error.code === "ACTIONABILITY_ABORTED");
  assert.equal(active.state.execution.pending.size, 0);
  assert.equal(inputs, 0);
});

test("native pre-effect rejection is surfaced without observation or input retry", async () => {
  let reads = 0, inputs = 0;
  const rejection = new Error("INPUT_REJECTED");
  const context = contextFor({
    observe: async () => { reads++; return observation([node("root", [0, 0, 400, 800], [], { scrollable: true })]); },
    swipe: async () => { inputs++; throw rejection; },
  });
  await assert.rejects(new Locator(context, { id: "end" }).scrollIntoViewIfNeeded(), error => error === rejection);
  assert.equal(reads, 2);
  assert.equal(inputs, 1);
});

test("a visible decoration cannot authorize a swipe while its real scroll surface is offscreen", async () => {
  let reads = 0;
  const gestures = [];
  const context = contextFor({
    observe: async () => {
      reads++;
      const ready = reads > 2;
      return observation([node("decoration", [0, 0, 400, 800], [
        node("pane", ready ? [0, 100, 400, 700] : [400, 0, 400, 800],
          gestures.length ? [node("end", [0, 400, 100, 450])] : [],
          { scrollable: true, visible: ready }),
      ])]);
    },
    swipe: async params => { assert.equal(reads, 4); gestures.push(params); },
  });
  await new Locator(context, { id: "decoration" }).locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.deepEqual(gestures, [{ from: [200, 580], to: [200, 220], observationId: `obs-${captures - 2}` }]);
  assert.equal(reads, 6, "two unusable captures must be followed by two real stable surface reads");
});

test("an offscreen target uses its nearest real scroll ancestor, never a sibling pane", async () => {
  const gestures = [];
  let reads = 0;
  const context = contextFor({
    observe: async () => {
      reads++;
      return observation([node("wrapper", [0, 0, 400, 800], [
        node("outer", [0, 50, 200, 750], [
          node("inner", [0, 100, 200, 500], [node("row", [0, 200, 100, 250]),
            node("end", [0, 300, 100, 350], [], { visible: gestures.length > 0 })],
            { visible: false, scrollable: true }),
        ], { scrollable: true }),
        node("sibling", [200, 100, 400, 500], [], { scrollable: true }),
      ], { visible: false })]);
    },
    swipe: async params => { gestures.push(params); },
  });
  // A non-hittable structural scroll wrapper can have actual visible children.
  await new Locator(context, { id: "end" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [100, 420]);
  assert.deepEqual(gestures[0].to, [100, 180]);

  context.ui.observe = async () => observation([node("root", [0, 0, 400, 800], [
    node("end", [0, 800, 100, 800], [], { visible: false }),
    node("unrelated-pane", [0, 100, 400, 500], [], { scrollable: true }),
  ])]);
  await assert.rejects(new Locator(context, { id: "end" }).scrollIntoViewIfNeeded({ timeoutMs: 40 }), /LOCATOR_SCROLL_TIMEOUT/);
  assert.equal(gestures.length, 1, "an unrelated sibling cannot scroll a known target");
});

test("missing targets require one known scroll surface or an explicit pane", async () => {
  let inputs = 0;
  const context = contextFor({
    observe: async () => observation([
      node("left", [0, 100, 190, 500], [], { scrollable: true }),
      node("right", [210, 100, 400, 500], [], { scrollable: true }),
    ]),
    swipe: async () => { inputs++; },
  });
  await assert.rejects(new Locator(context, { id: "missing" }).scrollIntoViewIfNeeded(), /LOCATOR_SCROLL_CONTAINER_AMBIGUOUS/);
  assert.equal(inputs, 0);
  for (const extra of [{}, { scrollable: false }, { scrollable: true, unavailableFields: ["scrollable"] }]) {
    context.ui.observe = async () => observation([node("decoration", [0, 0, 400, 800], [], extra)]);
    await assert.rejects(new Locator(context, { id: "missing" }).scrollIntoViewIfNeeded({ timeoutMs: 40 }), /LOCATOR_SCROLL_TIMEOUT/);
  }
  assert.equal(inputs, 0, "native scrollability cannot be inferred from a visible full-screen rectangle");
  const gestures = [];
  context.ui.observe = async () => observation([node("custom-pane", [10, 100, 190, 500],
    gestures.length ? [node("missing", [20, 200, 100, 250])] : [])]);
  context.ui.swipe = async params => { gestures.push(params); };
  await new Locator(context, { id: "missing" }).scrollIntoViewIfNeeded({ container: new Locator(context, { id: "custom-pane" }) });
  assert.equal(gestures.length, 1, "an explicit author-selected custom surface does not invent native scrollability");
  assert.deepEqual(gestures[0].from, [100, 420]);
  assert.deepEqual(gestures[0].to, [100, 180]);
});

test("a nested scrollable text field does not compete with the outer page for an unmaterialized target", async () => {
  const gestures = [];
  const context = contextFor({
    observe: async () => observation([node("list", [0, 100, 400, 700], [
      node("input", [10, 200, 390, 250], [], { scrollable: true, editable: true }),
      ...(gestures.length ? [node("end", [10, 500, 100, 550])] : []),
    ], { scrollable: true })]),
    swipe: async params => { gestures.push(params); },
  });
  await new Locator(context, { id: "end" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [200, 580]);
  assert.deepEqual(gestures[0].to, [200, 220]);
  context.ui.observe = async () => observation([
    node("list", [0, 100, 400, 700], [], { scrollable: true }),
    node("input", [10, 200, 390, 250], [], { scrollable: true, editable: true }),
  ], { treeStructure: "flat" });
  await assert.rejects(new Locator(context, { id: "missing" }).scrollIntoViewIfNeeded(), /LOCATOR_SCROLL_CONTAINER_AMBIGUOUS/);
  assert.equal(gestures.length, 1, "flat geometry cannot establish that the field is inside the list");
});

test("an offscreen inner region can be brought into view only by a usable true ancestor", async () => {
  const gestures = [];
  const context = contextFor({
    observe: async () => observation([node("outer", [0, 100, 200, 700], [
      node("heading", [0, 100, 200, 150]),
      node("inner", gestures.length ? [0, 200, 200, 600] : [200, 200, 200, 600], [
        node("end", [10, 300, 100, 350], [], { visible: gestures.length > 0 }),
      ], { scrollable: true, visible: gestures.length > 0 }),
    ], { scrollable: true }), node("sibling", [200, 100, 400, 700], [], { scrollable: true })]),
    swipe: async params => { gestures.push(params); },
  });
  await new Locator(context, { id: "outer" }).locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [100, 580]);
  assert.deepEqual(gestures[0].to, [100, 220]);
});

test("compound locators retain required scopes and never borrow a sibling scroll region", async () => {
  const gestures = [];
  let leftReady = false, latest;
  const context = contextFor({
    observe: async () => latest = observation([
      node("left", [0, 100, 190, 500], gestures.length ? [node("end", [0, 300, 100, 350], [], { role: "button" })] : [], { scrollable: leftReady }),
      node("right", [210, 100, 400, 500], [], { scrollable: true }),
    ]),
    swipe: async params => { gestures.push(params); },
  });
  const left = new Locator(context, { id: "left" }).locator({ id: "end" });
  const scoped = left.and(new Locator(context, { role: "button" }));
  const mixedUnion = left.or(new Locator(context, { id: "unscoped-alternative" }));
  const right = new Locator(context, { id: "right" }).locator({ id: "end" });
  const boundedUnion = left.or(right), disjointIntersection = left.and(right);
  // Script exact Engine answers; this test does not implement another AST matcher.
  const answers = new Map([
    [JSON.stringify(scoped.selector), () => latest.tree[0].children ?? []],
    [JSON.stringify(mixedUnion.selector), () => latest.tree[0].id === "unscoped-alternative" ? [latest.tree[0]] : latest.tree[0].children ?? []],
    [JSON.stringify(boundedUnion.selector), () => latest.tree[0].children ?? []],
    [JSON.stringify(disjointIntersection.selector), () => []],
  ]);
  context.ui.resolve = async ({ observationId, queries }) => ({ observationId, results: await Promise.all(queries.map(async query => {
    const answer = answers.get(JSON.stringify(query.selector));
    return answer ? { queryId: query.queryId, nodeIds: answer().map(node => node.nodeId), complete: true, unavailableReasons: [] } :
      (await fixtureResolve(latest)({ observationId, queries: [query] })).results[0];
  })) });
  await assert.rejects(scoped.scrollIntoViewIfNeeded({ timeoutMs: 40 }), /LOCATOR_SCROLL_TIMEOUT/);
  assert.equal(gestures.length, 0);
  leftReady = true;
  await scoped.scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [95, 420]);
  gestures.length = 0;
  await assert.rejects(disjointIntersection.scrollIntoViewIfNeeded({ timeoutMs: 40 }), /LOCATOR_SCROLL_TIMEOUT/);
  assert.equal(gestures.length, 0, "every necessary conjunctive scope must contain the chosen surface");
  await assert.rejects(mixedUnion.scrollIntoViewIfNeeded(), /LOCATOR_SCROLL_CONTAINER_AMBIGUOUS/);
  assert.equal(gestures.length, 0);
  await assert.rejects(boundedUnion.scrollIntoViewIfNeeded(), /LOCATOR_SCROLL_CONTAINER_AMBIGUOUS/);
  assert.equal(gestures.length, 0);
  // A fully resolved visible union needs no scroll region, even with mixed scope.
  context.ui.observe = async () => latest = observation([node("unscoped-alternative", [0, 0, 100, 50])]);
  await mixedUnion.scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 0);
});

test("JavaScript falsy and foreign container values cannot authorize viewport gestures", async () => {
  let reads = 0, inputs = 0;
  const context = contextFor({ observe: async () => { reads++; return observation([node("decoration", [0, 0, 400, 800])]); },
    swipe: async () => { inputs++; } });
  for (const container of [null, false, 0, "", {}, new Locator({ ...context }, { id: "foreign" })])
    await assert.rejects(new Locator(context, { id: "missing" }).scrollIntoViewIfNeeded({ container }), /LOCATOR_CONTEXT_MISMATCH/);
  assert.equal(reads, 0);
  assert.equal(inputs, 0);
});

test("a visible complete target does not depend on a broader inferred ancestor query", async () => {
  let latest, inputs = 0, queries = 0;
  const context = contextFor({
    observe: async () => latest = observation([node("pane", [0, 100, 400, 700], [node("end", [10, 200, 100, 250])], { role: "list" }),
      node("unrelated", [0, 0, 100, 50], [], { unavailableFields: ["role"] })]),
    swipe: async () => { inputs++; },
  });
  const target = new Locator(context, { role: "list" }).locator({ id: "end" });
  context.ui.resolve = async ({ observationId, queries: requested }) => ({ observationId, results: requested.map(query => {
    queries++;
    if (JSON.stringify(query.selector) === JSON.stringify(target.selector))
      return { queryId: query.queryId, nodeIds: [latest.tree[0].children[0].nodeId], complete: true, unavailableReasons: [] };
    assert.deepEqual(query.selector, { role: "list" });
    return { queryId: query.queryId, nodeIds: [latest.tree[0].nodeId], complete: false, unavailableReasons: ["SELECTOR_FACTS_UNAVAILABLE"] };
  }) });
  await target.scrollIntoViewIfNeeded();
  assert.equal(inputs, 0);
  assert.equal(queries, 2, "only the full target query is needed for each stable read; the final same-capture lookup reuses its answer");
});

test("multiple inferred ancestors preserve target uniqueness rather than requiring ancestor uniqueness", async () => {
  const gestures = [];
  const context = contextFor({
    observe: async () => observation([
      node("pane", [0, 100, 190, 500], [node("end", [0, 300, 100, 350], [], { visible: gestures.length > 0 })], { scrollable: true }),
      node("pane", [210, 100, 400, 500], [], { scrollable: true }),
    ]),
    swipe: async params => { gestures.push(params); },
  });
  await new Locator(context, { id: "pane" }).locator({ id: "end" }).scrollIntoViewIfNeeded();
  assert.equal(gestures.length, 1);
  assert.deepEqual(gestures[0].from, [95, 420]);
  assert.deepEqual(gestures[0].to, [95, 180]);
});
