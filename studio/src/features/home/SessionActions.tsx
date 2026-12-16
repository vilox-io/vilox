import { useMemo } from "react";
import {
  Cpu,
  FileCheck2,
  FileText,
  FolderKanban,
  HardDrive,
  Info,
  KeyRound,
  Layers3,
  MessageSquare,
  Play,
  RadioTower,
  Smartphone,
  type LucideIcon,
} from "lucide-react";
import type { ExtensionTab, NavigateParams, Page } from "../../navigation";
import { useStudio } from "../../StudioContext";
import "./session-actions.css";

interface AgentCall {
  method?: unknown;
  params?: unknown;
  result?: unknown;
}

interface SessionAction {
  key: string;
  label: string;
  title: string;
  page: Page;
  params: NavigateParams;
  icon: LucideIcon;
}

const MAX_SESSION_LINKS = 6;
const NO_CALLS: AgentCall[] = [];
const EXTENSION_LABELS: Record<ExtensionTab, string> = {
  plugins: "插件",
  resources: "资源",
  cases: "用例包",
  sources: "来源",
};
const CATALOG_KIND_TABS: Record<string, ExtensionTab> = {
  plugin: "plugins",
  resource: "resources",
  case: "cases",
};

function asRecord(value: unknown) {
  if (!value || typeof value !== "object" || Array.isArray(value))
    return undefined;
  return value as Record<string, unknown>;
}

function text(value: unknown) {
  return typeof value === "string" ? value.trim() : "";
}

function directField(value: unknown, field: string) {
  return text(asRecord(value)?.[field]);
}

function shortId(value: string) {
  const parts = value.split(/[/:_-]+/).filter(Boolean);
  const tail = parts.at(-1) ?? value;
  return tail.length > 10 ? tail.slice(-10) : tail;
}

function collectFieldValues(
  value: unknown,
  field: string,
  output: Set<string>,
  depth = 0,
) {
  if (!value || depth > 4) return;
  if (Array.isArray(value)) {
    for (const item of value.slice(0, 24)) {
      collectFieldValues(item, field, output, depth + 1);
    }
    return;
  }
  const object = asRecord(value);
  if (!object) return;
  const direct = object[field];
  if (typeof direct === "string" && direct.trim()) {
    output.add(direct.trim());
  } else if (Array.isArray(direct)) {
    for (const item of direct.slice(0, 24)) {
      if (typeof item === "string" && item.trim()) output.add(item.trim());
    }
  }
  for (const [key, child] of Object.entries(object)) {
    if (key === field || key === "screenshot" || key === "tree") continue;
    if (child && typeof child === "object") {
      collectFieldValues(child, field, output, depth + 1);
    }
  }
}

function fieldValues(item: AgentCall, field: string) {
  const values = new Set<string>();
  collectFieldValues(item.result, field, values);
  collectFieldValues(item.params, field, values);
  return [...values];
}

function collectNamedObjects(
  value: unknown,
  idField: string,
  nameField: string,
  names: Map<string, string>,
  depth = 0,
  overwrite = true,
) {
  if (!value || depth > 4) return;
  if (Array.isArray(value)) {
    for (const item of value.slice(0, 24)) {
      collectNamedObjects(
        item,
        idField,
        nameField,
        names,
        depth + 1,
        overwrite,
      );
    }
    return;
  }
  const object = asRecord(value);
  if (!object) return;
  const id = text(object[idField]);
  const name = text(object[nameField]);
  if (id && name && (overwrite || !names.has(id))) names.set(id, name);
  for (const [key, child] of Object.entries(object)) {
    if (key === "screenshot" || key === "tree") continue;
    if (child && typeof child === "object") {
      collectNamedObjects(
        child,
        idField,
        nameField,
        names,
        depth + 1,
        overwrite,
      );
    }
  }
}

function routeKey(page: Page, params: NavigateParams) {
  return JSON.stringify([
    page,
    params.workspaceId ?? "",
    params.deviceId ?? "",
    params.runId ?? "",
    params.settingsTab ?? "",
    params.extensionTab ?? "",
    params.casesTab ?? "",
    params.casePackage ?? "",
  ]);
}

function networkDeviceId(item: AgentCall) {
  const params = new Set<string>();
  collectFieldValues(item.params, "deviceId", params);
  if (params.size === 1) return [...params][0];
  const result = new Set<string>();
  collectFieldValues(item.result, "deviceId", result);
  if (result.size === 1) return [...result][0];
  return "";
}

function catalogTab(item: AgentCall, method: string): ExtensionTab {
  if (
    method === "catalog.sources" ||
    method.startsWith("catalog.source.") ||
    method.startsWith("catalog.caseSource.")
  ) {
    return "sources";
  }
  const kinds = new Set<string>();
  collectFieldValues(item.result, "kind", kinds);
  collectFieldValues(item.params, "kind", kinds);
  const tabs = new Set<ExtensionTab>();
  for (const kind of kinds) {
    const tab = CATALOG_KIND_TABS[kind];
    if (tab) tabs.add(tab);
  }
  return tabs.size === 1 ? [...tabs][0] : "sources";
}

