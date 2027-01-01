import { call } from "../../bridge";
import type {
  Flow,
  MethodName,
  MethodParams,
  MockRule,
  MockScene,
  NetworkCA,
  NetworkEnvironmentStatus,
  NetworkFlowSummary,
  RunFlowCell,
} from "../../generated/protocol";

export interface CaptureStart {
  proxy: string;
}

export type CaptureCA = NetworkCA;

export type CaptureFlowSummary = Omit<NetworkFlowSummary, "urlPreview" | "methodPreview" | "ruleIdPreview"> & {
  seq?: number;
  method: string;
  url: string;
  ruleId?: string;
  mock?: boolean;
  patched?: boolean;
  error?: string;
};

export type CaptureFlow = Flow;

export type { RunFlowCell };

export interface MockList {
  rules: MockRule[];
  scenes: MockScene[];
  currentScene: string;
}

export interface MockRuleResult {
  rule: MockRule;
}

export interface MockSaveResult {
  rule: MockRule;
  hash: string;
}

export interface MockFlowPatch {
  fieldPath: string;
  value: unknown;
}

type RpcCall = <T>(method: MethodName, workspace: string, params?: Record<string, unknown>) => Promise<T>;

const rpcCall = call as unknown as RpcCall;

export function captureStart(workspace: string, deviceId: string, studioSessionId: string) {
  return rpcCall<CaptureStart>("capture.start", workspace, { deviceId, studioSessionId });
}

export function captureStop(workspace: string, deviceId: string, studioSessionId: string) {
  return rpcCall<CaptureStart>("capture.stop", workspace, { deviceId, studioSessionId });
}

export function captureClear(workspace: string, deviceId?: string) {
  return rpcCall<{ cleared: boolean }>("capture.clear", workspace, deviceId ? { deviceId } : {});
}

export async function captureFlows(workspace: string, query: string, includeHistory = false): Promise<CaptureFlowSummary[]> {
  const flows = await call("capture.flows", workspace, { ...(query ? { query } : {}), includeHistory });
  return flows.map(flow => ({
    ...flow,
    method: flow.method ?? flow.methodPreview,
    url: flow.url ?? flow.urlPreview,
  }));
}

export function captureFlow(workspace: string, flowId: string, runCell?: RunFlowCell) {
  return rpcCall<CaptureFlow>("capture.flow", workspace, { flowId, runCell });
}

export function captureCA(workspace: string, deviceId?: string) {
  return rpcCall<CaptureCA>("capture.ca", workspace, deviceId ? { deviceId } : {});
}

export function mockList(workspace: string) {
  return rpcCall<MockList>("mock.list", workspace);
}

export function mockSave(workspace: string, rule: MockRule, expectedHash?: string) {
  return rpcCall<MockSaveResult>("mock.save", workspace, {
    rule,
    ...(expectedHash ? { expectedHash } : {}),
  });
}

export function mockDelete(workspace: string, { ruleId, hash }: MockRule) {
  return rpcCall<unknown>("mock.delete", workspace, { ruleId, expectedHash: hash });
}

export function mockSelect(workspace: string, ruleId: string, responseId: string | null) {
  return rpcCall<unknown>("mock.select", workspace, { ruleId, responseId });
}

export function mockScene(
  workspace: string,
  action: MethodParams<"mock.scene">["action"],
  name: string,
  sceneId?: string,
) {
  return call("mock.scene", workspace, { action, name, sceneId });
}

export function mockFromFlow(workspace: string, flowId: string, options?: { patch?: MockFlowPatch; runCell?: RunFlowCell }) {
  return rpcCall<MockRuleResult>("mock.fromFlow", workspace, {
    flowId,
    ...options,
  });
}

export function envGet(workspace: string) {
  return rpcCall<NetworkEnvironmentStatus>("env.get", workspace);
}

export function envSet(
  workspace: string,
  environment: string,
  pluginId?: string,
  color?: string,
  overrides?: Record<string, string>,
) {
  return rpcCall<NetworkEnvironmentStatus>("env.set", workspace, {
    environment,
    ...(pluginId ? { pluginId } : {}),
    ...(color ? { color } : {}),
    ...(overrides !== undefined ? { overrides } : {}),
  });
}
