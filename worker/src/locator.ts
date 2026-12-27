import type {NativeOperationArgs} from "./operation-contract.js";
import {randomUUID} from "node:crypto";
import type {TestContext} from "./context.js";
import {op,ownOperation,OpError} from "./operation.js";
import {immutableSelector,textMatch,descendant,SelectorError,type Selector} from "./selector.js";
import type {NativeReadRequest,NativeOperationOutcome,NativeActionRequest} from "./generated/protocol.js";
let locatorSequence = 0;
export type NativeActionOptions = Pick<NativeActionRequest, "app" | "verify" | "capture" | "timeoutMs">;
export interface NativeReadOptions { timeoutMs?: number }
export interface NativeWaitOptions { state?: "visible" | "hidden"; timeoutMs?: number; app?: string }
export interface TextLocatorOptions { exact?: boolean }
export interface RoleLocatorOptions { name?: string | RegExp; exact?: boolean }
export interface LocatorFilter { hasText?: string | RegExp; hasNotText?: string | RegExp; has?: Locator; hasNot?: Locator }

export class Locator {
  readonly obligationId: string;
  readonly selector: Selector;
  constructor(private readonly context: TestContext, selector: Selector, obligationId?: string) {
    this.selector = immutableSelector(selector);
    this.obligationId = obligationId ?? `locator-${++locatorSequence}`;
  }
  locator(selector: Selector, obligationId?: string): Locator { return new Locator(this.context, descendant(this.selector, selector), obligationId); }
  getByRole(role: string, options: RoleLocatorOptions = {}): Locator { return this.locator({ role, ...(options.name === undefined ? {} : { label: textMatch(options.name, options) }) }); }
  getByLabel(value: string | RegExp, options: TextLocatorOptions = {}): Locator { return this.locator({ label: textMatch(value, options) }); }
  getByTestId(id: string): Locator { return this.locator({ id }); }
  getByPlaceholder(value: string | RegExp, options: TextLocatorOptions = {}): Locator { return this.locator({ placeholder: textMatch(value, options) }); }
  getByText(value: string | RegExp, options: TextLocatorOptions = {}): Locator { return this.locator({ text: textMatch(value, options) }); }
  filter(options: LocatorFilter): Locator {
    for (const child of [options.has, options.hasNot]) if (child && child.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return new Locator(this.context, { kind: "filter", locator: this.selector,
      ...(options.hasText === undefined ? {} : { hasText: textMatch(options.hasText, { exact: false }) }),
      ...(options.hasNotText === undefined ? {} : { hasNotText: textMatch(options.hasNotText, { exact: false }) }),
      ...(options.has ? { has: options.has.selector } : {}), ...(options.hasNot ? { hasNot: options.hasNot.selector } : {}) });
  }
  and(other: Locator): Locator { return this.combine("and", other); }
  or(other: Locator): Locator { return this.combine("or", other); }
  private combine(kind: "and" | "or", other: Locator): Locator {
    if (other.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return new Locator(this.context, { kind, locators: [this.selector, other.selector] });
  }
  /** Index is this capture's enumeration order, not a stable business identity. */
  nth(index: number): Locator {
    if (!Number.isSafeInteger(index) || index < -10000 || index > 10000) throw new SelectorError("SELECTOR_INDEX_INVALID");
    return new Locator(this.context, { kind: "nth", locator: this.selector, index });
  }
  first(): Locator { return this.nth(0); }
  last(): Locator { return this.nth(-1); }
  async count(): Promise<number> {
    return ownOperation(async () => {
      const value = await this.readProperty("count");
      if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0) throw new SelectorError("SELECTOR_RESOLUTION_UNVERIFIED");
      return value;
    });
  }
  private async readProperty(property: NativeReadRequest["property"], options: NativeReadOptions = {}): Promise<unknown> {
    const wait = property !== "count";
    const result = await this.context.ui.read({ property, selector: this.selector,
      ...(wait ? {wait:true,...(options.timeoutMs === undefined ? {} : {timeoutMs:options.timeoutMs})} : {}) });
    if (!result.readId || result.property !== property) throw new SelectorError("NATIVE_READ_RESULT_INVALID");
    if (!result.available && (wait || result.code === "SELECTOR_RESOLUTION_UNVERIFIED")) throw new SelectorError(result.code || "NATIVE_READ_RESULT_UNAVAILABLE");
    return result.available ? result.value : undefined;
  }
  async textContent(options: NativeReadOptions = {}): Promise<string> { return ownOperation(async () => { const value = await this.readProperty("text",options); if(typeof value !== "string") throw new SelectorError("NATIVE_READ_RESULT_INVALID");return value; }); }
  async isEnabled(options: NativeReadOptions = {}): Promise<boolean> { return this.readBoolean("enabled",options); }
  async isFocused(options: NativeReadOptions = {}): Promise<boolean> { return this.readBoolean("focused",options); }
  async isChecked(options: NativeReadOptions = {}): Promise<boolean> { return this.readBoolean("checked",options); }
  private readBoolean(property: "enabled"|"focused"|"checked", options: NativeReadOptions): Promise<boolean> { return ownOperation(async()=>{const value=await this.readProperty(property,options);if(typeof value!=="boolean")throw new SelectorError("NATIVE_READ_RESULT_INVALID");return value;}); }
  async inputValue(options: NativeReadOptions = {}): Promise<string> {
    return ownOperation(async () => {
      const value = await this.readProperty("text",options);
      if (typeof value !== "string") throw new SelectorError("INPUT_VALUE_UNAVAILABLE");
      return value;
    });
  }
  async screenshot(): Promise<Buffer> {
    return captureScreenshot(this.selector);
  }
  async boundingBox(options: NativeReadOptions = {}): Promise<{ x: number; y: number; width: number; height: number }> {
    return ownOperation(async () => { const bounds = await this.readProperty("bounds",options); if (!validBounds(bounds)) throw new SelectorError("NATIVE_READ_RESULT_INVALID");
      return { x: bounds[0], y: bounds[1], width: bounds[2] - bounds[0], height: bounds[3] - bounds[1] }; });
  }
  private async native(...args: NativeOperationArgs): Promise<NativeOperationOutcome> {
    const outcome = await op<NativeOperationOutcome>(...args);
    if (outcome.status !== "succeeded" && outcome.status !== "noop")
      throw new OpError(outcome.code || (outcome.status === "running" ? "NATIVE_OPERATION_IN_PROGRESS" : "NATIVE_OPERATION_INCOMPLETE"), outcome);
    return outcome;
  }
  async click(options: NativeActionOptions = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "tap", selector: this.selector });
  }
  async tap(options: NativeActionOptions = {}): Promise<unknown> { return this.click(options); }
  async longPress(options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "longPress", selector: this.selector,
      durationMs: options.durationMs ?? 1500 });
  }
  async doubleTap(options: NativeActionOptions = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "doubleTap", selector: this.selector });
  }
  async fill(text: string, options: NativeActionOptions = {}): Promise<unknown> { return this.type(text, { ...options, replace: true }); }
  async type(text: string, options: NativeActionOptions & { replace?: boolean } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "type", selector: this.selector, text, replace: options.replace ?? false });
  }
  async clear(options: NativeActionOptions = {}): Promise<unknown> { return this.fill("", options); }
  async check(options: NativeActionOptions = {}): Promise<void> {
    await this.native("native.action", { ...options, operationId: randomUUID(), action: "setChecked", selector: this.selector, checked: true });
  }
  async uncheck(options: NativeActionOptions = {}): Promise<void> {
    await this.native("native.action", { ...options, operationId: randomUUID(), action: "setChecked", selector: this.selector, checked: false });
  }
  async dragTo(target: Locator, options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    if (target.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "drag", selector: this.selector, targetSelector: target.selector,
      durationMs: options.durationMs ?? 800 });
  }
  async pinch(scale: number, options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "pinch", selector: this.selector, scale,
      durationMs: options.durationMs ?? 800 });
  }
  async waitFor(options: NativeWaitOptions = {}): Promise<unknown> {
    const state = options.state ?? "visible";
    if (state !== "visible" && state !== "hidden") throw new SelectorError("NATIVE_WAIT_STATE_INVALID");
    return op("wait", { selector: this.selector, app: options.app, condition: "visible", expected: state === "visible", timeoutMs: options.timeoutMs ?? this.context.timeouts.assertionMs });
  }
  async scroll(direction: "up" | "down" | "left" | "right", options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "scroll", selector: this.selector, direction,
      ...(options.durationMs === undefined ? {} : { durationMs: options.durationMs }) });
  }
  /** Shares the case deadline unless a shorter operation timeout is declared. */
  async scrollIntoViewIfNeeded(options: NativeActionOptions & { direction?: "up" | "down" | "left" | "right"; container?: Locator; maxSwipes?: number } = {}): Promise<NativeOperationOutcome> {
    if (options.container !== undefined && (!(options.container instanceof Locator) || options.container.context !== this.context)) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return this.native("native.scroll", { ...options, container: options.container?.selector, operationId: randomUUID(), selector: this.selector,
      direction: options.direction ?? "up",
      ...(options.maxSwipes === undefined ? {} : { maxSwipes: options.maxSwipes }) });
  }
}

