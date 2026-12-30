import assert from "node:assert/strict";
import test from "node:test";
import { matchTemplate, type TemplateMatchBounds } from "./template-reference.ts";
import { encodePng } from "../dist/visual.js";

const PATTERN_3X3 = [10, 200, 40, 120, 250, 80, 30, 170, 220];

function pngFromPixels(width: number, height: number, channels: number, pixels: number[]): Buffer {
  return encodePng({
    width,
    height,
    channels,
    data: Buffer.from(pixels),
  });
}

function grayImage(width: number, height: number, fill: (x: number, y: number) => number): number[] {
  const pixels = new Array<number>(width * height);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      pixels[y * width + x] = fill(x, y);
    }
  }
  return pixels;
}

function placePattern(
  image: number[],
  imageWidth: number,
  pattern: number[],
  patternWidth: number,
  patternHeight: number,
  targetX: number,
  targetY: number,
): void {
  for (let y = 0; y < patternHeight; y++) {
    for (let x = 0; x < patternWidth; x++) {
      image[(targetY + y) * imageWidth + targetX + x] = pattern[y * patternWidth + x];
    }
  }
}

function directBestNcc(
  image: number[],
  imageWidth: number,
  imageHeight: number,
  template: number[],
  templateWidth: number,
  templateHeight: number,
): { x: number; y: number; score: number } {
  const templateCount = templateWidth * templateHeight;
  const templateMean = template.reduce((sum, value) => sum + value, 0) / templateCount;
  let templateEnergy = 0;
  for (const value of template) {
    const centered = value - templateMean;
    templateEnergy += centered * centered;
  }
  let best = { x: 0, y: 0, score: -Infinity };
  for (let top = 0; top <= imageHeight - templateHeight; top++) {
    for (let left = 0; left <= imageWidth - templateWidth; left++) {
      let patchSum = 0;
      for (let y = 0; y < templateHeight; y++) {
        for (let x = 0; x < templateWidth; x++) {
          patchSum += image[(top + y) * imageWidth + left + x];
        }
      }
      const patchMean = patchSum / templateCount;
      let numerator = 0;
      let patchEnergy = 0;
      for (let y = 0; y < templateHeight; y++) {
        for (let x = 0; x < templateWidth; x++) {
          const templateCentered = template[y * templateWidth + x] - templateMean;
          const patchCentered = image[(top + y) * imageWidth + left + x] - patchMean;
          numerator += templateCentered * patchCentered;
          patchEnergy += patchCentered * patchCentered;
        }
      }
      const score =
        templateEnergy === 0 || patchEnergy === 0 ? 0 : numerator / Math.sqrt(templateEnergy * patchEnergy);
      if (score > best.score) best = { x: left, y: top, score };
    }
  }
  return best;
}

function boxIoU(first: TemplateMatchBounds, second: TemplateMatchBounds): number {
  const left = Math.max(first.x, second.x);
  const top = Math.max(first.y, second.y);
  const right = Math.min(first.x + first.width, second.x + second.width);
  const bottom = Math.min(first.y + first.height, second.y + second.height);
  const width = Math.max(0, right - left);
  const height = Math.max(0, bottom - top);
  if (width === 0 || height === 0) return 0;
  const intersection = width * height;
  return intersection / (first.width * first.height + second.width * second.height - intersection);
}

test("matches an exact grayscale template and returns score, bounds, and center", () => {
  const imageWidth = 11;
  const imageHeight = 9;
  const image = grayImage(imageWidth, imageHeight, (x, y) => (x * 13 + y * 17) % 31);
  placePattern(image, imageWidth, PATTERN_3X3, 3, 3, 5, 3);

  const result = matchTemplate(
    pngFromPixels(imageWidth, imageHeight, 1, image),
    pngFromPixels(3, 3, 1, PATTERN_3X3),
  );

  assert.ok(result.best);
  assert.deepEqual(result.best.bounds, { x: 5, y: 3, width: 3, height: 3 });
  assert.deepEqual(result.best.center, { x: 6.5, y: 4.5 });
  assert.ok(Math.abs(result.best.score - 1) < 1e-9);
  assert.deepEqual(result.matches[0], result.best);
});

