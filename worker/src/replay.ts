import { createEnginePort, type EnginePort } from "./engine-port.js";
import type { RunCoverageTarget } from "./generated/protocol.js";

export interface ReplayRequest {
  readonly definitionHash: string;
  readonly deviceIds: string[];
  readonly coverageTargets: RunCoverageTarget[];
  readonly allowFlaky?: boolean;
}

export async function replay(request: ReplayRequest, port: EnginePort = createEnginePort()) {
  if (!request.definitionHash || request.coverageTargets.length === 0) throw new Error("REPLAY_IDENTITY_REQUIRED");
  return port.call({ method: "run.start", params: { ...request, kind: "regression" } });
}
