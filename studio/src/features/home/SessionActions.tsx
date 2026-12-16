import { useMemo } from "react";
import {
  Cpu, FileCheck2, FileText, FolderKanban, HardDrive, Info, KeyRound,
  Layers3, Play, RadioTower, Smartphone, type LucideIcon,
} from "lucide-react";
import {
  EXTENSION_TABS, type ExtensionTab, type NavigateParams,
  type Page, type SettingsTab,
} from "../../navigation";
import { useStudio } from "../../StudioContext";
import "./session-actions.css";

interface AgentCall {
  method?: unknown;
  params?: unknown;
  result?: unknown;
  status?: unknown;
}

interface SessionAction {
  key: string;
  rank: number;
  page: Page;
  params: NavigateParams;
  label: string;
  title: string;
  icon: LucideIcon;
}

interface RunTarget {
  runId: string;
  deviceId?: string;
  caseId?: string;
  attempt?: number;
  step?: number;
}

interface CaseRecord {
  caseId: string;
  testId: string;
  title: string;
}

interface CaseFileLookup {
  packageId: string;
  records: Map<string, CaseRecord>;
}

const MAX_SESSION_LINKS = 6;
const NO_CALLS: AgentCall[] = [];
const REDACTED = "[redacted]";
const CATALOG_TABS: Record<string, ExtensionTab> = {
  plugin: "plugins",
  resource: "resources",
  case: "cases",
};

// Keep replayability aligned with actionDraftSteps in engine/internal/agentloop/draft.go.
const USAGE_METRIC_KEYS = new Set(
  "inputtoken outputtoken totaltoken prompttoken completiontoken reasoningtoken cachedtoken maxtoken tokencount tokenusage apikeyenv apikeyset".split(" "),
);
const SENSITIVE_EXACT_KEYS = new Set("pwd xauth otp jwt".split(" "));
const SENSITIVE_SUFFIXES = [
  "authorization", "cookie", "apikey", "password", "passwd", "passcode",
  "privatekey", "secretkey", "accesskey", "authkey", "subscriptionkey",
  "signingkey", "clientsecret", "verificationcode", "credential", "credentials",
  "token", "secret", "signature", "密码", "口令", "验证码", "密钥", "令牌",
];
const SENSITIVE_SELECTOR_MARKERS = "password passwd passcode 密码 口令 验证码 otp secret token".split(" ");
const REPLAYABLE_METHODS = new Set(
  "device.act app.launch app.stop web.click web.fill web.scroll".split(" "),
);
const SELECTOR_ACTIONS = new Set(["tap", "click", "longPress"]);
const LAUNCH_ACTIONS = new Set(["launch", "terminate", "stop"]);
const ATTENTION_RUN_STATUSES = new Set(["failed", "unstable", "blocked", "interrupted"]);

const asRecord = (value: unknown) =>
  value && typeof value === "object" && !Array.isArray(value)
    ? value as Record<string, unknown>
    : undefined;
const text = (value: unknown) => typeof value === "string" ? value.trim() : "";
const field = (value: unknown, key: string) => text(asRecord(value)?.[key]);
const list = (value: unknown): unknown[] => Array.isArray(value) ? value : [];
const firstText = (...values: unknown[]) => values.map(text).find(Boolean) || "";
const textList = (value: unknown) => list(value).map(text).filter(Boolean);
const positiveIndex = (value: unknown) =>
  typeof value === "number" && Number.isSafeInteger(value) && value > 0
    ? value
    : undefined;

function normalizeKey(value: string) {
  return value.trim().toLowerCase().replace(/[^\p{L}\p{Nd}]/gu, "");
}

function isSensitiveName(name: string) {
  if (USAGE_METRIC_KEYS.has(name)) return false;
  return SENSITIVE_EXACT_KEYS.has(name)
    || SENSITIVE_SUFFIXES.some(suffix => name.endsWith(suffix));
}

