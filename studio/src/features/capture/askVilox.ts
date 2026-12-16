import type { DeviceView } from "../../studio-state";
import { deviceName } from "../../device-display";
import { routeHash } from "../../navigation";
import type { CaptureFlowSummary } from "../mock/rpc";

export interface AskViloxPayload {
  text: string;
  returnHash: string;
}

function withoutQueryOrFragment(url: string) {
  const hashIndex = url.indexOf("#");
  const fragmentless = hashIndex === -1 ? url : url.slice(0, hashIndex);
  const queryIndex = fragmentless.indexOf("?");
  return queryIndex === -1 ? fragmentless : fragmentless.slice(0, queryIndex);
}

function requestLocation(url: string) {
  try {
    const parsed = new URL(url);
    return { host: parsed.host || "—", path: parsed.pathname || "/" };
  } catch {
    const stripped = withoutQueryOrFragment(url)
      .replace(/^[a-z][a-z0-9+.-]*:\/\//i, "")
      .replace(/^\/\//, "");
    if (!stripped) return { host: "—", path: "/" };
    if (stripped.startsWith("/")) return { host: "—", path: stripped };
    const slash = stripped.indexOf("/");
    const authority = slash === -1 ? stripped : stripped.slice(0, slash);
    if (!authority || /\s/.test(authority)) return { host: "—", path: stripped };
    const host = authority.slice(authority.lastIndexOf("@") + 1) || "—";
    return { host, path: slash === -1 ? "/" : stripped.slice(slash) };
  }
}

function deviceLabel(flow: CaptureFlowSummary, device?: DeviceView) {
  if (!flow.deviceId) return "未归属设备";
  const name = device ? deviceName(device) : "";
  if (!name || name === flow.deviceId || flow.deviceId.endsWith(name)) return flow.deviceId;
  return `${name}（${flow.deviceId}）`;
}

export function askViloxPayload(
  workspace: string,
  flow: CaptureFlowSummary,
  device?: DeviceView,
): AskViloxPayload {
  const location = requestLocation(flow.url);
  const target = location.host === "—" ? location.path : `${location.host}${location.path}`;
  const base = routeHash("network", {
    workspaceId: workspace,
    deviceId: flow.deviceId || undefined,
  });
  const flowQuery = `flowId=${encodeURIComponent(flow.flowId)}${flow.runCell ? "&archive=1" : ""}`;
  return {
    text: [
      "请结合当前工作区的抓包记录，解释我选中的请求并给出下一步建议。",
      `请求 ID：${flow.flowId}`,
      `请求：${flow.method} ${target}`,
      `设备：${deviceLabel(flow, device)}`,
    ].join("\n"),
    returnHash: `${base}${base.includes("?") ? "&" : "?"}${flowQuery}`,
  };
}

export function flowRestoreFromHash(hash: string) {
  const queryIndex = hash.indexOf("?");
  if (queryIndex === -1) return { flowId: "", archive: false };
  const query = new URLSearchParams(hash.slice(queryIndex + 1));
  return {
    flowId: query.get("flowId") ?? "",
    archive: query.get("archive") === "1",
  };
}
