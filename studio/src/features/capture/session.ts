import { StudioError } from "../../bridge";
import { deviceErrorMessage } from "../../device-state";
import type { DeviceView, WorkspaceView } from "../../studio-state";

const OWNERSHIP_CONFLICT_CODES = [
  "CAPTURE_OWNER_CONFLICT",
  "CAPTURE_WORKSPACE_CONFLICT",
] as const;

const OWNER_HINT_CODES = [
  "CAPTURE_DEVICE_CONFLICT",
  "MAC_PROXY_RESTORE_PENDING",
] as const;

export interface CaptureOwner {
  deviceId: string;
  workspaceId: string;
  sessionId: string;
  proxy: string;
  appName: string;
  source: "studio" | "flows" | "conflict";
}

export interface CaptureApplication {
  id: string;
  name: string;
  label: string;
  targets: Record<string, string>;
}

function firstTarget(values: Iterable<string>) {
  for (const value of values) {
    const target = value.trim();
    if (target) return target;
  }
  return "";
}

function reasonCode(reason: unknown) {
  if (reason instanceof StudioError) return reason.code;
  if (reason instanceof Error) {
    return reason.message.match(/^([A-Z][A-Z0-9_]+)(?::|\s|$)/)?.[1] ?? "";
  }
  return "";
}

function reasonText(reason: unknown, fallback = "") {
  if (reason instanceof Error) return reason.message || fallback;
  if (typeof reason === "string") return reason || fallback;
  return fallback;
}

function hasReasonCode(reason: unknown, codes: readonly string[]) {
  const code = reasonCode(reason);
  const message = reasonText(reason);
  return codes.some(token => code === token || message.includes(token));
}

function workspaceTargets(app: WorkspaceView) {
  return firstTarget([
    ...(app.applications ?? []).flatMap(item => Object.values(item.targets ?? {})),
    ...Object.values(app.apps ?? {}),
  ]);
}

export function duplicateAppNames(workspaces: WorkspaceView[]) {
  const counts = new Map<string, number>();
  for (const app of workspaces) {
    const name = app.name.trim() || app.applications?.[0]?.name?.trim() || "未命名应用";
    counts.set(name, (counts.get(name) ?? 0) + 1);
  }
  return new Set([...counts].filter(([, count]) => count > 1).map(([name]) => name));
}

export function appDisplayName(app: WorkspaceView | undefined, duplicates?: Set<string>) {
  if (!app) return "未命名应用";
  const name = app.name.trim() || app.applications?.[0]?.name?.trim() || "未命名应用";
  if (!duplicates?.has(name)) return name;
  const packageName = workspaceTargets(app);
  return packageName ? `${name} · ${packageName}` : name;
}

export function workspaceLabels(workspaces: WorkspaceView[]) {
  const duplicates = duplicateAppNames(workspaces);
  return new Map(workspaces.map(app => [app.workspaceId, appDisplayName(app, duplicates)]));
}

export function captureApplications(info: WorkspaceView | undefined): CaptureApplication[] {
  if (!info) return [];
  const applications: CaptureApplication[] = [];
  const seen = new Set<string>();
  const primaryTargets = info.apps ?? {};
  const primaryTarget = firstTarget(Object.values(primaryTargets));
  const hasPrimary = Boolean(info.appId?.trim() || primaryTarget);
  if (hasPrimary) {
    const id = info.appId?.trim() || "__workspace__";
    const name = String(info.name ?? "").trim() || primaryTarget || "当前应用";
    applications.push({ id, name, label: name, targets: primaryTargets });
    seen.add(id);
  }
  (info.applications ?? []).forEach((app, index) => {
    const targets = app.targets ?? {};
    const target = firstTarget(Object.values(targets));
    const id = String(app.id ?? "").trim() || `application-${index}`;
    if (seen.has(id)) return;
    const name = String(app.name ?? "").trim() || target || "未命名应用";
    applications.push({ id, name, label: name, targets });
    seen.add(id);
  });
  if (!applications.length) {
    const name = String(info.name ?? "").trim() || "当前应用";
    applications.push({ id: "__workspace__", name, label: name, targets: primaryTargets });
  }
  const counts = new Map<string, number>();
  for (const app of applications) counts.set(app.name, (counts.get(app.name) ?? 0) + 1);
  const usedLabels = new Map<string, number>();
  return applications.map((app, index) => {
    let label = app.name;
    if ((counts.get(app.name) ?? 0) > 1) {
      const packageName = firstTarget(Object.values(app.targets));
      label = packageName ? `${app.name} · ${packageName}` : `${app.name} (${index + 1})`;
    }
    const duplicate = usedLabels.get(label) ?? 0;
    usedLabels.set(label, duplicate + 1);
    return { ...app, label: duplicate ? `${label} (${duplicate + 1})` : label };
  });
}

export function displayWorkspaceIds(message: string, labels: Map<string, string>) {
  let next = message;
  for (const [workspaceId, label] of labels) {
    if (workspaceId) next = next.split(workspaceId).join(`「${label}」`);
  }
  next = next.replace(/workspace_[0-9a-z]{8,}/gi, "其他应用");
  return next.replaceAll("工作区", "应用");
}

export function conflictWorkspaceId(reason: unknown, workspaces: WorkspaceView[]) {
  if (!hasReasonCode(reason, [...OWNERSHIP_CONFLICT_CODES, ...OWNER_HINT_CODES])) return "";
  const message = `${reasonCode(reason)} ${reasonText(reason)}`;
  const known = workspaces.find(app => app.workspaceId && message.includes(app.workspaceId));
  if (known) return known.workspaceId;
  return message.match(/\bworkspace\s+(workspace_[0-9a-z_]+)/i)?.[1] ?? "";
}

export function captureErrorMessage(
  reason: unknown,
  device: DeviceView | undefined,
  workspaces: WorkspaceView[],
  labels: Map<string, string>,
  fallback: string,
  currentWorkspace = "",
) {
  const code = reasonCode(reason);
  const raw = reasonText(reason);
  const ownerId = conflictWorkspaceId(reason, workspaces);
  if (hasReasonCode(reason, OWNERSHIP_CONFLICT_CODES) || ownerId) {
    if (ownerId && ownerId === currentWorkspace) {
      return "这台设备的代理正由当前应用的其他会话或运行占用，请先在原会话停止或等待运行结束";
    }
    const owner = ownerId ? labels.get(ownerId) ?? "" : "";
    return owner
      ? `代理由「${owner}」占用，请先停止该应用的抓包或等待运行结束`
      : "代理由其他会话或运行占用，请先在原会话停止";
  }
  if (code === "CAPTURE_STUDIO_SESSION_DISCONNECTED" || raw.includes("CAPTURE_STUDIO_SESSION_DISCONNECTED")) {
    return "抓包会话已断开，请重新开始";
  }
  return displayWorkspaceIds(deviceErrorMessage(reason, device, fallback), labels);
}

export function clearErrorMessage(reason: unknown, labels: Map<string, string>) {
  if (hasReasonCode(reason, OWNERSHIP_CONFLICT_CODES)) {
    return "运行正在使用抓包数据，结束后才能清空。";
  }
  return displayWorkspaceIds(reasonText(reason, "清空流量失败"), labels);
}
