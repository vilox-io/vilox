import assert from "node:assert/strict";
import test from "node:test";
import { encodePng } from "../dist/visual.js";
import { measureVisualHealth } from "../dist/visual-health.js";

function raster(width, height, paint) {
  const data = Buffer.alloc(width * height * 4, 255);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const [red, green, blue] = paint(x, y);
      const offset = (y * width + x) * 4;
      data[offset] = red;
      data[offset + 1] = green;
      data[offset + 2] = blue;
    }
  }
  return encodePng({ width, height, channels: 4, data });
}

test("solid white and black frames are not healthy", () => {
  for (const pixel of [[255, 255, 255], [0, 0, 0]]) {
    const result = measureVisualHealth(raster(16, 16, () => pixel));
    assert.equal(result.pass, false);
    assert.equal(result.uniqueColors, 1);
    assert.equal(result.dominantRatio, 1);
  }
});

test("rich content stays healthy after a one pixel change", () => {
  const paint = (x, y) => [(x * 17 + y * 3) % 255, (y * 13 + 40) % 255, (x * 9 + y * 7) % 255];
  const changed = (x, y) => x === 3 && y === 3 ? [1, 2, 3] : paint(x, y);
  for (const source of [paint, changed]) {
    const result = measureVisualHealth(raster(48, 48, source));
    assert.equal(result.pass, true, JSON.stringify(result));
  }
});

test("ignoreRegions remove a dominant blank area and keep outer content", () => {
  const png = raster(100, 100, (x, y) => {
    if (x === 0) return [(y * 3) % 256, (y * 5) % 256, 40 + (y % 180)];
    if (x === 1) return [(y * 7) % 256, 20 + (y % 200), (255 - y) % 256];
    return [255, 255, 255];
  });
  const blocked = measureVisualHealth(png);
  assert.equal(blocked.pass, false);
  assert.ok(blocked.dominantRatio > 0.97);
  const kept = measureVisualHealth(png, { ignoreRegions: [{ x1: 0.02, y1: 0, x2: 1, y2: 1 }] });
  assert.equal(kept.pass, true, JSON.stringify(kept));
});

test("minUniqueColors overrides the default color floor", () => {
  const colors = [[0, 0, 0], [255, 255, 255], [255, 0, 0], [0, 0, 255]];
  const png = raster(80, 80, (x, y) => colors[(y < 40 ? 0 : 2) + (x < 40 ? 0 : 1)]);
  const rejected = measureVisualHealth(png);
  assert.equal(rejected.pass, false);
  assert.equal(rejected.uniqueColors, 4);
  const accepted = measureVisualHealth(png, { minUniqueColors: 4 });
  assert.equal(accepted.pass, true, JSON.stringify(accepted));
});