function buildSessionActions(
  calls: AgentCall[],
  workspace: string,
  currentWorkspaceName: string,
  devices: ReadonlyArray<{ deviceId: string; name: string }>,
): SessionAction[] {
  const deviceNames = new Map(devices.map(d => [d.deviceId, d.name]));
  const pluginNames = new Map<string, string>();
  const workspaceNames = new Map<string, string>();
  for (const item of calls) {
    const method = text(item.method);
    collectNamedObjects(item.result, "deviceId", "name", deviceNames);
    collectNamedObjects(
      item.result,
      "deviceId",
      "alias",
      deviceNames,
      0,
      false,
    );
    if (method.startsWith("plugin.")) {
      collectNamedObjects(item.result, "id", "name", pluginNames);
    }
    if (method.startsWith("workspace.")) {
      collectNamedObjects(item.result, "workspaceId", "name", workspaceNames);
    }
  }

  const actions = new Map<string, SessionAction>();
  const scoped = (extra: NavigateParams = {}): NavigateParams => ({
    ...(workspace ? { workspaceId: workspace } : {}),
    ...extra,
  });

  function add(
    page: Page,
    params: NavigateParams,
    label: string,
    title: string,
    icon: LucideIcon,
  ) {
    const key = routeKey(page, params);
    if (actions.has(key)) return;
    actions.set(key, { key, page, params, label, title, icon });
  }

  function deviceName(deviceId: string) {
    return deviceNames.get(deviceId) || shortId(deviceId);
  }

  function addDevice(deviceId: string) {
    if (!deviceId) {
      add("devices", scoped(), "设备", "打开设备", Smartphone);
      return;
    }
    const name = deviceName(deviceId);
    add(
      "devices",
      scoped({ deviceId }),
      `设备 · ${name}`,
      `打开设备：${name}（${deviceId}）`,
      Smartphone,
    );
  }

  function addRun(runId: string) {
    if (!runId) return;
    add(
      "runs",
      scoped({ runId }),
      `运行 · ${shortId(runId)}`,
      `打开运行：${runId}`,
      Play,
    );
  }

  function addCapture(deviceId: string) {
    if (!deviceId) {
      add("network", scoped(), "抓包", "打开抓包与 Mock", RadioTower);
      return;
    }
    const name = deviceName(deviceId);
    add(
      "network",
      scoped({ deviceId }),
      `抓包 · ${name}`,
      `打开抓包：${name}（${deviceId}）`,
      RadioTower,
    );
  }

  function addCases(path = "") {
    add(
      "cases",
      scoped({ casesTab: "mine" }),
      "用例",
      path ? `打开用例：${path}` : "打开用例",
      FileText,
    );
  }

  function addSettings(
    tab: "model" | "env" | "storage" | "workspace" | "about",
    label: string,
    title: string,
    icon: LucideIcon,
    targetWorkspace = "",
  ) {
    add(
      "settings",
      scoped({
        ...(targetWorkspace ? { workspaceId: targetWorkspace } : {}),
        settingsTab: tab,
      }),
      label,
      title,
      icon,
    );
  }

  function addExtension(
    tab: ExtensionTab,
    label = EXTENSION_LABELS[tab],
    title = "",
  ) {
    add(
      "extensions",
      scoped({ extensionTab: tab }),
      label,
      title || `打开扩展 · ${EXTENSION_LABELS[tab]}`,
      Layers3,
    );
  }

  for (let index = calls.length - 1; index >= 0; index--) {
    const item = calls[index];
    const method = text(item.method);
    if (!method) continue;
    const params = asRecord(item.params);
    const result = asRecord(item.result);

    if (method.startsWith("device.") || method.startsWith("app.")) {
      const generic =
        method === "device.list" ||
        method === "device.discover" ||
        method === "device.groups";
      const deviceId = generic ? "" : (fieldValues(item, "deviceId")[0] ?? "");
      addDevice(deviceId);
      if (method === "device.observe") {
        const runId = fieldValues(item, "runId")[0] ?? "";
        if (runId) addRun(runId);
      }
      continue;
    }

    if (method.startsWith("case.")) {
      if (method === "case.record.start") {
        const deviceId = fieldValues(item, "deviceId")[0] ?? "";
        if (deviceId) addDevice(deviceId);
      }
      if (method === "case.qualify") {
        const runId =
          directField(item.result, "runId") ||
          fieldValues(item, "runId")[0] ||
          "";
        if (runId) addRun(runId);
      }
      addCases(directField(params, "path") || directField(result, "path"));
      continue;
    }

    if (method.startsWith("run.")) {
      if (method === "run.manage") {
        addSettings("storage", "存储", "打开设置 · 存储", HardDrive);
        continue;
      }
      if (method === "run.list") {
        add("runs", scoped(), "运行", "打开运行", Play);
        continue;
      }
      if (method === "run.rerun") {
        const nextRunId = directField(item.result, "runId");
        const runId = nextRunId || fieldValues(item, "runId")[0] || "";
        if (runId) addRun(runId);
        else add("runs", scoped(), "运行", "打开运行", Play);
        continue;
      }
      const runIds = fieldValues(item, "runId").slice(0, 2);
      if (runIds.length) {
        for (const runId of runIds) addRun(runId);
      } else {
        add("runs", scoped(), "运行", "打开运行", Play);
      }
      continue;
    }

    if (method === "task.start") {
      const runIds = fieldValues(item, "runIds").slice(0, 3);
      if (runIds.length) {
        for (const runId of runIds) addRun(runId);
      } else {
        add("runs", scoped(), "运行", "打开运行", Play);
      }
      continue;
    }

    if (method.startsWith("capture.") || method.startsWith("mock.")) {
      addCapture(networkDeviceId(item));
      continue;
    }

    if (method.startsWith("env.")) {
      addSettings("env", "环境变量", "打开设置 · 环境变量与抓包目标", KeyRound);
      continue;
    }

    if (method.startsWith("context.")) {
      addExtension("resources");
      continue;
    }

    if (method.startsWith("catalog.")) {
      addExtension(catalogTab(item, method));
      continue;
    }

    if (method.startsWith("plugin.")) {
      const pluginId =
        fieldValues(item, "pluginId")[0] ||
        directField(item.result, "id") ||
        "";
      const name = pluginId ? pluginNames.get(pluginId) || "" : "";
      const display = name || (pluginId ? shortId(pluginId) : "");
      addExtension(
        "plugins",
        display ? `插件 · ${display}` : "插件",
        pluginId ? `打开扩展 · 插件：${name || pluginId}` : "打开扩展 · 插件",
      );
      if (method === "plugin.invoke") {
        const deviceId = fieldValues(item, "deviceId")[0] ?? "";
        if (deviceId) addDevice(deviceId);
      }
      continue;
    }

    if (method.startsWith("model.")) {
      addSettings("model", "模型设置", "打开设置 · AI 模型", Cpu);
      continue;
    }

    if (
      method === "engine.storageStatus" ||
      method === "engine.storageSet" ||
      method === "engine.storageCleanup"
    ) {
      addSettings("storage", "存储", "打开设置 · 存储", HardDrive);
      continue;
    }

    if (method.startsWith("engine.") || method.startsWith("service.")) {
      addSettings("about", "关于与更新", "打开设置 · 关于与更新", Info);
      continue;
    }

    if (method.startsWith("workspace.")) {
      let targetWorkspace = "";
      if (method === "workspace.create" || method === "workspace.import") {
        targetWorkspace = directField(item.result, "workspaceId");
      } else if (method !== "workspace.remove" && method !== "workspace.list") {
        targetWorkspace =
          directField(params, "workspaceId") ||
          directField(result, "workspaceId");
      }
      const name = targetWorkspace
        ? workspaceNames.get(targetWorkspace) || ""
        : currentWorkspaceName;
      addSettings(
        "workspace",
        name ? `工作区 · ${name}` : "工作区",
        targetWorkspace
          ? `打开设置 · 工作区：${name || targetWorkspace}（${targetWorkspace}）`
          : "打开设置 · 工作区",
        FolderKanban,
        targetWorkspace,
      );
    }
  }

  return [...actions.values()].slice(0, MAX_SESSION_LINKS);
}

