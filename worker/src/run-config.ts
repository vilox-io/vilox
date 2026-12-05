import {duration} from "./duration.js";

// Collection and attempt registration freeze the same effective policy.
// Resource consumers read this result instead of inventing execution defaults.
export function normalizeRunConfig(config: Record<string, unknown>) {
  const raw = config.run;
  if (raw !== undefined && (!raw || typeof raw !== "object" || Array.isArray(raw)))
    throw new Error("INVALID_PROJECT_RUN_POLICY");
  const { retry: _retry, recovery: _recovery, ...declared } = (raw ?? {}) as { retry?: unknown; recovery?: unknown; timeouts?: { test?: string; assertion?: string } };
  if (declared.timeouts !== undefined && (!declared.timeouts || typeof declared.timeouts !== "object" || Array.isArray(declared.timeouts)))
    throw new Error("INVALID_PROJECT_RUN_POLICY");
  for (const key of ["test", "assertion"] as const) {
    const value = declared.timeouts?.[key];
    if (value !== undefined && (typeof value !== "string" || value.length === 0))
      throw new Error(key === "test" ? "INVALID_TEST_TIMEOUT" : "INVALID_ASSERTION_TIMEOUT");
  }
  if (declared.timeouts && Object.keys(declared.timeouts).some(key => !["test", "assertion"].includes(key)))
    throw new Error("INVALID_PROJECT_TIMEOUT_POLICY");
  const projectRun = {
    ...declared,
    timeouts: { ...declared.timeouts, test: declared.timeouts?.test ?? "3m", assertion: declared.timeouts?.assertion ?? "10s" },
  };
  config.run = projectRun;
  for (const [key,code] of [["test","INVALID_TEST_TIMEOUT"],["assertion","INVALID_ASSERTION_TIMEOUT"]] as const) {
    let budget:number;
    try {budget=duration(projectRun.timeouts[key]);}catch {throw new Error(code);}
    if (!Number.isSafeInteger(budget) || budget < 1) throw new Error(code);
  }
  return projectRun;
}
