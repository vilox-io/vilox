import {
  FileText,
  House,
  Play,
  Plug,
  RadioTower,
  Settings as SettingsIcon,
  Smartphone,
  Store,
  type LucideIcon,
} from "lucide-react";

export const NAV_GROUP_LABELS = {
  home: "",
  test: "测试",
  debug: "调试",
  footer: "设置与插件",
} as const;

export type PageGroup = keyof typeof NAV_GROUP_LABELS;

export const PAGES = [
  { id: "overview", label: "首页", icon: House, group: "home" },
  { id: "devices", label: "设备", icon: Smartphone, group: "test" },
  { id: "cases", label: "用例", icon: FileText, group: "test" },
  { id: "runs", label: "运行", icon: Play, group: "test" },
  { id: "market", label: "市场", icon: Store, group: "test" },
  { id: "network", label: "抓包", icon: RadioTower, group: "debug" },
  { id: "plugins", label: "插件", icon: Plug, group: "footer" },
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
  workspace: "工作区",
  about: "关于与更新",
} as const;
export type SettingsTab = keyof typeof SETTINGS_TABS;

export const MARKET_TABS = {
  plugins: "插件",
  resources: "资源库",
  cases: "用例中心",
  publishes: "我的发布",
  updates: "可更新",
} as const;
export type MarketTab = keyof typeof MARKET_TABS;

export interface RouteTarget {
  page: Page;
  workspaceId: string;
  deviceId: string;
  runId: string;
  settingsTab?: SettingsTab;
  marketTab?: MarketTab;
}

function isPage(value: string): value is Page {
  return PAGES.some(page => page.id === value);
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
    settingsTab: page === "settings" && tab && Object.hasOwn(SETTINGS_TABS, tab)
      ? tab as SettingsTab
      : undefined,
    marketTab: page === "market" && tab && Object.hasOwn(MARKET_TABS, tab)
      ? tab as MarketTab
      : page === "market" ? "plugins" : undefined,
  };
}

export interface NavigateParams {
  deviceId?: string;
  runId?: string;
  settingsTab?: SettingsTab;
  marketTab?: MarketTab;
}

export function createNavigation(browser: Pick<Window, "location" | "history" | "addEventListener" | "removeEventListener">) {
  const listeners = new Set<() => void>();
  const read = () => routeTarget(browser.location.hash).page;
  const changed = () => {
    for (const listener of listeners) listener();
  };
  return {
    read,
    target: () => routeTarget(browser.location.hash),
    navigate(page: Page, params: NavigateParams = {}) {
      const query = new URLSearchParams();
      if (params.deviceId) query.set("deviceId", params.deviceId);
      if (params.runId) query.set("runId", params.runId);
      if (params.settingsTab) query.set("tab", params.settingsTab);
      if (params.marketTab) query.set("tab", params.marketTab);
      const hash = "#/" + page + (query.size ? "?" + query : "");
      if (browser.location.hash !== hash) browser.location.hash = hash;
      else changed();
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
