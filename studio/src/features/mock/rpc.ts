import { call } from "../../bridge";
import type { MockFlowPatch, NetworkFlowSummary, RunFlowCell } from "../../generated/protocol";

export type {
  Flow as CaptureFlow,
  MockListResult as MockList,
  NetworkCA as CaptureCA,
  RunFlowCell,
} from "../../generated/protocol";

export type CaptureFlowSummary = Omit<NetworkFlowSummary, "urlPreview" | "methodPreview" | "ruleIdPreview"> & {
  seq?: number;
  method: string;
  url: string;
  ruleId?: string;
  mock?: boolean;
  patched?: boolean;
  error?: string;
};

export async function captureFlows(workspace: string, query: string, includeHistory = false): Promise<CaptureFlowSummary[]> {
  const flows = await call("capture.flows", workspace, { ...(query ? { query } : {}), includeHistory });
  return flows.map(flow => ({
    ...flow,
    method: flow.method ?? flow.methodPreview,
    url: flow.url ?? flow.urlPreview,
  }));
}

export function captureFlow(workspace: string, flowId: string, runCell?: RunFlowCell) {
  return call("capture.flow", workspace, { flowId, runCell });
}

export function captureCA(workspace: string, deviceId?: string) {
  return call("capture.ca", workspace, deviceId ? { deviceId } : {});
}

export function mockFromFlow(workspace: string, flowId: string, options?: { patch?: MockFlowPatch; runCell?: RunFlowCell }) {
  return call("mock.fromFlow", workspace, {
    flowId,
    ...options,
  });
}

export function envGet(workspace: string) {
  return call("env.get", workspace);
}

export function envSet(
  workspace: string,
  environment: string,
  pluginId?: string,
  color?: string,
  overrides?: Record<string, string>,
) {
  return call("env.set", workspace, {
    environment,
    ...(pluginId ? { pluginId } : {}),
    ...(color ? { color } : {}),
    ...(overrides !== undefined ? { overrides } : {}),
  });
}
