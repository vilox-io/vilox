import { createEnginePort, type EnginePort } from "./engine-port.js";

export async function report(runId: string, port: EnginePort = createEnginePort()) {
  if (!runId) throw new Error("RUN_ID_REQUIRED");
  return port.report(runId);
}

export async function exportReport(runId: string, profile: "share" | "full" = "share", port: EnginePort = createEnginePort()) {
  if (!runId) throw new Error("RUN_ID_REQUIRED");
  return port.call({ method: "report.export", params: { runId, profile } });
}
