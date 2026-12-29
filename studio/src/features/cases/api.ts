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
  MethodParams,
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
  excerpt?: string;
  commit?: string;
}

// Plan checks follow the same condition semantics as exploration drafts:
// text on non-editable nodes, inputValue on public editable nodes, checked on
// native boolean nodes, visual as a nodeless full-screen expectation. The
// generated contract type owns the full condition set and the optional
// nodeRef; this alias only keeps the existing import sites stable.
export type DisplayPlanCheck = TaskPlanCheck;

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

export interface TaskConfirmationBuild {
  confirmations: TaskConfirmation[];
  missingExpectations: number;
  undecidedChecks: number;
  unfilledChecks: number;
}

export function taskCheckLocked(check: DisplayPlanCheck): boolean {
  return check.status === "accepted" || check.status === "rejected";
}

// The expected value a decision would execute with: the author's edit when
// present, otherwise the server-persisted candidate value. inputValue
// candidates never carry a plan-time expected, so an explicit edit is the
// only way they become defined; undefined and "" must stay distinct because
// an empty string is a valid explicit expectation there.
export function taskCheckEffectiveExpected(
  check: DisplayPlanCheck,
  decision?: TaskCheckDecision,
): string | boolean | undefined {
  return taskCheckLocked(check) ? check.expected : decision?.expected ?? check.expected;
}

// An accepted check blocks the start when its expectation is not yet concrete.
// inputValue requires an explicit expectation including the empty string —
// accepting alone can never satisfy it. Visual expectations are model review
// instructions and must be non-blank. Rejected checks need nothing.
export function taskCheckNeedsExpectation(
  check: DisplayPlanCheck,
  decision?: TaskCheckDecision,
): boolean {
  if (taskCheckEffectiveDecision(check, decision) !== true) return false;
  const expected = taskCheckEffectiveExpected(check, decision);
  if (check.condition === "inputValue") return expected === undefined;
  if (check.condition === "visual") {
    return typeof expected !== "string" || expected.trim() === "";
  }
  return false;
}

// A failed start can persist decisions before generation. Those decisions
// supersede any draft values still held in the drawer.
export function taskCheckEffectiveDecision(
  check: DisplayPlanCheck,
  decision?: TaskCheckDecision,
): boolean | undefined {
  return taskCheckLocked(check) ? check.status === "accepted" : decision?.accepted;
}

// Assembles the task.start confirmations the author has completed so far.
// Every suggested check of a point must end up in exactly one of
// acceptedChecks/rejectedChecks; undecided checks are reported as blocking
// because only an explicit accept or reject is a valid author decision.
export function buildTaskConfirmations(
  points: TaskPoint[],
  expectations: Record<string, { value: string; confirmed: boolean }>,
  decisions: Record<string, TaskCheckDecision>,
): TaskConfirmationBuild {
  const confirmations: TaskConfirmation[] = [];
  let missingExpectations = 0;
  let undecidedChecks = 0;
  let unfilledChecks = 0;
  for (const point of points) {
    const pointId = typeof point.id === "string" ? point.id : "";
    if (!pointId) continue;
    const checks = taskPointChecks(point);
    const acceptedChecks: string[] = [];
    const rejectedChecks: string[] = [];
    const checkReviews: Array<{ checkId: string; expected: string | boolean }> = [];
    let pendingChecks = 0;
    let unfilled = 0;
    for (const check of checks) {
      const checkId = trimCheckId(check.checkId);
      const decision = taskCheckLocked(check) ? undefined : decisions[checkId];
      const accepted = taskCheckEffectiveDecision(check, decision);
      if (accepted === true) {
        acceptedChecks.push(checkId);
        if (decision?.expected !== undefined) {
          checkReviews.push({ checkId, expected: decision.expected });
        }
        if (taskCheckNeedsExpectation(check, decision)) unfilled += 1;
      } else if (accepted === false) rejectedChecks.push(checkId);
      else pendingChecks += 1;
    }
    const needsExpectation = taskPointNeedsConfirmation(point);
    const draft = expectations[pointId];
    const confirmedExpected = needsExpectation && draft?.confirmed ? draft.value.trim() : "";
    if (needsExpectation && !confirmedExpected) missingExpectations += 1;
    undecidedChecks += pendingChecks;
    unfilledChecks += unfilled;
    if (pendingChecks > 0 || unfilled > 0) continue;
    if (needsExpectation && !confirmedExpected) continue;
    if (!checks.length && !needsExpectation) continue;
    // When resubmitting a confirmed point, repeat its persisted expectation.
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
  return { confirmations, missingExpectations, undecidedChecks, unfilledChecks };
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
  if (basisType === "requirement" || basisType === "knowledge") {
    return !point.basis?.ref?.trim() || !point.basis.excerpt?.trim();
  }
  return basisType !== "author";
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
    call("case.read", workspace, { path }),
  history,
  saveSource: (
    workspace: string,
    path: string,
    source: string,
    condition: { createOnly: true; draftRequest?: AgentDraftRequest } | { expectedVersion: string },
  ) => call("case.save", workspace, { path, source, ...condition }),
  check: (workspace: string, path: string) =>
    invoke("case.check", workspace, { path }) as Promise<CaseCheck>,
  qualify: (workspace: string, path: string, deviceIds: string[]) =>
    invoke("case.qualify", workspace, { path, deviceIds }) as Promise<{ runId: string }>,
  runStart: (
    workspace: string,
    selector: string,
    deviceIds: string[],
    options?: {
      requireDevicesIdle?: boolean;
      cases?: string[];
      cells?: Array<{ caseId: string; deviceId: string }>;
      referenceDeviceId?: string;
    },
  ) =>
    invoke("run.start", workspace, {
      cases: options?.cases ?? [selector],
      deviceIds,
      ...(options?.requireDevicesIdle ? { requireDevicesIdle: true } : {}),
      ...(options?.cells?.length ? { cells: options.cells } : {}),
      ...(options?.referenceDeviceId ? { referenceDeviceId: options.referenceDeviceId } : {}),
    }) as Promise<{ runId: string }>,
  taskPlan: (workspace: string, params: MethodParams<"task.plan">) =>
    invoke("task.plan", workspace, params) as Promise<TaskPlan>,
  taskGet: (workspace: string, taskId: string) =>
    invoke("task.get", workspace, { taskId }) as Promise<TaskPlan>,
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
