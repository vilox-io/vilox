import type {
  WebBinding, WebBindRequest, WebElement, WebInspection, WebSelector, WebSelectorStep, WebTarget,
} from "./generated/protocol.js";
import { setTimeout as delay } from "node:timers/promises";
import type { AuthorOperationLifecycle } from "./author-operation.js";
import type { OperationCall, NativeInputCall, OperationParams } from "./operation-contract.js";

type WebOperationCode =
  "WEB_BINDING_INVALID"
  | "WEB_CHECKED_STATE_UNAVAILABLE"
  | "WEB_CHECK_TIMEOUT_INVALID"
  | "WEB_FRAME_URL_REQUIRED"
  | "WEB_INSPECTION_CONTEXT_CHANGED"
  | "WEB_INSPECTION_INCOMPLETE"
  | "WEB_NATIVE_ANCHOR_REQUIRED"
  | "WEB_OBLIGATION_REQUIRED"
  | "WEB_ROOT_DEPTH"
  | "WEB_SELECTOR_INDEX_INVALID"
  | "WEB_SELECTOR_INVALID"
  | "WEB_SELECTOR_REQUIRED"
  | "WEB_TARGET_AMBIGUOUS"
  | "WEB_TARGET_MISSING_OR_AMBIGUOUS"
  | "WEB_TARGET_NOT_ACTIONABLE"
  | "WEB_TEXT_REQUIRED"
  | "WEB_TEXT_UNAVAILABLE"
  | "WEB_VALUE_UNAVAILABLE";

export class WebOperationError extends Error {
  constructor(readonly code: WebOperationCode) {
    super(code);
    this.name = "WebOperationError";
  }
}

export class WebWaitError extends Error {
  constructor(readonly code: "WEB_WAIT_INVALID" | "WEB_WAIT_ABORTED" | "WEB_WAIT_TIMEOUT") {
    super(code);
    this.name = "WebWaitError";
  }
}
function webActive(lifecycle: AuthorOperationLifecycle): void {
  if (lifecycle.signal.aborted) throw new WebWaitError("WEB_WAIT_ABORTED");
}

export type WebCall = OperationCall;
export type WebInput = NativeInputCall;
export interface WebViews {
  targets(): Promise<WebTarget[]>;
  page(options: { url: string; targetId?: string; debugPort?: number }): Promise<WebPage>;
}

function selector(steps: WebSelectorStep[]): WebSelector {
  if (!steps.length || steps.length > 16) throw new WebOperationError("WEB_SELECTOR_REQUIRED");
  return { steps };
}
const css = (value: string) => {
  if (!value.trim() || value.length > 4096) throw new WebOperationError("WEB_SELECTOR_INVALID");
  return { kind: "css", value } as WebSelectorStep;
};
const query = (kind: string, value: string, options: Record<string, unknown> = {}) => {
  if (!value || value.length > 4096) throw new WebOperationError("WEB_SELECTOR_INVALID");
  return { kind, value, ...options } as WebSelectorStep;
};
const attribute = (name: string, value: string) => `[${name}="${value.replace(/["\\\n\r\f]/g, character => "\\" + character.codePointAt(0)!.toString(16) + " ")}"]`;

/** These clients only speak Engine ops. They never receive a debugger URL,
 * device credential, direct socket, lease, or another mutation retry loop. */
export function createWebViews(read: WebCall, input: WebInput, lifecycle: AuthorOperationLifecycle, assertionMs: number): WebViews {
  if (!lifecycle || typeof lifecycle.run !== "function" || !lifecycle.signal || typeof lifecycle.signal.addEventListener !== "function")
    throw new TypeError("AUTHOR_OPERATION_LIFECYCLE_REQUIRED");
  const bind = (request: WebBindRequest): Promise<WebPage> => lifecycle.run(async () => {
    webActive(lifecycle);
    const binding = await read<WebBinding>("web.bind", request);
    webActive(lifecycle);
    if (!binding.contextId || !binding.documentId || !binding.app || !binding.deviceId || binding.url !== request.url)
      throw new WebOperationError("WEB_BINDING_INVALID");
    return new WebPage(binding, read, input, bind, lifecycle, assertionMs);
  });
  return {
    targets: () => lifecycle.run(async () => { webActive(lifecycle); return read<WebTarget[]>("web.targets"); }),
    page: options => bind({ url: options.url, ...(options.targetId ? { targetId: options.targetId } : {}), ...(options.debugPort === undefined ? {} : { debugPort: options.debugPort }) }),
  };
}

