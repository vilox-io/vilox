import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";

let temporary, createCanvasGesture;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-canvas-gesture-"));
  const output = join(temporary, "gesture.mjs");
  await build({ entryPoints: [resolve("src/canvas-gesture.ts")], outfile: output, bundle: true, format: "esm", platform: "node" });
  ({ createCanvasGesture } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const element = {};
const surface = (patch = {}) => ({ sessionKey: "session", observationId: "capture", viewport: "physical:200x400",
  physicalSize: [200, 400], image: "canonical-png", element, rect: { left: 10, top: 20, width: 100, height: 200 }, ...patch });
const pointer = (patch = {}) => ({ pointerId: 1, pointerType: "mouse", isPrimary: true, button: 0, buttons: 1,
  clientX: 35, clientY: 70, timeStamp: 1000, ...patch });
function start() { const gesture = createCanvasGesture(); assert.equal(gesture.begin(surface(), pointer()), true); return gesture; }
function up(patch = {}) { return pointer({ buttons: 0, timeStamp: 1500, ...patch }); }

test("one complete gesture maps physical integer endpoints and rounds actual elapsed time", () => {
  const gesture = start();
  gesture.move(surface(), pointer({ clientX: 60.4, clientY: 120.6, timeStamp: 1300 }));
  assert.deepEqual(gesture.finish(surface(), up({ clientX: 80.4, clientY: 170.6, timeStamp: 1543.7 })),
    { operation: "swipe", params: { from: [50, 100], to: [140, 301], durationMs: 544 } });
  assert.equal(gesture.finish(surface(), up()), null);
});
test("sub-threshold click stays a tap while exactly six CSS pixels is a swipe", () => {
  assert.deepEqual(start().finish(surface(), up({ clientX: 40.9 })), { operation: "tap", params: { x: 61, y: 100 } });
  assert.equal(start().finish(surface(), up({ clientX: 41 })).operation, "swipe");
});
test("maximum excursion is retained when a drag returns near or exactly to its origin", () => {
  for (const end of [35, 35.2]) {
    const gesture = start(); gesture.move(surface(), pointer({ clientX: 70, timeStamp: 1200 }));
    assert.deepEqual(gesture.finish(surface(), up({ clientX: end })), { cancelled: "returned" });
  }
  const gesture = start(); gesture.move(surface(), pointer({ clientX: 70, timeStamp: 1200 }));
  assert.equal(gesture.finish(surface(), up({ clientX: 36 })).operation, "swipe");
});
test("swipe durations outside the native range are rejected without clamping or falling back to tap", () => {
  for (const duration of [99, 3001]) assert.deepEqual(start().finish(surface(), up({ clientX: 70, timeStamp: 1000 + duration })), { cancelled: "duration" });
  for (const duration of [100, 3000]) assert.equal(start().finish(surface(), up({ clientX: 70, timeStamp: 1000 + duration })).params.durationMs, duration);
});
test("all capture binding and surface geometry changes invalidate a gesture", () => {
  for (const patch of [{ sessionKey: "next" }, { observationId: "next" }, { viewport: "rotated" }, { image: "next" },
    { element: {} }, { physicalSize: [400, 200] }, { rect: { left: 11, top: 20, width: 100, height: 200 } },
    { rect: { left: 10, top: 20, width: 101, height: 200 } }]) {
    assert.deepEqual(start().finish(surface(patch), up()), { cancelled: "surface" });
  }
});
test("leaving an image or letterbox cancels even after returning inside", () => {
  const gesture = start(); assert.equal(gesture.move(surface(), pointer({ clientX: 9, timeStamp: 1200 })), "outside");
  assert.equal(gesture.finish(surface(), up()), null);
  const letterbox = surface({ rect: { left: 0, top: 0, width: 200, height: 200 } });
  assert.equal(createCanvasGesture().begin(letterbox, pointer({ clientX: 25, clientY: 100 })), false);
});
test("non-primary or non-left pointers and changed pointer identity cannot dispatch", () => {
  for (const patch of [{ isPrimary: false }, { button: 2, buttons: 2 }, { buttons: 3 }, { pointerType: "unknown" }]) {
    assert.equal(createCanvasGesture().begin(surface(), pointer(patch)), false);
  }
  for (const patch of [{ pointerId: 2 }, { isPrimary: false }, { pointerType: "touch" }, { button: 2 }, { buttons: 1 }]) {
    assert.deepEqual(start().finish(surface(), up(patch)), { cancelled: "pointer" });
  }
  const gesture = start(); assert.equal(gesture.begin(surface(), pointer({ pointerId: 2 })), false);
  assert.equal(gesture.finish(surface(), up()), null);
});
test("invalid coordinates, dimensions, clocks and explicit cancellation never produce input", () => {
  for (const patch of [{ clientX: NaN }, { clientY: Infinity }, { timeStamp: NaN }]) {
    assert.equal(createCanvasGesture().begin(surface(), pointer(patch)), false);
  }
  for (const patch of [{ physicalSize: [0, 400] }, { physicalSize: [200, 400.5] }, { rect: { left: NaN, top: 0, width: 100, height: 200 } }]) {
    assert.equal(createCanvasGesture().begin(surface(patch), pointer()), false);
  }
  assert.deepEqual(start().finish(surface(), up({ timeStamp: 999 })), { cancelled: "clock" });
  const gesture = start(); gesture.cancel(); assert.equal(gesture.finish(surface(), up()), null);
});
