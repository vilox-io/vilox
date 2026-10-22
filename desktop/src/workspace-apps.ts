import type { Device } from "./generated/protocol";

export const APP_PLATFORMS = ["android", "ios", "harmony"] as const satisfies readonly Device["platform"][];

export function workspaceApps(form: FormData): Record<string, string> {
  const apps: Record<string, string> = {};
  for (const platform of APP_PLATFORMS) {
    const value = form.get(platform);
    if (typeof value === "string" && value) apps[platform] = value;
  }
  return apps;
}
