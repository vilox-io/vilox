import { createEnginePort, type EnginePort } from "./engine-port.js";

export interface PlanRequest {
  readonly goal: string;
  readonly expected?: Record<string, unknown>;
  readonly userPath?: string;
  readonly mock?: Record<string, unknown>;
  readonly sourceRefs?: string[];
  readonly knowledgeRoots?: string[];
  readonly deviceIds?: string[];
}

export async function plan(request: PlanRequest, port: EnginePort = createEnginePort()) {
  if (!request.goal.trim()) throw new Error("PLAN_GOAL_REQUIRED");
  return port.submitVerification({ ...request, execute: false });
}

export async function explore(request: PlanRequest & { budget?: Record<string, unknown> }, port: EnginePort = createEnginePort()) {
  if (!request.goal.trim()) throw new Error("EXPLORE_GOAL_REQUIRED");
  return port.startExploration({ ...request } as Record<string, unknown>);
}

export async function freeze(caseId: string, port: EnginePort = createEnginePort()) {
  if (!caseId) throw new Error("CASE_ID_REQUIRED");
  return port.call({ method: "case.freeze", params: { caseId } });
}
