import { call } from "../../bridge";
import type {
  AgentDraftRequest,
  CaseCheck,
  CaseEntry,
  CaseFile,
  CaseHistorySource,
  CaseHistoryVersion,
  CaseHistoryVersions,
  CaseStep,
  DeviceSummary,
  TaskPlanCheck,
} from "../../generated/protocol";

type Invoke = (
  method: string,
  workspaceId: string,
  params?: Record<string, unknown>,
) => Promise<unknown>;

const invoke = call as unknown as Invoke;

export type CasePlatform = "android" | "ios" | "harmony";
export type CaseSummary = CaseEntry;
export type CaseDetail = CaseFile;
export type { CaseCheck, CaseHistorySource, CaseHistoryVersion, CaseHistoryVersions, CaseStep };
export type DeviceLite = DeviceSummary;

export type TaskPlan = Record<string, unknown>;

export interface TaskBasis {
  type?: string;
  ref?: string;
}

// Task/plan files written before the condition contract narrowed to
// text/checked can still carry inputValue and visual checks. The display type
// keeps those renderable; they are historical records, never candidates the
// current engine can adjudicate.
export type LegacyCheckCondition = TaskPlanCheck["condition"] | "inputValue" | "visual";
export type DisplayPlanCheck = Omit<TaskPlanCheck, "condition"> & {
  condition: LegacyCheckCondition;
};

export interface TaskPoint {
  id?: string;
  text?: string;
  basis?: TaskBasis | null;
  expected?: string;
  checks?: DisplayPlanCheck[];
  cases?: string[];
  new?: boolean;
  mocks?: string[];
}

export interface TaskConfirmation {
  pointId: string;
  expected: string;
  acceptedChecks?: string[];
  rejectedChecks?: string[];
  checkReviews?: Array<{ checkId: string; expected: string | boolean }>;
}

export interface TaskCheckDecision {
  accepted?: boolean;
  expected?: string | boolean;
}

function trimCheckId(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

export function taskPointChecks(point: TaskPoint): DisplayPlanCheck[] {
  if (!Array.isArray(point.checks)) return [];
  return point.checks.filter(check =>
    Boolean(check) && trimCheckId(check?.checkId) !== "",
  );
}

// inputValue/visual only exist in files written before the contract narrowed;
// the engine no longer produces them and rejects their ids in confirmations,
// so they render read-only and stay out of every decision list.
export function taskCheckIsLegacy(check: DisplayPlanCheck): boolean {
  return check.condition === "inputValue" || check.condition === "visual";
}

export interface TaskConfirmationBuild {
  confirmations: TaskConfirmation[];
  missingExpectations: number;
  undecidedChecks: number;
}

// Resolves one candidate's current decision. The author's explicit choice in
// this drawer wins; otherwise an already adjudicated candidate keeps its
// accepted/rejected status, and only status "suggested" is still undecided.
export function taskCheckEffectiveDecision(
  check: DisplayPlanCheck,
  decision?: TaskCheckDecision,
): boolean | undefined {
  if (decision?.accepted !== undefined) return decision.accepted;
  if (check.status === "accepted") return true;
  if (check.status === "rejected") return false;
  return undefined;
}

// Assembles the task.start confirmations the author has completed so far.
// Every suggested current-condition check of a point must end up in exactly
// one of acceptedChecks/rejectedChecks; undecided checks are reported as
// blocking because only an explicit accept or reject is a valid author
// decision. Legacy inputValue/visual checks are skipped entirely: they are
// display-only history and the engine rejects their ids.
export function buildTaskConfirmations(
  points: TaskPoint[],
  expectations: Record<string, { value: string; confirmed: boolean }>,
  decisions: Record<string, TaskCheckDecision>,
): TaskConfirmationBuild {
  const confirmations: TaskConfirmation[] = [];
  let missingExpectations = 0;
  let undecidedChecks = 0;
  for (const point of points) {
    const pointId = typeof point.id === "string" ? point.id : "";
    if (!pointId) continue;
    const checks = taskPointChecks(point).filter(check => !taskCheckIsLegacy(check));
    const acceptedChecks: string[] = [];
    const rejectedChecks: string[] = [];
    const checkReviews: Array<{ checkId: string; expected: string | boolean }> = [];
    let pendingChecks = 0;
    for (const check of checks) {
      const checkId = trimCheckId(check.checkId);
      const decision = decisions[checkId];
      const accepted = taskCheckEffectiveDecision(check, decision);
      if (accepted === true) {
        acceptedChecks.push(checkId);
        if (decision?.expected !== undefined) {
          checkReviews.push({ checkId, expected: decision.expected });
        }
      } else if (accepted === false) rejectedChecks.push(checkId);
      else pendingChecks += 1;
    }
    const needsExpectation = taskPointNeedsConfirmation(point);
    const draft = expectations[pointId];
    const confirmedExpected = needsExpectation && draft?.confirmed ? draft.value.trim() : "";
    if (needsExpectation && !confirmedExpected) missingExpectations += 1;
    if (pendingChecks > 0) {
      undecidedChecks += pendingChecks;
      continue;
    }
    if (needsExpectation && !confirmedExpected) continue;
    if (!checks.length && !needsExpectation) continue;
    // Points that only carry candidate checks do not consume the expected text
    // semantically, but the contract still requires a non-empty value. The
    // point's draft expected text is the natural value, falling back to the
    // point text so an empty model draft can never deadlock the author.
    const expected = needsExpectation
      ? confirmedExpected
      : ((point.expected ?? "").trim() || (point.text ?? "").trim());
    if (!expected) {
      missingExpectations += 1;
      continue;
    }
    const entry: TaskConfirmation = { pointId, expected };
    if (acceptedChecks.length) entry.acceptedChecks = acceptedChecks;
    if (rejectedChecks.length) entry.rejectedChecks = rejectedChecks;
    if (checkReviews.length) entry.checkReviews = checkReviews;
    confirmations.push(entry);
  }
  return { confirmations, missingExpectations, undecidedChecks };
}

export function taskPlanPoints(plan?: TaskPlan | null): TaskPoint[] {
  if (!plan || !Array.isArray(plan.points)) return [];
  const points: TaskPoint[] = [];
  const rawPoints: unknown[] = plan.points;
  for (const raw of rawPoints) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) continue;
    points.push(raw as TaskPoint);
  }
  return points;
}

