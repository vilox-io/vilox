import { call } from "./bridge";
import {
  cacheReport,
  cachedReport,
  ReportCacheWriteError,
} from "./cache";
import type {
  Workspace,
  Device,
  DeviceOccupancy,
  DiscoveryCandidate,
  Hold,
  PreparationSummary,
  Run,
  RunReport,
  CaseVersion,
  StudioRejectedDocument,
} from "./generated/protocol";
import type { Draft, Session } from "./types";
import type { CaseDraftOpenRequest } from "./features/Cases";
import type { DownloadFeedback } from "./native-download";
import type { StudioCollection } from "./snapshot-refresh";
export type { StudioSnapshot, StudioHistoryPage } from "./generated/protocol";
export type HistoryState = Partial<
  Record<
    StudioCollection,
    { revision: string; nextCursor?: string; count: number; rejected: StudioRejectedDocument[]; stale: boolean }
  >
>;
export type StudioConnection = "connecting" | "online" | "failed";
export interface StudioState {
  workspaces: Workspace[];
  workspace: string;
  devices: Device[];
  deviceOccupancies: DeviceOccupancy[];
  candidates: DiscoveryCandidate[];
  manualHolds: Hold[];
  preparations: PreparationSummary[];
  runs: Run[];
  drafts: Draft[];
  versions: CaseVersion[];
  sessions: Session[];
  draftOpenRequest: CaseDraftOpenRequest | undefined;
  history: HistoryState;
  loadingPages: StudioCollection[];
  historyError: string;
  connection: StudioConnection;
  snapshotAsOf: string;
  busy: boolean;
  error: string;
  reportCacheWarning: string;
  notice: string;
  downloads: DownloadFeedback[];
  dialog: "workspace" | "run" | "explore" | null;
  report: RunReport | null;
  exploreDevices: string[];
  selectedRun: Run | null;
  attention: { device: Device; unknownInput: boolean } | null;
  search: boolean;
  connectionRevision: number;
  runActivity: Record<string, string>;
  startupComplete: boolean;
  selectedDeviceId: string;
  workbenchDefinition: string;
  workbenchDevices: string[];
  workbenchNetworkSessions: Record<string, string>;
}
export type StudioUpdate<T> = T | ((before: T) => T);
export function createStudioStore(workspace: string, startupComplete: boolean) {
  let state: StudioState = {
    workspace,
    startupComplete,
    workspaces: [],
    devices: [],
    deviceOccupancies: [],
    candidates: [],
    manualHolds: [],
    preparations: [],
    runs: [],
    drafts: [],
    versions: [],
    sessions: [],
    draftOpenRequest: undefined,
    history: {},
    loadingPages: [],
    historyError: "",
    connection: "connecting",
    snapshotAsOf: "0",
    busy: false,
    error: "",
    reportCacheWarning: "",
    notice: "",
    downloads: [],
    dialog: null,
    report: null,
    exploreDevices: [],
    selectedRun: null,
    attention: null,
    search: false,
    connectionRevision: 0,
    runActivity: {},
    selectedDeviceId: "",
    workbenchDefinition: "",
    workbenchDevices: [],
    workbenchNetworkSessions: {},
  };
  const listeners = new Set<() => void>();
  const setters = new Map<keyof StudioState, unknown>();
  let transactions = 0,
    changed = false;
  function publish() {
    if (!transactions && changed) {
      changed = false;
      for (const listener of [...listeners]) listener();
    }
  }
  function set<K extends keyof StudioState>(
    key: K,
    update: StudioUpdate<StudioState[K]>,
  ) {
    const value =
      typeof update === "function"
        ? (update as (previous: StudioState[K]) => StudioState[K])(state[key])
        : update;
    if (Object.is(state[key], value)) return;
    state = { ...state, [key]: value };
    changed = true;
    publish();
  }
  return {
    read: () => state,
    set,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    setter<K extends keyof StudioState>(
      key: K,
    ): (value: StudioUpdate<StudioState[K]>) => void {
      if (!setters.has(key))
        setters.set(key, (value: StudioUpdate<StudioState[K]>) =>
          set(key, value),
        );
      return setters.get(key) as (value: StudioUpdate<StudioState[K]>) => void;
    },
    transaction<T>(action: () => T): T {
      transactions++;
      try {
        return action();
      } finally {
        transactions--;
        publish();
      }
    },
  };
}

export async function openCurrentReport(
  {
    workspace,
    runId,
    online,
    current,
    opened,
    unavailable,
    cacheUnavailable,
  }: {
    workspace: string;
    runId: string;
    online: boolean;
    current: () => boolean;
    opened: (report: RunReport) => void;
    unavailable: (message: string) => void;
    cacheUnavailable: (message: string) => void;
  },
  io = {
    read: (workspace: string, runId: string) =>
      call("report.get", workspace, { runId }),
    remember: cacheReport,
    cached: cachedReport,
  },
) {
  if (!current()) return;
  try {
    let cacheWarning = "";
    let value = online
      ? await io.read(workspace, runId)
      : await io.cached(runId);
    if (!current()) return;
    if (
      value.workspaceId !== workspace ||
      value.run.workspaceId !== workspace ||
      value.run.runId !== runId
    )
      throw new Error("报告身份与当前运行或工作区不一致");
    if (online) {
      try {
        value = await io.remember(value);
      } catch (error) {
        if (!(error instanceof ReportCacheWriteError)) throw error;
        value = error.report;
        cacheWarning = error.message;
      }
      if (!current()) return;
      if (
        value.workspaceId !== workspace ||
        value.run.workspaceId !== workspace ||
        value.run.runId !== runId
      )
        throw new Error("已校验报告身份与当前运行或工作区不一致");
    }
    if (current()) opened(value);
    if (cacheWarning && current()) cacheUnavailable(cacheWarning);
  } catch (error) {
    if (current())
      unavailable(error instanceof Error ? error.message : "报告不可用");
  }
}
