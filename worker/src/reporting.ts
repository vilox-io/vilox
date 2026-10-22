import { createEnginePort, type EnginePort } from "./engine-port.js";

export async function report(runId: string, port: EnginePort = createEnginePort()) {
  if (!runId) throw new Error("RUN_ID_REQUIRED");
  return port.report(runId);
}

export async function exportReport(runId: string, profile: "share" = "share", port?: EnginePort) {
  if (!runId) throw new Error("RUN_ID_REQUIRED");
  if (profile !== "share") throw new Error("REPORT_EXPORT_PROFILE_UNSUPPORTED");
  return (port ?? createEnginePort()).call({ method: "report.export", params: { runId, profile: "share" } });
}
