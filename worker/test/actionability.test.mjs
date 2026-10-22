import test from "node:test";
import assert from "node:assert/strict";
import { waitForActionability } from "../dist/actionability.js";

const target = (capture, x = 20, overrides = {}) => ({
  nodeId: `${capture}:target`, id: "button", text: "Continue", class: "Button", package: "dev.vilox.demo",
  bounds: [x, 20, x + 40, 60], visible: true, enabled: true, sensitive: false, clickable: false, ...overrides,
});
const frame = (seq, x = 20, overrides = {}) => ({
  obsId: `obs-${seq}`, treeStructure: "hierarchical", captureSeq: String(seq), deviceId: "device", appContext: "dev.vilox.demo", epoch: "1",
  providerInstance: "native", studioInstanceId: "studio", origin: { holdId: "hold", connectionHash: "a".repeat(64) }, privacyFingerprint: "b".repeat(64), inputStateHash: "inputs-settled", afterSettled: true,
  viewport: { physicalSize: [320, 640], logicalSize: [320, 640], orientation: "portrait", transform: [1, 0, 0, 1, 0, 0] },
  tree: [target(seq, x)], ...overrides,
});
function prepare(frames, options = {}) {
  const calls = [], controller = new AbortController();
  const observe = async signal => {
    calls.push(signal);
    return structuredClone(frames[Math.min(calls.length - 1, frames.length - 1)]);
  };
  return {
    calls, controller,
    wait: extra => waitForActionability({ observe, resolve: observation => [observation.tree[0]], targetCount: 1,
      signal: controller.signal, timeoutMs: 1000, intervalMs: 16, ...options, ...extra }),
  };
}
const code = expected => error => error.code === expected;

test("moving target settles only after two genuinely new matching captures, returning the final capture", async () => {
  const f = prepare([frame(1, 320 - 40), frame(2, 25), frame(3, 20), frame(4, 20)]);
  const result = await f.wait();
  assert.equal(result.obsId, "obs-4");
  assert.equal(result.tree[0].nodeId, "4:target");
  assert.equal(f.calls.length, 4);
});

test("an invalidated read clears the stable candidate without changing identity or admitting a stale frame", async () => {
  const invalidated = Object.assign(new Error("controlled read invalidation"), { code: "OBSERVATION_CAPTURE_CHANGED" });
  const captures = [frame(1), invalidated, frame(1), frame(2), frame(3)];
  let reads = 0;
  const controller = new AbortController();
  const result = await waitForActionability({
    observe: async () => { const capture = captures[reads++]; if (capture instanceof Error) throw capture; return capture; },
    isCaptureChanged: error => error === invalidated,
    resolve: capture => [capture.tree[0]], targetCount: 1, signal: controller.signal, timeoutMs: 1000, intervalMs: 16,
  });
  assert.equal(result.obsId, "obs-3");
  assert.equal(reads, 5, "a discarded read or repeated old capture contributed stability");
});

test("read invalidation does not reset identity checks or the original wait budget", async () => {
  const invalidated = new Error("discarded read");
  const controller = new AbortController();
  let reads = 0;
  const options = { isCaptureChanged: error => error === invalidated, resolve: capture => [capture.tree[0]],
    targetCount: 1, signal: controller.signal, timeoutMs: 60, intervalMs: 16 };
  await assert.rejects(waitForActionability({ ...options, observe: async () => { reads++; throw invalidated; } }), code("ACTIONABILITY_TIMEOUT"));
  const completed = reads;
  await new Promise(resolve => setTimeout(resolve, 30));
  assert.equal(reads, completed, "expired wait kept reading");
  reads = 0;
  await assert.rejects(waitForActionability({ ...options, timeoutMs: 1000, observe: async () => {
    reads++;
    if (reads === 2) throw invalidated;
    return reads === 1 ? frame(1) : frame(2, 20, { epoch: "2" });
  } }), code("ACTIONABILITY_IDENTITY_CHANGED"));
  assert.equal(reads, 3);
});

