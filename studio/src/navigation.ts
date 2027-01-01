import {
  FileText,
  House,
  Layers3,
  Play,
  RadioTower,
  Settings as SettingsIcon,
  Smartphone,
  type LucideIcon,
} from "lucide-react";

export const NAV_GROUP_LABELS = {
  home: "",
  test: "测试",
  debug: "调试",
  capability: "扩展",
  conversation: "",
  footer: "设置",
} as const;

export type PageGroup = keyof typeof NAV_GROUP_LABELS;

export const PAGES = [
  { id: "overview", label: "首页", icon: House, group: "home" },
  { id: "devices", label: "设备", icon: Smartphone, group: "test" },
  { id: "cases", label: "用例", icon: FileText, group: "test" },
  { id: "runs", label: "运行", icon: Play, group: "test" },
  { id: "network", label: "抓包", icon: RadioTower, group: "debug" },
  { id: "extensions", label: "扩展", icon: Layers3, group: "capability" },
  { id: "settings", label: "设置", icon: SettingsIcon, group: "footer" },
] as const satisfies ReadonlyArray<{
  id: string;
  label: string;
  icon: LucideIcon;
  group: PageGroup;
}>;

export type Page = typeof PAGES[number]["id"];

export const PRIMARY_PAGES = PAGES.filter(page => page.group !== "footer");
export const SECONDARY_PAGES = PAGES.filter(page => page.group === "footer");

export const SETTINGS_TABS = {
  general: "通用",
  appearance: "外观",
  model: "AI 模型",
  env: "环境变量",
  storage: "存储",
  workspace: "工作区与应用",
  about: "关于与更新",
} as const;
export type SettingsTab = keyof typeof SETTINGS_TABS;

export const EXTENSION_TABS = {
  plugins: "插件",
  cases: "用例包",
  resources: "资源",
  sources: "来源",
} as const;
export type ExtensionTab = keyof typeof EXTENSION_TABS;

export const CASES_TABS = {
  mine: "我的用例",
  discover: "发现",
} as const;
export type CasesTab = keyof typeof CASES_TABS;

export interface RouteTarget {
  page: Page;
  workspaceId: string;
  deviceId: string;
  runId: string;
  caseId?: string;
  attempt?: number;
  step?: number;
  settingsTab?: SettingsTab;
  casesTab?: CasesTab;
  casePackage?: string;
  casePath?: string;
  caseTestId?: string;
  extensionTab?: ExtensionTab;
  pluginPage?: string;
}

function isPage(value: string): value is Page {
  return PAGES.some(page => page.id === value);
}

function parsePositiveIndex(value: string | null) {
  if (!value || !/^\d+$/.test(value)) return undefined;
  const parsed = Number(value);
  return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : undefined;
}

function positiveIndex(value?: number) {
  return value !== undefined && Number.isSafeInteger(value) && value > 0 ? value : undefined;
}

function setRunQuery(
  query: URLSearchParams,
  target: Pick<NavigateParams, "runId" | "caseId" | "attempt" | "step">,
) {
  if (target.runId) query.set("runId", target.runId);
  if (target.caseId) query.set("caseId", target.caseId);
  const attempt = positiveIndex(target.attempt);
  if (attempt !== undefined) query.set("attempt", String(attempt));
  const step = positiveIndex(target.step);
  if (step !== undefined) query.set("step", String(step));
}

