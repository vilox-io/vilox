import jpeg from "jpeg-js";
import { decodePng } from "./visual.js";

export interface TemplateRegion {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface TemplateMatchPoint {
  x: number;
  y: number;
}

export interface TemplateMatchBounds {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface TemplateMatchOptions {
  threshold?: number;
  region?: TemplateRegion;
  scale?: number;
  scales?: number[];
  nmsThreshold?: number;
  maxMatches?: number;
}

export interface TemplateMatch {
  score: number;
  scale: number;
  center: TemplateMatchPoint;
  bounds: TemplateMatchBounds;
}

export interface TemplateMatchResult {
  best: TemplateMatch | null;
  matches: TemplateMatch[];
}

interface ScalarImage {
  width: number;
  height: number;
  luma: Float64Array;
  alpha: Float64Array;
}

interface PreparedTemplate extends ScalarImage {
  scale: number;
  weights: Float64Array;
  sumWeights: number;
  variance: number;
  constant: boolean;
  opaque: boolean;
  weightedCentered: Float64Array;
}

const DEFAULT_THRESHOLD = 0.7;
const DEFAULT_NMS_THRESHOLD = 0.3;
const DEFAULT_MAX_MATCHES = 10;
const FFT_TILE_ROWS = 256;
const VARIANCE_EPSILON = 1e-8;

function toScalarImage(raster: ReturnType<typeof decodePng>, compositeAlpha: boolean): ScalarImage {
  const { width, height, channels, data } = raster;
  const pixelCount = width * height;
  const luma = new Float64Array(pixelCount);
  const alpha = new Float64Array(pixelCount);
  for (let index = 0; index < pixelCount; index++) {
    let value: number;
    let opacity = 1;
    if (channels === 1) {
      value = data[index];
    } else {
      const source = index * channels;
      value = 0.299 * data[source] + 0.587 * data[source + 1] + 0.114 * data[source + 2];
      if (channels === 4) opacity = data[source + 3] / 255;
    }
    luma[index] = compositeAlpha ? value * opacity : value;
    alpha[index] = opacity;
  }
  return { width, height, luma, alpha };
}

function decodeScalarImage(bytes: Buffer, kind: "screenshot" | "template"): ScalarImage {
  const screenshot = kind === "screenshot";
  const isJpeg = !screenshot && Buffer.isBuffer(bytes) && bytes[0] === 0xff && bytes[1] === 0xd8;
  try {
    if (isJpeg) {
      const image = jpeg.decode(bytes, { formatAsRGBA: false, tolerantDecoding: false });
      return toScalarImage({ ...image, channels: 3 }, false);
    }
    return toScalarImage(decodePng(bytes), screenshot);
  } catch (cause) {
    const errorCode = screenshot ? "TEMPLATE_SCREENSHOT_PNG_INVALID" : isJpeg ? "TEMPLATE_JPEG_INVALID" : "TEMPLATE_PNG_INVALID";
    throw new Error(errorCode, { cause });
  }
}

function normalizeRegion(region: TemplateRegion | undefined, width: number, height: number): TemplateRegion | null {
  if (!region) return { x: 0, y: 0, width, height };
  const { x, y, width: regionWidth, height: regionHeight } = region;
  if (
    !Number.isFinite(x) ||
    !Number.isFinite(y) ||
    !Number.isFinite(regionWidth) ||
    !Number.isFinite(regionHeight) ||
    regionWidth <= 0 ||
    regionHeight <= 0
  ) {
    throw new Error("TEMPLATE_REGION_INVALID");
  }
  const left = Math.max(0, Math.floor(x));
  const top = Math.max(0, Math.floor(y));
  const right = Math.min(width, Math.ceil(x + regionWidth));
  const bottom = Math.min(height, Math.ceil(y + regionHeight));
  if (right <= left || bottom <= top) return null;
  return { x: left, y: top, width: right - left, height: bottom - top };
}

function cropLuma(image: ScalarImage, region: TemplateRegion): Float64Array {
  if (region.x === 0 && region.y === 0 && region.width === image.width && region.height === image.height) {
    return image.luma;
  }
  const cropped = new Float64Array(region.width * region.height);
  for (let row = 0; row < region.height; row++) {
    const sourceStart = ((region.y + row) * image.width) + region.x;
    cropped.set(image.luma.subarray(sourceStart, sourceStart + region.width), row * region.width);
  }
  return cropped;
}

function clampCoordinate(value: number, maximum: number): number {
  return Math.max(0, Math.min(maximum, value));
}

function bilinearSample(
  source: Float64Array,
  width: number,
  height: number,
  sampleX: number,
  sampleY: number,
): number {
  const clampedX = clampCoordinate(sampleX, width - 1);
  const clampedY = clampCoordinate(sampleY, height - 1);
  const left = Math.floor(clampedX);
  const top = Math.floor(clampedY);
  const right = Math.min(width - 1, left + 1);
  const bottom = Math.min(height - 1, top + 1);
  const fx = clampedX - left;
  const fy = clampedY - top;
  const topValue = source[top * width + left] * (1 - fx) + source[top * width + right] * fx;
  const bottomValue = source[bottom * width + left] * (1 - fx) + source[bottom * width + right] * fx;
  return topValue * (1 - fy) + bottomValue * fy;
}

function resampleTemplate(
  template: ScalarImage,
  targetWidth: number,
  targetHeight: number,
): { luma: Float64Array; alpha: Float64Array } {
  if (targetWidth === template.width && targetHeight === template.height) {
    return { luma: template.luma, alpha: template.alpha };
  }
  const premultiplied = new Float64Array(template.width * template.height);
  for (let index = 0; index < premultiplied.length; index++) {
    premultiplied[index] = template.luma[index] * template.alpha[index];
  }
  const luma = new Float64Array(targetWidth * targetHeight);
  const alpha = new Float64Array(targetWidth * targetHeight);
  for (let row = 0; row < targetHeight; row++) {
    const sourceY = ((row + 0.5) * template.height) / targetHeight - 0.5;
    for (let col = 0; col < targetWidth; col++) {
      const sourceX = ((col + 0.5) * template.width) / targetWidth - 0.5;
      const destination = row * targetWidth + col;
      const scaledAlpha = bilinearSample(template.alpha, template.width, template.height, sourceX, sourceY);
      const scaledPremultiplied = bilinearSample(premultiplied, template.width, template.height, sourceX, sourceY);
      alpha[destination] = scaledAlpha;
      luma[destination] = scaledAlpha > 1e-8 ? scaledPremultiplied / scaledAlpha : 0;
    }
  }
  return { luma, alpha };
}

function prepareTemplate(
  template: ScalarImage,
  scale: number,
  targetWidth: number,
  targetHeight: number,
): PreparedTemplate | null {
  const { luma, alpha } = resampleTemplate(template, targetWidth, targetHeight);
  const weights = new Float64Array(alpha);
  let minAlpha = 1;
  let maxAlpha = 0;
  for (const value of alpha) {
    if (value < minAlpha) minAlpha = value;
    if (value > maxAlpha) maxAlpha = value;
  }
  if (maxAlpha <= 1e-8) return null;
  const opaque = maxAlpha - minAlpha <= 1e-6;
  if (opaque) weights.fill(1);

  let sumWeights = 0;
  let weightedSum = 0;
  for (let index = 0; index < weights.length; index++) {
    const weight = weights[index];
    sumWeights += weight;
    weightedSum += weight * luma[index];
  }
  if (sumWeights <= 1e-8) return null;

  const mean = weightedSum / sumWeights;
  const weightedCentered = new Float64Array(weights.length);
  let variance = 0;
  for (let index = 0; index < weights.length; index++) {
    const weight = weights[index];
    const centered = luma[index] - mean;
    weightedCentered[index] = weight * centered;
    variance += weight * centered * centered;
  }
  return {
    width: targetWidth,
    height: targetHeight,
    luma,
    alpha,
    scale,
    weights,
    sumWeights,
    variance,
    constant: variance <= VARIANCE_EPSILON * sumWeights,
    opaque,
    weightedCentered,
  };
}

function nextPowerOfTwo(value: number): number {
  let result = 1;
  while (result < value) result <<= 1;
  return result;
}

function fft1d(
  real: Float64Array,
  imaginary: Float64Array,
  offset: number,
  stride: number,
  length: number,
  inverse: boolean,
): void {
  if (length <= 1) return;
  for (let index = 1, reversed = 0; index < length; index++) {
    let bit = length >> 1;
    for (; reversed & bit; bit >>= 1) reversed ^= bit;
    reversed ^= bit;
    if (index < reversed) {
      const first = offset + index * stride;
      const second = offset + reversed * stride;
      const realValue = real[first];
      real[first] = real[second];
      real[second] = realValue;
      const imaginaryValue = imaginary[first];
      imaginary[first] = imaginary[second];
      imaginary[second] = imaginaryValue;
    }
  }
  for (let blockLength = 2; blockLength <= length; blockLength <<= 1) {
    const angle = ((inverse ? 2 : -2) * Math.PI) / blockLength;
    const rootReal = Math.cos(angle);
    const rootImaginary = Math.sin(angle);
    const half = blockLength >> 1;
    for (let block = 0; block < length; block += blockLength) {
      let twiddleReal = 1;
      let twiddleImaginary = 0;
      for (let pair = 0; pair < half; pair++) {
        const upperIndex = offset + (block + pair) * stride;
        const lowerIndex = offset + (block + pair + half) * stride;
        const lowerReal =
          real[lowerIndex] * twiddleReal - imaginary[lowerIndex] * twiddleImaginary;
        const lowerImaginary =
          real[lowerIndex] * twiddleImaginary + imaginary[lowerIndex] * twiddleReal;
        const upperReal = real[upperIndex];
        const upperImaginary = imaginary[upperIndex];
        real[upperIndex] = upperReal + lowerReal;
        imaginary[upperIndex] = upperImaginary + lowerImaginary;
        real[lowerIndex] = upperReal - lowerReal;
        imaginary[lowerIndex] = upperImaginary - lowerImaginary;
        const nextTwiddleReal = twiddleReal * rootReal - twiddleImaginary * rootImaginary;
        twiddleImaginary = twiddleReal * rootImaginary + twiddleImaginary * rootReal;
        twiddleReal = nextTwiddleReal;
      }
    }
  }
  if (inverse) {
    for (let index = 0; index < length; index++) {
      const position = offset + index * stride;
      real[position] /= length;
      imaginary[position] /= length;
    }
  }
}

function fft2d(
  real: Float64Array,
  imaginary: Float64Array,
  rows: number,
  columns: number,
  inverse: boolean,
): void {
  for (let row = 0; row < rows; row++) {
    fft1d(real, imaginary, row * columns, 1, columns, inverse);
  }
  for (let col = 0; col < columns; col++) {
    fft1d(real, imaginary, col, columns, rows, inverse);
  }
}

function loadTileAndTransform(
  source: Float64Array,
  sourceWidth: number,
  startRow: number,
  inputRows: number,
  paddedWidth: number,
  paddedHeight: number,
  real: Float64Array,
  imaginary: Float64Array,
): void {
  real.fill(0);
  imaginary.fill(0);
  for (let row = 0; row < inputRows; row++) {
    const sourceOffset = (startRow + row) * sourceWidth;
    real.set(source.subarray(sourceOffset, sourceOffset + sourceWidth), row * paddedWidth);
  }
  fft2d(real, imaginary, paddedHeight, paddedWidth, false);
}

function loadKernelAndTransform(
  kernel: Float64Array,
  kernelWidth: number,
  kernelHeight: number,
  paddedWidth: number,
  paddedHeight: number,
  real: Float64Array,
  imaginary: Float64Array,
): void {
  real.fill(0);
  imaginary.fill(0);
  for (let row = 0; row < kernelHeight; row++) {
    real.set(kernel.subarray(row * kernelWidth, (row + 1) * kernelWidth), row * paddedWidth);
  }
  fft2d(real, imaginary, paddedHeight, paddedWidth, false);
}

function multiplyWithConjugate(
  firstReal: Float64Array,
  firstImaginary: Float64Array,
  secondReal: Float64Array,
  secondImaginary: Float64Array,
  resultReal: Float64Array,
  resultImaginary: Float64Array,
  length: number,
): void {
  for (let index = 0; index < length; index++) {
    const firstRe = firstReal[index];
    const firstIm = firstImaginary[index];
    const secondRe = secondReal[index];
    const secondIm = secondImaginary[index];
    resultReal[index] = firstRe * secondRe + firstIm * secondIm;
    resultImaginary[index] = firstIm * secondRe - firstRe * secondIm;
  }
}

function buildIntegral(values: Float64Array, width: number, height: number): Float64Array {
  const stride = width + 1;
  const integral = new Float64Array((width + 1) * (height + 1));
  for (let row = 0; row < height; row++) {
    let rowSum = 0;
    const sourceOffset = row * width;
    const previousOffset = row * stride;
    const currentOffset = (row + 1) * stride;
    for (let col = 0; col < width; col++) {
      rowSum += values[sourceOffset + col];
      integral[currentOffset + col + 1] = integral[previousOffset + col + 1] + rowSum;
    }
  }
  return integral;
}

function windowSum(
  integral: Float64Array,
  imageWidth: number,
  x: number,
  y: number,
  width: number,
  height: number,
): number {
  const stride = imageWidth + 1;
  const topLeft = y * stride + x;
  const topRight = topLeft + width;
  const bottomLeft = (y + height) * stride + x;
  const bottomRight = bottomLeft + width;
  return integral[bottomRight] - integral[bottomLeft] - integral[topRight] + integral[topLeft];
}

function compareCandidates(first: TemplateMatch, second: TemplateMatch): number {
  if (first.score !== second.score) return second.score - first.score;
  if (first.bounds.y !== second.bounds.y) return first.bounds.y - second.bounds.y;
  if (first.bounds.x !== second.bounds.x) return first.bounds.x - second.bounds.x;
  return first.scale - second.scale;
}

class BoundedCandidateHeap {
  private readonly items: TemplateMatch[] = [];

