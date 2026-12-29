import type { ApplicationRun } from "../StudioContext";
import type { RunSummary } from "../run-submission";

export type RunGroup = {
  root: ApplicationRun;
  children: ApplicationRun[];
};

export function runScopeKey(workspaceId: string, runId: string) {
  return `${workspaceId}\u0000${runId}`;
}

export function runIdentity(run: Pick<ApplicationRun, "workspaceId" | "runId">) {
  return runScopeKey(run.workspaceId, run.runId);
}

export function activityTime(run: RunSummary) {
  return Date.parse(run.finishedAt ?? run.startedAt ?? run.createdAt ?? "") || 0;
}

export function groupsOf(runs: ApplicationRun[]) {
  const byId = new Map(runs.map(run => [runIdentity(run), run]));
  const groups = new Map<string, RunGroup>();
  for (const run of runs) {
    let root = run;
    const seen = new Set<string>();
    while (root.rerunOf) {
      const parentKey = runScopeKey(root.workspaceId, root.rerunOf);
      if (!byId.has(parentKey) || seen.has(runIdentity(root))) break;
      seen.add(runIdentity(root));
      root = byId.get(parentKey)!;
    }
    const rootKey = runIdentity(root);
    const group = groups.get(rootKey) ?? { root, children: [] };
    if (runIdentity(run) !== rootKey) group.children.push(run);
    groups.set(rootKey, group);
  }
  return [...groups.values()]
    .map(group => ({
      ...group,
      children: group.children.sort((a, b) => activityTime(b) - activityTime(a)),
    }))
    .sort((a, b) => Math.max(activityTime(b.root), ...b.children.map(activityTime)) -
      Math.max(activityTime(a.root), ...a.children.map(activityTime)));
}
