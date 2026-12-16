import type { DeviceView, WorkspaceView } from "../../studio-state";
import {
  applicationKey,
  listWorkspaceApplications,
  normalizedTargets,
} from "../workspace-management/app-management";

export interface DeviceApplication {
  key: string;
  workspaceId: string;
  appId: string;
  name: string;
  packageId: string;
}

function targetForDevice(targets: Record<string, string>, device: DeviceView) {
  return targets[`${device.platform}:${device.kind}`]?.trim()
    || targets[device.platform]?.trim()
    || "";
}

export function applicationsForDevice(
  workspace: WorkspaceView | undefined,
  device: DeviceView | undefined,
): DeviceApplication[] {
  if (!workspace?.workspaceId || !device) return [];
  const workspaceId = workspace.workspaceId;
  return listWorkspaceApplications(workspace).flatMap(application => {
    const targets = normalizedTargets(application.targets);
    const packageId = targetForDevice(targets, device);
    if (!packageId) return [];
    return [{
      key: applicationKey(application),
      workspaceId,
      appId: application.id.trim(),
      name: application.name.trim() || packageId,
      packageId,
    }];
  });
}
