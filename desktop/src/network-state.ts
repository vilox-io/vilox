import type { NetworkMockResponse, NetworkMockStatePin, NetworkMockStateSelection, NetworkMockStateSpec, NetworkRule, NetworkSession } from "./generated/protocol";
import { parseEditorJSON } from "./editor-json";
import { parseNetworkRules } from "./network-rules";

const responseFields = ["status", "headers", "body", "bodyBase64", "messageType", "schemaSources", "schemaRoots", "schemaDescriptorBase64", "grpc", "trailers", "grpcTrailersOnly"] as const;
const schemaFields: ReadonlyArray<keyof NetworkMockResponse> = ["schemaSources", "schemaRoots", "schemaDescriptorBase64"];
export function mockResponse(rule: NetworkRule): NetworkMockResponse {
  return Object.fromEntries(responseFields.filter(key => Object.hasOwn(rule, key) && (rule.messageType || !schemaFields.includes(key)))
    .map(key => [key, rule[key]])) as unknown as NetworkMockResponse;
}

export function configureMockSequence(source: string, id: string, stateId: string, exhaustion: string, sequenceJSON: string): string {
  const rules = parseNetworkRules(source) as NetworkRule[];
  const selected = rules.filter(rule => rule.id === id && rule.action === "mock");
  if (selected.length !== 1) throw new Error("请选择唯一的 Mock 规则。");
  if (!["failClosed", "passThrough", "repeatLast"].includes(exhaustion)) throw new Error("请明确选择耗尽策略。");
  if (stateId !== stateId.trim() || stateId.length > 120) throw new Error("共享 stateId 不能有首尾空格，最多 120 字符。");
  const sequence = parseEditorJSON(sequenceJSON, "命中次数必须是精确整数。") as NetworkMockStateSpec["sequence"];
  if (!Array.isArray(sequence) || !sequence.length || sequence.length > 128 || sequence.some(step =>
    !step || !Number.isSafeInteger(step.count) || step.count < 1 || step.count > 1_000_000_000 ||
    !step.response || typeof step.response !== "object" || Array.isArray(step.response) ||
    !Number.isInteger(step.response.status) || step.response.status < 200 || step.response.status > 599 ||
    Object.keys(step).some(key => key !== "count" && key !== "response") ||
    Object.keys(step.response).some(key => !(responseFields as readonly string[]).includes(key))))
    throw new Error("响应序列需要 1–128 段，每段包含正整数 count 与显式 response；状态码为 200–599。");
  const rule = { ...selected[0] };
  for (const key of responseFields) {
    if (rule.requestBody?.messageType && schemaFields.includes(key)) continue;
    delete rule[key];
  }
  rule.state = { ...(stateId ? { stateId } : {}), sequence, exhaustion: exhaustion as NetworkMockStateSpec["exhaustion"] };
  return JSON.stringify(rules.map(item => item.id === id ? rule : item), null, 2);
}

export type MockStateChoice = { revision: string; sessionId: string; scope: "binding" | "shared"; pin: NetworkMockStatePin };
export function mockStateSelections(revision: string, targets: readonly { sessionId: string }[], choices: readonly MockStateChoice[]): NetworkMockStateSelection[] {
  return choices.flatMap(choice => {
    if (choice.revision !== revision) throw new Error("状态选择属于另一个已保存修订，请重新选择。");
    const selected = choice.scope === "shared" ? targets : targets.filter(target => target.sessionId === choice.sessionId);
    if (!selected.length) throw new Error("独立状态只能应用到其原会话，请明确勾选该会话。");
    return selected.map(target => ({ sessionId: target.sessionId, ruleId: choice.pin.ruleId, stateRef: choice.pin.stateRef, generation: choice.pin.generation }));
  });
}

export function reusableRuleRevision(workspace: string, source: string, session: NetworkSession | null,
  saved: { workspace: string; sessionId: string; canonical: string; revision: string } | null): string {
  const canonical = JSON.stringify(parseNetworkRules(source));
  if (saved?.workspace === workspace && saved.sessionId === session?.sessionId && saved.canonical === canonical) return saved.revision;
  if (session?.workspaceId === workspace && !session.rulesOmitted && session.ruleRevision && JSON.stringify(session.rules) === canonical) return session.ruleRevision;
  return "";
}
