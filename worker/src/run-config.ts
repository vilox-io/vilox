import type {TestOptions} from "./runtime.js";
import {duration} from "./duration.js";

// Collection and configuration-only admission freeze the same effective policy.
// Resource consumers read this result instead of inventing execution defaults.
export function normalizeRunConfig(config: Record<string, unknown>) {
  const raw = config.run;
  if (raw !== undefined && (!raw || typeof raw !== "object" || Array.isArray(raw)))
    throw new Error("INVALID_PROJECT_RUN_POLICY");
  const declared = (raw ?? {}) as { recovery?: TestOptions["recovery"]; retry?: { max?: number }; timeouts?: { test?: string; inputSettle?: string; lifecycleSettle?: string; actionability?: string } };
  for (const value of [declared.retry, declared.timeouts, declared.recovery])
    if (value !== undefined && (!value || typeof value !== "object" || Array.isArray(value)))
      throw new Error("INVALID_PROJECT_RUN_POLICY");
  for (const key of ["test", "inputSettle", "lifecycleSettle", "actionability"] as const) {
    const value = declared.timeouts?.[key];
    if (value !== undefined && (typeof value !== "string" || value.length === 0))
      throw new Error(key === "test" ? "INVALID_TEST_TIMEOUT" : key === "inputSettle" ? "INVALID_INPUT_SETTLEMENT_BUDGET" : key === "actionability" ? "INVALID_ACTIONABILITY_BUDGET" : "INVALID_LIFECYCLE_SETTLEMENT_BUDGET");
  }
  const projectRun = {
    ...declared,
    retry: { ...declared.retry, max: declared.retry?.max ?? 0 },
    timeouts: { ...declared.timeouts, test: declared.timeouts?.test ?? "3m", inputSettle: declared.timeouts?.inputSettle ?? "20s", lifecycleSettle: declared.timeouts?.lifecycleSettle ?? "3m", actionability: declared.timeouts?.actionability ?? "30s" },
  };
  config.run = projectRun;
  if (
    projectRun?.retry?.max !== undefined &&
    (!Number.isSafeInteger(projectRun.retry.max) || projectRun.retry.max < 0)
  )
    throw new Error("INVALID_PROJECT_RETRY_BUDGET");
  for (const [key,code] of [["test","INVALID_TEST_TIMEOUT"],["inputSettle","INVALID_INPUT_SETTLEMENT_BUDGET"],["lifecycleSettle","INVALID_LIFECYCLE_SETTLEMENT_BUDGET"],["actionability","INVALID_ACTIONABILITY_BUDGET"]] as const) {
    let budget:number;
    try {budget=duration(projectRun.timeouts[key]);}catch {throw new Error(code);}
    if (!Number.isSafeInteger(budget) || budget < 1) throw new Error(code);
  }
  return projectRun;
}
