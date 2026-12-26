import { compare } from "odiff-bin";
import { deflateSync, inflateSync } from "node:zlib";
import { pathToFileURL } from "node:url";

// Pure-TypeScript raster pipeline for visual comparison. Decodes PNG input,
// applies fractional edge cropping and density normalization, re-encodes PNG,
// and delegates the final comparison to odiff with author-controlled options.
// No native modules: the only codecs required in practice are PNG screenshots
// produced by the device executors and PNG baselines stored in case packages.

interface Raster {
  width: number;
  height: number;
  channels: number;
  data: Buffer;
}

const PNG_SIGNATURE = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

function paeth(a: number, b: number, c: number): number {
  const p = a + b - c;
  const pa = Math.abs(p - a);
  const pb = Math.abs(p - b);
  const pc = Math.abs(p - c);
  if (pa <= pb && pa <= pc) return a;
  if (pb <= pc) return b;
  return c;
}

export function decodePng(input: Buffer): Raster {
  if (input.length < 8 || !input.subarray(0, 8).equals(PNG_SIGNATURE)) throw new Error("PNG_SIGNATURE_INVALID");
  let offset = 8;
  let width = 0;
  let height = 0;
  let bitDepth = 0;
  let colorType = 0;
  let palette: Buffer | undefined;
  let transparency: Buffer | undefined;
  const idat: Buffer[] = [];
  while (offset + 12 <= input.length) {
    const length = input.readUInt32BE(offset);
    const type = input.toString("ascii", offset + 4, offset + 8);
    const body = input.subarray(offset + 8, offset + 8 + length);
    if (type === "IHDR") {
      width = body.readUInt32BE(0);
      height = body.readUInt32BE(4);
      bitDepth = body[8];
      colorType = body[9];
      if (body[12] !== 0) throw new Error("PNG_INTERLACE_UNSUPPORTED");
    } else if (type === "PLTE") {
      palette = body;
    } else if (type === "tRNS") {
      transparency = body;
    } else if (type === "IDAT") {
      idat.push(Buffer.from(body));
    } else if (type === "IEND") {
      break;
    }
    offset += 12 + length;
  }
  if (!width || !height) throw new Error("PNG_IHDR_MISSING");
  const indexed = colorType === 3;
  const depths = indexed ? [1, 2, 4, 8] : [8, 16];
  if (!depths.includes(bitDepth)) throw new Error("PNG_BIT_DEPTH_UNSUPPORTED:" + bitDepth);
  const sourceChannels = colorType === 6 ? 4 : colorType === 2 ? 3 : colorType === 0 || indexed ? 1 : 0;
  if (!sourceChannels) throw new Error("PNG_COLOR_TYPE_UNSUPPORTED:" + colorType);
  const bytesPerSample = bitDepth === 16 ? 2 : 1;
  const sampleWidth = sourceChannels * bytesPerSample;
  const stride = indexed ? Math.ceil(width * bitDepth / 8) : width * sampleWidth;
  const inflated = inflateSync(Buffer.concat(idat));
  const expected = (stride + 1) * height;
  if (inflated.length < expected) throw new Error("PNG_DATA_TRUNCATED");
  // 16-bit samples are filtered at full sample width; we unfilter the full row
  // and keep the high byte of each sample so PNG output stays 8-bit clean.
  const data = Buffer.allocUnsafe(stride * height);
  for (let y = 0; y < height; y++) {
    const filter = inflated[y * (stride + 1)];
    const rowIn = y * (stride + 1) + 1;
    const rowOut = y * stride;
    for (let x = 0; x < stride; x++) {
      const raw = inflated[rowIn + x];
      const left = x >= sampleWidth ? data[rowOut + x - sampleWidth] : 0;
      const up = y > 0 ? data[rowOut + x - stride] : 0;
      const upLeft = y > 0 && x >= sampleWidth ? data[rowOut + x - stride - sampleWidth] : 0;
      let value: number;
      switch (filter) {
        case 0: value = raw; break;
        case 1: value = raw + left; break;
        case 2: value = raw + up; break;
        case 3: value = raw + ((left + up) >> 1); break;
        case 4: value = raw + paeth(left, up, upLeft); break;
        default: throw new Error("PNG_FILTER_UNSUPPORTED:" + filter);
      }
      data[rowOut + x] = value & 0xff;
    }
  }
  if (indexed) {
    if (!palette || !palette.length || palette.length % 3 || palette.length > 3 * (1 << bitDepth))
      throw new Error("PNG_PALETTE_INVALID");
    const rgba = Buffer.allocUnsafe(width * height * 4);
    const mask = (1 << bitDepth) - 1;
    for (let y = 0; y < height; y++) {
      for (let x = 0; x < width; x++) {
        // Indexed rows are byte-aligned and pack the leftmost pixel in the high bits.
        const bit = x * bitDepth;
        const packed = data[y * stride + Math.floor(bit / 8)];
        const index = (packed >> (8 - bitDepth - bit % 8)) & mask;
        if (index * 3 >= palette.length) throw new Error("PNG_PALETTE_INDEX_INVALID");
        const offset = (y * width + x) * 4;
        rgba[offset] = palette[index * 3];
        rgba[offset + 1] = palette[index * 3 + 1];
        rgba[offset + 2] = palette[index * 3 + 2];
        rgba[offset + 3] = transparency?.[index] ?? 255;
      }
    }
    return { width, height, channels: 4, data: rgba };
  }
  if (bitDepth === 8) return { width, height, channels: sourceChannels, data };
  const channels = sourceChannels;
  const outStride = width * channels;
  const compact = Buffer.allocUnsafe(outStride * height);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < outStride; x++) {
      compact[y * outStride + x] = data[y * stride + x * 2];
    }
  }
  return { width, height, channels, data: compact };
}

