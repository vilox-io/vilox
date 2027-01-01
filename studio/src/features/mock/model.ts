import type { MockResponse, MockRule, MockScene } from "../../generated/protocol";
import { flowLocation } from "../../network-inspection";
import type { CaptureFlowSummary, MockList } from "./rpc";

export function activeScene(library: MockList): MockScene | null {
  return library.scenes.find(scene => scene.name === library.currentScene) ?? null;
}

// Match SelectMockResponse's UTF-8 byte lengths. Keep the private Web
// precondition bounded even for arbitrary scene and response identifiers.
export async function reviewedSelection(scene: MockScene, rule: MockRule) {
  const encoder = new TextEncoder();
  const fields = [scene.sceneId, rule.hash ?? "", selectedResponseId(scene, rule.ruleId) ?? ""];
  const facts = fields.map(value => `${encoder.encode(value).length}:${value}`).join("");
  const hash = await crypto.subtle.digest("SHA-256", encoder.encode(facts));
  return Array.from(new Uint8Array(hash), byte => byte.toString(16).padStart(2, "0")).join("");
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
    responseId: "mock_response_" + crypto.randomUUID().replaceAll("-", ""),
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
