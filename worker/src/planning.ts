import { createEnginePort, type EnginePort } from "./engine-port.js";
import type { CaseDraftBase, GoalSpec } from "./generated/protocol.js";

export interface PlanRequest {
  readonly goal: string;
  readonly expected?: Record<string, unknown>;
  readonly userPath?: string;
  readonly mock?: Record<string, unknown>;
  readonly documentRefs?: string[];
  readonly deviceIds?: string[];
  readonly baseCase?: CaseDraftBase;
}

export interface ExploreRequest extends GoalSpec {
  readonly deviceIds: readonly [string, ...string[]];
}

export async function plan(request: PlanRequest, port: EnginePort = createEnginePort()) {
  if (!request.goal.trim()) throw new Error("PLAN_GOAL_REQUIRED");
  if (request.baseCase !== undefined && (!request.baseCase || typeof request.baseCase.caseId !== "string" || !request.baseCase.caseId.trim() ||
      !Number.isSafeInteger(request.baseCase.revision) || request.baseCase.revision < 1 ||
      Object.keys(request.baseCase).some(key => !["caseId", "revision"].includes(key)))) throw new Error("PLAN_BASE_CASE_INVALID");
  if (Object.keys(request).some(key => !["goal", "expected", "userPath", "mock", "documentRefs", "deviceIds", "baseCase"].includes(key)))
    throw new Error("PLAN_REQUEST_INVALID");
  return port.submitVerification({ ...request, execute: false });
}

export async function explore(request: ExploreRequest, port: EnginePort = createEnginePort()) {
  if (!request.goal.trim()) throw new Error("EXPLORE_GOAL_REQUIRED");
  if (!Array.isArray(request.deviceIds) || request.deviceIds.length === 0 ||
      request.deviceIds.some(device => typeof device !== "string" || !device.trim()) ||
      new Set(request.deviceIds).size !== request.deviceIds.length)
    throw new Error("EXPLORE_DEVICES_REQUIRED");
  if (Object.keys(request).some(key => !["goal", "deviceIds", "inputs", "until", "allowVision", "decisionSource", "web"].includes(key)))
    throw new Error("EXPLORE_REQUEST_INVALID");
  return port.startExploration({
    goal: request.goal,
    deviceIds: [...request.deviceIds],
    ...(request.inputs === undefined ? {} : { inputs: request.inputs }),
    ...(request.until === undefined ? {} : { until: request.until }),
    ...(request.allowVision === undefined ? {} : { allowVision: request.allowVision }),
    ...(request.decisionSource === undefined ? {} : { decisionSource: request.decisionSource }),
    ...(request.web === undefined ? {} : { web: request.web }),
  });
}
