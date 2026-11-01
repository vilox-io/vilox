export const device = (id = "device-a") => ({ deviceId: id, platform: "android", kind: "physical", epoch: "1", fenced: true, readiness: {}, capabilities: {}, alias: id });
export const preparation = (patch = {}) => ({
  preparationId: "prepare-original", workspaceId: "workspace-a", deviceId: "device-a", kind: "native", state: "interrupted",
  baseDevice: device(), resources: [{ resourceId: "owned-agent", kind: "native-agent", ownerScope: "studio", ownerId: "prepare-original", critical: true, requiredForVerdict: false, status: "unresolved", reason: "ORIGINAL_SOURCE_UNKNOWN", deviceId: "device-a" }],
  parameters: {}, studioInstance: "engine-original", createdAt: "2026-11-01T06:00:00Z", updatedAt: "2026-11-01T06:01:00Z",
  steps: [{ stepId: "native-input", kind: "connect", state: "unknown", resourceIds: ["owned-agent"], errorCode: "RESPONSE_LOST" }], keepFenced: true, dependencies: [], ...patch,
});
export const operation = (patch = {}) => ({ operationId: "app-original", deviceId: "device-a", workspaceId: "", principalId: "human-original", action: "install", appId: "dev.demo", state: "unknown", holdId: "management-hold-original", engineInstance: "engine-original", createdAt: "2026-11-01T06:00:00Z", updatedAt: "2026-11-01T06:01:00Z", requestHash: "original-hash", sourceId: "source-original", resolution: "unresolved", ...patch });
export const projection = (patch = {}) => { const result = operation(patch); return { operationId: result.operationId, deviceId: result.deviceId, workspaceId: result.workspaceId, kind: "app", state: "unknown", startedAt: result.createdAt, updatedAt: result.updatedAt, result }; };
export const plan = (patch = {}) => ({ planId: "app_recovery_original", operationId: "app-original", deviceId: "device-a", workspaceId: "", createdAt: "2026-11-01T06:02:00Z", operationRevision: 4, status: "closable_before_dispatch", sourceId: "source-original", reason: "ORIGINAL_GATE_PREPARED", ...patch });
export function memoryStorage() { const values = new Map(); return { values, getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, value) }; }
export function deferred() { let resolve; const promise = new Promise(done => { resolve = done; }); return { promise, resolve }; }