export function taskPointNeedsConfirmation(point: TaskPoint): boolean {
  if (!point.new) return false;
  const basisType = typeof point.basis?.type === "string" ? point.basis.type.trim() : "";
  return basisType !== "requirement" && basisType !== "knowledge" && basisType !== "author";
}

function history(workspace: string, path: string): Promise<CaseHistoryVersions>;
function history(workspace: string, path: string, commit: string): Promise<CaseHistorySource>;
function history(workspace: string, path: string, commit?: string) {
  return commit
    ? invoke("case.history", workspace, { path, commit }) as Promise<CaseHistorySource>
    : invoke("case.history", workspace, { path }) as Promise<CaseHistoryVersions>;
}

export const caseApi = {
  list: (workspace: string, collect = false) =>
    invoke("case.list", workspace, { collect }) as Promise<CaseSummary[]>,
  read: (workspace: string, path: string) =>
    invoke("case.read", workspace, { path }) as Promise<CaseDetail>,
  history,
  saveSource: (workspace: string, path: string, source: string, options?: { createOnly?: boolean; draftRequest?: AgentDraftRequest }) =>
    invoke("case.save", workspace, {
      path,
      source,
      ...(options?.createOnly ? { createOnly: true } : {}),
      ...(options?.draftRequest ? { draftRequest: options.draftRequest } : {}),
    }) as Promise<CaseDetail>,
  check: (workspace: string, path: string) =>
    invoke("case.check", workspace, { path }) as Promise<CaseCheck>,
  qualify: (workspace: string, path: string, deviceIds: string[]) =>
    invoke("case.qualify", workspace, { path, deviceIds }) as Promise<{ runId: string }>,
  baseline: (workspace: string, path: string, runId: string, cellId: string, step: number, attempt: number) =>
    invoke("case.baseline", workspace, { path, runId, cellId, step, attempt }) as Promise<{ file: string }>,
  runStart: (
    workspace: string,
    selector: string,
    deviceIds: string[],
    options?: { requireDevicesIdle?: boolean },
  ) =>
    invoke("run.start", workspace, {
      cases: [selector],
      deviceIds,
      ...(options?.requireDevicesIdle ? { requireDevicesIdle: true } : {}),
    }) as Promise<{ runId: string }>,
  taskPlan: (workspace: string, text: string, sessionId?: string) =>
    invoke("task.plan", workspace, { text, ...(sessionId ? { sessionId } : {}) }) as Promise<TaskPlan>,
  taskStart: (
    workspace: string,
    taskId: string,
    confirm: boolean,
    confirmations: TaskConfirmation[] = [],
  ) =>
    invoke("task.start", workspace, {
      taskId,
      ...(confirm ? { confirm: true } : {}),
      ...(confirmations.length > 0 ? { confirmations } : {}),
    }) as Promise<{ runIds?: string[] }>,
};