test("read cancellation and unclassified capture failures terminate without another sample", async () => {
  const invalidated = new Error("discarded read");
  const controller = new AbortController();
  let reads = 0;
  const options = { resolve: capture => [capture.tree[0]], targetCount: 1, signal: controller.signal, timeoutMs: 1000, intervalMs: 16 };
  for (const error of [invalidated, new Error("OBSERVATION_CAPTURE_CONSISTENCY_FAILED"), new Error("ENGINE_UNREACHABLE")]) {
    reads = 0;
    await assert.rejects(waitForActionability({ ...options, observe: async () => { reads++; throw error; } }), actual => actual === error);
    assert.equal(reads, 1);
  }
  reads = 0;
  await assert.rejects(waitForActionability({ ...options, isCaptureChanged: error => error === invalidated,
    observe: async () => { reads++; controller.abort(); throw invalidated; } }), code("ACTIONABILITY_ABORTED"));
  assert.equal(reads, 1);
});

test("changing unrelated clock text does not block a stable button and clickable is not universally required", async () => {
  const a = frame(1), b = frame(2);
  a.tree.push({ ...target(1), id: "clock", text: "12:00:01" });
  b.tree.push({ ...target(2), id: "clock", text: "12:00:02" });
  const f = prepare([a, b]);
  assert.equal((await f.wait()).obsId, "obs-2");
  assert.equal(f.calls.length, 2);
});

test("a selected target's text remains part of element actionability", async () => {
  const snapshots = [frame(1), frame(2), frame(3)];
  snapshots[1].tree[0].text = "Changed target";
  snapshots[2].tree[0].text = "Changed target";
  const f = prepare(snapshots);
  assert.equal((await f.wait()).obsId, "obs-3");
  assert.equal(f.calls.length, 3);
});

test("same observation copies and a renamed envelope of the same native capture do not count twice", async () => {
  const sameCapture = frame(1, 20, { obsId: "another-envelope" });
  const f = prepare([frame(1), frame(1), sameCapture, frame(2)]);
  assert.equal((await f.wait()).obsId, "obs-2");
  assert.equal(f.calls.length, 4);
});

test("reused observation id with another capture and regressing native capture are rejected", async () => {
  const reused = prepare([frame(1), frame(2, 20, { obsId: "obs-1" })]);
  await assert.rejects(reused.wait(), code("ACTIONABILITY_CAPTURE_CONFLICT"));
  const regressed = prepare([frame(2, 25), frame(1)]);
  await assert.rejects(regressed.wait(), code("ACTIONABILITY_CAPTURE_REGRESSED"));
});

test("a duplicate capture cannot silently change the chosen target facts", async () => {
  const f = prepare([frame(1, 25), frame(1, 20)]);
  await assert.rejects(f.wait(), code("ACTIONABILITY_CAPTURE_CONFLICT"));
});

test("uint64 sequences above Number precision stay distinct and bounded", async () => {
  const f = prepare([frame("9007199254740992"), frame("9007199254740993")]);
  assert.equal((await f.wait()).captureSeq, "9007199254740993");
  for (const invalid of ["0", "01", "-1", "1e3", "18446744073709551616", 2]) {
    await assert.rejects(prepare([frame(1, 20, { captureSeq: invalid })]).wait(), code("ACTIONABILITY_OBSERVATION_INVALID"));
  }
});

test("origin or input-state changes fail immediately without accepting a new authorization context", async () => {
  for (const field of ["deviceId", "appContext", "epoch", "providerInstance", "studioInstanceId", "inputStateHash"]) {
    const f = prepare([frame(1), frame(2, 20, { [field]: "changed" })]);
    await assert.rejects(f.wait(), code("ACTIONABILITY_IDENTITY_CHANGED"));
    assert.equal(f.calls.length, 2);
  }
  const changed = frame(2); changed.viewport.transform[4] = 10;
  await assert.rejects(prepare([frame(1), changed]).wait(), code("ACTIONABILITY_IDENTITY_CHANGED"));
  await assert.rejects(prepare([frame(1), frame(2, 20, { treeStructure: "flat" })]).wait(), code("ACTIONABILITY_IDENTITY_CHANGED"));
  for (const treeStructure of [undefined, "", "unknown"]) {
    await assert.rejects(prepare([frame(1, 20, { treeStructure })]).wait(), code("ACTIONABILITY_OBSERVATION_INVALID"));
  }
});