function crc32(buf: Buffer): number {
  let table = crc32.table;
  if (!table) {
    table = new Int32Array(256);
    for (let n = 0; n < 256; n++) {
      let c = n;
      for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
      table[n] = c;
    }
    crc32.table = table;
  }
  let crc = -1;
  for (let i = 0; i < buf.length; i++) crc = (crc >>> 8) ^ table[(crc ^ buf[i]) & 0xff];
  return (crc ^ -1) >>> 0;
}
crc32.table = undefined as Int32Array | undefined;

function pngChunk(type: string, data: Buffer): Buffer {
  const length = Buffer.alloc(4);
  length.writeUInt32BE(data.length, 0);
  const typed = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(typed), 0);
  return Buffer.concat([length, typed, crc]);
}

export function encodePng(raster: Raster): Buffer {
  const { width, height, channels, data } = raster;
  const colorType = channels === 4 ? 6 : channels === 3 ? 2 : 0;
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8;
  ihdr[9] = colorType;
  const stride = width * channels;
  const rawscan = Buffer.allocUnsafe((stride + 1) * height);
  for (let y = 0; y < height; y++) {
    rawscan[y * (stride + 1)] = 0;
    data.copy(rawscan, y * (stride + 1) + 1, y * stride, (y + 1) * stride);
  }
  return Buffer.concat([
    PNG_SIGNATURE,
    pngChunk("IHDR", ihdr),
    pngChunk("IDAT", deflateSync(rawscan, { level: 6 })),
    pngChunk("IEND", Buffer.alloc(0)),
  ]);
}

export function cropMarginsFraction(raster: Raster, margins: number[]): Raster {
  const [left, right, top, bottom] = margins;
  const width = raster.width;
  const height = raster.height;
  const leftCut = Math.round(width * left);
  const rightCut = Math.round(width * right);
  const topCut = Math.round(height * top);
  const bottomCut = Math.round(height * bottom);
  const cropWidth = width - leftCut - rightCut;
  const cropHeight = height - topCut - bottomCut;
  if (cropWidth < 1 || cropHeight < 1) throw new Error("VISUAL_CROP_EMPTY");
  const channels = raster.channels;
  const data = Buffer.allocUnsafe(cropWidth * cropHeight * channels);
  for (let y = 0; y < cropHeight; y++) {
    const srcStart = ((topCut + y) * width + leftCut) * channels;
    raster.data.copy(data, y * cropWidth * channels, srcStart, srcStart + cropWidth * channels);
  }
  return { width: cropWidth, height: cropHeight, channels, data };
}