export interface ScreenshotEvidence {
  evidenceId: string;
  bounds: number[];
  base64: string;
  observationId?: string;
  physicalSize?: [number, number] | null;
}

const screenshots = new WeakMap<Uint8Array, ScreenshotEvidence>();

export async function captureScreenshot(selector?: Selector): Promise<Buffer> {
  const result = await op<ScreenshotEvidence>("artifact.screenshot", selector ? { selector } : {});
  if (typeof result.base64 !== "string" || !result.evidenceId || !validBounds(result.bounds)) {
    throw new SelectorError("SCREENSHOT_EVIDENCE_REQUIRED");
  }
  const bytes = Buffer.from(result.base64, "base64");
  // A locator crop uses local coordinates, even if it spans the whole screen.
  const { evidenceId, bounds, base64 } = result;
  screenshots.set(bytes, selector ? { evidenceId, bounds, base64 } : result);
  return bytes;
}

export function screenshotEvidence(bytes: Uint8Array): ScreenshotEvidence | undefined {
  const recorded = screenshots.get(bytes);
  // A Buffer can be edited in place after capture. A modified image no
  // longer represents the Engine's evidence for matching or attachment.
  return recorded && Buffer.isBuffer(bytes) && bytes.toString("base64") === recorded.base64 ? recorded : undefined;
}

function validBounds(value: unknown): value is number[] {
  return Array.isArray(value) && value.length === 4 && value.every(n => typeof n === "number" && Number.isFinite(n)) && value[2] > value[0] && value[3] > value[1];
}