test("matches a direct TM_CCOEFF_NORMED calculation on a non-perfect patch", () => {
  const imageWidth = 7;
  const imageHeight = 6;
  const template = [15, 190, 70, 230, 45, 160];
  const image = grayImage(imageWidth, imageHeight, (x, y) => (x * 19 + y * 23 + 7) % 61);
  placePattern(image, imageWidth, template, 3, 2, 3, 2);
  image[(2 + 1) * imageWidth + 3 + 1] = Math.min(255, image[(2 + 1) * imageWidth + 3 + 1] + 35);

  const expected = directBestNcc(image, imageWidth, imageHeight, template, 3, 2);
  const result = matchTemplate(
    pngFromPixels(imageWidth, imageHeight, 1, image),
    pngFromPixels(3, 2, 1, template),
    { threshold: -1 },
  );

  assert.ok(result.best);
  assert.equal(result.best.bounds.x, expected.x);
  assert.equal(result.best.bounds.y, expected.y);
  assert.ok(Math.abs(result.best.score - expected.score) < 1e-9);
});

test("clips regions to image bounds and handles empty search spaces and oversized templates", () => {
  const imageWidth = 16;
  const imageHeight = 12;
  const image = grayImage(imageWidth, imageHeight, () => 18);
  placePattern(image, imageWidth, PATTERN_3X3, 3, 3, 1, 1);
  placePattern(image, imageWidth, PATTERN_3X3, 3, 3, 10, 6);
  const screenshot = pngFromPixels(imageWidth, imageHeight, 1, image);
  const template = pngFromPixels(3, 3, 1, PATTERN_3X3);

  const unrestricted = matchTemplate(screenshot, template);
  assert.ok(unrestricted.best);
  assert.deepEqual(unrestricted.best.bounds, { x: 1, y: 1, width: 3, height: 3 });

  const clipped = matchTemplate(screenshot, template, {
    region: { x: 9, y: 5, width: 100, height: 100 },
  });
  assert.ok(clipped.best);
  assert.deepEqual(clipped.best.bounds, { x: 10, y: 6, width: 3, height: 3 });
  assert.deepEqual(clipped.best.center, { x: 11.5, y: 7.5 });

  const negativeOrigin = matchTemplate(screenshot, template, {
    region: { x: -3, y: -3, width: 7, height: 7 },
  });
  assert.ok(negativeOrigin.best);
  assert.deepEqual(negativeOrigin.best.bounds, { x: 1, y: 1, width: 3, height: 3 });

  assert.deepEqual(
    matchTemplate(screenshot, template, {
      region: { x: -20, y: -20, width: 5, height: 5 },
    }),
    { best: null, matches: [] },
  );
  assert.deepEqual(
    matchTemplate(screenshot, template, {
      region: { x: 0, y: 0, width: 2, height: 2 },
    }),
    { best: null, matches: [] },
  );
  assert.deepEqual(matchTemplate(screenshot, pngFromPixels(20, 20, 1, new Array(400).fill(0))), {
    best: null,
    matches: [],
  });
  assert.throws(
    () => matchTemplate(screenshot, template, { region: { x: 0, y: 0, width: -1, height: 4 } }),
    /TEMPLATE_REGION_INVALID/,
  );
});

