import {duration} from "./duration.js";

// Collection and configuration-only admission freeze the same effective policy.
// Resource consumers read this result instead of inventing execution defaults.
export function normalizeRunConfig(config: Record<string, unknown>) {
  const raw = config.run;
  if (raw !== undefined && (!raw || typeof raw !== "object" || Array.isArray(raw)))
    throw new Error("INVALID_PROJECT_RUN_POLICY");
  const { retry: _retry, recovery: _recovery, ...declared } = (raw ?? {}) as { retry?: unknown; recovery?: unknown; timeouts?: { test?: string; assertion?: string; lifecycleSettle?: string } };
  for (const value of [declared.timeouts])
    if (value !== undefined && (!value || typeof value !== "object" || Array.isArray(value)))
      throw new Error("INVALID_PROJECT_RUN_POLICY");
  for (const key of ["test", "assertion", "lifecycleSettle"] as const) {
    const value = declared.timeouts?.[key];
    if (value !== undefined && (typeof value !== "string" || value.length === 0))
      throw new Error(key === "test" ? "INVALID_TEST_TIMEOUT" : key === "assertion" ? "INVALID_ASSERTION_TIMEOUT" : "INVALID_LIFECYCLE_SETTLEMENT_BUDGET");
  }
  if (declared.timeouts && Object.keys(declared.timeouts).some(key => !["test", "assertion", "lifecycleSettle"].includes(key)))
    throw new Error("INVALID_PROJECT_TIMEOUT_POLICY");
  const projectRun = {
    ...declared,
    timeouts: { ...declared.timeouts, test: declared.timeouts?.test ?? "3m", assertion: declared.timeouts?.assertion ?? "10s", lifecycleSettle: declared.timeouts?.lifecycleSettle ?? "3m" },
  };
  config.run = projectRun;
  for (const [key,code] of [["test","INVALID_TEST_TIMEOUT"],["assertion","INVALID_ASSERTION_TIMEOUT"],["lifecycleSettle","INVALID_LIFECYCLE_SETTLEMENT_BUDGET"]] as const) {
    let budget:number;
    try {budget=duration(projectRun.timeouts[key]);}catch {throw new Error(code);}
    if (!Number.isSafeInteger(budget) || budget < 1) throw new Error(code);
  }
  return projectRun;
}
