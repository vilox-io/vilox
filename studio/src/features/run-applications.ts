import type { RunCell, RunGet, RunSummary } from "../run-submission";
import type { WorkspaceView } from "../studio-state";
import { listWorkspaceApplications } from "./workspace-management/app-management";

export type RunAppOption = { key: string; appId: string; appName: string; packageIds?: string[] };

function combinedScope(values: string[]) {
  const scopes = [...new Set(values.filter(Boolean))].sort();
  if (scopes.length > 1) return `ids:${scopes.join(",")}`;
  return scopes[0] ?? "";
}

// Historical IDs can be package names. An exact logical ID wins, and an
// ambiguous package or display name stays separate from every matching app.
export function canonicalAppScope(facts: { appId?: string; appName?: string }, apps: readonly RunAppOption[]) {
  const ids = (facts.appId ?? "").split(",").map(value => value.trim()).filter(Boolean);
  if (ids.length) {
    return combinedScope(ids.map(id => {
      const byId = apps.find(app => app.appId === id);
      if (byId) return byId.key;
      const byPackage = apps.filter(app => app.packageIds?.includes(id));
      return byPackage.length === 1 ? byPackage[0].key : `id:${id}`;
    }));
  }
  const name = facts.appName?.trim();
  if (!name) return "";
  const byName = apps.filter(app => app.appName === name);
  return byName.length === 1 ? byName[0].key : `name:${name}`;
}

function runApps(run: RunSummary) {
  const ids = (run.appIds ?? []).map(id => id.trim()).filter(Boolean);
  const names = (run.appName ?? "").split(" · ").map(name => name.trim());
  if (!ids.length) return names.filter(Boolean).map(appName => ({ appId: "", appName }));
  return ids.map((appId, i) => ({ appId, appName: names.length === ids.length ? names[i] : "" }));
}

export function runMatchesApp(run: RunSummary, app: RunAppOption, apps: readonly RunAppOption[]) {
  return runApps(run).some(item => canonicalAppScope(item, apps) === app.key);
}

export function workspaceAppOptions(workspace?: WorkspaceView): RunAppOption[] {
  if (!workspace) return [];
  return listWorkspaceApplications(workspace).map(application => {
    const appId = application.id.trim();
    const appName = application.name.trim() || "未命名应用";
    return {
      key: appId ? `id:${appId}` : `name:${appName}`,
      appId,
      appName,
      packageIds: [...new Set(Object.values(application.targets).map(value => value.trim()).filter(Boolean))],
    };
  });
}

export function runAppOptions(workspaceApps: RunAppOption[], runs: RunSummary[]) {
  const options = new Map(workspaceApps.map(app => [app.key, app]));
  const historical = runs.flatMap(runApps);
  // Resolve names after IDs so newest-first ordering cannot hide ambiguity.
  for (const item of historical.filter(item => item.appId)) {
    const key = canonicalAppScope(item, workspaceApps);
    if (!options.has(key)) options.set(key, { ...item, key, appName: item.appName || item.appId });
  }
  const known = [...options.values()];
  for (const item of historical.filter(item => !item.appId)) {
    const key = canonicalAppScope(item, known);
    if (!options.has(key)) options.set(key, { ...item, key });
  }
  return [...options.values()].sort((left, right) => left.appName.localeCompare(right.appName, "zh-Hans-CN"));
}

export function appOptionLabel(item: RunAppOption, apps: readonly RunAppOption[]) {
  return item.appId && apps.some(other => other.key !== item.key && other.appName === item.appName)
    ? `${item.appName} · ${item.appId}` : item.appName;
}

export function caseAppScopes(detail: RunGet | undefined, summary: RunSummary | undefined, apps: readonly RunAppOption[]) {
  const byCase = new Map<string, { scope: string; name: string }>();
  const byPath = new Map<string, Set<string>>();
  for (const item of detail?.run.cases ?? []) {
    const scope = canonicalAppScope(item, apps);
    if (!scope) continue;
    byCase.set(item.caseId, { scope, name: item.appName?.trim() || "" });
    const pathScopes = byPath.get(item.path) ?? new Set<string>();
    pathScopes.add(scope);
    byPath.set(item.path, pathScopes);
  }
  const runScope = combinedScope((summary ? runApps(summary) : []).map(item => canonicalAppScope(item, apps)));
  return (cell: RunCell) => {
    const entry = byCase.get(cell.caseId);
    const pathScopes = byPath.get(cell.casePath ?? "");
    const scope = entry?.scope ?? (pathScopes?.size ? combinedScope([...pathScopes]) : runScope);
    const app = apps.find(option => option.key === scope);
    const name = entry?.name || app?.appName || summary?.appName || "未命名应用";
    return { scope, name: app && name === app.appName ? appOptionLabel(app, apps) : name };
  };
}

export function deviceApplications(cells: readonly RunCell[], deviceId: string) {
  const labels = new Set<string>();
  for (const cell of cells) {
    if (cell.deviceId !== deviceId || !cell.app) continue;
    const { appId, packageId, declaredArtifact } = cell.app;
    labels.add([appId, packageId, declaredArtifact && `声明的安装包 · ${declaredArtifact}`].filter(Boolean).join(" · "));
  }
  return [...labels];
}