export class WebPage {
  constructor(
    readonly binding: WebBinding,
    private readonly read: WebCall,
    private readonly input: WebInput,
    private readonly bind: (request: WebBindRequest) => Promise<WebPage>,
    private readonly lifecycle: AuthorOperationLifecycle,
    readonly assertionMs: number,
  ) {}
  locator(value: string): WebLocator { return new WebLocator(this, selector([css(value)]), this.lifecycle); }
  getByTestId(value: string): WebLocator { return new WebLocator(this, selector([query("testId", value)]), this.lifecycle); }
  getByText(value: string, options: { exact?: boolean } = {}): WebLocator { return new WebLocator(this, selector([query("text", value, { exact: options.exact ?? true })]), this.lifecycle); }
  getByRole(value: string, options: { name?: string; exact?: boolean; includeHidden?: boolean } = {}): WebLocator { return new WebLocator(this, selector([query("role", value, { ...options, exact: options.exact ?? true })]), this.lifecycle); }
  getByLabel(value: string, options: { exact?: boolean } = {}): WebLocator { return new WebLocator(this, selector([query("label", value, { exact: options.exact ?? true })]), this.lifecycle); }
  getByPlaceholder(value: string): WebLocator { return this.locator(attribute("placeholder", value)); }
  getByTitle(value: string): WebLocator { return this.locator(attribute("title", value)); }
  getByAltText(value: string): WebLocator { return this.locator(attribute("alt", value)); }
  async frame(value: string, expectedUrl: string): Promise<WebPage> {
    css(value);
    if (!expectedUrl) throw new WebOperationError("WEB_FRAME_URL_REQUIRED");
    if (this.binding.rootPath.length >= 16) throw new WebOperationError("WEB_ROOT_DEPTH");
    return this.bind({ url: this.binding.url, parentContextId: this.binding.contextId, rootPath: [...this.binding.rootPath, { kind: "frame", selector: value, expectedUrl }] });
  }
  async shadow(value: string): Promise<WebPage> {
    css(value);
    if (this.binding.rootPath.length >= 16) throw new WebOperationError("WEB_ROOT_DEPTH");
    return this.bind({ url: this.binding.url, parentContextId: this.binding.contextId, rootPath: [...this.binding.rootPath, { kind: "shadow", selector: value }] });
  }
  async inspect(value: WebSelector): Promise<WebInspection> {
    webActive(this.lifecycle);
    const result = await this.read<WebInspection>("web.inspect", { contextId: this.binding.contextId, selector: value });
    webActive(this.lifecycle);
    if (result.binding.contextId !== this.binding.contextId || result.binding.documentId !== this.binding.documentId || result.binding.app !== this.binding.app || result.binding.deviceId !== this.binding.deviceId || result.binding.url !== this.binding.url || result.binding.epoch !== this.binding.epoch || result.binding.sessionId !== this.binding.sessionId || JSON.stringify(result.binding.rootPath) !== JSON.stringify(this.binding.rootPath) || !result.captureId || !result.evidenceRef || !Array.isArray(result.elements))
      throw new WebOperationError("WEB_INSPECTION_CONTEXT_CHANGED");
    return result;
  }
  async mutate(operation: "web.click" | "web.fill" | "web.scroll", value: WebSelector, text?: string): Promise<unknown> {
    return this.lifecycle.run(async () => {
      webActive(this.lifecycle);
      if (operation === "web.fill" && (typeof text !== "string" || text.length > 10000)) throw new WebOperationError("WEB_TEXT_REQUIRED");
      const inspect = async () => {
        const snapshot = await this.inspect(value);
        webActive(this.lifecycle);
        if (!snapshot.complete || snapshot.total !== 1 || snapshot.elements.length !== 1) throw new WebOperationError("WEB_TARGET_MISSING_OR_AMBIGUOUS");
        const element = snapshot.elements[0];
        if (!element.enabled || operation === "web.fill" && !element.editable)
          throw new WebOperationError("WEB_TARGET_NOT_ACTIONABLE");
        if (!snapshot.binding.nativeAnchorId) throw new WebOperationError("WEB_NATIVE_ANCHOR_REQUIRED");
        return snapshot;
      };
      const paramsFor = (snapshot: WebInspection) => ({
        contextId: this.binding.contextId, captureId: snapshot.captureId, selector: value,
        anchorId: snapshot.binding.nativeAnchorId!,
      });
      let snapshot = await inspect();
      if (!snapshot.elements[0].visible && operation !== "web.scroll") {
        // Scrolling is an admitted input with its own receipt. Reads never
        // mutate the page, and a lost scroll reply cannot lead to a click.
        await this.input("web.scroll", paramsFor(snapshot));
        webActive(this.lifecycle);
        snapshot = await inspect();
      }
      if (operation !== "web.scroll" && !snapshot.elements[0].visible)
        throw new WebOperationError("WEB_TARGET_NOT_ACTIONABLE");
      if (operation === "web.scroll" && snapshot.elements[0].visible) return;
      // Once invoked, input owns its native completion. Cancellation must not
      // race that receipt into a fabricated rejected-before-effect result.
      const params = paramsFor(snapshot);
      if (operation === "web.fill") {
        return this.input(operation, { ...params, text: text! });
      }
      return this.input(operation, params);
    });
  }
  assertion(value: WebSelector, obligationId: string, matcher: OperationParams<"check.web">["matcher"], expected: unknown, negated: boolean, timeoutMs = this.assertionMs): Promise<unknown> {
    if (!obligationId) throw new WebOperationError("WEB_OBLIGATION_REQUIRED");
    return this.read("check.web", { obligationId, contextId: this.binding.contextId, selector: value, matcher, expected, negated, timeoutMs });
  }
}