test("uses template alpha as a mask and accepts grayscale screenshots", () => {
  const imageWidth = 9;
  const imageHeight = 8;
  const image = grayImage(imageWidth, imageHeight, (x, y) => (x * 11 + y * 19 + 5) % 47);
  const core = [20, 230, 180, 40];
  placePattern(image, imageWidth, core, 2, 2, 5, 3);

  const templateWidth = 4;
  const templateHeight = 4;
  const rgba = new Array<number>(templateWidth * templateHeight * 4);
  for (let index = 0; index < templateWidth * templateHeight * 4; index += 4) {
    rgba[index] = 250;
    rgba[index + 1] = 1;
    rgba[index + 2] = 240;
    rgba[index + 3] = 0;
  }
  for (let y = 0; y < 2; y++) {
    for (let x = 0; x < 2; x++) {
      const destination = ((y + 1) * templateWidth + x + 1) * 4;
      const value = core[y * 2 + x];
      rgba[destination] = value;
      rgba[destination + 1] = value;
      rgba[destination + 2] = value;
      rgba[destination + 3] = 255;
    }
  }

  const result = matchTemplate(
    pngFromPixels(imageWidth, imageHeight, 1, image),
    pngFromPixels(templateWidth, templateHeight, 4, rgba),
  );

  assert.ok(result.best);
  assert.deepEqual(result.best.bounds, { x: 4, y: 2, width: 4, height: 4 });
  assert.ok(Math.abs(result.best.score - 1) < 1e-9);

  assert.throws(
    () => matchTemplate(
      pngFromPixels(imageWidth, imageHeight, 1, image),
      pngFromPixels(2, 2, 4, new Array(16).fill(0)),
    ),
    /TEMPLATE_DEGENERATE/,
  );
});

test("rejects flat templates and finds no contrast in a constant screenshot", () => {
  const image = grayImage(6, 5, (x, y) => x * 20 + y * 30);
  assert.throws(
    () => matchTemplate(
      pngFromPixels(6, 5, 1, image),
      pngFromPixels(2, 2, 1, [128, 128, 128, 128]),
    ),
    /TEMPLATE_DEGENERATE/,
  );

  const constantImage = matchTemplate(
    pngFromPixels(5, 5, 1, new Array(25).fill(50)),
    pngFromPixels(2, 2, 1, [10, 200, 80, 140]),
  );
  assert.deepEqual(constantImage, { best: null, matches: [] });
});

test("supports multi-scale matching and filters duplicates with NMS", () => {
  const templateWidth = 4;
  const templateHeight = 4;
  const template = [0, 240, 20, 180, 220, 30, 200, 60, 15, 170, 90, 255, 250, 110, 40, 140];

  const scale = 2;
  const scaledWidth = templateWidth * scale;
  const scaledHeight = templateHeight * scale;
  const scaled = new Array<number>(scaledWidth * scaledHeight);
  for (let y = 0; y < scaledHeight; y++) {
    for (let x = 0; x < scaledWidth; x++) {
      const sourceX = Math.floor(x / scale);
      const sourceY = Math.floor(y / scale);
      scaled[y * scaledWidth + x] = template[sourceY * templateWidth + sourceX];
    }
  }

  const imageWidth = 24;
  const imageHeight = 18;
  const image = grayImage(imageWidth, imageHeight, (x, y) => (x * 5 + y * 7) % 29);
  placePattern(image, imageWidth, scaled, scaledWidth, scaledHeight, 4, 3);
  placePattern(image, imageWidth, scaled, scaledWidth, scaledHeight, 15, 8);

  const singleScale = matchTemplate(
    pngFromPixels(imageWidth, imageHeight, 1, image),
    pngFromPixels(templateWidth, templateHeight, 1, template),
    { scale: 2, threshold: 0.85 },
  );
  assert.ok(singleScale.best);
  assert.equal(singleScale.best.scale, 2);
  assert.deepEqual(singleScale.best.bounds, { x: 4, y: 3, width: 8, height: 8 });
  assert.ok(singleScale.best.score > 0.85);

  const multiScale = matchTemplate(
    pngFromPixels(imageWidth, imageHeight, 1, image),
    pngFromPixels(templateWidth, templateHeight, 1, template),
    { scales: [1, 2], threshold: 0.85, maxMatches: 5 },
  );
  assert.ok(multiScale.matches.length >= 2);
  assert.equal(multiScale.matches[0].scale, 2);
  assert.ok(multiScale.matches[0].score >= multiScale.matches[1].score);
  assert.ok(multiScale.matches.some((match) => match.bounds.x === 4 && match.bounds.y === 3));
  assert.ok(multiScale.matches.some((match) => match.bounds.x === 15 && match.bounds.y === 8));

  const narrowTemplate = [0, 100, 0];
  const narrowImage = [0, 100, 0, 100, 0];
  const kept = matchTemplate(
    pngFromPixels(5, 1, 1, narrowImage),
    pngFromPixels(3, 1, 1, narrowTemplate),
    { nmsThreshold: 0.3, maxMatches: 5 },
  );
  assert.equal(kept.matches.length, 2);
  assert.ok(kept.matches.every((match) => match.score > 0.999));

  const suppressed = matchTemplate(
    pngFromPixels(5, 1, 1, narrowImage),
    pngFromPixels(3, 1, 1, narrowTemplate),
    { nmsThreshold: 0.2, maxMatches: 5 },
  );
  assert.equal(suppressed.matches.length, 1);
  for (let first = 0; first < multiScale.matches.length; first++) {
    for (let second = first + 1; second < multiScale.matches.length; second++) {
      assert.ok(boxIoU(multiScale.matches[first].bounds, multiScale.matches[second].bounds) < 0.3);
    }
  }
});

