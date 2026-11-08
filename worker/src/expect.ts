import type { AttemptCheckBackendParams } from "./generated/protocol.js";
import {op} from "./operation.js";
import {Locator} from "./locator.js";
import {WebLocator,webAssertion,type WebLocatorAssertion} from "./webview.js";
import type {Selector} from "./selector.js";
import {NetworkRequestExpectation,type NetworkRequestAssertion} from "./network.js";
export interface ValueAssertion {
  toEqual: (expected: unknown, obligationId?: string) => Promise<unknown>;
}
export interface LocatorAssertion extends ValueAssertion {
  toBeVisible: () => Promise<unknown>;
  toHaveText: (text: string) => Promise<unknown>;
  toBeChecked: () => Promise<unknown>;
  not: { toBeChecked: () => Promise<unknown> };
}
export interface UiStateQuery {
  property: "keyboardVisible";
}
export interface UiStateAssertionOptions {
  timeoutMs: number;
}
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
  const params = { obligationId: id, selector: value.selector, timeoutMs: 10000 };
  const checked = (expected: boolean) => op("check.ui", { ...params, matcher: "checked", expected });
  return {
    ...result,
    toBeVisible: () => op("check.ui", { ...params, matcher: "visible" }),
    toHaveText: (text: string) => op("check.ui", { ...params, matcher: "text", expected: text }),
    toBeChecked: () => checked(true),
    not: { toBeChecked: () => checked(false) },
  };
}
expect.ui = (id: string, selector: Selector) => ({
  toHaveText: (text: string) =>
    op("check.ui", {
      obligationId: id,
      selector,
      matcher: "text",
      expected: text,
      timeoutMs: 10000,
    }),
  toBeVisible: () =>
    op("check.ui", { obligationId: id, selector, matcher: "visible", timeoutMs: 10000 }),
});
expect.uiState = (id: string, query: UiStateQuery): UiStateAssertion => ({
  toEqual: (expected: boolean, options: UiStateAssertionOptions = { timeoutMs: 10000 }) =>
    op("check.ui", { obligationId: id, matcher: query.property, expected, timeoutMs: options.timeoutMs }),
});
expect.visual = (id: string, baseline: string) => ({
  toMatch: () => op("check.visual", { obligationId: id, baseline }),
});
expect.backend = (id: string, path: string, options: Pick<AttemptCheckBackendParams, "origin"> = {}) => ({
  toEqual: (expected: unknown) =>
    op("check.backend", { obligationId: id, path, expected, ...options }),
});
