import test from "node:test";
import assert from "node:assert/strict";
import { canvasPoint } from "../src/geometry.ts";
test("letterboxed device image maps physical coordinates and ignores padding", () => {
  const rect = { left: 10, top: 20, width: 300, height: 600 };
  assert.deepEqual(canvasPoint(160, 320, rect, [200, 200]), { x: 100, y: 100 });
  assert.equal(canvasPoint(160, 40, rect, [200, 200]), null);
  assert.equal(canvasPoint(310, 320, rect, [200, 200]), null);
  assert.deepEqual(
    canvasPoint(
      159,
      319,
      { left: 10, top: 20, width: 150, height: 300 },
      [300, 600],
    ),
    { x: 298, y: 598 },
  );
});
