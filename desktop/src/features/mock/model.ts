import type { MockResponse, MockRule, MockScene } from "../../generated/protocol";
import { flowLocation } from "../../network-inspection";
import type { CaptureFlowSummary, MockList } from "./rpc";

export function activeScene(library: MockList): MockScene | null {
  return (
    library.scenes.find((scene) => scene.sceneId === library.currentScene) ??
    library.scenes.find((scene) => scene.name === library.currentScene) ??
    null
  );
}

export function selectedResponseId(
  scene: MockScene | null,
  ruleId: string,
): string | null {
  const value = scene?.selections[ruleId];
  return typeof value === "string" ? value : null;
}

export function ruleForFlow(
  library: MockList,
  flow: Pick<CaptureFlowSummary, "method" | "url"> & { ruleId?: string },
): MockRule | null {
  if (flow.ruleId) {
    const exact = library.rules.find((rule) => rule.ruleId === flow.ruleId);
    if (exact) return exact;
  }
  const location = flowLocation(flow.url);
  const host = location.host.replace(/:\d+$/, "");
  const path = location.path.split("?")[0];
  return (
    library.rules.find(
      (rule) =>
        rule.match.method.toUpperCase() === flow.method.toUpperCase() &&
        rule.match.host === host &&
        rule.match.path === path,
    ) ?? null
  );
}

export function headerRows(
  headers?: Record<string, Array<string>>,
): Array<{ name: string; value: string }> {
  return Object.entries(headers ?? {}).flatMap(([name, values]) =>
    values.length
      ? values.map((value) => ({ name, value }))
      : [{ name, value: "" }],
  );
}

export function rowsToHeaders(
  rows: readonly { name: string; value: string }[],
): Record<string, Array<string>> {
  const headers: Record<string, Array<string>> = {};
  for (const row of rows) {
    const name = row.name.trim();
    if (!name) continue;
    headers[name] = [...(headers[name] ?? []), row.value];
  }
  return headers;
}

export function newResponse(name: string): MockResponse {
  return {
    kind: "replace",
    responseId: "",
    name,
    status: 200,
    headers: { "Content-Type": ["application/json"] },
    body: "{}",
    bodyKind: "json",
    delayMs: 0,
  };
}

export function cloneRule(rule: MockRule): MockRule {
  return structuredClone(rule);
}

export function responseKindLabel(response: MockResponse) {
  return response.kind === "patch" ? "改字段" : "整段替换";
}
