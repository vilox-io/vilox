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

function history(workspace: string, path: string): Promise<CaseHistoryVersions>;
function history(workspace: string, path: string, commit: string): Promise<CaseHistorySource>;
function history(workspace: string, path: string, commit?: string) {
  return commit
    ? invoke("case.history", workspace, { path, commit }) as Promise<CaseHistorySource>
    : invoke("case.history", workspace, { path }) as Promise<CaseHistoryVersions>;
}

export const caseApi = {
  list: (workspace: string) =>
    invoke("case.list", workspace, {}) as Promise<CaseSummary[]>,
  read: (workspace: string, path: string) =>
    invoke("case.read", workspace, { path }) as Promise<CaseDetail>,
  history,
  saveSource: (workspace: string, path: string, source: string) =>
    invoke("case.save", workspace, { path, source }) as Promise<CaseDetail>,
  saveSteps: (workspace: string, path: string, steps: CaseStep[]) =>
    invoke("case.save", workspace, { path, steps }) as Promise<CaseDetail>,
  check: (workspace: string, path: string) =>
    invoke("case.check", workspace, { path }) as Promise<CaseCheck>,
  qualify: (workspace: string, path: string, deviceIds: string[]) =>
    invoke("case.qualify", workspace, { path, deviceIds }) as Promise<{ runId: string }>,
  baseline: (workspace: string, path: string, runId: string, cellId: string, step: number) =>
    invoke("case.baseline", workspace, { path, runId, cellId, step }) as Promise<{ file: string }>,
  runStart: (workspace: string, path: string, deviceIds: string[]) =>
    invoke("run.start", workspace, { cases: [path], deviceIds }) as Promise<{ runId: string }>,
  runStep: (workspace: string, runId: string, action: "pause" | "continue" | "next") =>
    invoke("run.step", workspace, { runId, action }) as Promise<unknown>,
  taskPlan: (workspace: string, text: string) =>
    invoke("task.plan", workspace, { text }) as Promise<Record<string, unknown>>,
  taskStart: (workspace: string, taskId: string, confirm: boolean) =>
    invoke("task.start", workspace, {
      taskId,
      ...(confirm ? { confirm: true } : {}),
    }) as Promise<{ runIds?: string[] }>,
};
