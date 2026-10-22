import type { ScreenTextConfig, ScreenTextReadResult, ScreenTextLine } from "./generated/protocol.js";
import type { OperationCall, NativeInputCall } from "./operation-contract.js";
import type { AuthorOperationRunner } from "./author-operation.js";

export type { ScreenTextConfig, ScreenTextReadResult, ScreenTextLine } from "./generated/protocol.js";
export interface ScreenTextOptions {
  readonly config?: ScreenTextConfig;
  readonly timeoutMs?: number;
}
export interface ScreenTextMatchOptions extends ScreenTextOptions {
  readonly exact?: boolean;
  readonly minConfidence?: number;
  /** Top-left physical pixel rectangle [left, top, right, bottom]. */
  readonly region?: readonly number[];
}
export interface ScreenTextMatch {
  readonly capture: ScreenTextReadResult;
  readonly line: ScreenTextLine;
}
type ScreenTextFilterOptions = Pick<ScreenTextMatchOptions, "exact" | "minConfidence" | "region">;

export class ScreenTextError extends Error {
  constructor(readonly code: string) {
    super(code);
    this.name = "ScreenTextError";
  }
}
const fail = (code: string) => new ScreenTextError(code);
const config = (): ScreenTextConfig => ({ languages: ["en-US"], recognitionLevel: "accurate", revision: 3, languageCorrection: false, minimumTextHeight: 0 });
const finite = (value: unknown): value is number => typeof value === "number" && Number.isFinite(value);

function validateMatchOptions(options: ScreenTextMatchOptions): void {
  if (options.minConfidence !== undefined && (!finite(options.minConfidence) || options.minConfidence < 0 || options.minConfidence > 1))
    throw fail("SCREEN_TEXT_CONFIDENCE_INVALID");
  const box = options.region;
  if (box !== undefined && (!Array.isArray(box) || box.length !== 4 || !box.every(finite) || box[0] < 0 || box[1] < 0 || box[2] <= box[0] || box[3] <= box[1] || box[2] > 16384 || box[3] > 16384))
    throw fail("SCREEN_TEXT_REGION_INVALID");
}
function matches(result: ScreenTextReadResult, value: string | RegExp, options: ScreenTextMatchOptions): ScreenTextLine[] {
  const region = options.region, threshold = options.minConfidence ?? 0.7;
  return result.lines.filter(line => {
    if (line.confidence < threshold || region && (line.bounds[0] < region[0] || line.bounds[1] < region[1] || line.bounds[2] > region[2] || line.bounds[3] > region[3])) return false;
    // Stateful regexp flags must not make a line's result depend on its index
    // or mutate an author's reusable RegExp instance.
    if (value instanceof RegExp) return new RegExp(value.source, value.flags.replace(/[gy]/g, "")).test(line.text);
    return options.exact === false ? line.text.includes(value) : line.text === value;
  });
}

export class Screen {
  constructor(
    private readonly op: OperationCall,
    private readonly input: NativeInputCall,
    private readonly run: AuthorOperationRunner,
    readonly signal: AbortSignal,
  ) {}

  texts(options: ScreenTextOptions = {}): Promise<ScreenTextReadResult> {
    return this.run(async () => {
      const timeoutMs = options.timeoutMs ?? 30000;
      if (!Number.isInteger(timeoutMs) || timeoutMs < 1 || timeoutMs > 60000) throw fail("SCREEN_TEXT_BUDGET_INVALID");
      if (this.signal.aborted) throw fail("SCREEN_TEXT_CANCELLED");
      const result = await this.op<ScreenTextReadResult>("screen.read", { config: options.config ?? config(), timeoutMs });
      if (this.signal.aborted) throw fail("SCREEN_TEXT_CANCELLED");
      if (!result?.resultId || !result.observationId || !result.evidenceId || !result.screenshotRef || result.source !== "apple-vision" ||
          !Number.isInteger(result.width) || !Number.isInteger(result.height) || result.width < 1 || result.height < 1 || !Array.isArray(result.lines) ||
          result.lines.some(line => !line || typeof line.text !== "string" || !finite(line.confidence) || line.confidence < 0 || line.confidence > 1 ||
            !Array.isArray(line.bounds) || line.bounds.length !== 4 || !line.bounds.every(finite) || line.bounds[0] < 0 || line.bounds[1] < 0 ||
            line.bounds[2] > result.width || line.bounds[3] > result.height || line.bounds[2] <= line.bounds[0] || line.bounds[3] <= line.bounds[1]))
        throw fail("SCREEN_TEXT_RESULT_INVALID");
      return result;
    });
  }