export function scaleRaster(raster: Raster, targetWidth: number, targetHeight: number): Raster {
  if (raster.width === targetWidth && raster.height === targetHeight) return raster;
  const channels = raster.channels;
  const data = Buffer.allocUnsafe(targetWidth * targetHeight * channels);
  for (let y = 0; y < targetHeight; y++) {
    const srcY = Math.min(raster.height - 1, Math.floor((y * raster.height) / targetHeight));
    for (let x = 0; x < targetWidth; x++) {
      const srcX = Math.min(raster.width - 1, Math.floor((x * raster.width) / targetWidth));
      const src = (srcY * raster.width + srcX) * channels;
      const dst = (y * targetWidth + x) * channels;
      for (let c = 0; c < channels; c++) data[dst + c] = raster.data[src + c];
    }
  }
  return { width: targetWidth, height: targetHeight, channels, data };
}

export function toRgba(raster: Raster): Raster {
  if (raster.channels === 4) return raster;
  const data = Buffer.allocUnsafe(raster.width * raster.height * 4);
  for (let i = 0; i < raster.width * raster.height; i++) {
    if (raster.channels === 3) {
      data[i * 4] = raster.data[i * 3];
      data[i * 4 + 1] = raster.data[i * 3 + 1];
      data[i * 4 + 2] = raster.data[i * 3 + 2];
    } else {
      data[i * 4] = data[i * 4 + 1] = data[i * 4 + 2] = raster.data[i];
    }
    data[i * 4 + 3] = 255;
  }
  return { width: raster.width, height: raster.height, channels: 4, data };
}

export interface VisualCompareRequest {
  comparator?: "pixel" | "exact" | "perceptual";
  threshold?: number;
  antialiasing?: boolean;
  maxDiffRatio?: number;
  cropMargins?: number[];
  ignoreRegions?: Array<{ x1: number; y1: number; x2: number; y2: number }>;
}

export interface VisualCompareResult {
  valid: boolean;
  equal: boolean;
  comparator: string;
  diffCount?: number;
  diffPercentage?: number;
  pixelDiffRatio?: number;
  maxDiffRatio?: number;
  reason?: string;
  baselineSize?: [number, number];
  actualSize?: [number, number];
  normalizedSize?: [number, number];
  score?: number;
  error?: string;
}

async function fileBuffer(path: string): Promise<Buffer> {
  const { readFile } = await import("node:fs/promises");
  return readFile(path);
}

function grayValue(raster: Raster, x: number, y: number): number {
  const offset = (y * raster.width + x) * raster.channels;
  if (raster.channels === 1) return raster.data[offset];
  return 0.299 * raster.data[offset] + 0.587 * raster.data[offset + 1] + 0.114 * raster.data[offset + 2];
}

function resizeGray(raster: Raster, width: number, height: number): Float64Array {
  const out = new Float64Array(width * height);
  for (let y = 0; y < height; y++) {
    const sy = height === raster.height
      ? y
      : Math.max(0, Math.min(raster.height - 1, ((y + 0.5) * raster.height) / height - 0.5));
    const y0 = Math.floor(sy);
    const y1 = Math.min(raster.height - 1, y0 + 1);
    const fy = sy - y0;
    for (let x = 0; x < width; x++) {
      const sx = width === raster.width
        ? x
        : Math.max(0, Math.min(raster.width - 1, ((x + 0.5) * raster.width) / width - 0.5));
      const x0 = Math.floor(sx);
      const x1 = Math.min(raster.width - 1, x0 + 1);
      const fx = sx - x0;
      const top = grayValue(raster, x0, y0) * (1 - fx) + grayValue(raster, x1, y0) * fx;
      const bottom = grayValue(raster, x0, y1) * (1 - fx) + grayValue(raster, x1, y1) * fx;
      out[y * width + x] = top * (1 - fy) + bottom * fy;
    }
  }
  return out;
}

function differenceHash(gray: Float64Array): Uint8Array {
  const bits = new Uint8Array(64);
  let offset = 0;
  for (let y = 0; y < 8; y++) {
    for (let x = 0; x < 8; x++) {
      bits[offset++] = gray[y * 9 + x] > gray[y * 9 + x + 1] ? 1 : 0;
    }
  }
  return bits;
}

function averageHash(gray: Float64Array): Uint8Array {
  let mean = 0;
  for (const value of gray) mean += value;
  mean /= gray.length;
  const bits = new Uint8Array(64);
  for (let i = 0; i < bits.length; i++) bits[i] = gray[i] > mean ? 1 : 0;
  return bits;
}