test("unsettled frames neither establish a first origin nor contribute a stable sample", async () => {
  const before = frame(99, 20, { appContext: "unsettled-app", afterSettled: false });
  const f = prepare([before, frame(1), frame(2, 20, { afterSettled: false }), frame(3), frame(4)]);
  assert.equal((await f.wait()).obsId, "obs-4");
  assert.equal(f.calls.length, 5);
  const changed = prepare([frame(1), frame(2, 20, { afterSettled: false, inputStateHash: "new-input" })]);
  await assert.rejects(changed.wait(), code("ACTIONABILITY_IDENTITY_CHANGED"));
});

test("invisible, disabled, missing or empty targets clear stability instead of authorizing input", async () => {
  for (const unavailable of [undefined, target(2, 20, { enabled: false }), target(2, 20, { visible: false }), target(2, 20, { bounds: [20, 20, 20, 60] })]) {
    const f = prepare([frame(1), frame(2, 20, { tree: [unavailable] }), frame(3), frame(4)]);
    assert.equal((await f.wait()).obsId, "obs-4");
    assert.equal(f.calls.length, 4);
  }
});

test("drag source and destination must be stable together in the same two captures", async () => {
  const frames = [frame(1), frame(2), frame(3), frame(4)];
  frames.forEach((observation, index) => observation.tree.push(target(index + 1, index === 0 ? 100 : 110, { id: "destination" })));
  frames[2].tree[0] = target(3, 25);
  frames[3].tree[0] = target(4, 25);
  const f = prepare(frames, { targetCount: 2, resolve: observation => [observation.tree[0], observation.tree[1]] });
  assert.equal((await f.wait()).obsId, "obs-4");
  assert.equal(f.calls.length, 4);
  const missingSlot = prepare([frame(1)], { targetCount: 2 });
  await assert.rejects(missingSlot.wait(), code("ACTIONABILITY_RESOLUTION_INVALID"));
});

test("protected values are never accessed and target native state changes require another stable pair", async () => {
  let read = 0;
  const snapshots = [frame(1), frame(2), frame(3)];
  snapshots.forEach(observation => {
    observation.tree[0].sensitive = true;
    Object.defineProperty(observation.tree[0], "value", { get() { read++; throw new Error("protected value read"); } });
  });
  snapshots[0].tree[0].checked = false;
  snapshots[1].tree[0].checked = true;
  snapshots[2].tree[0].checked = true;
  let calls = 0;
  const result = await waitForActionability({ observe: async () => snapshots[calls++], resolve: observation => [observation.tree[0]], targetCount: 1,
    signal: new AbortController().signal, intervalMs: 16, timeoutMs: 1000 });
  assert.equal(result.obsId, "obs-3");
  assert.equal(read, 0);
});

test("malformed geometry, missing origin and resolver ambiguity are not treated as temporary readiness", async () => {
  for (const bounds of [[20, 20, 10, 60], [-1, 20, 40, 60], [20, 20, 500, 60], [20, NaN, 40, 60]]) {
    await assert.rejects(prepare([frame(1, 20, { tree: [target(1, 20, { bounds })] })]).wait(), code("ACTIONABILITY_TARGET_INVALID"));
  }
  await assert.rejects(prepare([frame(1, 20, { providerInstance: "" })]).wait(), code("ACTIONABILITY_OBSERVATION_INVALID"));
  for (const origin of [undefined, {}, { holdId: "", connectionHash: "a".repeat(64) }, { holdId: "hold", connectionHash: "bad" }]) {
    await assert.rejects(prepare([frame(1, 20, { origin })]).wait(), code("ACTIONABILITY_OBSERVATION_INVALID"));
  }
  const ambiguous = new Error("LOCATOR_AMBIGUOUS");
  await assert.rejects(prepare([frame(1)], { resolve: () => { throw ambiguous; } }).wait(), error => error === ambiguous);
});

