import type { ImageLocateOptions, ImageLocateResult, ScreenshotFrame, TestContext } from "./context.js";
import { screenshotEvidence, type ScreenshotEvidence } from "./locator.js";
import { op, ownOperation } from "./operation.js";
import type { TemplateMatch, TemplateRegion } from "./template.js";

export interface OCROptions {
  screenshot?: Uint8Array;
  region?: TemplateRegion;
  matchRange?: boolean;
}

type Bounds = [number, number, number, number];
export interface OCRItem {
  text: string;
  confidence: number;
  bounds: Bounds;
  polygon?: number[][];
  words?: Array<{ text: string; bounds: Bounds }>;
}

export interface OCRResult {
  items: OCRItem[];
  image: { width: number; height: number };
  observationId?: string;
  evidenceId?: string;
}

export interface ImageTextOptions extends OCROptions {
  exact?: boolean;
  minConfidence?: number;
}

async function capture(ctx: TestContext, screenshot?: Uint8Array) {
  const source = screenshot ?? await ctx.ui.screenshot();
  const bytes = Buffer.isBuffer(source) ? source : Buffer.from(source);
  const size = readPngSize(bytes);
  const evidence = screenshotEvidence(source);
  const frame = evidence && deviceFrame(evidence, size);
  return {
    size, observationId: frame?.observationId, evidenceId: evidence?.evidenceId,
    input: { ...(evidence ? { evidenceId: evidence.evidenceId } : { screenshot: bytes.toString("base64") }),
      ...(frame && { observationId: frame.observationId }) },
  };
}

function inside(bounds: Bounds, size: OCRResult["image"], region?: TemplateRegion) {
  if (!Array.isArray(bounds) || bounds.length !== 4 || !bounds.every(Number.isFinite)) return false;
  const [left, top, right, bottom] = bounds;
  return left >= 0 && top >= 0 && right > left && bottom > top && right <= size.width && bottom <= size.height
    && (!region || (left >= region.x && top >= region.y && right <= region.x + region.width && bottom <= region.y + region.height));
}

export async function locate(ctx: TestContext, template: Uint8Array, options: ImageLocateOptions = {}): Promise<ImageLocateResult> {
  const { screenshot, ...settings } = options;
  const frame = await capture(ctx, screenshot);
  const { matches } = await op<{ matches: TemplateMatch[] }>("capability.call", {
    id: "vision.template", version: 1, input: { ...frame.input, template: Buffer.from(template).toString("base64"), options: settings },
  });
  if (!Array.isArray(matches) || matches.length > (settings.maxMatches ?? 10)) throw new Error("TEMPLATE_RESULT_INVALID");
  let previous = 1;
  for (const match of matches) {
    const { x, y, width, height } = match.bounds;
    if (!inside([x, y, x + width, y + height], frame.size, settings.region)
        || !Number.isFinite(match.score) || match.score < (settings.threshold ?? 0.7) || match.score > previous
        || !Number.isFinite(match.scale) || match.scale <= 0
        || match.center.x !== x + width / 2 || match.center.y !== y + height / 2) {
      throw new Error("TEMPLATE_RESULT_INVALID");
    }
    previous = match.score;
  }
  return { matches, best: matches[0] ?? null, screenshotSize: frame.size,
    evidenceId: frame.evidenceId, observationId: frame.observationId };
}

// A test context belongs to one frozen attempt. Keep only its last explicit
// device frame, and share the pending request across simultaneous queries.
type Frame = Awaited<ReturnType<typeof capture>>;
const lastRecognition = new WeakMap<TestContext, { key: string; result: Promise<OCRResult> }>();

export async function recognize(ctx: TestContext, options: OCROptions = {}): Promise<OCRResult> {
  const { screenshot, matchRange = false } = options;
  const region = options.region && { ...options.region };
  const frame = await capture(ctx, screenshot);
  if (!screenshot || !frame.observationId || !frame.evidenceId) return inferText(frame, matchRange, region);

  const key = JSON.stringify([frame.observationId, frame.evidenceId, matchRange,
    region && [region.x, region.y, region.width, region.height]]);
  let entry = lastRecognition.get(ctx);
  if (entry?.key !== key) {
    entry = { key, result: inferText(frame, matchRange, region) };
    lastRecognition.set(ctx, entry);
  }
  try {
    return structuredClone(await entry.result);
  } catch (error) {
    if (lastRecognition.get(ctx) === entry) lastRecognition.delete(ctx);
    throw error;
  }
}

