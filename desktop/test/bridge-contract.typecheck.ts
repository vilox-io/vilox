import { call, StudioError } from "../src/bridge";
import type { MethodName, MethodParams, MethodResult, Run, Workspace } from "../src/generated/protocol";
async function typedBridge() {
  const workspaces: Workspace[] = await call("workspace.list");
  const created = await call("workspace.create", "", { name: "demo", root: "/repo", apps: {} });
  const run: Run = await call("run.start", created.workspaceId, { definitionHash: "definition", deviceIds: ["ios"] }, "request-1");
  const params: MethodParams<"device.app.install"> = { deviceId: "ios", file: "/app.ipa" };
  const operation: string = (await call("device.app.install", "", params)).operationId;
  const page = await call("studio.page", created.workspaceId, { collection: "runs", cursor: "cursor" });
  if (page.collection === "runs") { const value: Run | undefined = page.items?.[0]; void value; }
  const report = await call("report.get", created.workspaceId, { runId: run.runId });
  const payload: string = report.sealedPayloadBase64;
  const snapshotOrder: string[] | undefined = report.networkRuleSnapshots?.[0].applications;
  void [workspaces, operation, payload, snapshotOrder];
  // @ts-expect-error Unknown methods have no compatibility overload.
  call("workspace.typo", "", {});
  // @ts-expect-error Required params cannot be omitted.
  call("device.app.install", "");
  // @ts-expect-error Device identity is required.
  call("device.app.install", "", { file: "/app.ipa" });
  // @ts-expect-error Nested values retain their generated types.
  call("workspace.create", "", { name: "demo", root: "/repo", apps: { ios: 123 } });
  // @ts-expect-error Closed empty params reject extra keys.
  call("studio.status", "", { invent: true });
  // @ts-expect-error Callers cannot choose arbitrary return types.
  call<Run>("workspace.list");
  // @ts-expect-error A method result cannot be claimed as an unrelated DTO.
  const unrelated: Promise<Run> = call("workspace.list");
  // @ts-expect-error Explicit method unions preserve params correlation.
  call<"workspace.create" | "run.start">("run.start", "project", { name: "demo", root: "/repo", apps: {} });
  const dynamic: MethodName = Math.random() ? "workspace.create" : "run.start";
  const uncorrelated: MethodParams<"workspace.create"> | MethodParams<"run.start"> = { name: "demo", root: "/repo", apps: {} };
  // @ts-expect-error Separate unions do not prove a method/params pair.
  call(dynamic, "project", uncorrelated);
  // @ts-expect-error Removed source variants cannot pass the boundary.
  call("case.save", "project", { title: "old", source: "steps: []", sourceKind: "yaml" });
  // @ts-expect-error Freezing requires actual version source.
  call("case.freeze", "project", { caseId: "case" });
  // @ts-expect-error Undescribed results remain unknown.
  const future: string = await call("baseline.accept", "project", { evidenceId: "evidence", name: "baseline" });
  const request = await call("request.status", "project", { method: "run.start", requestId: "request-1" });
  // @ts-expect-error Arbitrary original request results remain unknown.
  request.result!.result.runId;
  const error = new StudioError("UNKNOWN", "unknown", { raw: true });
  // @ts-expect-error Error data requires actual narrowing.
  error.data.operationId;
  // @ts-expect-error Collection narrows items to the actual DTO.
  if (page.collection === "drafts") { const invalid: Run | undefined = page.items?.[0]; void invalid; }
  // @ts-expect-error Result mappings require a known method.
  type MissingResult = MethodResult<"missing.method">;
  void [unrelated, future];
}
void typedBridge;
