import type { Device } from "./generated/protocol";

export const APP_PLATFORMS = ["android", "ios", "harmony"] as const satisfies readonly Device["platform"][];

export function workspaceApps(form: FormData, existing: Record<string, string> = {}): Record<string, string> {
  const apps = { ...existing };
  for (const platform of APP_PLATFORMS) {
    const value = form.get(platform);
    if (typeof value !== "string") continue;
    if (value) apps[platform] = value;
    else delete apps[platform];
  }
  return apps;
}

export function workspaceAllowedApps(form: FormData, existing: Record<string, string[]> = {}): Record<string, string[]> {
  const apps = { ...existing };
  for (const platform of APP_PLATFORMS) {
    const value = form.get(`${platform}AllowedApps`);
    if (typeof value !== "string") continue;
    apps[platform] = [...new Set(value.split(/\r?\n/).map(app => app.trim()).filter(Boolean))];
  }
  return apps;
}