test("control ownership, carrier generation and privacy changes terminate a stable wait", async () => {
  for (const changed of [
    { origin: { holdId: "another-hold", connectionHash: "a".repeat(64) } },
    { origin: { holdId: "hold", connectionHash: "c".repeat(64) } },
    { privacyFingerprint: "c".repeat(64) },
  ]) {
    const f = prepare([frame(1), frame(2, 20, changed)]);
    await assert.rejects(f.wait(), code("ACTIONABILITY_IDENTITY_CHANGED"));
    assert.equal(f.calls.length, 2);
  }
});

test("abort before observation and during sampling admits no further callback", async () => {
  const before = prepare([frame(1)]); before.controller.abort();
  await assert.rejects(before.wait(), code("ACTIONABILITY_ABORTED")); assert.equal(before.calls.length, 0);
  const after = prepare([frame(1), frame(2)]);
  await assert.rejects(after.wait({ observe: async () => { after.calls.push(true); after.controller.abort(); return frame(1); } }), code("ACTIONABILITY_ABORTED"));
  assert.equal(after.calls.length, 1);
});

test("abort during the observation interval interrupts it without waiting for another read", async () => {
  const f = prepare([frame(1), frame(2)]);
  let entered;
  const firstRead = new Promise(resolve => { entered = resolve; });
  const result = f.wait({ intervalMs: 100, observe: async () => { f.calls.push(true); entered(); return frame(1); } });
  await firstRead;
  await new Promise(resolve => setImmediate(resolve));
  f.controller.abort();
  await assert.rejects(result, error => error.code === "ACTIONABILITY_ABORTED" && error.name === "AbortError");
  assert.equal(f.calls.length, 1);
});

test("deadline includes a slow observation ignoring AbortSignal and stops further reads", async () => {
  const f = prepare([frame(1)]);
  let complete;
  const pending = new Promise(resolve => { complete = resolve; });
  await assert.rejects(f.wait({ timeoutMs: 25, observe: async signal => { f.calls.push(signal); return pending; } }), code("ACTIONABILITY_TIMEOUT"));
  assert.equal(f.calls.length, 1);
  assert.equal(f.calls[0].aborted, true);
  complete(frame(1));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(f.calls.length, 1);
});

test("duplicate captures expire within the total budget and observation errors are not retried", async () => {
  const f = prepare([frame(1)], { timeoutMs: 40 });
  await assert.rejects(f.wait(), code("ACTIONABILITY_TIMEOUT"));
  assert.ok(f.calls.length >= 1 && f.calls.length <= 3);
  const unavailable = new Error("NATIVE_NODE_GEOMETRY_INVALID");
  let calls = 0;
  await assert.rejects(prepare([frame(1)]).wait({ observe: async () => { calls++; throw unavailable; } }), error => error === unavailable);
  assert.equal(calls, 1);
});

test("sampling and total budgets are explicit and bounded", async () => {
  for (const options of [{ timeoutMs: 0 }, { timeoutMs: 120001 }, { intervalMs: 0 }, { intervalMs: 1001 }, { targetCount: 0 }, { targetCount: 9 }]) {
    const f = prepare([frame(1)]);
    await assert.rejects(f.wait(options), code("ACTIONABILITY_OPTIONS_INVALID"));
    assert.equal(f.calls.length, 0);
  }
});

test("a total timeout shorter than the sampling interval is a legal deadline", async () => {
  for (const timeoutMs of [1, 20, 50]) {
    const f = prepare([frame(1), frame(2)]);
    await assert.rejects(f.wait({ timeoutMs, intervalMs: 100 }), code("ACTIONABILITY_TIMEOUT"));
    assert.ok(f.calls.length <= 1, "a second read was admitted after the deadline");
  }
});
