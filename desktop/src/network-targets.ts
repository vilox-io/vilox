import type { Session } from "./types";
import { StudioError, type StudioRequestReference } from "./bridge";
import type { NetworkMockStateSelection, MethodParams } from "./generated/protocol";

export type NetworkTarget = Pick<Session, "sessionId" | "workspaceId" | "deviceId" | "generation" | "bindingId" | "mockSetId" | "mockRevision" | "rulesHash" | "ruleRevision" | "mockStates" | "state" | "borrowedBy" | "rulesOmitted">;
export type NetworkApplyResult = {
  mockSetId: string;
  revision: string;
  ruleRevision: string;
  rulesHash: string;
  state: "applied" | "partial";
  results: { sessionId: string; state: "applied" | "pending_unbound" | "committed_unconfirmed" | "not_started" | "failed";
    generation?: string; bindingId?: string; mockSetId?: string; revision?: string; error?: string }[];
  receiptPersisted?: false;
  request?: StudioRequestReference;
};
export function networkTargetReason(session: Session, workspace: string): string {
  if (session.workspaceId !== workspace) return "不属于当前项目";
  if (session.rulesOmitted) return "规则正文未提供";
  if (session.borrowedBy) return "已借给运行";
  if (session.state !== "active") return "会话未处于活动状态";
  if (!session.generation || !session.bindingId) return "缺少当前绑定或修订";
  return "";
}
export function selectNetworkTarget(session: Session, workspace: string): NetworkTarget {
  const reason = networkTargetReason(session, workspace);
  if (reason) throw new Error(`${session.sessionId}: ${reason}`);
  const { sessionId, workspaceId, deviceId, generation, bindingId, mockSetId, mockRevision, rulesHash, ruleRevision, mockStates, state, borrowedBy, rulesOmitted } = session;
  return { sessionId, workspaceId, deviceId, generation, bindingId, mockSetId, mockRevision, rulesHash, ruleRevision, mockStates, state, borrowedBy, rulesOmitted };
}
export function networkTargetChanged(target: NetworkTarget, sessions: Session[], workspace: string): boolean {
  const session = sessions.find((item) => item.sessionId === target.sessionId && item.workspaceId === workspace);
  return !session || !!networkTargetReason(session, workspace) ||
    JSON.stringify(selectNetworkTarget(session, workspace)) !== JSON.stringify(target);
}
export function networkApplyParams(workspace: string, selected: readonly NetworkTarget[], sessions: Session[], revision: string): MethodParams<"network.apply"> {
  if (typeof revision !== "string" || !revision) throw new Error("请先保存当前规则版本，再明确应用。");
  if (!selected.length) throw new Error("请明确选择要应用 Mock 的会话；未选择的设备保持原规则。");
  const ids = selected.map((target) => target.sessionId);
  if (new Set(ids).size !== ids.length || selected.some((target) => target.workspaceId !== workspace))
    throw new Error("Mock 目标不属于当前项目或重复。");
  if (selected.some((target) => networkTargetChanged(target, sessions, workspace)))
    throw new Error("所选会话的修订、绑定或借用状态已变化；请取消后重新选择并复核。");
  return { sessionIds: ids, expectedGenerations: Object.fromEntries(selected.map((target) => [target.sessionId, target.generation])), revision };
}
export async function applyNetworkTargets(
  workspace: string, selected: readonly NetworkTarget[], sessions: Session[], revision: string,
  invoke: (method: "network.apply", workspace: string, params: MethodParams<"network.apply">) => Promise<NetworkApplyResult>,
  stateSelections: readonly NetworkMockStateSelection[] = [],
): Promise<NetworkApplyResult> {
  const params = networkApplyParams(workspace, selected, sessions, revision);
  if (stateSelections.length) params.stateSelections = [...stateSelections];
  let result: unknown;
  let uncertain: StudioError | undefined;
  try {
    result = await invoke("network.apply", workspace, params);
  } catch (error) {
    if (!(error instanceof StudioError)) throw error;
    const operation = error.code === "MUTATION_RESULT_NOT_DURABLE" || error.code === "MUTATION_RESULT_KEY_UNAVAILABLE"
      ? object(error.data)?.operationError : error;
    const operationError = object(operation);
    const data = object(operationError?.data);
    if (operationError?.code !== "NETWORK_APPLY_RECEIPT_NOT_DURABLE" || typeof operationError.message !== "string" || data?.receiptPersisted !== false) throw error;
    if (error.request && (error.request.method !== "network.apply" || error.request.workspaceId !== workspace ||
        typeof error.request.requestId !== "string" || !error.request.requestId)) throw error;
    result = data.receipt;
    uncertain = error;
  }
  const receipt = validateReceipt(result, selected, revision);
  if (uncertain) return { ...receipt, receiptPersisted: false, request: uncertain.request };
  return receipt;
}
function object(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as Record<string, unknown> : undefined;
}
function validateReceipt(value: unknown, selected: readonly NetworkTarget[], revision: string): NetworkApplyResult {
  const result = object(value);
  const expected = new Set(selected.map((target) => target.sessionId));
  if (!result || result.ruleRevision !== revision || typeof result.mockSetId !== "string" || !result.mockSetId || typeof result.revision !== "string" || !result.revision ||
      typeof result.rulesHash !== "string" || !result.rulesHash || result.rulesHash !== result.revision ||
      (result.state !== "applied" && result.state !== "partial") ||
      !Array.isArray(result.results) || result.results.length !== expected.size ||
      result.results.some((value: unknown) => {
        const item = object(value);
        return !item || typeof item.sessionId !== "string" || !expected.delete(item.sessionId) ||
          typeof item.state !== "string" || !["applied", "pending_unbound", "committed_unconfirmed", "not_started", "failed"].includes(item.state) ||
          ["generation", "bindingId", "mockSetId", "revision", "error"].some((key) => item[key] !== undefined && typeof item[key] !== "string") ||
          item.mockSetId !== undefined && item.mockSetId !== result.mockSetId ||
          item.revision !== undefined && item.revision !== result.revision;
      }) || expected.size || result.state === "applied" && result.results.some((item: { state: string }) => item.state !== "applied"))
    throw new Error("Mock 应用响应与所选目标不一致；生效状态未确认，请逐会话读回，不能自动重提。");
  return result as NetworkApplyResult;
}