function isDraftSensitive(value: unknown): boolean {
  if (typeof value === "string") return value === REDACTED;
  if (Array.isArray(value)) return value.some(isDraftSensitive);
  const object = asRecord(value);
  if (!object) return false;
  return Object.entries(object).some(([key, item]) => {
    const lower = key.toLowerCase();
    return isSensitiveName(normalizeKey(key))
      || ((lower === "protected" || lower === "sensitive" || lower === "secure") && item === true)
      || (lower === "inputprotection" && typeof item === "string" && item.toLowerCase() === "protected")
      || isDraftSensitive(item);
  });
}

function selectorText(value: unknown): string {
  if (typeof value === "string") return ` ${value.toLowerCase()}`;
  const values = Array.isArray(value) ? value : Object.values(asRecord(value) ?? {});
  return values.map(selectorText).join("");
}

function hasSensitiveSelector(selector: Record<string, unknown>) {
  const values = selectorText(selector);
  return SENSITIVE_SELECTOR_MARKERS.some(marker => values.includes(marker));
}

const hasLaunchTarget = (params: Record<string, unknown>) =>
  Boolean(text(params.appId) || text(params.app));

function isReplayableCall(call: AgentCall) {
  if (call.status !== "done") return false;
  const method = text(call.method);
  if (!REPLAYABLE_METHODS.has(method)) return false;
  const params = call.params === undefined ? {} : asRecord(call.params);
  if (!params || isDraftSensitive(params)) return false;
  if (method.startsWith("web.")) return true;
  if (method === "app.launch" || method === "app.stop") return hasLaunchTarget(params);
  const action = typeof params.action === "string" ? params.action : "";
  if (!action.trim()) return false;
  const selector = asRecord(params.selector);
  const hasSelector = Boolean(selector && Object.keys(selector).length > 0);
  if (SELECTOR_ACTIONS.has(action)) return hasSelector;
  if (action === "type") {
    return Boolean(
      selector && Object.keys(selector).length > 0
      && !hasSensitiveSelector(selector)
      && typeof params.text === "string",
    );
  }
  if (action === "key") return typeof params.key === "string" && params.key !== "";
  if (action === "back" || action === "home") return true;
  return LAUNCH_ACTIONS.has(action) && hasLaunchTarget(params);
}

function splitCellId(value: unknown) {
  const raw = text(value).replace(/\\/g, "/").replace(/\/$/, "");
  const index = raw.lastIndexOf("/");
  return index > 0 && index < raw.length - 1
    ? { caseId: raw.slice(0, index), deviceId: raw.slice(index + 1) }
    : {};
}

const runCellTarget = (value: unknown) =>
  typeof value === "string"
    ? splitCellId(value)
    : {
      caseId: field(value, "caseId") || undefined,
      deviceId: field(value, "deviceId") || undefined,
    };

function runTargetFromCell(value: unknown, runId = field(value, "runId")): RunTarget | undefined {
  return runId
    ? {
      runId,
      caseId: field(value, "caseId") || undefined,
      deviceId: field(value, "deviceId") || undefined,
      attempt: positiveIndex(asRecord(value)?.attempt),
      step: positiveIndex(asRecord(value)?.failedStep),
    }
    : undefined;
}