function perceptionHash(gray: Float64Array): Uint8Array {
  const size = 32;
  const cosine = Array.from({ length: 8 }, (_, frequency) =>
    Float64Array.from({ length: size }, (_, sample) =>
      Math.cos((Math.PI * (2 * sample + 1) * frequency) / (2 * size))));
  const coefficients = new Float64Array(64);
  let offset = 0;
  for (let v = 0; v < 8; v++) {
    for (let u = 0; u < 8; u++) {
      let total = 0;
      for (let y = 0; y < size; y++) {
        let row = 0;
        for (let x = 0; x < size; x++) row += gray[y * size + x] * cosine[u][x];
        total += row * cosine[v][y];
      }
      coefficients[offset++] = total;
    }
  }
  let mean = 0;
  for (const value of coefficients) mean += value;
  mean /= coefficients.length;
  const bits = new Uint8Array(64);
  for (let i = 0; i < bits.length; i++) bits[i] = coefficients[i] > mean ? 1 : 0;
  return bits;
}

function similarity(left: Uint8Array, right: Uint8Array): number {
  let differing = 0;
  for (let i = 0; i < left.length; i++) differing += left[i] === right[i] ? 0 : 1;
  return 1 - differing / left.length;
}

function perceptualDiffEvidence(baseline: Raster, actual: Raster): Buffer {
  const left = toRgba(baseline);
  const right = toRgba(actual);
  const width = left.width + right.width;
  const height = left.height;
  const data = Buffer.alloc(width * height * 4);
  for (let y = 0; y < height; y++) {
    data.set(left.data.subarray(y * left.width * 4, (y + 1) * left.width * 4), y * width * 4);
    data.set(right.data.subarray(y * right.width * 4, (y + 1) * right.width * 4), y * width * 4 + left.width * 4);
  }
  return encodePng({ width, height, channels: 4, data });
}

function pixelDifference(left: Raster, right: Raster): { count: number; ratio: number } {
  const a = toRgba(left);
  const b = toRgba(right);
  const width = Math.min(a.width, b.width);
  const height = Math.min(a.height, b.height);
  const total = Math.max(a.width * a.height, b.width * b.height);
  if (total <= 0) return { count: 0, ratio: 0 };
  let differing = Math.abs(a.width * a.height - b.width * b.height);
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const ai = (y * a.width + x) * 4;
      const bi = (y * b.width + x) * 4;
      const delta = Math.max(
        Math.abs(a.data[ai] - b.data[bi]),
        Math.abs(a.data[ai + 1] - b.data[bi + 1]),
        Math.abs(a.data[ai + 2] - b.data[bi + 2]),
        Math.abs(a.data[ai + 3] - b.data[bi + 3]),
      );
      // Ignore single-step noise such as antialiasing while still catching
      // small buttons and icons whose pixels change visibly.
      if (delta > 16) differing++;
    }
  }
  return { count: differing, ratio: differing / total };
}

