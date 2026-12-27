import { call } from "../../bridge";
import type { MethodResultByName } from "../../generated/protocol";
import type { WorkspaceView } from "../../studio-state";

export const PLATFORMS = [
  { id: "android", label: "Android", fieldLabel: "Android 包名" },
  { id: "ios", label: "iOS", fieldLabel: "iOS Bundle ID" },
  { id: "harmony", label: "HarmonyOS", fieldLabel: "HarmonyOS 包名" },
] as const;

export const DEVICE_KINDS = [
  { id: "physical", label: "真机" },
  { id: "simulator", label: "模拟器" },
] as const;

export const DEVICE_OVERRIDE_KEYS = PLATFORMS.flatMap(platform =>
  DEVICE_KINDS.map(kind => `${platform.id}:${kind.id}`),
);

export type WorkspacePreview = MethodResultByName["workspace.preview"];
export type RemoveMode = "detach" | "delete";

export type WorkspaceApplication = {
  kind: "primary" | "additional";
  id: string;
  name: string;
  targets: Record<string, string>;
};

export type ApplicationExclusion =
  | { kind: "primary" }
  | { kind: "additional"; id: string };

export function applicationKey(application: WorkspaceApplication) {
  return `${application.kind}:${application.kind === "additional" ? application.id : "primary"}`;
}

export function hasPrimaryApplication(workspace: WorkspaceView) {
  return Boolean(workspace.appId?.trim())
    || Object.values(workspace.apps ?? {}).some(value => Boolean(value?.trim()));
}

export function isManagedLabWorkspace(workspace: WorkspaceView) {
  return workspace.managed === true && Boolean(workspace.exampleCase);
}

export function listWorkspaceApplications(workspace: WorkspaceView): WorkspaceApplication[] {
  const applications: WorkspaceApplication[] = [];
  if (hasPrimaryApplication(workspace)) {
    applications.push({
      kind: "primary",
      id: workspace.appId?.trim() ?? "",
      name: workspace.name,
      targets: normalizedTargets(workspace.apps ?? {}),
    });
  }
  (workspace.applications ?? []).forEach(application => {
    applications.push({
      kind: "additional",
      id: application.id,
      name: application.name,
      targets: application.targets ?? {},
    });
  });
  return applications;
}

export function isApplicationId(value: string) {
  return /^[a-z0-9][a-z0-9._-]*$/.test(value);
}

export function sameApplication(application: WorkspaceApplication, exclusion?: ApplicationExclusion) {
  if (!exclusion) return false;
  if (exclusion.kind === "primary") return application.kind === "primary";
  return application.kind === "additional" && application.id === exclusion.id;
}

export function idConflict(
  workspace: WorkspaceView,
  id: string,
  exclusion?: ApplicationExclusion,
) {
  const normalized = id.trim();
  if (!normalized) return undefined;
  return listWorkspaceApplications(workspace).find(application =>
    !sameApplication(application, exclusion) && application.id.trim() === normalized,
  );
}

export interface TargetConflict {
  application: WorkspaceApplication;
  platform: string;
  targetKey: string;
  value: string;
}

export function targetConflicts(
  workspace: WorkspaceView,
  targets: Record<string, string>,
  exclusion?: ApplicationExclusion,
) {
  const applications = listWorkspaceApplications(workspace).filter(application =>
    !sameApplication(application, exclusion),
  );
  const matches: TargetConflict[] = [];
  const seen = new Set<string>();
  for (const [targetKey, rawValue] of Object.entries(targets)) {
    const value = rawValue.trim();
    if (!value) continue;
    const platform = targetKey.split(":")[0];
    for (const application of applications) {
      const registered = Object.entries(application.targets).some(([existingKey, existingValue]) =>
        existingKey.split(":")[0] === platform && existingValue.trim() === value,
      );
      if (!registered) continue;
      const key = `${applicationKey(application)}:${platform}:${value}`;
      if (seen.has(key)) continue;
      seen.add(key);
      matches.push({ application, platform, targetKey, value });
    }
  }
  return matches;
}

