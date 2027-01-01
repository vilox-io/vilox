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
  const resolved = new Map<string, ApplicationRun>();
  const unique = byId.size === runs.length;

  function rootOf(run: ApplicationRun) {
    if (!run.rerunOf) return run;
    let root = run;
    const path = new Map<string, ApplicationRun>();
    while (root.rerunOf) {
      const key = runIdentity(root);
      const cached = resolved.get(key);
      if (cached) {
        root = cached;
        break;
      }
      const parent = byId.get(runScopeKey(root.workspaceId, root.rerunOf));
      if (!parent || path.has(key)) break;
      path.set(key, root);
      root = parent;
    }
    // On a cycle the first repeated node is the root for this walk. Each
    // member reached from itself therefore stays its own root. Conflicting
    // rows with the same ID can have distinct parents, so never memoize them.
    if (unique) {
      let inCycle = false;
      for (const [key, node] of path) {
        if (node === root) inCycle = true;
        resolved.set(key, inCycle ? node : root);
      }
    }
    return root;
  }

  const groups = new Map<string, { group: RunGroup; latest: number }>();
  const times = new Map<ApplicationRun, number>();
  for (const run of runs) {
    const root = rootOf(run);
    const rootKey = runIdentity(root);
    let entry = groups.get(rootKey);
    if (!entry) {
      entry = { group: { root, children: [] }, latest: activityTime(root) };
      groups.set(rootKey, entry);
    }
    if (run !== root && runIdentity(run) !== rootKey) {
      const time = activityTime(run);
      times.set(run, time);
      entry.group.children.push(run);
      entry.latest = Math.max(entry.latest, time);
    }
  }

  return [...groups.values()]
    .sort((a, b) => b.latest - a.latest)
    .map(({ group }) => {
      group.children.sort((a, b) => times.get(b)! - times.get(a)!);
      return group;
    });
}
