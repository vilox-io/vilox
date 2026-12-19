import { call } from "../../bridge";
import type {
  CaseCheck,
  CaseEntry,
  CaseFile,
  CaseHistorySource,
  CaseHistoryVersion,
  CaseHistoryVersions,
  CaseStep,
  DeviceSummary,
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

export interface TaskPoint {
  id?: string;
  text?: string;
  basis?: TaskBasis | null;
  expected?: string;
  cases?: string[];
  new?: boolean;
  mocks?: string[];
}

export interface TaskConfirmation {
  pointId: string;
  expected: string;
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
  saveSource: (workspace: string, path: string, source: string, options?: { createOnly?: boolean }) =>
    invoke("case.save", workspace, {
      path,
      source,
      ...(options?.createOnly ? { createOnly: true } : {}),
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
  taskPlan: (workspace: string, text: string) =>
    invoke("task.plan", workspace, { text }) as Promise<TaskPlan>,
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
