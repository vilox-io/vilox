import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";
import { decodePng } from "./visual.js";

export interface VisualHealthMeasureOptions {
  minStdDev?: number;
  maxDominantRatio?: number;
  minUniqueColors?: number;
  minContrast?: number;
  ignoreRegions?: Array<{ x1: number; y1: number; x2: number; y2: number }>;
}

export interface VisualHealthMeasurement {
  valid: true;
  pass: boolean;
  stdDev: number;
  dominantRatio: number;
  uniqueColors: number;
  contrast: number;
  pixelCount: number;
  reasons: string[];
}

const DEFAULT_MIN_STD_DEV = 8;
const DEFAULT_MAX_DOMINANT_RATIO = 0.97;
const DEFAULT_MIN_UNIQUE_COLORS = 8;
const DEFAULT_MIN_CONTRAST = 15;

function finite(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value);
}

function resolvedOptions(options: VisualHealthMeasureOptions = {}) {
  if (options === null || typeof options !== "object" || Array.isArray(options)) throw new Error("VISUAL_HEALTH_OPTIONS_INVALID");
  if (options.minStdDev !== undefined && (!finite(options.minStdDev) || options.minStdDev < 0 || options.minStdDev > 128)) {
    throw new Error("VISUAL_HEALTH_STDDEV_INVALID");
  }
  if (options.maxDominantRatio !== undefined && (!finite(options.maxDominantRatio) || options.maxDominantRatio < 0 || options.maxDominantRatio > 1)) {
    throw new Error("VISUAL_HEALTH_DOMINANT_RATIO_INVALID");
  }
  if (options.minUniqueColors !== undefined && (!Number.isInteger(options.minUniqueColors) || options.minUniqueColors < 0 || options.minUniqueColors > 4096)) {
    throw new Error("VISUAL_HEALTH_UNIQUE_COLORS_INVALID");
  }
  if (options.minContrast !== undefined && (!finite(options.minContrast) || options.minContrast < 0 || options.minContrast > 255)) {
    throw new Error("VISUAL_HEALTH_CONTRAST_INVALID");
  }
  const ignoreRegions = options.ignoreRegions ?? [];
  if (!Array.isArray(ignoreRegions)) throw new Error("VISUAL_HEALTH_IGNORE_REGION_INVALID");
  for (const region of ignoreRegions) {
    if (!region || !finite(region.x1) || !finite(region.y1) || !finite(region.x2) || !finite(region.y2)
      || region.x1 < 0 || region.y1 < 0 || region.x2 > 1 || region.y2 > 1
      || region.x2 <= region.x1 || region.y2 <= region.y1) {
      throw new Error("VISUAL_HEALTH_IGNORE_REGION_INVALID");
    }
  }
  return {
    minStdDev: options.minStdDev ?? DEFAULT_MIN_STD_DEV,
    maxDominantRatio: options.maxDominantRatio ?? DEFAULT_MAX_DOMINANT_RATIO,
    minUniqueColors: options.minUniqueColors ?? DEFAULT_MIN_UNIQUE_COLORS,
    minContrast: options.minContrast ?? DEFAULT_MIN_CONTRAST,
    ignoreRegions,
  };
}

function luminance(red: number, green: number, blue: number): number {
  return 0.299 * red + 0.587 * green + 0.114 * blue;
}

function round(value: number, digits: number): number {
  const scale = 10 ** digits;
  return Math.round(value * scale) / scale;
}

function percentile(sorted: number[], ratio: number): number {
  if (sorted.length === 1) return sorted[0];
  const rank = (sorted.length - 1) * ratio;
  const low = Math.floor(rank);
  const high = Math.ceil(rank);
  if (low === high) return sorted[low];
  const weight = rank - low;
  return sorted[low] * (1 - weight) + sorted[high] * weight;
}

export function measureVisualHealth(png: Buffer, options?: VisualHealthMeasureOptions): VisualHealthMeasurement {
  const settings = resolvedOptions(options ?? {});
  const raster = decodePng(png);
  const { width, height, channels, data } = raster;
  const samples: number[] = [];
  const buckets = new Map<number, number>();
  for (let y = 0; y < height; y++) {
    for (let x = 0; x < width; x++) {
      const centerX = x + 0.5;
      const centerY = y + 0.5;
      const ignored = settings.ignoreRegions.some(region =>
        centerX >= region.x1 * width && centerX < region.x2 * width
        && centerY >= region.y1 * height && centerY < region.y2 * height);
      if (ignored) continue;
      const offset = (y * width + x) * channels;
      if (channels === 4 && data[offset + 3] === 0) continue;
      const red = data[offset];
      const green = channels === 1 ? red : data[offset + 1];
      const blue = channels === 1 ? red : data[offset + 2];
      samples.push(luminance(red, green, blue));
      const key = ((red >> 4) << 8) | ((green >> 4) << 4) | (blue >> 4);
      buckets.set(key, (buckets.get(key) ?? 0) + 1);
    }
  }
  if (samples.length === 0) throw new Error("VISUAL_HEALTH_EMPTY");
  const mean = samples.reduce((sum, value) => sum + value, 0) / samples.length;
  const variance = samples.reduce((sum, value) => sum + (value - mean) ** 2, 0) / samples.length;
  let dominant = 0;
  for (const count of buckets.values()) if (count > dominant) dominant = count;
  const ordered = samples.slice().sort((left, right) => left - right);
  const stdDev = Math.sqrt(variance);
  const dominantRatio = dominant / samples.length;
  const uniqueColors = buckets.size;
  const contrast = percentile(ordered, 0.95) - percentile(ordered, 0.05);
  const reasons: string[] = [];
  if (stdDev < settings.minStdDev) reasons.push("stdDev");
  if (dominantRatio > settings.maxDominantRatio) reasons.push("dominantRatio");
  if (uniqueColors < settings.minUniqueColors) reasons.push("uniqueColors");
  if (contrast < settings.minContrast) reasons.push("contrast");
  return {
    valid: true,
    pass: reasons.length === 0,
    stdDev: round(stdDev, 4),
    dominantRatio: round(dominantRatio, 6),
    uniqueColors,
    contrast: round(contrast, 4),
    pixelCount: samples.length,
    reasons,
  };
}

function publish(value: unknown): void {
  console.log(JSON.stringify(value));
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  try {
    const [imagePath, optionsJson] = process.argv.slice(2);
    if (!imagePath) throw new Error("VISUAL_HEALTH_IMAGE_REQUIRED");
    const options = optionsJson ? JSON.parse(optionsJson) as VisualHealthMeasureOptions : undefined;
    publish(measureVisualHealth(readFileSync(imagePath), options));
  } catch (error) {
    const message = error instanceof SyntaxError
      ? "VISUAL_HEALTH_OPTIONS_INVALID"
      : error instanceof Error ? error.message : String(error);
    publish({ valid: false, error: message });
  }
}