export class WebLocator {
  constructor(readonly page: WebPage, readonly selector: WebSelector, private readonly lifecycle: AuthorOperationLifecycle) {}
  private derive(step: WebSelectorStep): WebLocator { return new WebLocator(this.page, selector([...this.selector.steps, step]), this.lifecycle); }
  locator(value: string): WebLocator { return this.derive(css(value)); }
  getByTestId(value: string): WebLocator { return this.derive(query("testId", value)); }
  getByText(value: string, options: { exact?: boolean } = {}): WebLocator { return this.derive(query("text", value, { exact: options.exact ?? true })); }
  getByRole(value: string, options: { name?: string; exact?: boolean; includeHidden?: boolean } = {}): WebLocator { return this.derive(query("role", value, { ...options, exact: options.exact ?? true })); }
  getByLabel(value: string, options: { exact?: boolean } = {}): WebLocator { return this.derive(query("label", value, { exact: options.exact ?? true })); }
  getByPlaceholder(value: string): WebLocator { return this.locator(attribute("placeholder", value)); }
  getByTitle(value: string): WebLocator { return this.locator(attribute("title", value)); }
  getByAltText(value: string): WebLocator { return this.locator(attribute("alt", value)); }
  nth(index: number): WebLocator {
    if (!Number.isInteger(index) || index < 0 || index > 999) throw new WebOperationError("WEB_SELECTOR_INDEX_INVALID");
    return this.derive({ kind: "nth", index });
  }
  first(): WebLocator { return this.nth(0); }
  async read(): Promise<WebElement[]> {
    const snapshot = await this.page.inspect(this.selector);
    if (!snapshot.complete || snapshot.elements.length !== snapshot.total) throw new WebOperationError("WEB_INSPECTION_INCOMPLETE");
    return snapshot.elements;
  }
  private async one(): Promise<WebElement> {
    const elements = await this.read();
    if (elements.length !== 1) throw new WebOperationError("WEB_TARGET_MISSING_OR_AMBIGUOUS");
    return elements[0];
  }
  async count(): Promise<number> { return (await this.read()).length; }
  async textContent(): Promise<string> { const element = await this.one(); if (!element.textComplete) throw new WebOperationError("WEB_TEXT_UNAVAILABLE"); return element.text; }
  async inputValue(): Promise<string> { const element = await this.one(); if (!element.valueAvailable || typeof element.value !== "string") throw new WebOperationError("WEB_VALUE_UNAVAILABLE"); return element.value; }
  async isVisible(): Promise<boolean> { const elements = await this.read(); if (!elements.length) return false; if (elements.length !== 1) throw new WebOperationError("WEB_TARGET_AMBIGUOUS"); return elements[0].visible; }
  async isEnabled(): Promise<boolean> { return (await this.one()).enabled; }
  async isEditable(): Promise<boolean> { return (await this.one()).editable; }
  async isFocused(): Promise<boolean> { return (await this.one()).focused; }
  async isChecked(): Promise<boolean> { const value = (await this.one()).checked; if (typeof value !== "boolean") throw new WebOperationError("WEB_CHECKED_STATE_UNAVAILABLE"); return value; }
  async boundingBox(): Promise<WebElement["bounds"]> { return (await this.one()).bounds; }
  click(): Promise<unknown> { return this.page.mutate("web.click", this.selector); }
  scrollIntoViewIfNeeded(): Promise<unknown> { return this.page.mutate("web.scroll", this.selector); }
  fill(text: string): Promise<unknown> { if (typeof text !== "string" || text.length > 10000) throw new WebOperationError("WEB_TEXT_REQUIRED"); return this.page.mutate("web.fill", this.selector, text); }
  clear(): Promise<unknown> { return this.fill(""); }
  async waitFor(options: { state?: "visible" | "hidden" | "attached" | "detached"; timeoutMs?: number } = {}): Promise<void> {
    return this.lifecycle.run(async () => {
      const state = options.state ?? "visible", timeout = options.timeoutMs ?? this.page.assertionMs;
      if (!["visible", "hidden", "attached", "detached"].includes(state) || !Number.isSafeInteger(timeout) || timeout < 1 || timeout > 9223372036854)
        throw new WebWaitError("WEB_WAIT_INVALID");
      const deadline = Math.min(performance.now() + timeout, this.lifecycle.deadline), budget = new AbortController();
      const signal = AbortSignal.any([this.lifecycle.signal, budget.signal]);
      const reason = () => new WebWaitError(this.lifecycle.signal.aborted ? "WEB_WAIT_ABORTED" : "WEB_WAIT_TIMEOUT");
      let onAbort!: () => void;
      const interrupted = new Promise<never>((_, reject) => {
        onAbort = () => reject(reason());
        if (signal.aborted) onAbort(); else signal.addEventListener("abort", onAbort, { once: true });
      });
      void interrupted.catch(() => {});
      let timer: ReturnType<typeof setTimeout> | undefined;
      const arm = () => { const remaining = deadline - performance.now(); if (remaining <= 0) budget.abort(); else timer = setTimeout(arm, Math.min(remaining, 2147483647)); };
      arm();
      const check = () => {
        if (signal.aborted) throw reason();
        if (performance.now() >= deadline) throw new WebWaitError("WEB_WAIT_TIMEOUT");
      };
      const within = <V>(read: () => Promise<V>) => Promise.race([Promise.resolve().then(() => { check(); return read(); }), interrupted]);
      try {
        for (;;) {
          check();
          const elements = await within(() => this.read());
          check();
          if (["visible", "hidden"].includes(state) && elements.length > 1) throw new WebOperationError("WEB_TARGET_AMBIGUOUS");
          const visible = elements.length === 1 && elements[0].visible;
          const done = state === "attached" ? elements.length > 0 : state === "detached" ? elements.length === 0 : state === "visible" ? visible : !visible;
          if (done) return;
          await within(() => delay(Math.min(100, Math.max(0, deadline - performance.now())), undefined, { signal }));
        }
      } finally {
        clearTimeout(timer);
        signal.removeEventListener("abort", onAbort);
        budget.abort();
      }
    });
  }
}