test("preserves peak coordinates across FFT tiling boundaries", () => {
  const imageWidth = 32;
  const imageHeight = 300;
  const image = grayImage(imageWidth, imageHeight, (x, y) => (x * 7 + y * 3) % 251);
  const template = [9, 180, 42, 230, 77, 160, 12, 205, 99, 140, 250, 31, 66, 190, 22, 112];
  placePattern(image, imageWidth, template, 4, 4, 17, 280);

  const result = matchTemplate(
    pngFromPixels(imageWidth, imageHeight, 1, image),
    pngFromPixels(4, 4, 1, template),
  );

  assert.ok(result.best);
  assert.deepEqual(result.best.bounds, { x: 17, y: 280, width: 4, height: 4 });
  assert.ok(Math.abs(result.best.score - 1) < 1e-9);
});

test("sorts matches by score, applies threshold, and validates inputs", () => {
  const imageWidth = 20;
  const imageHeight = 10;
  const image = grayImage(imageWidth, imageHeight, (x, y) => (x * 3 + y * 5) % 23);
  placePattern(image, imageWidth, PATTERN_3X3, 3, 3, 1, 1);
  placePattern(image, imageWidth, PATTERN_3X3, 3, 3, 12, 5);
  image[(5 + 1) * imageWidth + 12 + 1] = (image[(5 + 1) * imageWidth + 12 + 1] + 60) % 256;
  const screenshot = pngFromPixels(imageWidth, imageHeight, 1, image);
  const template = pngFromPixels(3, 3, 1, PATTERN_3X3);

  const defaultResult = matchTemplate(screenshot, template);
  assert.ok(defaultResult.matches.length >= 2);
  for (let index = 1; index < defaultResult.matches.length; index++) {
    assert.ok(defaultResult.matches[index - 1].score >= defaultResult.matches[index].score);
  }

  const strict = matchTemplate(screenshot, template, { threshold: 0.999999 });
  assert.ok(strict.best);
  assert.equal(strict.matches.length, 1);
  assert.deepEqual(strict.best.bounds, { x: 1, y: 1, width: 3, height: 3 });

  assert.throws(
    () => matchTemplate(Buffer.from("not a png"), template),
    /TEMPLATE_SCREENSHOT_PNG_INVALID/,
  );
  assert.throws(
    () => matchTemplate(screenshot, Buffer.from("not a png")),
    /TEMPLATE_PNG_INVALID/,
  );
  assert.throws(() => matchTemplate(screenshot, template, { threshold: 2 }), /TEMPLATE_THRESHOLD_INVALID/);
  assert.throws(() => matchTemplate(screenshot, template, { scale: 0 }), /TEMPLATE_SCALE_INVALID/);
  assert.throws(() => matchTemplate(screenshot, template, { scales: [] }), /TEMPLATE_SCALE_INVALID/);
  assert.throws(() => matchTemplate(screenshot, template, { nmsThreshold: 2 }), /TEMPLATE_NMS_THRESHOLD_INVALID/);
  assert.throws(() => matchTemplate(screenshot, template, { maxMatches: 0 }), /TEMPLATE_MAX_MATCHES_INVALID/);
});
