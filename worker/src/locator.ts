import type {NativeOperationArgs} from "./operation-contract.js";
import {randomUUID} from "node:crypto";
import type {TestContext} from "./context.js";
import {runtime,hash} from "./runtime.js";
import {op,ownOperation,OpError} from "./operation.js";
import {immutableSelector,textMatch,descendant,SelectorError,type Selector} from "./selector.js";
import {CollectError,type CollectOptions,type CollectResult} from "./collect.js";
import type {NativeReadRequest,NativeOperationOutcome,NativeActionRequest} from "./generated/protocol.js";
export function locatorId(selector: Selector): string {
  return `locator-${hash(JSON.stringify(selector)).slice(0, 16)}`;
}
export type NativeActionOptions = Pick<NativeActionRequest, "app" | "verify" | "capture" | "timeoutMs">;
export interface NativeReadOptions { timeoutMs?: number }
export interface NativeWaitOptions { state?: "visible" | "hidden"; timeoutMs?: number }
export interface TextLocatorOptions { exact?: boolean }
export interface RoleLocatorOptions { name?: string | RegExp; exact?: boolean }
export interface LocatorFilter { hasText?: string | RegExp; hasNotText?: string | RegExp; has?: Locator; hasNot?: Locator }

export class Locator {
  readonly obligationId: string;
  readonly selector: Selector;
  constructor(private readonly context: TestContext, selector: Selector, obligationId?: string) {
    this.selector = immutableSelector(selector);
    this.obligationId = obligationId ?? locatorId(this.selector);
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
    const result = await op<{ base64: string; evidenceId: string; bounds: number[] }>("artifact.screenshot", { selector: this.selector });
    if (typeof result.base64 !== "string" || !result.evidenceId || !validBounds(result.bounds)) throw new SelectorError("SCREENSHOT_EVIDENCE_REQUIRED");
    const bytes = Buffer.from(result.base64, "base64");
    screenshotEvidence.set(bytes, { evidenceId: result.evidenceId, bounds: result.bounds, hash: hash(bytes) });
    return bytes;
  }
  async boundingBox(options: NativeReadOptions = {}): Promise<{ x: number; y: number; width: number; height: number }> {
    return ownOperation(async () => { const bounds = await this.readProperty("bounds",options); if (!validBounds(bounds)) throw new SelectorError("NATIVE_READ_RESULT_INVALID");
      return { x: bounds[0], y: bounds[1], width: bounds[2] - bounds[0], height: bounds[3] - bounds[1] }; });
  }
  private async native(...args: NativeOperationArgs): Promise<NativeOperationOutcome> {
    const outcome = await op<NativeOperationOutcome>(...args);
    if (outcome.status === "interrupted") runtime().fenced = true;
    if (outcome.status !== "succeeded" && outcome.status !== "noop")
      throw new OpError(outcome.code || (outcome.status === "running" ? "NATIVE_OPERATION_IN_PROGRESS" : "NATIVE_OPERATION_INCOMPLETE"), outcome);
    return outcome;
  }
  async click(options: NativeActionOptions = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "tap", selector: this.selector, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async tap(options: NativeActionOptions = {}): Promise<unknown> { return this.click(options); }
  async longPress(options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "longPress", selector: this.selector,
      durationMs: options.durationMs ?? 1500, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async doubleTap(options: NativeActionOptions = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "doubleTap", selector: this.selector,
      timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async fill(text: string, options: NativeActionOptions = {}): Promise<unknown> { return this.type(text, { ...options, replace: true }); }
  async type(text: string, options: NativeActionOptions & { replace?: boolean } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "type", selector: this.selector, text, replace: options.replace ?? false, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async clear(options: NativeActionOptions = {}): Promise<unknown> { return this.fill("", options); }
  async check(options: NativeActionOptions = {}): Promise<void> {
    await this.native("native.action", { ...options, operationId: randomUUID(), action: "setChecked", selector: this.selector, checked: true, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async uncheck(options: NativeActionOptions = {}): Promise<void> {
    await this.native("native.action", { ...options, operationId: randomUUID(), action: "setChecked", selector: this.selector, checked: false, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async dragTo(target: Locator, options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    if (target.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "drag", selector: this.selector, targetSelector: target.selector,
      durationMs: options.durationMs ?? 800, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async pinch(scale: number, options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "pinch", selector: this.selector, scale,
      durationMs: options.durationMs ?? 800, timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  async waitFor(options: NativeWaitOptions = {}): Promise<unknown> {
    const state = options.state ?? "visible";
    if (state !== "visible" && state !== "hidden") throw new SelectorError("NATIVE_WAIT_STATE_INVALID");
    return op("wait", { selector: this.selector, condition: "visible", expected: state === "visible", timeoutMs: options.timeoutMs ?? 10000 });
  }
  async scroll(direction: "up" | "down" | "left" | "right", options: NativeActionOptions & { durationMs?: number } = {}): Promise<unknown> {
    return this.native("native.action", { ...options, operationId: randomUUID(), action: "scroll", selector: this.selector, direction,
      ...(options.durationMs === undefined ? {} : { durationMs: options.durationMs }), timeoutMs: options.timeoutMs ?? this.context.timeouts.actionabilityMs });
  }
  /** Scrolls under the operation deadline (30 seconds by default); maxSwipes is optional and has no hidden default. */
  async scrollIntoViewIfNeeded(options: NativeActionOptions & { direction?: "up" | "down" | "left" | "right"; container?: Locator; maxSwipes?: number } = {}): Promise<NativeOperationOutcome> {
    if (options.container !== undefined && (!(options.container instanceof Locator) || options.container.context !== this.context)) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
    return this.native("native.scroll", { ...options, container: options.container?.selector, operationId: randomUUID(), selector: this.selector,
      direction: options.direction ?? "up",
      ...(options.maxSwipes === undefined ? {} : { maxSwipes: options.maxSwipes }), timeoutMs: options.timeoutMs ?? 30000 });
  }
  async collect(options: CollectOptions<Locator>): Promise<CollectResult> {
    return ownOperation(async () => {
      for (const locator of [options.container, options.start, options.end]) if (!(locator instanceof Locator) || locator.context !== this.context) throw new SelectorError("LOCATOR_CONTEXT_MISMATCH");
      const outcome = await op<NativeOperationOutcome>("native.collect", { ...(options.app === undefined ? {} : {app:options.app}), operationId: randomUUID(), rowSelector: this.selector,
        container: options.container.selector, start: options.start.selector, end: options.end.selector,
        fields: Object.fromEntries(Object.entries(options.fields).map(([name, field]) => [name, { ...field, ...(field.selector ? { selector: immutableSelector(field.selector) } : {}) }])),
        stableKey: options.stableKey, direction: options.direction ?? "up", maxPages: options.maxPages ?? 20, maxItems: options.maxItems ?? 1000, timeoutMs: options.timeoutMs ?? 30000 });
      if (outcome.status === "interrupted") runtime().fenced = true;
      if (!outcome.collect) throw new OpError(outcome.code || "COLLECT_RESULT_UNAVAILABLE", outcome);
      const collection = outcome.collect as CollectResult; // scalar fields are enforced by NativeCollectResult schema
      if (outcome.code || !["succeeded", "partial"].includes(outcome.status)) {
        const error = new OpError(outcome.code || "NATIVE_OPERATION_INCOMPLETE", outcome);
        throw new CollectError(error.code, collection, error);
      }
      if (options.artifactName) await this.context.testInfo.attach(options.artifactName, { contentType: "application/json", body: JSON.stringify(collection) });
      return collection;
    });
  }
}

export const screenshotEvidence = new WeakMap<Uint8Array, { evidenceId: string; bounds: number[]; hash: string }>();
function validBounds(value: unknown): value is number[] {
  return Array.isArray(value) && value.length === 4 && value.every(n => typeof n === "number" && Number.isFinite(n)) && value[2] > value[0] && value[3] > value[1];
}