export interface WebLocatorAssertion {
  readonly not: WebLocatorAssertion;
  toBeVisible(options?: { timeoutMs?: number }): Promise<unknown>;
  toBeHidden(options?: { timeoutMs?: number }): Promise<unknown>;
  toBeEnabled(options?: { timeoutMs?: number }): Promise<unknown>;
  toBeDisabled(options?: { timeoutMs?: number }): Promise<unknown>;
  toBeEditable(options?: { timeoutMs?: number }): Promise<unknown>;
  toBeChecked(options?: { timeoutMs?: number }): Promise<unknown>;
  toBeFocused(options?: { timeoutMs?: number }): Promise<unknown>;
  toHaveText(value: string, options?: { timeoutMs?: number }): Promise<unknown>;
  toHaveValue(value: string, options?: { timeoutMs?: number }): Promise<unknown>;
  toHaveCount(value: number, options?: { timeoutMs?: number }): Promise<unknown>;
}
export function webAssertion(locator: WebLocator, obligationId: string, negated = false): WebLocatorAssertion {
  const check = (matcher: OperationParams<"check.web">["matcher"], expected: unknown, options: { timeoutMs?: number } = {}) => {
    const timeout = options.timeoutMs ?? locator.page.assertionMs;
    if (!Number.isSafeInteger(timeout) || timeout < 1 || timeout > 9223372036854) throw new WebOperationError("WEB_CHECK_TIMEOUT_INVALID");
    return locator.page.assertion(locator.selector, obligationId, matcher, expected, negated, timeout);
  };
  return {
    get not() { return webAssertion(locator, obligationId, !negated); },
    toBeVisible: options => check("visible", true, options),
    toBeHidden: options => check("hidden", true, options),
    toBeEnabled: options => check("enabled", true, options),
    toBeDisabled: options => check("enabled", false, options),
    toBeEditable: options => check("editable", true, options),
    toBeChecked: options => check("checked", true, options),
    toBeFocused: options => check("focused", true, options),
    toHaveText: (value, options) => check("text", value, options),
    toHaveValue: (value, options) => check("value", value, options),
    toHaveCount: (value, options) => check("count", value, options),
  };
}
