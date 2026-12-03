import {
  CircleDot,
  Crosshair,
  FileText,
  House,
  Play,
  Plug,
  RadioTower,
  Settings as SettingsIcon,
  Smartphone,
  type LucideIcon,
} from "lucide-react";

export const PAGES = [
  { id: "overview", label: "首页", icon: House },
  { id: "devices", label: "设备", icon: Smartphone },
  { id: "cases", label: "用例", icon: FileText },
  { id: "runs", label: "运行", icon: Play },
  { id: "network", label: "抓包", icon: RadioTower },
  { id: "plugins", label: "插件", icon: Plug },
  { id: "inspect", label: "检查器", icon: Crosshair },
  { id: "record", label: "录制", icon: CircleDot },
  { id: "settings", label: "设置", icon: SettingsIcon },
] as const satisfies ReadonlyArray<{ id: string; label: string; icon: LucideIcon }>;

// These routes remain directly addressable from CLI and task context.
export const CONTEXT_PAGES = new Set<string>(["inspect", "record"]);
export const MAIN_PAGES = PAGES.filter(page => !CONTEXT_PAGES.has(page.id));

export type Page = typeof PAGES[number]["id"];

export const SETTINGS_TABS = { engine: "引擎", project: "项目", models: "模型", permissions: "权限与存储" } as const;
export type SettingsTab = keyof typeof SETTINGS_TABS;

export function pageFromHash(hash: string): Page {
  return PAGES.find(page => hash.split("?", 1)[0] === "#/" + page.id)?.id ?? "overview";
}

export function routeTarget(hash: string) {
  const page = pageFromHash(hash);
  const query = new URLSearchParams(hash.split("?").slice(1).join("?"));
  const tab = query.get("tab");
  const settingsTab = page === "settings" && tab !== null && Object.hasOwn(SETTINGS_TABS, tab) ? tab as SettingsTab : undefined;
  return { page, settingsTab, workspaceId: query.get("workspaceId") ?? "", deviceId: query.get("deviceId") ?? "", runId: query.get("runId") ?? "" };
}

export function createNavigation(browser: Pick<Window, "location" | "history" | "addEventListener" | "removeEventListener">) {
  const listeners = new Set<() => void>();
  const read = () => pageFromHash(browser.location.hash);
  const canonicalize = () => {
    const route = routeTarget(browser.location.hash);
    const query = new URLSearchParams();
    if (["inspect", "record"].includes(route.page)) {
      for (const key of ["workspaceId", "deviceId", "runId"] as const) if (route[key]) query.set(key, route[key]);
    }
    if (route.page === "network" && route.deviceId) query.set("deviceId", route.deviceId);
    if (route.settingsTab) query.set("tab", route.settingsTab);
    const hash = "#/" + read() + (query.size ? "?" + query : "");
    if (browser.location.hash !== hash) browser.history.replaceState(null, "", hash);
  };
  const changed = () => {
    canonicalize();
    for (const listener of listeners) listener();
  };
  return {
    read,
    navigate(page: Page, params?: { deviceId?: string }) {
      const query = new URLSearchParams();
      if (page === "network" && params?.deviceId) query.set("deviceId", params.deviceId);
      const hash = "#/" + page + (query.size ? "?" + query : "");
      if (browser.location.hash === hash) return;
      browser.location.hash = hash;
      changed();
    },
    subscribe(listener: () => void) {
      if (listeners.size === 0) {
        canonicalize();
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
