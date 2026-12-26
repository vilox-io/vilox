import type { NetworkRequestObservation, AttemptCheckBackendParams, CheckResult, LayoutRule as GeneratedLayoutRule, LayoutSnapshotNode as GeneratedLayoutSnapshotNode, VisualTarget as GeneratedVisualTarget } from "./generated/protocol.js";
import {op,OpError,rejectedStepIndex} from "./operation.js";
import {runtime} from "./runtime.js";
import {Locator} from "./locator.js";
import {WebLocator,webAssertion,type WebLocatorAssertion} from "./webview.js";
import type {Selector} from "./selector.js";
import {NetworkRequestExpectation,type NetworkRequestAssertion} from "./network.js";
export interface ValueAssertion {
  toEqual: (
    expected: unknown,
    obligationId?: string,
    evidence?: { observations: readonly NetworkRequestObservation[] },
  ) => Promise<CheckResult>;
}
export interface RejectionAssertion {
  toHaveCode: (expectedCode: string) => Promise<CheckResult>;
}
export interface AssertionOptions { timeoutMs?: number; app?: string }
function assertionTimeout(options: AssertionOptions = {}): number {
  const timeout = options.timeoutMs ?? runtime().context!.timeouts.assertionMs;
  if (!Number.isSafeInteger(timeout) || timeout < 1) throw new Error("INVALID_ASSERTION_TIMEOUT");
  return timeout;
}
export interface LocatorAssertion extends ValueAssertion {
  toBeVisible: (options?: AssertionOptions) => Promise<CheckResult>;
  toHaveText: (text: string, options?: AssertionOptions) => Promise<CheckResult>;
  toBeChecked: (options?: AssertionOptions) => Promise<CheckResult>;
  not: { toBeChecked: (options?: AssertionOptions) => Promise<CheckResult> };
}
export interface UiStateQuery {
  property: "keyboardVisible";
}
export interface UiStateAssertionOptions extends AssertionOptions {}
export interface UiStateAssertion {
  toEqual: (expected: boolean, options?: UiStateAssertionOptions) => Promise<CheckResult>;
}
export function expect(value: NetworkRequestExpectation, obligationId?: string): NetworkRequestAssertion;
export function expect(value: WebLocator, obligationId?: string): WebLocatorAssertion;
export function expect(value: Locator, obligationId?: string): LocatorAssertion;
export function expect(value: unknown, obligationId?: string): ValueAssertion;
export function expect(value: unknown, obligationId?: string): ValueAssertion | LocatorAssertion | WebLocatorAssertion | NetworkRequestAssertion {
  if (value instanceof NetworkRequestExpectation) return value.assertion(obligationId);
  if (value instanceof WebLocator) return webAssertion(value, obligationId ?? "author-ui");
  const result: ValueAssertion = {
    toEqual: (expected: unknown, id = obligationId ?? "author-value", evidence) =>
      op<CheckResult>("check.value", {
        obligationId: id,
        actual: value,
        expected,
        ...(evidence && { observationSteps: evidence.observations.map(batch => {
          if (batch.step === undefined) throw new OpError("OBSERVATION_STEP_NOT_FOUND", {});
          return batch.step;
        }) }),
      }),
  };
  if (!(value instanceof Locator)) return result;
  const id = obligationId ?? value.obligationId;
  const params = { obligationId: id, selector: value.selector };
  const checked = (expected: boolean, options?: AssertionOptions) => op<CheckResult>("check.ui", { ...params, ...options, matcher: "checked", expected, timeoutMs: assertionTimeout(options) });
  return {
    ...result,
    toBeVisible: (options?: AssertionOptions) => op<CheckResult>("check.ui", { ...params, ...options, matcher: "visible", timeoutMs: assertionTimeout(options) }),
    toHaveText: (text: string, options?: AssertionOptions) => op<CheckResult>("check.ui", { ...params, ...options, matcher: "text", expected: text, timeoutMs: assertionTimeout(options) }),
    toBeChecked: (options?: AssertionOptions) => checked(true, options),
    not: { toBeChecked: (options?: AssertionOptions) => checked(false, options) },
  };
}
expect.ui = (id: string, selector: Selector) => ({
  toHaveText: (text: string, options?: AssertionOptions) =>
    op<CheckResult>("check.ui", {
      obligationId: id,
      selector,
      ...options,
      matcher: "text",
      expected: text,
      timeoutMs: assertionTimeout(options),
    }),
  toBeVisible: (options?: AssertionOptions) =>
    op<CheckResult>("check.ui", { obligationId: id, selector, ...options, matcher: "visible", timeoutMs: assertionTimeout(options) }),
});
expect.uiState = (id: string, query: UiStateQuery): UiStateAssertion => ({
  toEqual: (expected: boolean, options: UiStateAssertionOptions = {}) =>
    op<CheckResult>("check.ui", { obligationId: id, ...options, matcher: query.property, expected, timeoutMs: assertionTimeout(options) }),
});
export interface VisualAssertionOptions {
  comparator?: "pixel" | "exact" | "perceptual";
  threshold?: number;
  antialiasing?: boolean;
  maxDiffRatio?: number;
  cropMargins?: [number, number, number, number];
  ignoreRegions?: Array<{ x1: number; y1: number; x2: number; y2: number }>;
  target?: VisualTarget;
  canonicalProfiles?: string[];
  allowProfileSkip?: boolean;
}
export interface VisualTarget extends GeneratedVisualTarget {
  expand?: [number, number, number, number];
}
export interface VisualComponentOptions extends Omit<VisualAssertionOptions, "target"> {
  component: string;
  state: string;
  target: VisualTarget;
}
export interface VisualHealthOptions {
  target?: VisualTarget;
  minStdDev?: number;
  maxDominantRatio?: number;
  minUniqueColors?: number;
  minContrast?: number;
  ignoreRegions?: Array<{ x1: number; y1: number; x2: number; y2: number }>;
}
export interface VisualHealthAssertion {
  toBeNonBlank: () => Promise<CheckResult>;
  toMatch: () => Promise<CheckResult>;
}
export type LayoutSelector = Selector;
export type LayoutPadding = NonNullable<GeneratedLayoutRule["padding"]>;
export type LayoutRule = GeneratedLayoutRule;
export type LayoutSnapshotNode = GeneratedLayoutSnapshotNode;
export interface LayoutCheckSpec {
  root?: LayoutSelector;
  rules?: LayoutRule[];
  snapshot?: LayoutSnapshotNode;
  expectedSnapshotPath?: string;
  ignoreSelectors?: LayoutSelector[];
  ignoreTextSelectors?: LayoutSelector[];
  coordinateSpace?: "logical" | "physical" | "ratio";
  tolerance?: number;
  compareText?: boolean;
  order?: { strictOrder?: boolean; siblingOrder?: boolean };
  maxExtraNodes?: number;
  maxMissingNodes?: number;
}
expect.layout = (id: string, spec: LayoutCheckSpec) => ({
  toMatch: () => op<CheckResult>("check.layout", { obligationId: id, ...spec }),
});
expect.visual = (id: string, baseline: string, options?: VisualAssertionOptions) => ({
  toMatch: () => op<CheckResult>("check.visual", { obligationId: id, baseline, ...(options ? { options } : {}) }),
});
expect.visualHealth = (id: string, options?: VisualHealthOptions): VisualHealthAssertion => {
  const run = () => op<CheckResult>("check.visualHealth", { obligationId: id, ...(options ? { options } : {}) });
  return { toBeNonBlank: run, toMatch: run };
};
expect.visualComponent = (id: string, options: VisualComponentOptions) => {
  const { component, state, target, ...compare } = options;
  if (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(component) || !/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(state)) {
    throw new Error("VISUAL_COMPONENT_KEY_INVALID");
  }
  return expect.visual(id, `components/${component}/${state}`, {
    ...compare,
    target,
  });
};
expect.backend = (id: string, path: string, options: Pick<AttemptCheckBackendParams, "origin"> = {}) => ({
  toEqual: (expected: unknown) =>
    op<CheckResult>("check.backend", { obligationId: id, path, expected, ...options }),
});
expect.rejection = (caught: unknown, obligationId?: string): RejectionAssertion => ({
  toHaveCode: (expectedCode: string) => {
    const id = obligationId ?? "author-rejection";
    if (caught === null || caught === undefined) {
      return op<CheckResult>("check.value", { obligationId: id, actual: null, expected: expectedCode });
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
    return op<CheckResult>("check.value", params);
  },
});
