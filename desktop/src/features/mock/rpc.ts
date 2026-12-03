import { call } from "../../bridge";
import type {
  MethodName,
  MockRule,
  MockScene,
  NetworkEnvironmentStatus,
} from "../../generated/protocol";

export interface CaptureStart {
  proxy: string;
}

export interface CaptureCA {
  file?: string;
  installed?: boolean;
}

export interface CaptureFlowSummary {
  flowId: string;
  seq?: number;
  deviceId?: string;
  method: string;
  url: string;
  status?: number;
  at: string;
  durationMs?: number;
  mock?: boolean;
  patched?: boolean;
  truncated?: boolean;
  error?: string;
}

export interface CaptureFlow extends CaptureFlowSummary {
  protocol?: string;
  requestHeaders?: Record<string, string>;
  responseHeaders?: Record<string, string>;
  requestBody?: string;
  requestBodyBase64?: boolean;
  responseBody?: string;
  responseBodyBase64?: boolean;
  originalResponseBody?: string;
  incomplete?: boolean;
  ruleId?: string;
}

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

export function captureStart(workspace: string, deviceId: string) {
  return rpcCall<CaptureStart>("capture.start", workspace, { deviceId });
}

export function captureStop(workspace: string, deviceId: string) {
  return rpcCall<CaptureStart>("capture.stop", workspace, { deviceId });
}

export function captureFlows(workspace: string, deviceId: string, query: string) {
  return rpcCall<CaptureFlowSummary[]>("capture.flows", workspace, {
    ...(deviceId ? { deviceId } : {}),
    ...(query ? { query } : {}),
  });
}

export function captureFlow(workspace: string, flowId: string) {
  return rpcCall<CaptureFlow>("capture.flow", workspace, { flowId });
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

export function mockDelete(workspace: string, ruleId: string) {
  return rpcCall<unknown>("mock.delete", workspace, { ruleId });
}

export function mockSelect(workspace: string, ruleId: string, responseId: string | null) {
  return rpcCall<unknown>("mock.select", workspace, { ruleId, responseId });
}

export function mockScene(
  workspace: string,
  action: "save" | "activate" | "delete",
  name: string,
) {
  return rpcCall<unknown>("mock.scene", workspace, { action, name });
}

export function mockFromFlow(workspace: string, flowId: string, patch?: MockFlowPatch) {
  return rpcCall<MockRuleResult>("mock.fromFlow", workspace, {
    flowId,
    ...(patch ? { patch } : {}),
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