function rawMessage(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function errorCode(reason: unknown) {
  if (!reason || typeof reason !== "object" || !("code" in reason)) return "";
  const code = (reason as { code?: unknown }).code;
  return typeof code === "string" ? code : "";
}

export function friendlyError(reason: unknown, fallback: string) {
  const code = errorCode(reason);
  const raw = rawMessage(reason).trim();
  const text = `${code} ${raw}`;
  if (text.includes("CASE_PATH_REQUIRED")) return "请填写工作区内的用例路径，例如 cases/first-run.vilox.ts。";
  if (text.includes("CASE_PATH_INVALID")) {
    return "用例路径无效，请使用工作区内的相对路径，并确认文件以 .vilox.ts 结尾（例如 cases/first-run.vilox.ts）。";
  }
  if (text.includes("WORKSPACE_NAME_REQUIRED")) return "请填写工作区名称。";
  if (text.includes("APPLICATION_ID_INVALID")) {
    return "应用标识格式无效，请使用小写字母、数字、点、短横线或下划线，并以字母或数字开头。";
  }
  if (text.includes("APPLICATION_DECLARATION_INVALID")) {
    return "应用需要填写名称、有效的应用标识，以及至少一个平台包名。";
  }
  if (text.includes("APPLICATION_DUPLICATE")) return "应用标识已被当前工作区中的其他应用使用。";
  if (text.includes("APPLICATION_TARGET_INVALID")) return "平台或包名格式无效，请检查三端包名和目标平台。";
  if (text.includes("WORKSPACE_CHANGED") || text.includes("APPLICATION_CHANGED")) {
    return "配置已变化，请刷新后重新核对应用。";
  }
  if (text.includes("APPLICATION_NOT_FOUND")) return "该应用已不存在，请刷新后重试。";
  if (text.includes("INVALID_DATA_SCOPE_POLICY")) return "测试数据范围声明不完整，请先为该应用配置平台包名后再确认。";
  if (text.includes("LAB_APPLICATION_MANAGED")) {
    return "Lab 示例的主应用标识与平台映射由示例安装管理；请通过「添加平台」更新，不要手动修改。";
  }
  if (text.includes("WORKSPACE_EXAMPLE_UNSUPPORTED")) {
    return "创建空工作区不再附带示例；请使用首页的 Lab 示例安装。";
  }
  if (text.includes("APP_ID_INVALID")) return "包名格式无效，请检查三端包名。";
  if (text.includes("WORKSPACE_ROOT_OVERLAP")) return "该目录已被其他工作区接入，或与已有目录重叠。";
  if (text.includes("WORKSPACE_ROOT_REQUIRED")) return "请填写可用的项目目录。";
  if (text.includes("WORKSPACE_NOT_MANAGED")) return "本地目录不能删除，只能移除工作区登记。";
  if (text.includes("WORKSPACE_BUSY")) return "工作区正在运行、抓包、录制或执行任务，结束后再试。";
  if (text.includes("WORKSPACE_LAST")) return "至少保留一个工作区。";
  if (text.includes("WORKSPACE_FILES_RESTORE_FAILED")) return "目录未恢复原位，请停止操作并检查目录权限。";
  if (text.includes("WORKSPACE_FILES_DELETE_FAILED")) return "文件删除未完成，请检查目录权限后重试。";
  if (text.includes("NOT_FOUND")) return "工作区或应用不存在，请刷新后重试。";
  if (/ENOENT|no such file or directory/i.test(raw)) return "目录不存在，请检查路径。";
  if (/EACCES|permission denied/i.test(raw)) return "没有访问该目录的权限。";
  if (/workspace|workspace_/i.test(text)) return fallback;
  return raw || fallback;
}

export function integer(value: number | undefined) {
  if (value === undefined || !Number.isFinite(value)) return undefined;
  return Math.max(0, Math.trunc(value));
}

export function countText(value: number | undefined) {
  return integer(value)?.toLocaleString("en-US") ?? "—";
}

export function byteText(value: number | undefined) {
  return integer(value)?.toLocaleString("en-US") ?? "—";
}

export function readableBytes(value: number | undefined) {
  const bytes = integer(value);
  if (bytes === undefined) return "—";
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(bytes >= 10 * 1024 ** 3 ? 1 : 2)} GB`;
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

export async function readPreview(workspaceId: string) {
  return await call("workspace.preview", "", { workspaceId }) as WorkspacePreview;
}

export async function readPreviews(workspaceIds: string[]) {
  return await Promise.all(workspaceIds.map(async workspaceId => {
    try {
      return { workspaceId, preview: await readPreview(workspaceId), error: "" };
    } catch (reason) {
      return { workspaceId, preview: undefined, error: rawMessage(reason) };
    }
  }));
}

export function normalizedTargets(targets: Record<string, string>) {
  const result: Record<string, string> = {};
  for (const [key, value] of Object.entries(targets)) {
    const trimmed = value.trim();
    if (trimmed) result[key] = trimmed;
  }
  return result;
}
