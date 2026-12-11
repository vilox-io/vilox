import type { AttemptCheckBackendParams } from "./generated/protocol.js";
import {op,OpError,rejectedStepIndex} from "./operation.js";
import {runtime} from "./runtime.js";
import {Locator} from "./locator.js";
import {WebLocator,webAssertion,type WebLocatorAssertion} from "./webview.js";
import type {Selector} from "./selector.js";
import {NetworkRequestExpectation,type NetworkRequestAssertion} from "./network.js";
export interface ValueAssertion {
  toEqual: (expected: unknown, obligationId?: string) => Promise<unknown>;
}
export interface RejectionAssertion {
  toHaveCode: (expectedCode: string) => Promise<unknown>;
}
export interface AssertionOptions { timeoutMs?: number; app?: string }
function assertionTimeout(options: AssertionOptions = {}): number {
  const timeout = options.timeoutMs ?? runtime().context!.timeouts.assertionMs;
  if (!Number.isSafeInteger(timeout) || timeout < 1) throw new Error("INVALID_ASSERTION_TIMEOUT");
  return timeout;
}
export interface LocatorAssertion extends ValueAssertion {
  toBeVisible: (options?: AssertionOptions) => Promise<unknown>;
  toHaveText: (text: string, options?: AssertionOptions) => Promise<unknown>;
  toBeChecked: (options?: AssertionOptions) => Promise<unknown>;
  not: { toBeChecked: (options?: AssertionOptions) => Promise<unknown> };
}
export interface UiStateQuery {
  property: "keyboardVisible";
}
export interface UiStateAssertionOptions extends AssertionOptions {}
export interface UiStateAssertion {
  toEqual: (expected: boolean, options?: UiStateAssertionOptions) => Promise<unknown>;
}
export function expect(value: NetworkRequestExpectation, obligationId?: string): NetworkRequestAssertion;
export function expect(value: WebLocator, obligationId?: string): WebLocatorAssertion;
export function expect(value: Locator, obligationId?: string): LocatorAssertion;
export function expect(value: unknown, obligationId?: string): ValueAssertion;
export function expect(value: unknown, obligationId?: string): ValueAssertion | LocatorAssertion | WebLocatorAssertion | NetworkRequestAssertion {
  if (value instanceof NetworkRequestExpectation) return value.assertion(obligationId);
  if (value instanceof WebLocator) return webAssertion(value, obligationId ?? "author-ui");
  const result: ValueAssertion = {
    toEqual: (expected: unknown, id = obligationId ?? "author-value") =>
      op("check.value", { obligationId: id, actual: value, expected }),
  };
  if (!(value instanceof Locator)) return result;
  const id = obligationId ?? value.obligationId;
  const params = { obligationId: id, selector: value.selector };
  const checked = (expected: boolean, options?: AssertionOptions) => op("check.ui", { ...params, ...options, matcher: "checked", expected, timeoutMs: assertionTimeout(options) });
  return {
    ...result,
    toBeVisible: (options?: AssertionOptions) => op("check.ui", { ...params, ...options, matcher: "visible", timeoutMs: assertionTimeout(options) }),
    toHaveText: (text: string, options?: AssertionOptions) => op("check.ui", { ...params, ...options, matcher: "text", expected: text, timeoutMs: assertionTimeout(options) }),
    toBeChecked: (options?: AssertionOptions) => checked(true, options),
    not: { toBeChecked: (options?: AssertionOptions) => checked(false, options) },
  };
}
expect.ui = (id: string, selector: Selector) => ({
  toHaveText: (text: string, options?: AssertionOptions) =>
    op("check.ui", {
      obligationId: id,
      selector,
      ...options,
      matcher: "text",
      expected: text,
      timeoutMs: assertionTimeout(options),
    }),
  toBeVisible: (options?: AssertionOptions) =>
    op("check.ui", { obligationId: id, selector, ...options, matcher: "visible", timeoutMs: assertionTimeout(options) }),
});
expect.uiState = (id: string, query: UiStateQuery): UiStateAssertion => ({
  toEqual: (expected: boolean, options: UiStateAssertionOptions = {}) =>
    op("check.ui", { obligationId: id, ...options, matcher: query.property, expected, timeoutMs: assertionTimeout(options) }),
});
expect.visual = (id: string, baseline: string) => ({
  toMatch: () => op("check.visual", { obligationId: id, baseline }),
});
expect.backend = (id: string, path: string, options: Pick<AttemptCheckBackendParams, "origin"> = {}) => ({
  toEqual: (expected: unknown) =>
    op("check.backend", { obligationId: id, path, expected, ...options }),
});
expect.rejection = (caught: unknown, obligationId?: string): RejectionAssertion => ({
  toHaveCode: (expectedCode: string) => {
    const id = obligationId ?? "author-rejection";
    if (caught === null || caught === undefined) {
      return op("check.value", { obligationId: id, actual: null, expected: expectedCode });
    }
    if (!(caught instanceof OpError)) return Promise.reject(caught);
    const stepIndex = rejectedStepIndex(caught);
    if (stepIndex === undefined) return Promise.reject(caught);
    const params = {
      obligationId: id,
      actual: caught.code,
      expected: expectedCode,
      rejectedStep: stepIndex,
    };
    return op("check.value", params);
  },
});
