import type {
  Flow,
  JSONPatchOperation,
  MockLibrary,
  MockResponse,
  MockRule,
  MockScene,
  NetworkFlowSummary,
} from "../../generated/protocol";

export type FlowSummaryWithTiming = NetworkFlowSummary & {
  durationMs?: number;
  sizeBytes?: string | number;
};

export function activeScene(library: MockLibrary): MockScene | null {
  return library.scenes.find((scene) => scene.sceneId === library.activeSceneId) ?? null;
}

export function selectedResponseId(scene: MockScene | null, ruleId: string): string | null {
  const value = scene?.selections[ruleId];
  return typeof value === "string" ? value : null;
}

export function selectedResponse(scene: MockScene | null, rule: MockRule): MockResponse | null {
  const id = selectedResponseId(scene, rule.ruleId);
  return id ? rule.responses.find((response) => response.responseId === id) ?? null : null;
}

export function ruleForFlow(library: MockLibrary, flow: Pick<NetworkFlowSummary, "ruleIdPreview" | "ruleIdTruncated">): MockRule | null {
  if (!flow.ruleIdPreview) return null;
  return library.rules.find((rule) => rule.ruleId === flow.ruleIdPreview) ??
    (flow.ruleIdTruncated ? library.rules.find((rule) => rule.ruleId.startsWith(flow.ruleIdPreview)) : undefined) ??
    null;
}

export function ruleForFullFlow(library: MockLibrary, flow: Pick<Flow, "ruleId">): MockRule | null {
  if (!flow.ruleId) return null;
  return library.rules.find((rule) => rule.ruleId === flow.ruleId) ?? null;
}

export function pointerEscape(segment: string) {
  return segment.replace(/~/g, "~0").replace(/\//g, "~1");
}

export function pointerTokens(pointer: string): string[] {
  if (!pointer.startsWith("/")) return [];
  return pointer.slice(1).split("/").map((token) => token.replace(/~1/g, "/").replace(/~0/g, "~"));
}

export function prettyBody(text: string | undefined, contentType?: string): string {
  if (!text) return "";
  if (!/json/i.test(contentType ?? "") && !/^\s*[\[{]/.test(text)) return text;
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

function getAt(value: unknown, tokens: readonly string[]): unknown {
  let cursor: unknown = value;
  for (const token of tokens) {
    if (!cursor || typeof cursor !== "object") return undefined;
    if (Array.isArray(cursor)) {
      const index = Number(token);
      if (!Number.isSafeInteger(index)) return undefined;
      cursor = cursor[index];
    } else {
      cursor = (cursor as Record<string, unknown>)[token];
    }
  }
  return cursor;
}

function setAt(value: unknown, tokens: readonly string[], next: unknown): unknown {
  if (!tokens.length) return next;
  if (Array.isArray(value)) {
    const copy = [...value];
    const index = Number(tokens[0]);
    if (!Number.isSafeInteger(index)) return value;
    copy[index] = setAt(copy[index], tokens.slice(1), next);
    return copy;
  }
  if (!value || typeof value !== "object") return value;
  const copy = { ...(value as Record<string, unknown>) };
  copy[tokens[0]] = setAt(copy[tokens[0]], tokens.slice(1), next);
  return copy;
}

function removeAt(value: unknown, tokens: readonly string[]): unknown {
  if (!tokens.length) return value;
  if (Array.isArray(value)) {
    const copy = [...value];
    const index = Number(tokens[0]);
    if (!Number.isSafeInteger(index)) return value;
    if (tokens.length === 1) return copy.filter((_, item) => item !== index);
    copy[index] = removeAt(copy[index], tokens.slice(1));
    return copy;
  }
  if (!value || typeof value !== "object") return value;
  const copy = { ...(value as Record<string, unknown>) };
  if (tokens.length === 1) delete copy[tokens[0]];
  else copy[tokens[0]] = removeAt(copy[tokens[0]], tokens.slice(1));
  return copy;
}

function addAt(value: unknown, tokens: readonly string[], next: unknown): unknown {
  if (!tokens.length) return next;
  if (Array.isArray(value)) {
    const copy = [...value];
    const index = Number(tokens[0]);
    if (!Number.isSafeInteger(index)) return value;
    if (tokens.length === 1) {
      copy.splice(index, 0, next);
      return copy;
    }
    copy[index] = addAt(copy[index], tokens.slice(1), next);
    return copy;
  }
  if (!value || typeof value !== "object") return value;
  const copy = { ...(value as Record<string, unknown>) };
  if (tokens.length === 1) {
    if (Object.hasOwn(copy, tokens[0])) {
      copy[tokens[0]] = next;
    } else {
      copy[tokens[0]] = next;
    }
  } else {
    copy[tokens[0]] = addAt(copy[tokens[0]], tokens.slice(1), next);
  }
  return copy;
}

export function applyJSONPatches(source: string, patches: readonly JSONPatchOperation[]): string {
  let value: unknown;
  try {
    value = JSON.parse(source);
  } catch {
    return source;
  }
  for (const patch of patches) {
    const tokens = pointerTokens(patch.path);
    switch (patch.op) {
      case "add":
        value = addAt(value, tokens, patch.value);
        break;
      case "remove":
        value = removeAt(value, tokens);
        break;
      case "replace":
        value = setAt(value, tokens, patch.value);
        break;
      case "copy": {
        const copy = getAt(value, pointerTokens(patch.from ?? ""));
        value = addAt(value, tokens, copy);
        break;
      }
      case "move": {
        const moved = getAt(value, pointerTokens(patch.from ?? ""));
        value = removeAt(value, pointerTokens(patch.from ?? ""));
        value = addAt(value, tokens, moved);
        break;
      }
      case "test":
        break;
    }
  }
  return JSON.stringify(value, null, 2);
}

export function previewMockResponse(originalBody: string, response: MockResponse | null): string {
  if (!response) return "";
  if (response.kind === "replace") {
    if (response.bodyKind === "binaryBase64" && response.body) {
      try {
        return atob(response.body);
      } catch {
        return response.body;
      }
    }
    return prettyBody(response.body ?? "");
  }
  if (response.jsonPatches?.length) return applyJSONPatches(originalBody, response.jsonPatches);
  if (response.patches?.length) {
    let value: unknown = null;
    try {
      value = JSON.parse(originalBody);
    } catch {
      return originalBody;
    }
    for (const patch of response.patches) {
      if (patch.op === "set") value = setAt(value, patch.path, patch.value);
      else if (patch.op === "clear") value = removeAt(value, patch.path);
    }
    return JSON.stringify(value, null, 2);
  }
  return originalBody;
}

export function headerRows(headers?: Record<string, Array<string>>): Array<{ name: string; value: string }> {
  return Object.entries(headers ?? {}).flatMap(([name, values]) =>
    values.length ? values.map((value) => ({ name, value })) : [{ name, value: "" }]);
}

export function rowsToHeaders(rows: readonly { name: string; value: string }[]): Record<string, Array<string>> {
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