export async function visualCompare(baselinePath: string, actualPath: string, diffPath: string, request: VisualCompareRequest): Promise<VisualCompareResult> {
  const comparator = request.comparator ?? "pixel";
  const baselineBytes = await fileBuffer(baselinePath);
  const actualBytes = await fileBuffer(actualPath);
  let baseline = decodePng(baselineBytes);
  let actual = decodePng(actualBytes);
  const baselineSize: [number, number] = [baseline.width, baseline.height];
  const actualSize: [number, number] = [actual.width, actual.height];

  if (request.cropMargins && request.cropMargins.length === 4) {
    baseline = cropMarginsFraction(baseline, request.cropMargins);
    actual = cropMarginsFraction(actual, request.cropMargins);
  }

  // Density normalization: when pixel density differs (physical resolutions
  // of the same logical layout), scale both to the smaller width. Scaling is
  // nearest-neighbor and deterministic; odiff still measures the residual.
  let normalizedSize: [number, number] | undefined;
  if (baseline.width !== actual.width || baseline.height !== actual.height) {
    const targetWidth = Math.min(baseline.width, actual.width);
    const ratioBaseline = targetWidth / baseline.width;
    const targetHeightBaseline = Math.max(1, Math.round(baseline.height * ratioBaseline));
    const ratioActual = targetWidth / actual.width;
    const targetHeightActual = Math.max(1, Math.round(actual.height * ratioActual));
    baseline = scaleRaster(baseline, targetWidth, targetHeightBaseline);
    actual = scaleRaster(actual, targetWidth, targetHeightActual);
    if (baseline.height !== actual.height) {
      const targetHeight = Math.min(baseline.height, actual.height);
      baseline = scaleRaster(baseline, targetWidth, targetHeight);
      actual = scaleRaster(actual, targetWidth, targetHeight);
    }
    normalizedSize = [targetWidth, baseline.height];
  }

  if (comparator === "perceptual") {
    const baselineGray = resizeGray(baseline, 32, 32);
    const actualGray = resizeGray(actual, 32, 32);
    const a = similarity(
      averageHash(resizeGray(baseline, 8, 8)),
      averageHash(resizeGray(actual, 8, 8)),
    );
    const d = similarity(
      differenceHash(resizeGray(baseline, 9, 8)),
      differenceHash(resizeGray(actual, 9, 8)),
    );
    const p = similarity(perceptionHash(baselineGray), perceptionHash(actualGray));
    const score = 0.3 * a + 0.4 * d + 0.3 * p;
    const threshold = request.threshold ?? 0.98;
    const maxDiffRatio = request.maxDiffRatio ?? 0.02;
    const local = pixelDifference(baseline, actual);
    const equal = score >= threshold && local.ratio <= maxDiffRatio;
    let reason: string | undefined;
    if (!equal) {
      reason = score < threshold ? "perceptual-diff" : "perceptual-local-diff";
    }
    if (!equal) {
      const { writeFile } = await import("node:fs/promises");
      await writeFile(diffPath, perceptualDiffEvidence(baseline, actual));
    }
    return {
      valid: true,
      equal,
      comparator,
      score,
      diffCount: local.count,
      diffPercentage: local.ratio * 100,
      pixelDiffRatio: local.ratio,
      maxDiffRatio,
      baselineSize,
      actualSize,
      normalizedSize,
      reason,
    };
  }

  const { writeFile } = await import("node:fs/promises");
  const preBaseline = baselinePath + ".pre.png";
  const preActual = actualPath + ".pre.png";
  await writeFile(preBaseline, encodePng(toRgba(baseline)));
  await writeFile(preActual, encodePng(toRgba(actual)));

  if (comparator === "exact") {
    const equal = encodePng(toRgba(baseline)).equals(encodePng(toRgba(actual)));
    return { valid: true, equal, comparator, baselineSize, actualSize, normalizedSize, reason: equal ? undefined : "pixel-diff" };
  }

  const width = baseline.width;
  const height = baseline.height;
  const ignoreRegions = (request.ignoreRegions ?? []).map((region) => ({
    x1: Math.round(region.x1 * width),
    y1: Math.round(region.y1 * height),
    x2: Math.round(region.x2 * width),
    y2: Math.round(region.y2 * height),
  }));
  const odiffOptions: Parameters<typeof compare>[3] = {
    threshold: request.threshold ?? 0.1,
    antialiasing: request.antialiasing ?? true,
    captureDiffLines: true,
    captureDiffCols: true,
  };
  if (ignoreRegions.length > 0) odiffOptions.ignoreRegions = ignoreRegions;
  const result = await compare(preBaseline, preActual, diffPath, odiffOptions);
  if (result.match) {
    return { valid: true, equal: true, comparator, baselineSize, actualSize, normalizedSize, diffCount: 0, diffPercentage: 0 };
  }
  if (result.reason === "pixel-diff") {
    const maxDiffRatio = request.maxDiffRatio ?? 0;
    const tolerated = maxDiffRatio > 0 && result.diffPercentage / 100 <= maxDiffRatio;
    return {
      valid: true,
      equal: tolerated,
      comparator,
      diffCount: result.diffCount,
      diffPercentage: result.diffPercentage,
      baselineSize,
      actualSize,
      normalizedSize,
      reason: tolerated ? "within-tolerance" : "pixel-diff",
    };
  }
  return { valid: true, equal: false, comparator, baselineSize, actualSize, normalizedSize, reason: result.reason };
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const [baseline, actual, diff, optionsJson] = process.argv.slice(2);
  let options: VisualCompareRequest = {};
  if (optionsJson) {
    try {
      options = JSON.parse(optionsJson);
    } catch {
      console.log(JSON.stringify({ valid: false, equal: false, error: "VISUAL_OPTIONS_INVALID" }));
      process.exit(0);
    }
  }
  visualCompare(baseline, actual, diff, options)
    .then((value) => console.log(JSON.stringify(value)))
    .catch((error) => {
      console.log(JSON.stringify({ valid: false, equal: false, error: String(error && error.message ? error.message : error) }));
    });
}
