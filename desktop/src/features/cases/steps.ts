import type { CaseStep } from "./api";

export interface StepDraft {
  id: string;
  index: number;
  operation: string;
  target: string;
  params: Record<string, unknown>;
  source?: string;
}

let nextStepId = 0;

function stringValue(value: unknown) {
  if (typeof value === "string") return value;
  if (value === undefined || value === null) return "";
  return JSON.stringify(value);
}

export function draftSteps(steps: CaseStep[] | undefined): StepDraft[] {
  return (steps ?? []).map((step, position) => {
    return {
      id: `step-${++nextStepId}`,
      index: typeof step.index === "number" ? step.index : position,
      operation: stringValue(step.operation),
      target: stepTarget({ target: stringValue(step.target), params: step.params ?? {} }),
      params: step.params ?? {},
      ...(step.source ? { source: step.source } : {}),
    };
  });
}

export function apiSteps(steps: StepDraft[]): CaseStep[] {
  return steps.map((step, position) => ({
    index: position,
    operation: step.operation,
    target: step.target,
    params: step.params,
    ...(step.source ? { source: step.source } : {}),
  }));
}

export function newStep(index: number): StepDraft {
  return {
    id: `step-${++nextStepId}`,
    index,
    operation: "click",
    target: "",
    params: {},
  };
}

export function selectorOperations(operation: string) {
  return ["tap", "click", "longPress", "type", "fill", "assert"].includes(operation);
}

export function selectorValue(params: Record<string, unknown>) {
  const selector = params.selector;
  return selector && typeof selector === "object" && !Array.isArray(selector)
    ? selector as Record<string, unknown>
    : null;
}

export function stepTarget(step: { target: string; params: Record<string, unknown> }) {
  const selector = selectorValue(step.params);
  if (!selector) return step.target;
  const keys = Object.keys(selector);
  return keys.length === 1 && typeof selector[keys[0]] === "string"
    ? selector[keys[0]] as string
    : JSON.stringify(selector);
}

export function parseSelector(text: string) {
  try {
    const value = JSON.parse(text);
    return value && typeof value === "object" && !Array.isArray(value)
      ? value as Record<string, unknown>
      : null;
  } catch {
    return null;
  }
}

export function selectorFromTarget(step: { target: string; params: Record<string, unknown> }, text: string) {
  const trimmed = text.trim();
  if (trimmed.startsWith("{")) return parseSelector(text);
  const selector = selectorValue(step.params);
  const keys = selector ? Object.keys(selector) : [];
  if (selector && keys.length === 1) return { ...selector, [keys[0]]: text };
  return trimmed ? { id: text } : null;
}

export function stepIssue(step: StepDraft) {
  const params = step.params;
  const known = [
    "tap", "click", "longPress", "type", "fill", "key", "swipe",
    "tapPoint", "launch", "terminate", "app.sdk.call", "assert", "raw",
  ];
  if (!known.includes(step.operation) && !step.source)
    return "未知操作";
  if (selectorOperations(step.operation) && !Object.keys(selectorValue(params) ?? {}).length)
    return "缺少选择器";
  if ((step.operation === "type" || step.operation === "fill") && typeof params.text !== "string")
    return "缺少输入文本";
  if (step.operation === "key" && typeof params.key !== "string")
    return "缺少按键";
  if (step.operation === "tapPoint" && (typeof params.x !== "number" || typeof params.y !== "number"))
    return "缺少坐标";
  if (step.operation === "assert") {
    if (typeof params.obligationId !== "string" || !params.obligationId)
      return "缺少断言编号";
    if (typeof params.condition !== "string" || !params.condition)
      return "缺少断言条件";
  }
  if (step.operation === "raw" && !params.source && !step.source)
    return "缺少源码";
  return "";
}

export function stepsIssue(steps: StepDraft[]) {
  for (let index = 0; index < steps.length; index++) {
    const issue = stepIssue(steps[index]);
    if (issue) return `第 ${index + 1} 步${issue}。`;
  }
  return "";
}

export function stepDetail(step: StepDraft) {
  const { selector: _selector, ...params } = step.params;
  return Object.keys(params).length ? JSON.stringify(params) : "";
}