  text(value: string | RegExp, options: ScreenTextMatchOptions = {}): ScreenTextLocator {
    if (!(typeof value === "string" && value.length > 0) && !(value instanceof RegExp)) throw fail("SCREEN_TEXT_MATCH_REQUIRED");
    validateMatchOptions(options);
    return new ScreenTextLocator(this, value, options, this.input, this.run);
  }

  /** Evaluate every condition against one captured image, with no model call. */
  waitFor(conditions: readonly { text: string | RegExp; present?: boolean; options?: ScreenTextFilterOptions }[],
    options: ScreenTextOptions & { intervalMs?: number } = {}): Promise<ScreenTextReadResult> {
    return this.run(async () => {
      if (!Array.isArray(conditions) || conditions.length < 1 || conditions.length > 32) throw fail("SCREEN_TEXT_CONDITIONS_INVALID");
      for (const condition of conditions) {
        this.text(condition.text, condition.options);
        if (condition.present !== undefined && typeof condition.present !== "boolean" ||
            Object.keys(condition.options ?? {}).some(key => !["exact", "minConfidence", "region"].includes(key)))
          throw fail("SCREEN_TEXT_CONDITIONS_INVALID");
      }
      const timeout = options.timeoutMs ?? 30000, interval = options.intervalMs ?? 150;
      if (!Number.isInteger(timeout) || timeout < 1 || timeout > 60000 || !Number.isInteger(interval) || interval < 25 || interval > 5000)
        throw fail("SCREEN_TEXT_BUDGET_INVALID");
      const deadline = performance.now() + timeout;
      for (;;) {
        if (this.signal.aborted) throw fail("SCREEN_TEXT_CANCELLED");
        const remaining = Math.floor(deadline - performance.now());
        if (remaining < 1) throw fail("SCREEN_TEXT_TIMEOUT");
        const capture = await this.texts({ ...options, timeoutMs: remaining });
        if (performance.now() >= deadline) throw fail("SCREEN_TEXT_TIMEOUT");
        if (conditions.every(condition => (matches(capture, condition.text, condition.options ?? {}).length > 0) === (condition.present ?? true))) return capture;
        await pause(this.signal, Math.min(interval, Math.max(1, deadline - performance.now())));
      }
    });
  }
}

function pause(signal: AbortSignal, milliseconds: number): Promise<void> {
  return new Promise((resolve, reject) => {
    const abort = () => { clearTimeout(timer); signal.removeEventListener("abort", abort); reject(fail("SCREEN_TEXT_CANCELLED")); };
    const timer = setTimeout(() => { signal.removeEventListener("abort", abort); resolve(); }, milliseconds);
    if (signal.aborted) abort(); else signal.addEventListener("abort", abort, { once: true });
  });
}

export class ScreenTextLocator {
  constructor(private readonly screen: Screen, private readonly value: string | RegExp,
    private readonly options: ScreenTextMatchOptions, private readonly input: NativeInputCall, private readonly run: AuthorOperationRunner) {}

  count(): Promise<number> {
    return this.run(async () => matches(await this.screen.texts(this.options), this.value, this.options).length);
  }

  read(): Promise<ScreenTextMatch> {
    return this.run(async () => {
      const capture = await this.screen.texts(this.options), lines = matches(capture, this.value, this.options);
      if (lines.length !== 1) throw fail(lines.length ? "SCREEN_TEXT_AMBIGUOUS" : "SCREEN_TEXT_NOT_FOUND");
      return { capture, line: lines[0] };
    });
  }

  textContent(): Promise<string> {
    return this.run(async () => (await this.read()).line.text);
  }

  waitFor(options: { timeoutMs?: number; intervalMs?: number } = {}): Promise<ScreenTextReadResult> {
    const { exact, minConfidence, region } = this.options;
    return this.screen.waitFor([{ text: this.value, options: { exact, minConfidence, region } }], { config: this.options.config, ...options });
  }

  click(): Promise<unknown> {
    return this.run(async () => {
      const { capture, line } = await this.read();
      if (this.screen.signal.aborted) throw fail("SCREEN_TEXT_CANCELLED");
      // This is a new, observation-bound coordinate input, never a fabricated
      // native selector or replay of an earlier settled/uncertain input.
      return this.input("tap", { x: (line.bounds[0] + line.bounds[2]) / 2, y: (line.bounds[1] + line.bounds[3]) / 2, observationId: capture.observationId });
    });
  }
}