function casePath(value: unknown) {
  return text(value).replace(/\\/g, "/").replace(/^\.\//, "");
}

function caseIdForEntry(value: unknown) {
  const path = casePath(field(value, "path"));
  if (!path) return "";
  const testId = field(value, "testId");
  return testId ? `${path}#${testId}` : path;
}

function uniqueCaseId(lookup: Map<string, CaseFileLookup>, rawPath: unknown) {
  const info = lookup.get(casePath(rawPath));
  return info?.records.size === 1 ? [...info.records.keys()][0] : "";
}

function resolveRunCaseSelection(lookup: Map<string, CaseFileLookup>, raw: unknown) {
  const value = text(raw);
  if (!value) return "";
  const separator = value.indexOf("#");
  if (separator < 0) return uniqueCaseId(lookup, value);
  const path = casePath(value.slice(0, separator));
  const selector = value.slice(separator + 1);
  if (!path || !selector) return "";
  const info = lookup.get(path);
  if (!info) return "";
  const records = [...info.records.values()];
  const byTestId = records.filter(record => record.testId === selector);
  if (byTestId.length === 1) return byTestId[0].caseId;
  const byTitle = records.filter(record => record.title === selector);
  return byTitle.length === 1 ? byTitle[0].caseId : "";
}

function focusRunCell(cells: unknown[]) {
  const rows = cells
    .map(asRecord)
    .filter((cell): cell is Record<string, unknown> => Boolean(cell));
  if (rows.length === 1) return rows[0];
  const attention = rows.filter(cell =>
    ATTENTION_RUN_STATUSES.has(field(cell, "status")) || cell.evidenceIncomplete === true
  );
  return attention.length === 1 ? attention[0] : undefined;
}

function taskRunIds(value: unknown, method: string) {
  if (method === "task.start") return textList(asRecord(value)?.runIds);
  const tasks = method === "task.get" ? [asRecord(value)] : list(value).map(asRecord);
  const runIds: string[] = [];
  for (const task of tasks) {
    for (const runId of textList(task?.runs).reverse()) {
      if (!runIds.includes(runId)) runIds.push(runId);
    }
  }
  return runIds;
}

const catalogEntryKinds = (value: unknown) =>
  list(value).flatMap(row => {
    const record = asRecord(row);
    return [field(record?.entry, "kind"), field(record, "kind")].filter(Boolean);
  });

function catalogTab(
  method: string,
  params: Record<string, unknown>,
  rawResult: unknown,
): ExtensionTab {
  if (
    method === "catalog.sources"
    || method.startsWith("catalog.source.")
    || method.startsWith("catalog.caseSource.")
  ) return "sources";
  const result = asRecord(rawResult);
  const rows = list(rawResult);
  const kinds = new Set(
    [
      params.kind,
      result?.kind,
      ...catalogEntryKinds(rows),
      ...catalogEntryKinds(params.items),
      ...catalogEntryKinds(result?.items),
      ...catalogEntryKinds(asRecord(params.plan)?.items),
      ...catalogEntryKinds(asRecord(result?.plan)?.items),
    ].map(text).filter(kind => CATALOG_TABS[kind]),
  );
  return kinds.size === 1 ? CATALOG_TABS[[...kinds][0]] : "sources";
}

function collectSessionLookups(
  calls: AgentCall[],
  workspace: string,
  currentWorkspaceName: string,
  devices: ReadonlyArray<{ deviceId: string; name: string }>,
) {
  const deviceNames = new Map<string, string>();
  for (const device of devices) {
    const name = device.name.trim();
    if (device.deviceId && name) deviceNames.set(device.deviceId, name);
  }
  const workspaceNames = new Map<string, string>();
  if (workspace && currentWorkspaceName) workspaceNames.set(workspace, currentWorkspaceName);
  const pluginNames = new Map<string, string>();
  const pluginPages = new Set<string>();
  const casesByPath = new Map<string, CaseFileLookup>();

  for (const call of calls) {
    const method = text(call.method);
    if (method === "device.list") {
      for (const item of list(asRecord(call.result)?.devices)) {
        const id = field(item, "deviceId");
        const name = firstText(field(item, "name"), field(item, "alias"));
        if (id && name) deviceNames.set(id, name);
      }
    } else if (method === "device.rename") {
      const id = field(call.result, "deviceId");
      const name = firstText(field(call.result, "name"), field(call.result, "alias"));
      if (id && name) deviceNames.set(id, name);
    } else if (method.startsWith("workspace.")) {
      const items = Array.isArray(call.result) ? call.result : [call.result];
      for (const item of items) {
        const id = field(item, "workspaceId");
        const name = field(item, "name");
        if (id && name) workspaceNames.set(id, name);
      }
    } else if (
      method === "plugin.list"
      || method === "plugin.install"
      || method === "plugin.enable"
    ) {
      const items = method === "plugin.list" ? list(call.result) : [call.result];
      for (const item of items) {
        const id = field(item, "id");
        const name = field(item, "name");
        if (id && name) pluginNames.set(id, name);
        for (const action of list(asRecord(item)?.actions)) {
          const actionId = field(action, "id");
          const placements = list(asRecord(asRecord(action)?.ui)?.placements).map(text);
          if (id && actionId && placements.includes("page")) {
            pluginPages.add(`${id}/${actionId}`);
          }
        }
      }
    } else if (method === "case.list") {
      for (const row of list(call.result)) {
        const owner = field(row, "workspaceId");
        if (owner && workspace && owner !== workspace) continue;
        const path = casePath(field(row, "path"));
        if (!path) continue;
        let info = casesByPath.get(path);
        if (!info) {
          info = { packageId: "", records: new Map() };
          casesByPath.set(path, info);
        }
        const packageId = field(row, "packageId");
        if (packageId) info.packageId = packageId;
        const testId = field(row, "testId");
        const caseId = testId ? `${path}#${testId}` : path;
        const title = field(row, "title") || info.records.get(caseId)?.title || "";
        info.records.set(caseId, { caseId, testId, title });
      }
    }
  }

  return { deviceNames, workspaceNames, pluginNames, pluginPages, casesByPath };
}

function buildSessionActions(
  calls: AgentCall[],
  workspace: string,
  currentWorkspaceName: string,
  devices: ReadonlyArray<{ deviceId: string; name: string }>,
): SessionAction[] {
  const links = new Map<string, SessionAction>();
  const { deviceNames, workspaceNames, pluginNames, pluginPages, casesByPath } =
    collectSessionLookups(calls, workspace, currentWorkspaceName, devices);
  const scope = (extra: NavigateParams = {}, targetWorkspace = workspace): NavigateParams => ({
    ...(targetWorkspace ? { workspaceId: targetWorkspace } : {}),
    ...extra,
  });
  const add = (
    key: string,
    rank: number,
    page: Page,
    params: NavigateParams,
    label: string,
    title: string,
    icon: LucideIcon,
  ) => {
    const existing = links.get(key);
    if (!existing || rank > existing.rank) {
      links.set(key, { key, rank, page, params, label, title, icon });
    }
  };
  const deviceName = (deviceId: string) =>
    deviceNames.get(deviceId) || deviceId;

  const addDevice = (deviceId = "") => {
    if (!deviceId) return add("device", 1, "devices", scope(), "设备", "打开设备", Smartphone);
    const name = deviceName(deviceId);
    add(`device:${deviceId}`, 2, "devices", scope({ deviceId }),
      `设备 · ${name}`, `打开设备：${name}（${deviceId}）`, Smartphone);
  };
  const addRuns = () => add("runs", 1, "runs", scope(), "运行", "打开运行", Play);
  const addRun = (target: RunTarget) => {
    if (!target.runId) return;
    const rank = 1 + [target.deviceId, target.caseId, target.attempt, target.step]
      .filter(Boolean).length;
    add(`run:${target.runId}`, rank, "runs", scope({ ...target }),
      `运行 · ${target.runId}`,
      `打开运行：${target.runId}${target.step ? ` · 步骤 ${target.step}` : ""}`, Play);
  };
  const addNetwork = (deviceId = "") => {
    if (!deviceId) return add("network", 1, "network", scope(), "抓包", "打开抓包与 Mock", RadioTower);
    const name = deviceName(deviceId);
    add(`network:${deviceId}`, 2, "network", scope({ deviceId }),
      `抓包 · ${name}`, `打开抓包：${name}（${deviceId}）`, RadioTower);
  };
  const addSettings = (
    tab: SettingsTab,
    icon: LucideIcon,
    label: string,
    title = `打开设置 · ${label}`,
    targetWorkspace = "",
  ) => {
    const target = targetWorkspace || workspace;
    add(`settings:${tab}:${target}`, targetWorkspace ? 2 : 1, "settings",
      scope({ settingsTab: tab }, target),
      label, title, icon);
  };
  const addWorkspace = (targetId = "", targetName = "") => {
    const id = targetId || workspace;
    const name = targetName || workspaceNames.get(id) || "";
    const display = name || id;
    const detail = display === id ? id : `${display}（${id}）`;
    addSettings("workspace", FolderKanban,
      display ? `工作区 · ${display}` : "工作区",
      id ? `打开设置 · 工作区：${detail}` : "打开设置 · 工作区",
      targetId);
  };
  const addCases = (packageId = "") => {
    const key = packageId ? `cases:${packageId}` : "cases";
    add(
      key,
      packageId ? 2 : 1,
      "cases",
      scope({
        casesTab: "mine",
        ...(packageId ? { casePackage: packageId } : {}),
      }),
      packageId ? `用例 · ${packageId}` : "用例",
      packageId ? `打开用例包：${packageId}` : "打开用例",
      FileText,
    );
  };
  const addCaseForPath = (path: string) =>
    addCases(casesByPath.get(path)?.packageId ?? "");
  const addExtension = (tab: ExtensionTab, detail = "", pluginPage = "") => {
    const label = EXTENSION_TABS[tab];
    const key = pluginPage ? `extension:${tab}:${pluginPage}` : `extension:${tab}`;
    const rank = pluginPage ? 3 : detail ? 2 : 1;
    add(key, rank, "extensions",
      scope({ extensionTab: tab, ...(pluginPage ? { pluginPage } : {}) }),
      detail ? `${label} · ${detail}` : label,
      pluginPage
        ? `打开插件页面：${detail || pluginPage}`
        : detail ? `打开扩展 · ${label}：${detail}` : `打开扩展 · ${label}`,
      Layers3);
  };

  for (let index = calls.length - 1; index >= 0; index--) {
    const call = calls[index];
    const method = text(call.method);
    if (!method) continue;
    const params = asRecord(call.params) ?? {};
    const result = asRecord(call.result);

    if (
      method.startsWith("device.")
      || method.startsWith("app.")
      || method.startsWith("web.")
    ) {
      if (method === "device.list") {
        const items = list(result?.devices);
        addDevice(items.length === 1 ? field(items[0], "deviceId") : "");
      } else {
        const deviceId = firstText(field(params, "deviceId"), field(result, "deviceId"));
        if (method === "device.observe" && field(result, "runId")) {
          const caseId = field(result, "caseId")
            || uniqueCaseId(casesByPath, field(result, "casePath"));
          addRun({
            runId: field(result, "runId"),
            caseId: caseId || undefined,
            deviceId: deviceId || undefined,
          });
        }
        addDevice(deviceId);
      }
    } else if (method.startsWith("case.")) {
      const path = casePath(firstText(field(params, "path"), field(result, "path")));
      if (method === "case.list") {
        const items = list(call.result);
        const single = items.length === 1 ? asRecord(items[0]) : undefined;
        if (single) {
          addCaseForPath(casePath(field(single, "path")));
          const lastRunId = field(single, "lastRunId");
          if (lastRunId) {
            addRun({ runId: lastRunId, caseId: caseIdForEntry(single) || undefined });
          }
        } else {
          addCases();
        }
      } else if (method === "case.qualify") {
        const runId = firstText(field(result, "runId"), field(params, "runId"));
        const caseId = uniqueCaseId(casesByPath, path);
        const deviceIds = textList(params.deviceIds);
        if (runId) {
          addRun({
            runId,
            caseId: caseId || undefined,
            deviceId: caseId && deviceIds.length === 1 ? deviceIds[0] : undefined,
          });
        } else {
          addRuns();
        }
        addCaseForPath(path);
      } else if (method === "case.baseline") {
        addRun({
          runId: field(params, "runId"),
          ...splitCellId(field(params, "cellId")),
          attempt: positiveIndex(params.attempt),
          step: positiveIndex(params.step),
        });
        addCaseForPath(path);
      } else if (method === "case.record.start") {
        addDevice(field(params, "deviceId"));
        if (path) addCaseForPath(path);
        else addCases();
      } else if (method === "case.delete") {
        addCases();
      } else if (path) addCaseForPath(path);
      else addCases();
    } else if (method.startsWith("run.")) {
      if (method === "run.manage") addSettings("storage", HardDrive, "存储");
      else if (method === "run.list") {
        const items = list(call.result);
        if (items.length === 1) addRun({ runId: field(items[0], "runId") });
        else addRuns();
      } else if (method === "run.start") {
        const runId = field(result, "runId");
        if (!runId) addRuns();
        else {
          const cases = textList(params.cases);
          const deviceIds = textList(params.deviceIds);
          const caseId = cases.length === 1
            ? resolveRunCaseSelection(casesByPath, cases[0])
            : "";
          addRun({
            runId,
            caseId: caseId || undefined,
            deviceId: caseId && deviceIds.length === 1 ? deviceIds[0] : undefined,
          });
        }
      } else if (method === "run.rerun") {
        const runId = field(result, "runId");
        if (!runId) addRuns();
        else {
          const cells = list(params.cells);
          addRun({
            runId,
            ...(cells.length === 1 ? runCellTarget(cells[0]) : {}),
          });
        }
      } else if (method === "run.get") {
        const run = asRecord(result?.run);
        const runId = firstText(
          field(run, "runId"),
          field(result, "runId"),
          field(params, "runId"),
        );
        const cells = list(result?.matrix).length
          ? list(result?.matrix)
          : list(asRecord(result?.result)?.cells);
        const cell = focusRunCell(cells);
        if (runId) addRun(runTargetFromCell(cell, runId) ?? { runId });
        else addRuns();
      } else if (method === "run.triage") {
        const cellId = firstText(field(params, "cellId"), field(result?.evidence, "cell"));
        const runId = firstText(field(params, "runId"), field(result, "runId"));
        if (runId) {
          addRun({
            runId,
            ...splitCellId(cellId),
            attempt: positiveIndex(params.attempt) ?? positiveIndex(result?.attempt),
            step: positiveIndex(result?.failedStep),
          });
        } else addRuns();
      } else if (method === "run.export") {
        const cells = list(params.cells);
        addRun({
          runId: field(params, "runId"),
          ...(cells.length === 1 ? runCellTarget(cells[0]) : {}),
        });
      } else {
        const runId = firstText(field(result, "runId"), field(params, "runId"), field(result?.run, "runId"));
        if (runId) addRun({ runId });
        else addRuns();
      }
    } else if (method === "task.start" || method === "task.get" || method === "task.list") {
      const runIds = taskRunIds(call.result, method).slice(0, 2);
      if (runIds.length) for (const runId of runIds) addRun({ runId });
      else addRuns();
    } else if (method.startsWith("capture.") || method.startsWith("mock.")) {
      const flows = method === "capture.flows" ? list(call.result) : [];
      const singleFlow = flows.length === 1 ? asRecord(flows[0]) : undefined;
      const runCell = method === "capture.flow" || method === "mock.fromFlow"
        ? params.runCell
        : singleFlow?.runCell;
      const target = runTargetFromCell(runCell);
      if (target) addRun(target);
      let deviceId = firstText(
        field(params, "deviceId"),
        target?.deviceId,
        field(runCell, "deviceId"),
        field(result, "deviceId"),
      );
      if (!deviceId && method === "capture.flows") {
        const ids = list(call.result).map(item => field(item, "deviceId"));
        if (ids.length && ids.every(id => id && id === ids[0])) deviceId = ids[0];
      }
      addNetwork(deviceId);
    } else if (method.startsWith("env.")) {
      if (method === "env.hosts") addWorkspace();
      else if (method.startsWith("env.vars.")) addSettings("env", KeyRound, "环境变量");
      else addNetwork();
    } else if (method.startsWith("context.")) addExtension("resources");
    else if (method.startsWith("catalog.")) {
      addExtension(catalogTab(method, params, call.result));
    } else if (method.startsWith("plugin.")) {
      if (method === "plugin.invoke" && field(params, "deviceId")) addDevice(field(params, "deviceId"));
      let pluginId = field(params, "pluginId");
      if (method === "plugin.install" || method === "plugin.enable") {
        pluginId = firstText(field(result, "id"), pluginId);
      } else if (method === "plugin.list") {
        const items = list(call.result);
        if (items.length === 1) pluginId = field(items[0], "id");
      }
      const pluginName = pluginId ? pluginNames.get(pluginId) || "" : "";
      const detail = pluginId
        ? pluginName ? `${pluginName}（${pluginId}）` : pluginId
        : "";
      const actionId = method === "plugin.invoke" ? field(params, "action") : "";
      const pluginPage = pluginId && actionId && pluginPages.has(`${pluginId}/${actionId}`)
        ? `${pluginId}/${actionId}`
        : "";
      addExtension("plugins", detail, pluginPage);
    } else if (method.startsWith("model.")) addSettings("model", Cpu, "模型设置", "打开设置 · AI 模型");
    else if (method === "engine.storageStatus" || method === "engine.storageSet" || method === "engine.storageCleanup") {
      addSettings("storage", HardDrive, "存储");
    } else if (method.startsWith("engine.") || method.startsWith("service.")) addSettings("about", Info, "关于与更新");
    else if (method.startsWith("workspace.")) {
      if (method === "workspace.list") {
        const items = list(call.result);
        if (items.length === 1) addWorkspace(field(items[0], "workspaceId"), field(items[0], "name"));
        else addWorkspace();
      } else if (method === "workspace.remove") addWorkspace();
      else {
        const targetId = firstText(
          field(result, "workspaceId"),
          field(params, "workspaceId"),
          workspace,
        );
        addWorkspace(
          targetId && targetId !== workspace ? targetId : "",
          firstText(field(result, "name"), workspaceNames.get(targetId) || ""),
        );
      }
    }
  }

  const keys = [...links.keys()];
  if (keys.some(key => key.startsWith("device:"))) links.delete("device");
  if (keys.some(key => key.startsWith("run:"))) links.delete("runs");
  if (keys.some(key => key.startsWith("network:"))) links.delete("network");
  if (keys.some(key => key.startsWith("cases:"))) links.delete("cases");
  if (keys.some(key => key.startsWith("extension:plugins:"))) links.delete("extension:plugins");
  return [...links.values()].slice(0, MAX_SESSION_LINKS);
}

export function SessionActions({
  workspace,
  calls = NO_CALLS,
  onReview,
}: {
  workspace: string;
  calls?: AgentCall[];
  onReview: () => void;
}) {
  const { navigate, workspaceInfo, workspaces, devices } = useStudio();
  const currentWorkspaceName =
    workspaces.find(item => item.workspaceId === workspace)?.name.trim()
    || (workspaceInfo?.workspaceId === workspace ? workspaceInfo.name.trim() : "");
  const actions = useMemo(
    () => buildSessionActions(calls, workspace, currentWorkspaceName, devices),
    [calls, currentWorkspaceName, workspace, devices],
  );
  const canReview = useMemo(() => calls.some(isReplayableCall), [calls]);
  if (!actions.length && !canReview) return null;

  return (
    <div
      className={`home-session-actions${actions.length ? "" : " home-session-actions--solo"}`}
      role="group"
      aria-label="会话快捷操作"
    >
      {actions.length > 0 && (
        <div className="home-session-routes" role="group" aria-label="相关位置">
          {actions.map((action) => {
            const Icon = action.icon;
            return (
              <button
                key={action.key}
                type="button"
                className="home-session-action home-session-route"
                title={action.title}
                onClick={() => navigate(action.page, action.params)}
              >
                <Icon size={13} strokeWidth={1.75} aria-hidden="true" />
                <span className="home-session-action-label">{action.label}</span>
              </button>
            );
          })}
        </div>
      )}
      {canReview && (
        <div className="home-session-callbacks" role="group" aria-label="会话操作">
          <button
            type="button"
            className="home-session-action home-session-action--review"
            onClick={onReview}
          >
            <FileCheck2 size={13} strokeWidth={1.75} aria-hidden="true" />
            <span className="home-session-action-label">审阅用例</span>
          </button>
        </div>
      )}
    </div>
  );
}