  constructor(private readonly limit: number) {}

  offer(candidate: TemplateMatch): void {
    if (this.items.length < this.limit) {
      this.items.push(candidate);
      this.bubbleUp(this.items.length - 1);
      return;
    }
    if (compareCandidates(candidate, this.items[0]) >= 0) return;
    this.items[0] = candidate;
    this.sinkDown(0);
  }

  sorted(): TemplateMatch[] {
    return [...this.items].sort(compareCandidates);
  }

  private bubbleUp(start: number): void {
    let index = start;
    while (index > 0) {
      const parent = (index - 1) >> 1;
      if (compareCandidates(this.items[index], this.items[parent]) <= 0) break;
      [this.items[index], this.items[parent]] = [this.items[parent], this.items[index]];
      index = parent;
    }
  }

  private sinkDown(start: number): void {
    let index = start;
    while (true) {
      const left = index * 2 + 1;
      const right = left + 1;
      let worst = index;
      if (left < this.items.length && compareCandidates(this.items[left], this.items[worst]) > 0) worst = left;
      if (right < this.items.length && compareCandidates(this.items[right], this.items[worst]) > 0) worst = right;
      if (worst === index) break;
      [this.items[index], this.items[worst]] = [this.items[worst], this.items[index]];
      index = worst;
    }
  }
}

function intersectionOverUnion(first: TemplateMatchBounds, second: TemplateMatchBounds): number {
  const left = Math.max(first.x, second.x);
  const top = Math.max(first.y, second.y);
  const right = Math.min(first.x + first.width, second.x + second.width);
  const bottom = Math.min(first.y + first.height, second.y + second.height);
  const width = Math.max(0, right - left);
  const height = Math.max(0, bottom - top);
  if (width === 0 || height === 0) return 0;
  const intersection = width * height;
  const union = first.width * first.height + second.width * second.height - intersection;
  return union > 0 ? intersection / union : 0;
}

function collectPeaks(
  scores: Float64Array,
  outputWidth: number,
  outputHeight: number,
  templateWidth: number,
  templateHeight: number,
  scale: number,
  threshold: number,
  offsetX: number,
  offsetY: number,
  heap: BoundedCandidateHeap,
): void {
  for (let row = 0; row < outputHeight; row++) {
    for (let col = 0; col < outputWidth; col++) {
      const index = row * outputWidth + col;
      const score = scores[index];
      if (score < threshold) continue;
      let isPeak = true;
      for (let deltaRow = -1; deltaRow <= 1 && isPeak; deltaRow++) {
        for (let deltaCol = -1; deltaCol <= 1; deltaCol++) {
          if (deltaRow === 0 && deltaCol === 0) continue;
          const neighborRow = row + deltaRow;
          const neighborCol = col + deltaCol;
          if (neighborRow < 0 || neighborRow >= outputHeight || neighborCol < 0 || neighborCol >= outputWidth) continue;
          const neighborIndex = neighborRow * outputWidth + neighborCol;
          const neighborScore = scores[neighborIndex];
          if (neighborScore > score || (neighborScore === score && neighborIndex < index)) {
            isPeak = false;
            break;
          }
        }
      }
      if (!isPeak) continue;
      const x = offsetX + col;
      const y = offsetY + row;
      heap.offer({
        score,
        scale,
        bounds: { x, y, width: templateWidth, height: templateHeight },
        center: { x: x + templateWidth / 2, y: y + templateHeight / 2 },
      });
    }
  }
}

function clampScore(score: number): number {
  if (!Number.isFinite(score)) return 0;
  const clamped = Math.max(-1, Math.min(1, score));
  if (clamped >= 1 - 1e-12) return 1;
  if (clamped <= -1 + 1e-12) return -1;
  return clamped;
}

export function matchTemplate(
  screenshotPng: Buffer,
  template: Buffer,
  options: TemplateMatchOptions = {},
): TemplateMatchResult {
  const threshold = options.threshold ?? DEFAULT_THRESHOLD;
  if (!Number.isFinite(threshold) || threshold < -1 || threshold > 1) {
    throw new Error("TEMPLATE_THRESHOLD_INVALID");
  }
  const nmsThreshold = options.nmsThreshold ?? DEFAULT_NMS_THRESHOLD;
  if (!Number.isFinite(nmsThreshold) || nmsThreshold < 0 || nmsThreshold > 1) {
    throw new Error("TEMPLATE_NMS_THRESHOLD_INVALID");
  }
  const maxMatches = options.maxMatches ?? DEFAULT_MAX_MATCHES;
  if (!Number.isInteger(maxMatches) || maxMatches < 1) {
    throw new Error("TEMPLATE_MAX_MATCHES_INVALID");
  }

  const scaleValues = options.scales ?? (options.scale === undefined ? [1] : [options.scale]);
  if (scaleValues.length === 0) throw new Error("TEMPLATE_SCALE_INVALID");
  for (const scale of scaleValues) {
    if (!Number.isFinite(scale) || scale <= 0) throw new Error("TEMPLATE_SCALE_INVALID");
  }

  const screenshot = decodeScalarImage(screenshotPng, "screenshot");
  const templateImage = decodeScalarImage(template, "template");
  const region = normalizeRegion(options.region, screenshot.width, screenshot.height);
  if (!region) return { best: null, matches: [] };

  const searchLuma = cropLuma(screenshot, region);
  const searchWidth = region.width;
  const searchHeight = region.height;

  const preparedTemplates: PreparedTemplate[] = [];
  const seenDimensions = new Set<string>();
  for (const scale of scaleValues) {
    const targetWidth = Math.max(1, Math.round(templateImage.width * scale));
    const targetHeight = Math.max(1, Math.round(templateImage.height * scale));
    if (targetWidth > searchWidth || targetHeight > searchHeight) continue;
    const dimensionKey = `${targetWidth}x${targetHeight}`;
    if (seenDimensions.has(dimensionKey)) continue;
    seenDimensions.add(dimensionKey);
    const prepared = prepareTemplate(templateImage, scale, targetWidth, targetHeight);
    if (prepared) preparedTemplates.push(prepared);
  }
  if (preparedTemplates.length === 0) return { best: null, matches: [] };

  let squaredLuma: Float64Array | null = null;
  const getSquaredLuma = (): Float64Array => {
    if (squaredLuma) return squaredLuma;
    squaredLuma = new Float64Array(searchLuma.length);
    for (let index = 0; index < searchLuma.length; index++) {
      squaredLuma[index] = searchLuma[index] * searchLuma[index];
    }
    return squaredLuma;
  };

  let integral: Float64Array | null = null;
  let squaredIntegral: Float64Array | null = null;
  const ensureIntegrals = (): { integral: Float64Array; squaredIntegral: Float64Array } => {
    if (!integral || !squaredIntegral) {
      integral = buildIntegral(searchLuma, searchWidth, searchHeight);
      squaredIntegral = buildIntegral(getSquaredLuma(), searchWidth, searchHeight);
    }
    return { integral, squaredIntegral };
  };

  const candidateLimit = Math.max(512, maxMatches * 64);
  const heap = new BoundedCandidateHeap(candidateLimit);

  for (const prepared of preparedTemplates) {
    const outputWidth = searchWidth - prepared.width + 1;
    const outputHeight = searchHeight - prepared.height + 1;
    const scores = new Float64Array(outputWidth * outputHeight);

    if (prepared.constant) {
      scores.fill(1);
      collectPeaks(
        scores,
        outputWidth,
        outputHeight,
        prepared.width,
        prepared.height,
        prepared.scale,
        threshold,
        region.x,
        region.y,
        heap,
      );
      continue;
    }

    const paddedWidth = nextPowerOfTwo(searchWidth);
    const maxInputRows = Math.min(searchHeight, FFT_TILE_ROWS + prepared.height - 1);
    const paddedHeight = nextPowerOfTwo(maxInputRows);
    const transformSize = paddedWidth * paddedHeight;
    const imageReal = new Float64Array(transformSize);
    const imageImaginary = new Float64Array(transformSize);
    const kernelReal = new Float64Array(transformSize);
    const kernelImaginary = new Float64Array(transformSize);
    const resultReal = new Float64Array(transformSize);
    const resultImaginary = new Float64Array(transformSize);

    if (prepared.opaque) {
      const integrals = ensureIntegrals();
      for (let tileRow = 0; tileRow < outputHeight; tileRow += FFT_TILE_ROWS) {
        const tileOutputRows = Math.min(FFT_TILE_ROWS, outputHeight - tileRow);
        const inputRows = tileOutputRows + prepared.height - 1;
        loadTileAndTransform(
          searchLuma,
          searchWidth,
          tileRow,
          inputRows,
          paddedWidth,
          paddedHeight,
          imageReal,
          imageImaginary,
        );
        loadKernelAndTransform(
          prepared.weightedCentered,
          prepared.width,
          prepared.height,
          paddedWidth,
          paddedHeight,
          kernelReal,
          kernelImaginary,
        );
        multiplyWithConjugate(
          imageReal,
          imageImaginary,
          kernelReal,
          kernelImaginary,
          resultReal,
          resultImaginary,
          transformSize,
        );
        fft2d(resultReal, resultImaginary, paddedHeight, paddedWidth, true);
        for (let localRow = 0; localRow < tileOutputRows; localRow++) {
          const globalRow = tileRow + localRow;
          const scoreOffset = globalRow * outputWidth;
          const transformOffset = localRow * paddedWidth;
          for (let col = 0; col < outputWidth; col++) {
            const sum = windowSum(
              integrals.integral,
              searchWidth,
              col,
              globalRow,
              prepared.width,
              prepared.height,
            );
            const sumSquares = windowSum(
              integrals.squaredIntegral,
              searchWidth,
              col,
              globalRow,
              prepared.width,
              prepared.height,
            );
            const variance = sumSquares - (sum * sum) / prepared.sumWeights;
            if (variance <= VARIANCE_EPSILON * prepared.sumWeights) {
              scores[scoreOffset + col] = 0;
              continue;
            }
            const score = resultReal[transformOffset + col] / Math.sqrt(prepared.variance * variance);
            scores[scoreOffset + col] = clampScore(score);
          }
        }
      }
    } else {
      const squared = getSquaredLuma();
      const temporarySums = new Float64Array(FFT_TILE_ROWS * outputWidth);
      for (let tileRow = 0; tileRow < outputHeight; tileRow += FFT_TILE_ROWS) {
        const tileOutputRows = Math.min(FFT_TILE_ROWS, outputHeight - tileRow);
        const inputRows = tileOutputRows + prepared.height - 1;
        loadTileAndTransform(
          searchLuma,
          searchWidth,
          tileRow,
          inputRows,
          paddedWidth,
          paddedHeight,
          imageReal,
          imageImaginary,
        );
        loadKernelAndTransform(
          prepared.weightedCentered,
          prepared.width,
          prepared.height,
          paddedWidth,
          paddedHeight,
          kernelReal,
          kernelImaginary,
        );
        multiplyWithConjugate(
          imageReal,
          imageImaginary,
          kernelReal,
          kernelImaginary,
          resultReal,
          resultImaginary,
          transformSize,
        );
        fft2d(resultReal, resultImaginary, paddedHeight, paddedWidth, true);
        for (let localRow = 0; localRow < tileOutputRows; localRow++) {
          const scoreOffset = (tileRow + localRow) * outputWidth;
          const transformOffset = localRow * paddedWidth;
          for (let col = 0; col < outputWidth; col++) {
            scores[scoreOffset + col] = resultReal[transformOffset + col];
          }
        }

        loadKernelAndTransform(
          prepared.weights,
          prepared.width,
          prepared.height,
          paddedWidth,
          paddedHeight,
          kernelReal,
          kernelImaginary,
        );
        multiplyWithConjugate(
          imageReal,
          imageImaginary,
          kernelReal,
          kernelImaginary,
          resultReal,
          resultImaginary,
          transformSize,
        );
        fft2d(resultReal, resultImaginary, paddedHeight, paddedWidth, true);
        for (let localRow = 0; localRow < tileOutputRows; localRow++) {
          const temporaryOffset = localRow * outputWidth;
          const transformOffset = localRow * paddedWidth;
          for (let col = 0; col < outputWidth; col++) {
            temporarySums[temporaryOffset + col] = resultReal[transformOffset + col];
          }
        }

        loadTileAndTransform(
          squared,
          searchWidth,
          tileRow,
          inputRows,
          paddedWidth,
          paddedHeight,
          imageReal,
          imageImaginary,
        );
        multiplyWithConjugate(
          imageReal,
          imageImaginary,
          kernelReal,
          kernelImaginary,
          resultReal,
          resultImaginary,
          transformSize,
        );
        fft2d(resultReal, resultImaginary, paddedHeight, paddedWidth, true);
        for (let localRow = 0; localRow < tileOutputRows; localRow++) {
          const scoreOffset = (tileRow + localRow) * outputWidth;
          const temporaryOffset = localRow * outputWidth;
          const transformOffset = localRow * paddedWidth;
          for (let col = 0; col < outputWidth; col++) {
            const sum = temporarySums[temporaryOffset + col];
            const sumSquares = resultReal[transformOffset + col];
            const variance = sumSquares - (sum * sum) / prepared.sumWeights;
            if (variance <= VARIANCE_EPSILON * prepared.sumWeights) {
              scores[scoreOffset + col] = 0;
              continue;
            }
            const score = scores[scoreOffset + col] / Math.sqrt(prepared.variance * variance);
            scores[scoreOffset + col] = clampScore(score);
          }
        }
      }
    }

    collectPeaks(
      scores,
      outputWidth,
      outputHeight,
      prepared.width,
      prepared.height,
      prepared.scale,
      threshold,
      region.x,
      region.y,
      heap,
    );
  }

  const selected: TemplateMatch[] = [];
  for (const candidate of heap.sorted()) {
    if (selected.length >= maxMatches) break;
    let suppressed = false;
    for (const existing of selected) {
      const overlap = intersectionOverUnion(candidate.bounds, existing.bounds);
      if (overlap > 0 && overlap >= nmsThreshold) {
        suppressed = true;
        break;
      }
    }
    if (!suppressed) selected.push(candidate);
  }

  return { best: selected[0] ?? null, matches: selected };
}
