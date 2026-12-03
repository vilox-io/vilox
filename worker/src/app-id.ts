export function appIdFor(apps: Record<string, string> | undefined, platform: string, kind: string): string {
  return apps?.[`${platform}:${kind}`] || apps?.[platform] || "";
}
