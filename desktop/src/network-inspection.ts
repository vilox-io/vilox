import type { CaptureFlow, CaptureFlowSummary } from "./features/mock/rpc";

export interface FlowLocation {
  host: string;
  path: string;
}

export function flowLocation(url: string): FlowLocation {
  try {
    const parsed = new URL(url);
    return {
      host: parsed.host || "—",
      path: `${parsed.pathname}${parsed.search}` || "/",
    };
  } catch {
    const match = url.match(/^[a-z]+:\/\/([^/]+)(.*)$/i);
    return match
      ? { host: match[1], path: match[2] || "/" }
      : { host: "—", path: url };
  }
}

export function durationText(value?: number) {
  return value === undefined || !Number.isFinite(value)
    ? "—"
    : `${Math.round(value)} ms`;
}

export function byteText(value?: number) {
  if (value === undefined || !Number.isFinite(value)) return "—";
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`;
  return `${(value / 1024 / 1024).toFixed(1)} MB`;
}

export function bodyByteLength(value: string) {
  return new TextEncoder().encode(value).byteLength;
}

function binaryPreview(bytes: Uint8Array) {
  return `[二进制 ${bytes.byteLength} bytes]\n${Array.from(bytes.slice(0, 256))
    .map((value) => value.toString(16).padStart(2, "0"))
    .join(" ")}`;
}

export function decodeBody(value?: string, base64 = false) {
  if (!value) return "";
  if (!base64) return value;
  try {
    const bytes = Uint8Array.from(atob(value), (char) => char.charCodeAt(0));
    try {
      const text = new TextDecoder("utf-8", { fatal: true }).decode(bytes);
      return /[\u0000-\u0008\u000b\u000c\u000e-\u001f]/.test(text)
        ? binaryPreview(bytes)
        : text;
    } catch {
      return binaryPreview(bytes);
    }
  } catch {
    return value;
  }
}

export function requestBody(flow: CaptureFlow) {
  return decodeBody(flow.requestBody, flow.requestBodyBase64);
}

export function responseBody(flow: CaptureFlow) {
  return decodeBody(flow.responseBody, flow.responseBodyBase64);
}

export function originalResponseBody(flow: CaptureFlow) {
  if (flow.originalResponseBody !== undefined) return flow.originalResponseBody;
  return flow.mock || flow.patched ? "" : responseBody(flow);
}

export function flowIsMocked(flow: Pick<CaptureFlowSummary, "mock" | "patched">) {
  return Boolean(flow.mock || flow.patched);
}

export function flowMockLabel(flow: Pick<CaptureFlowSummary, "mock" | "patched">) {
  if (flow.patched) return "改字段";
  if (flow.mock) return "Mock";
  return "";
}

export function flowSize(flow: CaptureFlow) {
  const request = requestBody(flow);
  const response = responseBody(flow);
  return {
    request: request ? bodyByteLength(request) : undefined,
    response: response ? bodyByteLength(response) : undefined,
  };
}

export function headerValue(
  headers: Record<string, string> | undefined,
  name: string,
) {
  if (!headers) return "";
  const wanted = name.toLowerCase();
  for (const [key, value] of Object.entries(headers)) {
    if (key.toLowerCase() === wanted) return value;
  }
  return "";
}