export function routeTarget(hash: string): RouteTarget {
  const [path, search = ""] = hash.replace(/^#\/?/, "").split("?", 2);
  const page = isPage(path) ? path : "overview";
  const query = new URLSearchParams(search);
  const tab = query.get("tab");
  return {
    page,
    workspaceId: query.get("workspaceId") ?? "",
    deviceId: query.get("deviceId") ?? "",
    runId: query.get("runId") ?? "",
    caseId: query.get("caseId") || undefined,
    attempt: parsePositiveIndex(query.get("attempt")),
    step: parsePositiveIndex(query.get("step")),
    settingsTab: page === "settings" && tab && Object.hasOwn(SETTINGS_TABS, tab)
      ? tab as SettingsTab
      : undefined,
    pluginPage: page === "extensions" ? query.get("pluginPage") ?? undefined : undefined,
    extensionTab: page === "extensions" && tab && Object.hasOwn(EXTENSION_TABS, tab)
      ? tab as ExtensionTab
      : undefined,
    casePath: page === "cases" ? query.get("casePath") ?? undefined : undefined,
    caseTestId: page === "cases" ? query.get("caseTestId") ?? undefined : undefined,
    casePackage: page === "cases" ? query.get("package") ?? undefined : undefined,
    casesTab: page === "cases" && tab && Object.hasOwn(CASES_TABS, tab)
      ? tab as CasesTab
      : undefined,
  };
}

export interface NavigateParams {
  workspaceId?: string;
  deviceId?: string;
  runId?: string;
  caseId?: string;
  attempt?: number;
  step?: number;
  settingsTab?: SettingsTab;
  casesTab?: CasesTab;
  casePackage?: string;
  casePath?: string;
  caseTestId?: string;
  extensionTab?: ExtensionTab;
  pluginPage?: string;
}

export function routeHash(page: Page, params: NavigateParams = {}) {
  const query = new URLSearchParams();
  if (params.workspaceId) query.set("workspaceId", params.workspaceId);
  if (params.deviceId) query.set("deviceId", params.deviceId);
  setRunQuery(query, params);
  if (params.settingsTab) query.set("tab", params.settingsTab);
  if (page === "extensions" && params.pluginPage) query.set("pluginPage", params.pluginPage);
  if (params.extensionTab) query.set("tab", params.extensionTab);
  if (page === "cases" && params.casePath) {
    query.set("casePath", params.casePath);
    if (params.caseTestId) query.set("caseTestId", params.caseTestId);
  } else if (params.casePackage) query.set("package", params.casePackage);
  if (params.casesTab) query.set("tab", params.casesTab);
  return "#/" + page + (query.size ? "?" + query : "");
}

export function workspaceHash(hash: string, workspaceId: string) {
  const target = routeTarget(hash);
  const sameWorkspace = target.workspaceId === workspaceId;
  return routeHash(target.page, {
    workspaceId,
    deviceId: target.deviceId,
    settingsTab: target.settingsTab,
    extensionTab: target.extensionTab,
    casesTab: target.casesTab,
    ...(!target.workspaceId || sameWorkspace ? {
      runId: target.runId, caseId: target.caseId, step: target.step, attempt: target.attempt,
    } : {}),
    ...(sameWorkspace ? {
      pluginPage: target.pluginPage, casePackage: target.casePackage,
      casePath: target.casePath, caseTestId: target.caseTestId,
    } : {}),
  });
}

export function createNavigation(browser: Pick<Window, "location" | "history" | "addEventListener" | "removeEventListener">) {
  const listeners = new Set<() => void>();
  const read = () => routeTarget(browser.location.hash).page;
  const changed = () => {
    for (const listener of listeners) listener();
  };
  const write = (hash: string, mode: "push" | "replace") => {
    if (browser.location.hash === hash) return;
    const url = browser.location.pathname + browser.location.search + hash;
    if (mode === "replace") browser.history.replaceState(null, "", url);
    else browser.history.pushState(null, "", url);
    changed();
  };
  return {
    read,
    target: () => routeTarget(browser.location.hash),
    navigate(page: Page, params: NavigateParams = {}, mode: "push" | "replace" = "push") {
      const hash = routeHash(page, params);
      if (browser.location.hash === hash) changed();
      else write(hash, mode);
    },
    selectWorkspace(workspaceId: string) {
      write(workspaceHash(browser.location.hash, workspaceId), "push");
    },
    syncWorkspace(workspaceId: string) {
      write(workspaceHash(browser.location.hash, workspaceId), "replace");
    },
    subscribe(listener: () => void) {
      if (listeners.size === 0) {
        browser.addEventListener("hashchange", changed);
        browser.addEventListener("popstate", changed);
      }
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          browser.removeEventListener("hashchange", changed);
          browser.removeEventListener("popstate", changed);
        }
      };
    },
  };
}