export function SessionActions({
  workspace,
  calls = NO_CALLS,
  onFeedback,
  onReview,
}: {
  workspace: string;
  calls?: AgentCall[];
  onFeedback: () => void;
  onReview: () => void;
}) {
  const { navigate, workspaceInfo, devices } = useStudio();
  const currentWorkspaceName =
    workspaceInfo?.workspaceId === workspace ? workspaceInfo.name : "";
  const actions = useMemo(
    () => buildSessionActions(calls, workspace, currentWorkspaceName, devices),
    [calls, currentWorkspaceName, workspace, devices],
  );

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
                <span className="home-session-action-label">
                  {action.label}
                </span>
              </button>
            );
          })}
        </div>
      )}
      <div
        className="home-session-callbacks"
        role="group"
        aria-label="会话操作"
      >
        <button
          type="button"
          className="home-session-action home-session-action--review"
          onClick={onReview}
        >
          <FileCheck2 size={13} strokeWidth={1.75} aria-hidden="true" />
          <span className="home-session-action-label">审阅用例</span>
        </button>
        <button
          type="button"
          className="home-session-action home-session-action--feedback"
          onClick={onFeedback}
        >
          <MessageSquare size={13} strokeWidth={1.75} aria-hidden="true" />
          <span className="home-session-action-label">提需求</span>
        </button>
      </div>
    </div>
  );
}