async function inferText(frame: Frame, matchRange: boolean, region?: TemplateRegion): Promise<OCRResult> {
  const { items } = await op<{ items: OCRItem[] }>("capability.call", {
    id: "vision.ocr", version: 1, matchRange,
    input: { ...frame.input, ...(region && { region }) },
  });
  if (!Array.isArray(items)) throw new Error("OCR_RESULT_INVALID");
  for (const item of items) {
    if (typeof item.text !== "string" || !item.text || !Number.isFinite(item.confidence)
        || item.confidence < 0 || item.confidence > 1 || !inside(item.bounds, frame.size, region)) {
      throw new Error("OCR_RESULT_INVALID");
    }
    if (item.words) {
      const [x,y,right,bottom] = item.bounds;
      if (!Array.isArray(item.words) || item.words.some(word => typeof word.text !== "string" || !word.text
          || !inside(word.bounds, frame.size, { x, y, width: right-x, height: bottom-y }))
          || item.words.map(word => word.text).join("") !== item.text) throw new Error("OCR_WORDS_INVALID");
    }
  }
  return { items, image: frame.size, observationId: frame.observationId, evidenceId: frame.evidenceId };
}

// Only use boundaries reported by the recognizer. Never estimate a character
// position by dividing the width of a proportional-font line.
function rangeBounds(item: OCRItem, text: string): Bounds[] {
  if (item.text === text) return [item.bounds];
  if (!item.words?.length) throw new Error("OCR_RANGE_UNAVAILABLE");
  const found: Bounds[] = [];
  for (let start = 0; start < item.words.length; start++) {
    let part = "";
    const box: Bounds = [...item.words[start].bounds];
    for (let end = start; end < item.words.length; end++) {
      const word = item.words[end];
      part += word.text;
      if (!text.startsWith(part)) break;
      const [l,t,r,b] = word.bounds;
      box[0] = Math.min(box[0], l); box[1] = Math.min(box[1], t);
      box[2] = Math.max(box[2], r); box[3] = Math.max(box[3], b);
      if (part === text) { found.push(box); break; }
    }
  }
  if (!found.length) throw new Error("OCR_RANGE_UNAVAILABLE");
  return found;
}

export class ImageTextLocator {
  private readonly ctx: TestContext;
  private readonly text: string;
  private readonly options: ImageTextOptions & { minConfidence: number };
  constructor(ctx: TestContext, text: string, options: ImageTextOptions = {}) {
    const threshold = options.minConfidence ?? 0.8;
    if (!text.trim() || !Number.isFinite(threshold) || threshold < 0 || threshold > 1) throw new Error("OCR_QUERY_INVALID");
    this.ctx = ctx;
    this.text = text;
    this.options = { ...options, minConfidence: threshold };
  }

  private async resolve() {
    const { items, observationId } = await this.ctx.vision.ocr(this.options);
    const { exact, matchRange, minConfidence } = this.options;
    const matches = items.filter(item => item.confidence >= minConfidence
      && (matchRange || exact === false ? item.text.includes(this.text) : item.text === this.text));
    const boxes = matches.flatMap(item => matchRange ? rangeBounds(item, this.text) : [item.bounds]);
    return { boxes, observationId };
  }

  async isVisible() { return (await this.resolve()).boxes.length > 0; }

  click() {
    return ownOperation(async () => {
      const { boxes, observationId } = await this.resolve();
      if (!boxes.length) throw new Error("OCR_TEXT_NOT_FOUND");
      if (boxes.length !== 1) throw new Error("OCR_TEXT_AMBIGUOUS");
      if (!observationId) throw new Error("OBSERVED_POINT_REQUIRED");
      const [left,top,right,bottom] = boxes[0];
      return this.ctx.ui.tapPoint({ x: (left+right)/2, y: (top+bottom)/2, observationId });
    });
  }
}

export function deviceFrame(
  frame: ScreenshotEvidence,
  size: { width: number; height: number },
): ScreenshotFrame | undefined {
  if (typeof frame.observationId !== "string" || !frame.observationId ||
      !Array.isArray(frame.physicalSize) || frame.physicalSize.length !== 2 ||
      frame.physicalSize[0] !== size.width || frame.physicalSize[1] !== size.height ||
      frame.bounds[0] !== 0 || frame.bounds[1] !== 0 ||
      frame.bounds[2] !== size.width || frame.bounds[3] !== size.height) return undefined;
  return { observationId: frame.observationId, evidenceId: frame.evidenceId, ...size };
}

export function readPngSize(bytes: Buffer): { width: number; height: number } {
  if (bytes.length < 24 || bytes.readBigUInt64BE() !== 0x89504e470d0a1a0an) throw new Error("PNG_SIGNATURE_INVALID");
  return { width: bytes.readUInt32BE(16), height: bytes.readUInt32BE(20) };
}
