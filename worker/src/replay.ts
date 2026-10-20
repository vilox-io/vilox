import { createEnginePort, type EnginePort } from "./engine-port.js";

export interface ReplayRequest {
  readonly definitionHash: string;
  readonly deviceIds: string[];
  readonly allowFlaky?: boolean;
}

export async function replay(request: ReplayRequest, port: EnginePort = createEnginePort()) {
  if (!request.definitionHash || request.deviceIds.length === 0) throw new Error("REPLAY_IDENTITY_REQUIRED");
  return port.call({ method: "run.start", params: { ...request, kind: "regression" } });
}
